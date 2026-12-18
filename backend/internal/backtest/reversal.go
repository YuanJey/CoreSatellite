package backtest

import (
	"context"
	"math"

	"coresatellite/backend/internal/domain"
)

func runSupertrendReversal(ctx context.Context, candles []domain.Candle, result MonthlyResult) (MonthlyResult, error) {
	components := resonanceComponentSeries(candles)
	fast, risk := components[0], components[3]
	atr := atrSeries(candles, resonancePeriod)
	var trade MonthlyTrade
	var fills []resonanceFill
	direction := 0
	finish := func(time int64, price float64, reason string) {
		trade.FillCount = len(fills)
		for index := 1; index < len(fills); index++ {
			fill := fills[index]
			trade.ReversalAddOns = append(trade.ReversalAddOns, ReversalAddOn{
				Time: fill.entryTime, Price: fill.entryPrice, Multiplier: resonanceMultipliers[index],
				PnLR: resonancePnLR(fills[index:index+1], price, direction, result.FeeBps),
			})
		}
		result.Trades = append(result.Trades, finishResonanceTrade(trade, fills, time, price, reason, direction, result.FeeBps))
		fills = nil
	}
	for index := 2; index < len(candles); index++ {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		candle := candles[index]
		if candle.OpenTime < result.ReportStart {
			continue
		}
		if candle.CloseTime > result.ReportEnd {
			break
		}

		signal := index - 1
		nextDirection := fast[signal].direction
		flipped := nextDirection != 0 && fast[signal-1].direction == -nextDirection
		riskLine := risk[signal].line
		// A fill near the reference line still needs a meaningful sizing distance.
		distance := math.Max(math.Abs(candle.Open-riskLine), atr[signal])
		validDistance := risk[signal].direction != 0 && finite(distance) && distance > 0
		if flipped {
			if len(fills) > 0 {
				finish(candle.OpenTime, candle.Open, "fast_supertrend_reversal")
			}
			result.Metrics.CandidateCount++
			if !validDistance {
				continue
			}
			direction = nextDirection
			directionName := "long"
			if direction < 0 {
				directionName = "short"
			}
			trade = MonthlyTrade{
				CandleOpenTime: candle.OpenTime, Direction: directionName, EntryTime: candle.OpenTime,
				EntryPrice: candle.Open, ExtremePrice: candle.Open, StopPrice: riskLine,
			}
			fills = append(fills, resonanceFill{candle.OpenTime, candle.Open, distance, 0.5})
			result.Metrics.ActivatedCount++
			result.Metrics.TriggeredCount++
		} else if result.TrendMode == "supertrend_reversal" && len(fills) > 0 && validDistance {
			for len(fills) < 3 {
				stage := len(fills)
				line := components[stage]
				if line[signal-1].direction != -direction || line[signal].direction != direction ||
					components[1][signal].direction != direction {
					break
				}
				openRisk := 0.0
				for _, fill := range fills {
					adverseDistance := float64(direction) * (fill.entryPrice - riskLine)
					openRisk += fill.riskShare * math.Max(0, adverseDistance) / fill.riskDistance
				}
				share := math.Min(0.25, 1-openRisk)
				if share <= 0 {
					break
				}
				fills = append(fills, resonanceFill{candle.OpenTime, candle.Open, distance, share})
			}
		}
		if len(fills) > 0 && (index == len(candles)-1 || candles[index+1].CloseTime > result.ReportEnd) {
			finish(candle.CloseTime, candle.Close, "end_of_data")
		}
	}
	return result.finalizeTrades()
}
