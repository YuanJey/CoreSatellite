package backtest

import (
	"context"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const maChannelATRPeriod = 7

func IsMAChannel(trendMode string) bool {
	return maChannelPeriod(trendMode) > 0 || IsEMA7Channel(trendMode) || trendMode == EMA64HighLowTrendMode
}

func maChannelPeriod(trendMode string) int {
	switch trendMode {
	case "ma7_high_low":
		return machannel.Period
	case "ma8_high_low":
		return 8
	default:
		return 0
	}
}

type channelClose struct {
	high, low, atr        float64
	longStop, shortStop   float64
	blockLong, blockShort bool
}

func runMAChannel(ctx context.Context, candles []domain.Candle, result MonthlyResult, period int) (MonthlyResult, error) {
	atr := atrSeries(candles, maChannelATRPeriod)
	window := machannel.NewWindow(period)
	return runChannelBacktest(ctx, candles, result, func(index int) (channelClose, bool) {
		high, low := window.Add(candles, index)
		return channelClose{high: high, low: low, atr: atr[index], longStop: high, shortStop: low}, index+1 >= period
	})
}

func runChannelBacktest(ctx context.Context, candles []domain.Candle, result MonthlyResult, levelsAtClose func(int) (channelClose, bool)) (MonthlyResult, error) {
	var trade MonthlyTrade
	var stop, initialRisk, entryStop, entryATR float64
	var entryDirection string
	finish := func(time int64, price float64, reason string) {
		result.Trades = append(result.Trades, finishTrade(trade, time, price, reason, initialRisk, result.FeeBps))
		trade = MonthlyTrade{}
	}
	for index, candle := range candles {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		if candle.CloseTime > result.ReportEnd {
			break
		}
		inReport := candle.OpenTime >= result.ReportStart
		if inReport && trade.Direction == "" && entryDirection != "" {
			result.Metrics.CandidateCount++
			isLong := entryDirection == "long"
			if (isLong && candle.Open > entryStop) || (!isLong && candle.Open < entryStop) {
				stop = entryStop
				initialRisk = machannel.RiskDistance(candle.Open, stop, entryATR)
				trade = MonthlyTrade{
					CandleOpenTime: candle.OpenTime, Direction: entryDirection, EntryTime: candle.OpenTime,
					EntryPrice: candle.Open, ExtremePrice: candle.Open, StopPrice: stop, FillCount: 1,
				}
				result.Metrics.ActivatedCount++
				result.Metrics.TriggeredCount++
			} else {
				result.Metrics.RejectedEntryLocation++
			}
		}

		switch trade.Direction {
		case "long":
			if candle.Open <= stop {
				finish(candle.OpenTime, candle.Open, "ma_channel_stop_gap")
			} else if candle.Low <= stop {
				finish(candle.CloseTime, stop, "ma_channel_stop")
			}
		case "short":
			if candle.Open >= stop {
				finish(candle.OpenTime, candle.Open, "ma_channel_stop_gap")
			} else if candle.High >= stop {
				finish(candle.CloseTime, stop, "ma_channel_stop")
			}
		}

		entryDirection = ""
		if levels, confirmed := levelsAtClose(index); confirmed {
			if trade.Direction != "" {
				stop = machannel.Trail(trade.Direction, stop, levels.longStop, levels.shortStop)
			} else {
				entryDirection, _ = machannel.Signal(candle.Close, levels.high, levels.low)
				if (entryDirection == "long" && levels.blockLong) || (entryDirection == "short" && levels.blockShort) {
					entryDirection = ""
				}
				entryStop, entryATR = levels.longStop, levels.atr
				if entryDirection == "short" {
					entryStop = levels.shortStop
				}
			}
		}
		if trade.Direction != "" && (index == len(candles)-1 || candles[index+1].CloseTime > result.ReportEnd) {
			finish(candle.CloseTime, candle.Close, "end_of_data")
		}
	}
	return result.finalizeTrades()
}
