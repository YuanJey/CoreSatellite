package backtest

import (
	"context"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const SupertrendDynamicStopTrendMode = "supertrend_dynamic_stop"

func IsSupertrendDynamicStop(trendMode string) bool {
	return trendMode == SupertrendDynamicStopTrendMode
}

// runSupertrendDynamicStop 执行支持自定义 ATR 周期与倍数的 Supertrend 动态移动止损策略：
// 仅设置随 Supertrend 线单向移动的止损（不设止盈），当前 K 线止损后按收盘确认的最新趋势在下一根 K 线开盘价继续开仓。
func runSupertrendDynamicStop(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	trend := supertrendSeries(candles, result.STPeriod, result.STMultiplier)
	atr := atrSeries(candles, result.STPeriod)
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

		// 盘中先检查上一根已收盘确认的生效 Supertrend 止损价位
		switch trade.Direction {
		case "long":
			if candle.Open <= stop {
				finish(candle.OpenTime, candle.Open, "st_dynamic_stop_gap")
			} else if candle.Low <= stop {
				finish(candle.CloseTime, stop, "st_dynamic_stop")
			}
		case "short":
			if candle.Open >= stop {
				finish(candle.OpenTime, candle.Open, "st_dynamic_stop_gap")
			} else if candle.High >= stop {
				finish(candle.CloseTime, stop, "st_dynamic_stop")
			}
		}

		// 收盘结算：若仍持仓则随最新确认的 Supertrend 线单向移动止损；
		// 若空仓（含本根 K 线刚触发止损平仓）则按本根收盘确认的 Supertrend 方向在下一根开盘继续建仓。
		entryDirection = ""
		point := trend[index]
		if point.direction != 0 && finite(point.line) && finite(atr[index]) && atr[index] > 0 {
			if trade.Direction != "" {
				if (trade.Direction == "long" && point.direction == 1) || (trade.Direction == "short" && point.direction == -1) {
					stop = machannel.Trail(trade.Direction, stop, point.line, point.line)
				}
			} else {
				entryDirection = "short"
				if point.direction == 1 {
					entryDirection = "long"
				}
				entryStop = point.line
				entryATR = atr[index]
			}
		}

		if trade.Direction != "" && (index == len(candles)-1 || candles[index+1].CloseTime > result.ReportEnd) {
			finish(candle.CloseTime, candle.Close, "end_of_data")
		}
	}
	return result.finalizeTrades()
}
