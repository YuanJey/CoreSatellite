package backtest

import (
	"context"
	"errors"
	"math"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const (
	maChannelATRPeriod      = 7
	MA7OppositeFibTrendMode = "ma7_high_low_opposite_fib"
)

func IsMAChannel(trendMode string) bool {
	return maChannelPeriod(trendMode) > 0 ||
		trendMode == MA7OppositeFibTrendMode ||
		IsEMA7Channel(trendMode) ||
		trendMode == EMA64HighLowTrendMode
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

func runMA7OppositeFib(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	if result.Interval != "1d" {
		return MonthlyResult{}, errors.New("日线 MA7 斐波那契回测需要 1d 数据集")
	}
	atr := atrSeries(candles, maChannelATRPeriod)
	window := machannel.NewWindow(machannel.Period)
	var trade MonthlyTrade
	var stop, initialStop, initialRisk, entryStop, entryATR float64
	var fibStage int
	var entryDirection string
	finish := func(time int64, price float64, reason string) {
		result.Trades = append(result.Trades, finishTrade(trade, time, price, reason, initialRisk, result.FeeBps))
		trade = MonthlyTrade{}
		fibStage = 0
	}
	stopReason := func(gap bool) string {
		if fibStage > 0 {
			if gap {
				return "ma_fib_trail_stop_gap"
			}
			return "ma_fib_trail_stop"
		}
		if gap {
			return "ma_channel_stop_gap"
		}
		return "ma_channel_stop"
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
				initialStop = entryStop
				stop = initialStop
				fibStage = 0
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

		// 先检验当根开盘或盘中是否触及已生效止损，未触发时再按当根极值推进斐波那契阶梯
		switch trade.Direction {
		case "long":
			if candle.Open <= stop {
				finish(candle.OpenTime, candle.Open, stopReason(true))
			} else if candle.Low <= stop {
				finish(candle.CloseTime, stop, stopReason(false))
			} else {
				trade.ExtremePrice = math.Max(trade.ExtremePrice, candle.High)
				newStop, newStage := machannel.FibonacciLadderStop(trade.EntryPrice, initialStop, trade.ExtremePrice, "long")
				if newStage > fibStage && newStop > stop {
					stop, fibStage = newStop, newStage
					// 盘中最高点必先于收盘发生，若收盘已回落至新解锁阶梯止损下方则当日结算离场
					if candle.Close <= stop {
						finish(candle.CloseTime, stop, "ma_fib_trail_stop")
					}
				}
			}
		case "short":
			if candle.Open >= stop {
				finish(candle.OpenTime, candle.Open, stopReason(true))
			} else if candle.High >= stop {
				finish(candle.CloseTime, stop, stopReason(false))
			} else {
				trade.ExtremePrice = math.Min(trade.ExtremePrice, candle.Low)
				newStop, newStage := machannel.FibonacciLadderStop(trade.EntryPrice, initialStop, trade.ExtremePrice, "short")
				if newStage > fibStage && newStop < stop {
					stop, fibStage = newStop, newStage
					// 盘中最低点必先于收盘发生，若收盘已反弹至新解锁阶梯止损上方则当日结算离场
					if candle.Close >= stop {
						finish(candle.CloseTime, stop, "ma_fib_trail_stop")
					}
				}
			}
		}

		entryDirection = ""
		high, low := window.Add(candles, index)
		// 纯斐波那契阶梯模式忽略持仓期间对侧 MA7 摆动，仅在空仓时生成次日突破信号与初始对侧止损
		if index+1 >= machannel.Period && trade.Direction == "" {
			entryDirection, _ = machannel.Signal(candle.Close, high, low)
			entryStop, entryATR = low, atr[index]
			if entryDirection == "short" {
				entryStop = high
			}
		}
		if trade.Direction != "" && (index == len(candles)-1 || candles[index+1].CloseTime > result.ReportEnd) {
			finish(candle.CloseTime, candle.Close, "end_of_data")
		}
	}
	return result.finalizeTrades()
}
