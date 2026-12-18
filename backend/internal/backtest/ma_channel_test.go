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
