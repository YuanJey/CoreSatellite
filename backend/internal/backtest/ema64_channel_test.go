package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestEMA64UsesOppositeStopAfterFourHourConfirmation(t *testing.T) {
	const barsPerSignal = 16
	const executionMS = ema64SignalMS / barsPerSignal
	const start = ema64DayMS
	const firstEntry = ema64Period * barsPerSignal
	const firstStop = firstEntry + barsPerSignal
	const end = firstStop + barsPerSignal
	for _, side := range []string{"long", "short"} {
		t.Run(side, func(t *testing.T) {
			candles := make([]domain.Candle, end)
			for index := range candles {
				openTime := start + int64(index)*executionMS
				candles[index] = domain.Candle{
					OpenTime: openTime, CloseTime: openTime + executionMS - 1,
					Open: 100, High: 110, Low: 90, Close: 100,
				}
			}
			candles[firstEntry-1].High, candles[firstEntry-1].Close = 114, 112
			for index := firstEntry; index < firstStop; index++ {
				bar := &candles[index]
				bar.Open, bar.High, bar.Low, bar.Close = 112, 116, 105, 112
			}
			candles[firstStop].Open, candles[firstStop].Low = 110, 90.2
			// This extreme is inside the same UTC day but after the entry and exit.
			candles[end-1].High, candles[end-1].Low = 190, 10
			if side == "short" {
				for index := range candles {
					bar := &candles[index]
					bar.Open, bar.Close = 200-bar.Open, 200-bar.Close
					bar.High, bar.Low = 200-bar.Low, 200-bar.High
				}
			}
			result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "15m", ReportStart: start, ReportEnd: candles[end-1].CloseTime,
				STPeriod: 7, STMultiplier: 2, ATRPeriod: 7, BaseATRMultiplier: 0.5,
				TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, TrendMode: EMA64HighLowTrendMode,
			}, nil)
			if err != nil || len(result.Trades) != 1 {
				t.Fatalf("expected one trade, got %v, err %v", result.Trades, err)
			}
			trade := result.Trades[0]
			const longExit = 90.0 + (105-90)*(2.0/65)
			initialStop, exitPrice := 90.0, longExit
			if side == "short" {
				initialStop, exitPrice = 200-initialStop, 200-exitPrice
			}
			const expectedR = (longExit - 112) / (112 - 90)
			if trade.Direction != side || trade.EntryTime != candles[firstEntry].OpenTime || trade.ExitTime != candles[firstStop].CloseTime ||
				trade.ExitReason != "ma_channel_stop" || trade.StopPrice != initialStop || math.Abs(trade.ExitPrice-exitPrice) > 1e-9 ||
				math.Abs(trade.PnLR-expectedR) > 1e-9 {
				t.Fatalf("unexpected EMA64 trade: %+v", trade)
			}
		})
	}
}
