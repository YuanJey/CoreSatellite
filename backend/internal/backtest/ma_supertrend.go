package backtest

import (
	"context"
	"math"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const maSupertrendSTPeriod = 10
const maSupertrendSTMultiplier = 3.0

func runMASupertrend(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	trend := supertrendSeries(candles, maSupertrendSTPeriod, maSupertrendSTMultiplier)
	atr := atrSeries(candles, machannel.Period)
	var trade MonthlyTrade
	var risk, highMA, lowMA float64
	var window machannel.Window
	for index, candle := range candles {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		if candle.CloseTime > result.ReportEnd {
			break
		}
		if index >= machannel.Period && candle.OpenTime >= result.ReportStart {
			entryDuringBar := false
			signal := trend[index-1]
			direction := float64(signal.direction)
			side, limit, target, touch := "long", lowMA, highMA, candle.Low
			if direction < 0 {
				side, limit, target, touch = "short", highMA, lowMA, candle.High
			}
			stop := signal.line
			if trade.Direction == "" && signal.direction != 0 && lowMA < highMA {
				if direction*(limit-stop) > 0 {
					result.Metrics.CandidateCount++
					switch {
					case direction*(candle.Open-stop) <= 0:
						result.Metrics.RejectedEntryLocation++
					case direction*(touch-limit) <= 0:
						entry := candle.Open
						entryDuringBar = direction*(candle.Open-limit) > 0
						if entryDuringBar {
							entry = limit
						}
						trade = MonthlyTrade{
							CandleOpenTime: candle.OpenTime, Direction: side, EntryTime: candle.OpenTime,
							EntryPrice: entry, ExtremePrice: entry, StopPrice: stop, TargetPrice: target, FillCount: 1,
						}
						if entryDuringBar {
							trade.EntryTime = candle.CloseTime
						}
						risk = math.Max(math.Abs(stop-entry), atr[index-1])
						result.Metrics.ActivatedCount++
						result.Metrics.TriggeredCount++
					}
				}
			}
			if trade.Direction != "" {
				// Keep the initial bracket in the trade record for entry sizing.
				active := trade
				active.StopPrice, active.TargetPrice = stop, target
				exitTime, exitPrice, reason := candle.OpenTime, candle.Open, "ma_st_reversal"
				if trade.Direction == side {
					exitTime, exitPrice, reason = maSupertrendExit(candle, active, entryDuringBar)
				}
				if reason == "" && (index == len(candles)-1 || candles[index+1].CloseTime > result.ReportEnd) {
					exitTime, exitPrice, reason = candle.CloseTime, candle.Close, "end_of_data"
				}
				if reason != "" {
					result.Trades = append(result.Trades, finishTrade(trade, exitTime, exitPrice, reason, risk, result.FeeBps))
					trade = MonthlyTrade{}
				}
			}
		}
		highMA, lowMA = window.Add(candles, index)
	}
	return result.finalizeTrades()
}

func maSupertrendExit(candle domain.Candle, trade MonthlyTrade, entryDuringBar bool) (int64, float64, string) {
	direction := 1.0
	adverse, favorable := candle.Low, candle.High
	if trade.Direction == "short" {
		direction = -1
		adverse, favorable = candle.High, candle.Low
	}
	if !entryDuringBar {
		if direction*(candle.Open-trade.StopPrice) <= 0 {
			return candle.OpenTime, candle.Open, "ma_st_stop_gap"
		}
		if direction*(candle.Open-trade.TargetPrice) >= 0 {
			return candle.OpenTime, candle.Open, "ma_st_target"
		}
	}
	if direction*(adverse-trade.StopPrice) <= 0 {
		return candle.CloseTime, trade.StopPrice, "ma_st_stop"
	}
	// The favorable extreme may have occurred before the limit entry filled.
	if (!entryDuringBar && direction*(favorable-trade.TargetPrice) >= 0) ||
		direction*(candle.Close-trade.TargetPrice) >= 0 {
		return candle.CloseTime, trade.TargetPrice, "ma_st_target"
	}
	return 0, 0, ""
}
