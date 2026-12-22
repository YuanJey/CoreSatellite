package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestEMA7UpdatesOppositeStopAfterDailyClose(t *testing.T) {
	const day = int64(86_400_000)
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			candles := make([]domain.Candle, 9)
			for index := range candles {
				candles[index] = domain.Candle{
					OpenTime: int64(index+1) * day, CloseTime: int64(index+2)*day - 1,
					Open: 100, High: 101, Low: 99, Close: 100,
				}
			}
			candles[6].High, candles[6].Close = 106, 105
			candles[7].Open, candles[7].High, candles[7].Low, candles[7].Close = 106, 108, 101, 106
			candles[8].Open, candles[8].High, candles[8].Low = 103, 107, 99.4
			initialStop, movedStop := 99.0, 99.5
			if side == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
				initialStop, movedStop = 200-initialStop, 200-movedStop
			}
			result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: candles[8].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: EMA7HighLowTrendMode,
			}, nil)
			if err != nil || len(result.Trades) != 1 {
				t.Fatalf("expected one EMA7 trade, got %v, err %v", result.Trades, err)
			}
			trade := result.Trades[0]
			const expectedR = (99.5 - 106) / (106 - 99)
			if trade.Direction != side || trade.EntryTime != candles[7].OpenTime || trade.ExitTime != candles[8].CloseTime ||
				trade.ExitReason != "ma_channel_stop" || trade.StopPrice != initialStop || trade.ExitPrice != movedStop ||
				math.Abs(trade.PnLR-expectedR) > 1e-9 {
				t.Fatalf("unexpected EMA7 trade: %+v", trade)
			}
		})
	}
}

func TestEMA7SmoothedStopWarmsUpAndUsesOneLine(t *testing.T) {
	const day = int64(86_400_000)
	const entry = 18
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			candles := make([]domain.Candle, entry+1)
			for index := range candles {
				candles[index] = domain.Candle{
					OpenTime: int64(index+1) * day, CloseTime: int64(index+2)*day - 1,
					Open: 100, High: 102, Low: 98, Close: 100,
				}
			}
			// An EMA7 breakout before the shared stop line is ready.
			candles[6].Open, candles[6].High, candles[6].Low, candles[6].Close = 90, 115, 86, 109
			candles[7].Open, candles[7].High, candles[7].Low = 101, 104, 95
			// OHLC4 is 105 at this close. Before it, OHLC4 was always 100.
			candles[entry-1].High, candles[entry-1].Close = 112, 110
			candles[entry].Open, candles[entry].High, candles[entry].Low, candles[entry].Close = 111, 112, 100.1, 101
			stop := 100.0 + (5.0/3.0)/14.0
			if side == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
				stop = 200 - stop
			}
			result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: candles[entry].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: EMA7SmoothedStopTrendMode,
			}, nil)
			if err != nil || len(result.Trades) != 1 || result.Metrics.CandidateCount != 1 {
				t.Fatalf("expected one EMA7 trade after smoothing warmup, got %+v, err %v", result.Trades, err)
			}
			trade := result.Trades[0]
			if trade.Direction != side || trade.EntryTime != candles[entry].OpenTime || trade.ExitTime != candles[entry].CloseTime ||
				trade.ExitReason != "ma_channel_stop" || math.Abs(trade.StopPrice-stop) > 1e-9 || math.Abs(trade.ExitPrice-stop) > 1e-9 {
				t.Fatalf("unexpected shared-stop trade: %+v", trade)
			}
		})
	}
}

func TestEMA7TickReplayUsesPreviousDayAndStopsInTradeOrder(t *testing.T) {
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			const firstSession = 18
			candles := make([]domain.Candle, firstSession+2)
			for index := range candles {
				openTime := int64(index+1) * utcDayMillis
				candles[index] = domain.Candle{
					OpenTime: openTime, CloseTime: openTime + utcDayMillis - 1,
					Open: 100, High: 102, Low: 98, Close: 100,
				}
			}
			signalDay := &candles[firstSession]
			signalDay.Open, signalDay.High, signalDay.Low, signalDay.Close = 99, 110, 99, 109
			nextDay := &candles[firstSession+1]
			nextDay.Open, nextDay.High, nextDay.Low, nextDay.Close = 109, 109, 108, 108

			open := signalDay.OpenTime
			sessions := map[int64][]domain.Tick{
				open: {
					{ID: 1, Timestamp: open, Price: 99},
					{ID: 2, Timestamp: open + 1, Price: 103},
					{ID: 3, Timestamp: open + 1, Price: 99},
					{ID: 4, Timestamp: open + 2, Price: 110},
					{ID: 5, Timestamp: signalDay.CloseTime, Price: 109},
				},
				nextDay.OpenTime: {
					{ID: 6, Timestamp: nextDay.OpenTime, Price: 109},
					{ID: 7, Timestamp: nextDay.CloseTime, Price: 108},
				},
			}
			if side == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
				for _, ticks := range sessions {
					for index := range ticks {
						ticks[index].Price = 200 - ticks[index].Price
					}
				}
			}
			loadTicks := func(_ context.Context, _ string, start, _ int64) ([]domain.Tick, error) {
				return sessions[start], nil
			}
			request := MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: open, ReportEnd: nextDay.CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: EMA7SmoothedIntradayTickMode,
			}
			intraday, err := RunMonthly(context.Background(), candles, request, loadTicks)
			if err != nil || len(intraday.Trades) != 1 {
				t.Fatalf("expected one intraday entry with no same-day reentry, got %+v, err %v", intraday.Trades, err)
			}
			trade := intraday.Trades[0]
			stopFill := ema7MarketFill(sessions[open][2].Price, side == "short", intraday.SlippageBps)
			if trade.Direction != side || trade.EntryTime != open+1 || trade.ExitTime != open+1 ||
				math.Abs(trade.StopPrice-100) > 1e-9 || trade.ExitPrice != stopFill || trade.ExitReason != "ma_channel_stop" {
				t.Fatalf("intraday must enter before the second same-millisecond print and exit at that print: %+v", trade)
			}

			request.TrendMode = EMA7SmoothedCloseTickMode
			baseline, err := RunMonthly(context.Background(), candles, request, loadTicks)
			if err != nil || len(baseline.Trades) != 1 {
				t.Fatalf("expected one close-confirmed entry, got %+v, err %v", baseline.Trades, err)
			}
			trade = baseline.Trades[0]
			if trade.Direction != side || trade.EntryTime != nextDay.OpenTime || trade.ExitReason != "end_of_data" {
				t.Fatalf("close-confirmed entry must wait for the next session's first print: %+v", trade)
			}
		})
	}
}

func TestEMA7SmoothedSlopeFiltersAdverseSlopeAndEntersOnAlignedSlope(t *testing.T) {
	const day = int64(86_400_000)
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			candles := make([]domain.Candle, 21)
			for index := range candles {
				candles[index] = domain.Candle{
					OpenTime: int64(index+1) * day, CloseTime: int64(index+2)*day - 1,
					Open: 100, High: 102, Low: 98, Close: 100,
				}
			}
			// 第 18 根日线收盘仍处于通道内，但压低 OHLC4=97 使首个就绪平滑止损值低于 100
			candles[17].Open, candles[17].High, candles[17].Low, candles[17].Close = 95, 99, 95, 99
			// 第 19 根日线收盘突破 EMA7 High，但当根 OHLC4=97 使平滑止损线斜率仍为负，应被斜率过滤拦截
			candles[18].Open, candles[18].High, candles[18].Low, candles[18].Close = 92, 103, 91, 102
			// 第 20 根日线继续上攻（OHLC4=107），平滑止损线斜率转正且收盘突破 EMA7 High，触发第 21 根开盘建仓
			candles[19].Open, candles[19].High, candles[19].Low, candles[19].Close = 103, 112, 102, 111
			candles[20].Open, candles[20].High, candles[20].Low, candles[20].Close = 111, 113, 108, 112

			if side == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
			}

			req := MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: candles[20].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: EMA7SmoothedSlopeTrendMode,
			}
			slopeFiltered, err := RunMonthly(context.Background(), candles, req, nil)
			if err != nil || len(slopeFiltered.Trades) != 1 || slopeFiltered.Metrics.CandidateCount != 1 {
				t.Fatalf("expected exactly one aligned-slope trade, got %+v, err %v", slopeFiltered.Trades, err)
			}
			trade := slopeFiltered.Trades[0]
			if trade.Direction != side || trade.EntryTime != candles[20].OpenTime || trade.ExitReason != "end_of_data" {
				t.Fatalf("unexpected slope-filtered trade: %+v", trade)
			}

			// 对照验证：未启用斜率过滤的原版平滑止损模式会在第 20 根开盘提前入场
			req.TrendMode = EMA7SmoothedStopTrendMode
			unfiltered, err := RunMonthly(context.Background(), candles, req, nil)
			if err != nil || len(unfiltered.Trades) != 1 || unfiltered.Trades[0].EntryTime != candles[19].OpenTime {
				t.Fatalf("expected unfiltered mode to enter one day earlier on counter-slope breakout, got %+v, err %v", unfiltered.Trades, err)
			}
		})
	}
}
