package backtest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const (
	EMA7SmoothedCloseTickMode    = "ema7_smoothed_close_tick"
	EMA7SmoothedIntradayTickMode = "ema7_smoothed_intraday_tick"
	ema7ReplaySlippageBps        = 1.0
	utcDayMillis                 = int64(24 * time.Hour / time.Millisecond)
)

func IsEMA7TickReplay(mode string) bool {
	return mode == EMA7SmoothedCloseTickMode || mode == EMA7SmoothedIntradayTickMode
}

func runEMA7TickReplay(ctx context.Context, candles []domain.Candle, result MonthlyResult, loadTicks TickLoader) (MonthlyResult, error) {
	if result.Interval != "1d" || result.ReportStart%utcDayMillis != 0 || (result.ReportEnd+1)%utcDayMillis != 0 {
		return MonthlyResult{}, errors.New("EMA7 逐笔回测需要完整的 UTC 日线起止日期")
	}
	if loadTicks == nil {
		return MonthlyResult{}, errors.New("EMA7 逐笔回测需要逐笔成交数据")
	}

	result.SlippageBps = ema7ReplaySlippageBps
	intraday := result.TrendMode == EMA7SmoothedIntradayTickMode
	atClose := ema7LevelsAtClose(candles, true)
	var previousCandle domain.Candle
	var levels channelClose
	var ready bool
	var trade MonthlyTrade
	var stop, initialRisk float64
	var lastTick domain.Tick
	finish := func(tick domain.Tick, reason string) {
		price := ema7MarketFill(tick.Price, trade.Direction == "short", result.SlippageBps)
		result.Trades = append(result.Trades, finishTrade(trade, tick.Timestamp, price, reason, initialRisk, result.FeeBps))
		trade = MonthlyTrade{}
	}

	expectedOpen := result.ReportStart
	for index, candle := range candles {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		if candle.OpenTime > result.ReportEnd {
			break
		}
		if candle.OpenTime >= result.ReportStart {
			if candle.OpenTime != expectedOpen || candle.CloseTime != expectedOpen+utcDayMillis-1 {
				return MonthlyResult{}, missingEMA7ReplayDay(expectedOpen)
			}
			if !ready || previousCandle.CloseTime+1 != candle.OpenTime || !finite(levels.atr) || levels.atr <= 0 {
				return MonthlyResult{}, errors.New("EMA7 逐笔回测起始日前需要连续日线预热")
			}
			ticks, err := loadTicks(ctx, result.Symbol, candle.OpenTime, candle.CloseTime)
			if err != nil {
				return MonthlyResult{}, err
			}
			if len(ticks) == 0 {
				return MonthlyResult{}, fmt.Errorf("%s 无逐笔成交数据", time.UnixMilli(expectedOpen).UTC().Format(time.DateOnly))
			}

			if trade.Direction != "" {
				stop = machannel.Trail(trade.Direction, stop, levels.longStop, levels.shortStop)
			}
			stoppedToday := false
			previousPrice := previousCandle.Close
			for i, tick := range ticks {
				if i%4096 == 0 && ctx.Err() != nil {
					return MonthlyResult{}, ctx.Err()
				}
				if tick.Timestamp < candle.OpenTime || tick.Timestamp > candle.CloseTime || tick.Price <= 0 || !finite(tick.Price) ||
					(i > 0 && (tick.Timestamp < lastTick.Timestamp || (tick.Timestamp == lastTick.Timestamp && tick.ID <= lastTick.ID))) {
					return MonthlyResult{}, fmt.Errorf("%s 逐笔成交价格或时间顺序无效", time.UnixMilli(expectedOpen).UTC().Format(time.DateOnly))
				}
				lastTick = tick
				if trade.Direction != "" {
					if (trade.Direction == "long" && tick.Price <= stop) || (trade.Direction == "short" && tick.Price >= stop) {
						reason := "ma_channel_stop"
						if i == 0 {
							reason = "ma_channel_stop_gap"
						}
						finish(tick, reason)
						stoppedToday = true
					}
				} else if !stoppedToday {
					direction := ema7ReplayEntry(intraday, i == 0, previousPrice, tick.Price, levels)
					if direction != "" {
						result.Metrics.CandidateCount++
						isLong := direction == "long"
						price := ema7MarketFill(tick.Price, isLong, result.SlippageBps)
						entryStop := levels.shortStop
						if isLong {
							entryStop = levels.longStop
						}
						if (isLong && tick.Price > entryStop && price > entryStop) || (!isLong && tick.Price < entryStop && price < entryStop) {
							stop = entryStop
							initialRisk = machannel.RiskDistance(price, stop, levels.atr)
							trade = MonthlyTrade{
								CandleOpenTime: candle.OpenTime, Direction: direction, EntryTime: tick.Timestamp, EntryPrice: price,
								ExtremePrice: tick.Price, StopPrice: stop, FillCount: 1,
							}
							result.Metrics.ActivatedCount++
							result.Metrics.TriggeredCount++
						} else {
							result.Metrics.RejectedEntryLocation++
						}
					}
				}
				previousPrice = tick.Price
			}
			expectedOpen += utcDayMillis
		}
		levels, ready = atClose(index)
		previousCandle = candle
	}
	if expectedOpen != result.ReportEnd+1 {
		return MonthlyResult{}, missingEMA7ReplayDay(expectedOpen)
	}
	if trade.Direction != "" {
		finish(lastTick, "end_of_data")
	}
	return result.finalizeTrades()
}

func missingEMA7ReplayDay(openTime int64) error {
	return fmt.Errorf("缺少完整 UTC 日线 %s", time.UnixMilli(openTime).UTC().Format(time.DateOnly))
}

func ema7ReplayEntry(intraday, firstTick bool, previousPrice, currentPrice float64, levels channelClose) string {
	if intraday {
		if previousPrice <= levels.high && currentPrice > levels.high {
			return "long"
		}
		if previousPrice >= levels.low && currentPrice < levels.low {
			return "short"
		}
	} else if firstTick {
		direction, _ := machannel.Signal(previousPrice, levels.high, levels.low)
		return direction
	}
	return ""
}

func ema7MarketFill(price float64, buy bool, slippageBps float64) float64 {
	if buy {
		return price * (1 + slippageBps/10_000)
	}
	return price * (1 - slippageBps/10_000)
}
