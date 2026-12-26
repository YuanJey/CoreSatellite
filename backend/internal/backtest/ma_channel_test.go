package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestMAChannelUsesPreviousStopBeforeUpdatingAtClose(t *testing.T) {
	candles := make([]domain.Candle, 9)
	for index := range candles {
		candles[index] = domain.Candle{
			OpenTime: int64(index+1) * 100, CloseTime: int64(index+2)*100 - 1,
			Open: 100, Close: 100, High: 101, Low: 99,
		}
	}
	candles[6].Close, candles[6].High = 109, 110
	candles[7].Open, candles[7].Close, candles[7].High, candles[7].Low = 110, 119, 120, 103
	candles[8].Open, candles[8].Close, candles[8].High, candles[8].Low = 119, 108, 120, 104

	for _, direction := range []string{"long", "short"} {
		t.Run(direction, func(t *testing.T) {
			input := append([]domain.Candle(nil), candles...)
			expectedStop := 105.0
			if direction == "short" {
				for index := range input {
					candle := &input[index]
					candle.Open, candle.Close = 200-candle.Open, 200-candle.Close
					candle.High, candle.Low = 200-candle.Low, 200-candle.High
				}
				expectedStop = 95
			}
			result, err := runMAChannel(context.Background(), input, MonthlyResult{ReportStart: 800, ReportEnd: 999}, 7)
			if err != nil || len(result.Trades) != 1 {
				t.Fatalf("expected one trade, got %v, err %v", result.Trades, err)
			}
			trade := result.Trades[0]
			if trade.Direction != direction || trade.EntryTime != 800 || trade.ExitTime != 999 ||
				trade.ExitReason != "ma_channel_stop" || math.Abs(trade.ExitPrice-expectedStop) > 1e-9 {
				t.Fatalf("unexpected trade: %+v", trade)
			}
		})
	}
}

func TestMA8UsesEightBarStopAndATR7ForSizing(t *testing.T) {
	candles := make([]domain.Candle, 9)
	for index := range candles {
		candles[index] = domain.Candle{
			OpenTime: int64(index+1) * 100, CloseTime: int64(index+2)*100 - 1,
			Open: 100, Close: 100, High: 101, Low: 99,
		}
	}
	candles[7].Close, candles[7].High, candles[7].Low = 103, 105, 97
	candles[8].Open, candles[8].Close, candles[8].High, candles[8].Low = 102, 103, 104, 101
	multiplier, cap := 1.05, 2.0
	result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
		Symbol: "ETHUSDT", Interval: "1d", ReportStart: 100, ReportEnd: 999,
		STPeriod: 7, STMultiplier: 2, ATRPeriod: 14, BaseATRMultiplier: 0.5,
		TimeoutMS: 900_000, MinRemainingRatio: 0.15, MaxRemainingRatio: 0.8,
		TargetR: 3, FeeBps: 5, TrendMode: "ma8_high_low", EntryMode: "trailing",
		UsePeakEquitySizing: true, InitialCapital: 10_000, RiskFraction: 0.01,
		LossStreakMultiplier: &multiplier, LossStreakMaxMultiplier: &cap,
	}, nil)
	if err != nil || len(result.Trades) != 1 {
		t.Fatalf("expected one MA8 trade, got %v, err %v", result.Trades, err)
	}
	if result.ATRPeriod != 7 || result.EntryMode != "trend_following" || result.ExitMode != "ma_channel_stop" ||
		result.LossStreakMultiplier != multiplier || result.LossStreakMaxMultiplier == nil || *result.LossStreakMaxMultiplier != cap {
		t.Fatalf("unexpected MA8 parameters: %+v", result)
	}
	trade := result.Trades[0]
	const ma8Stop = 101.5
	const atr7 = (6*2.0 + 8) / 7
	const expectedR = (ma8Stop - 102 - (ma8Stop+102)*0.0005) / atr7
	if trade.Direction != "long" || trade.EntryTime != 900 || trade.ExitReason != "ma_channel_stop" ||
		trade.ExitPrice != ma8Stop || trade.RiskBudget != 100 || math.Abs(trade.PnLR-expectedR) > 1e-9 {
		t.Fatalf("unexpected MA8 trade: %+v", trade)
	}
}

func TestMA7OppositeFibLocksInitialStopAndStepsThroughFibonacciLevels(t *testing.T) {
	const day = int64(86_400_000)
	for _, direction := range []string{"long", "short"} {
		t.Run(direction, func(t *testing.T) {
			candles := make([]domain.Candle, 11)
			for index := range candles {
				candles[index] = domain.Candle{
					OpenTime: int64(index+1) * day, CloseTime: int64(index+2)*day - 1,
					Open: 100, High: 101, Low: 99, Close: 100,
				}
			}
			// 第 7 根收盘突破 MA7 High(102)，锁定初始对侧止损 MA7 Low = 99
			candles[6].High, candles[6].Close = 108, 107
			// 第 8 根开盘 109 建仓（基准幅度 10），最高 115 未达 1.618(115.18)，即使当日低点抬高也不移动初始止损 99
			candles[7].Open, candles[7].High, candles[7].Low, candles[7].Close = 109, 115, 105, 114
			// 第 9 根盘中下探 99.2（高于初始止损 99 但低于实时 MA7 Low 99.857）必须存活，随后冲上 116 触达 1.618，止损移至 1.0(109)
			candles[8].Open, candles[8].High, candles[8].Low, candles[8].Close = 114, 116, 99.2, 115
			// 第 10 根冲高 136 跨越 2.618 直达 3.618(135.18)，止损跳升至上一级 2.618(125.18)
			candles[9].Open, candles[9].High, candles[9].Low, candles[9].Close = 115, 136, 114, 130
			// 第 11 根回撤下探 124，在 2.618(125.18) 触发斐波那契阶梯止盈离场
			candles[10].Open, candles[10].High, candles[10].Low, candles[10].Close = 129, 131, 124, 126

			expectedInitialStop, expectedExit := 99.0, 125.18
			if direction == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
				expectedInitialStop, expectedExit = 200-expectedInitialStop, 200-expectedExit
			}

			result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: candles[10].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: MA7OppositeFibTrendMode,
			}, nil)
			if err != nil || len(result.Trades) != 1 {
				t.Fatalf("expected one MA7 fib trade, got %+v, err %v", result.Trades, err)
			}
			trade := result.Trades[0]
			if trade.Direction != direction || trade.EntryTime != candles[7].OpenTime || trade.ExitTime != candles[10].CloseTime ||
				trade.ExitReason != "ma_fib_trail_stop" || math.Abs(trade.StopPrice-expectedInitialStop) > 1e-9 ||
				math.Abs(trade.ExitPrice-expectedExit) > 1e-9 {
				t.Fatalf("unexpected MA7 fib trade: %+v", trade)
			}

			// 验证同根冲高触达 1.618 后尾盘跌破 1.0 开仓价收盘时，当日按开仓保本价止盈离场
			sameBar := candles[:9]
			if direction == "long" {
				sameBar[8] = domain.Candle{OpenTime: 9 * day, CloseTime: 10*day - 1, Open: 114, High: 116, Low: 107, Close: 108}
			} else {
				sameBar[8] = domain.Candle{OpenTime: 9 * day, CloseTime: 10*day - 1, Open: 86, High: 93, Low: 84, Close: 92}
			}
			intradayRes, err := RunMonthly(context.Background(), sameBar, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: sameBar[8].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: MA7OppositeFibTrendMode,
			}, nil)
			if err != nil || len(intradayRes.Trades) != 1 {
				t.Fatalf("expected one same-bar breakeven trade, got %+v, err %v", intradayRes.Trades, err)
			}
			beTrade := intradayRes.Trades[0]
			if beTrade.ExitTime != sameBar[8].CloseTime || beTrade.ExitReason != "ma_fib_trail_stop" ||
				math.Abs(beTrade.ExitPrice-beTrade.EntryPrice) > 1e-9 {
				t.Fatalf("expected breakeven exit at entry price on same-bar reversal: %+v", beTrade)
			}
		})
	}
}
