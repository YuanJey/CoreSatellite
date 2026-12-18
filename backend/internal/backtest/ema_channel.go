package backtest

import (
	"context"
	"errors"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const (
	EMA7HighLowTrendMode      = "ema7_high_low_opposite"
	EMA7SmoothedStopTrendMode = machannel.SmoothedEMA7Mode
)

func IsEMA7Channel(trendMode string) bool {
	return trendMode == EMA7HighLowTrendMode || trendMode == EMA7SmoothedStopTrendMode || IsEMA7TickReplay(trendMode)
}

func runEMA7Channel(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	if result.Interval != "1d" {
		return MonthlyResult{}, errors.New("日线 EMA7 回测需要 1d 数据集")
	}
	return runChannelBacktest(ctx, candles, result, ema7LevelsAtClose(candles, result.TrendMode == EMA7SmoothedStopTrendMode))
}

func ema7LevelsAtClose(candles []domain.Candle, useSmoothedStop bool) func(int) (channelClose, bool) {
	atr := atrSeries(candles, maChannelATRPeriod)
	window := machannel.NewEMAWindow(7)
	var smoothedStop machannel.SmoothedStopWindow
	return func(index int) (channelClose, bool) {
		candle := candles[index]
		high, low, ready := window.Add(candle)
		levels := channelClose{
			high: high, low: low, atr: atr[index],
			longStop: low, shortStop: high,
		}
		if useSmoothedStop {
			line, stopReady := smoothedStop.Add(candle)
			levels.longStop, levels.shortStop = line, line
			ready = ready && stopReady
		}
		return levels, ready
	}
}
