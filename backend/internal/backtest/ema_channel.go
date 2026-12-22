package backtest

import (
	"context"
	"errors"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const (
	EMA7HighLowTrendMode       = "ema7_high_low_opposite"
	EMA7SmoothedStopTrendMode  = machannel.SmoothedEMA7Mode
	EMA7SmoothedSlopeTrendMode = machannel.SmoothedSlopeEMA7Mode
)

func IsEMA7Channel(trendMode string) bool {
	return trendMode == EMA7HighLowTrendMode ||
		trendMode == EMA7SmoothedStopTrendMode ||
		trendMode == EMA7SmoothedSlopeTrendMode ||
		IsEMA7TickReplay(trendMode)
}

func runEMA7Channel(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	if result.Interval != "1d" {
		return MonthlyResult{}, errors.New("日线 EMA7 回测需要 1d 数据集")
	}
	useSmoothedStop := result.TrendMode == EMA7SmoothedStopTrendMode || result.TrendMode == EMA7SmoothedSlopeTrendMode
	requireAlignedSlope := result.TrendMode == EMA7SmoothedSlopeTrendMode
	return runChannelBacktest(ctx, candles, result, ema7LevelsWithOptions(candles, useSmoothedStop, requireAlignedSlope))
}

func ema7LevelsAtClose(candles []domain.Candle, useSmoothedStop bool) func(int) (channelClose, bool) {
	return ema7LevelsWithOptions(candles, useSmoothedStop, false)
}

func ema7LevelsWithOptions(candles []domain.Candle, useSmoothedStop, requireAlignedSlope bool) func(int) (channelClose, bool) {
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
			if requireAlignedSlope {
				slope, hasSlope := smoothedStop.Slope()
				// 仅允许与平滑止损线一阶斜率严格同向的突破信号开仓
				levels.blockLong = !hasSlope || slope <= 0
				levels.blockShort = !hasSlope || slope >= 0
			}
			ready = ready && stopReady
		}
		return levels, ready
	}
}
