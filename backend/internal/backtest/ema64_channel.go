package backtest

import (
	"context"
	"errors"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const (
	EMA64HighLowTrendMode = "ema64_4h_high_low"
	ema64Period           = 64
	ema64SignalMS         = int64(4 * time.Hour / time.Millisecond)
	ema64DayMS            = int64(24 * time.Hour / time.Millisecond)
)

func runEMA64Channel(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	var executionMS int64
	switch result.Interval {
	case "15m":
		executionMS = int64(15 * time.Minute / time.Millisecond)
	case "4h":
		executionMS = ema64SignalMS
	default:
		return MonthlyResult{}, errors.New("4 小时 EMA64 回测需要 15m 或 4h 数据集")
	}
	for index, candle := range candles {
		if candle.OpenTime%executionMS != 0 || candle.CloseTime != candle.OpenTime+executionMS-1 ||
			(index > 0 && candle.OpenTime != candles[index-1].CloseTime+1) {
			return MonthlyResult{}, errors.New("4 小时 EMA64 回测需要按 UTC 对齐且连续的 K 线")
		}
		if candle.Low <= 0 || candle.Low > min(candle.Open, candle.Close) || candle.High < max(candle.Open, candle.Close) {
			return MonthlyResult{}, errors.New("4 小时 EMA64 回测发现无效的 K 线价格")
		}
	}
	signals := aggregateUTCChannelCandles(candles, executionMS, ema64SignalMS)
	if len(signals) < ema64Period {
		return MonthlyResult{}, errors.New("4 小时 EMA64 至少需要 64 根完整的 4h K 线来预热")
	}
	days := aggregateUTCChannelCandles(candles, executionMS, ema64DayMS)
	dailyATR := atrSeries(days, maChannelATRPeriod)
	signalIndex, confirmedDays := 0, 0
	window := machannel.NewEMAWindow(ema64Period)
	return runChannelBacktest(ctx, candles, result, func(index int) (channelClose, bool) {
		if signalIndex >= len(signals) || signals[signalIndex].CloseTime != candles[index].CloseTime {
			return channelClose{}, false
		}
		point := signals[signalIndex]
		signalIndex++
		high, low, ready := window.Add(point)
		if !ready {
			return channelClose{}, false
		}
		for confirmedDays < len(days) && days[confirmedDays].CloseTime <= point.CloseTime {
			confirmedDays++
		}
		if confirmedDays < maChannelATRPeriod {
			return channelClose{}, false
		}
		return channelClose{
			high: high, low: low, atr: dailyATR[confirmedDays-1],
			longStop: low, shortStop: high,
		}, true
	})
}

// The input has already been checked for contiguity. Drop partial periods at either edge.
func aggregateUTCChannelCandles(candles []domain.Candle, executionMS, intervalMS int64) []domain.Candle {
	if executionMS == intervalMS {
		return candles
	}
	barsPerCandle := int(intervalMS / executionMS)
	result := make([]domain.Candle, 0, len(candles)/barsPerCandle)
	first := 0
	for first < len(candles) && candles[first].OpenTime%intervalMS != 0 {
		first++
	}
	for first+barsPerCandle <= len(candles) {
		last := first + barsPerCandle - 1
		bar := candles[first]
		bar.Close, bar.CloseTime = candles[last].Close, candles[last].CloseTime
		for _, next := range candles[first+1 : last+1] {
			bar.High = max(bar.High, next.High)
			bar.Low = min(bar.Low, next.Low)
			bar.Volume += next.Volume
		}
		result = append(result, bar)
		first = last + 1
	}
	return result
}
