package machannel

import (
	"errors"
	"math"

	"coresatellite/backend/internal/domain"
)

const GridDay int64 = 86_400_000
const GridPeriod = 14

type GridEMAMode string

const (
	GridEMAPauseAdd  GridEMAMode = "pause_add"
	GridEMABreakEven GridEMAMode = "break_even"
)

func (mode GridEMAMode) Valid() bool {
	return mode == "" || mode == GridEMAPauseAdd || mode == GridEMABreakEven
}

func GridEMAAdverse(side int, price, ema float64) bool {
	return ema > 0 && float64(side)*(price-ema) <= 0
}

// GridTarget returns the regular profit target or the estimated fee-adjusted breakeven.
func GridTarget(side int, average, takeProfit, fee float64, breakEven bool) float64 {
	direction := float64(side)
	if breakEven {
		return average * (1 + direction*fee) / (1 - direction*fee)
	}
	return average * (1 + direction*takeProfit)
}

type GridSignal struct {
	High, Low, EMA, ATR float64
	Side                int
}

type GridWindow struct {
	channel Window
	ema     float64
}

func NewGridWindow() GridWindow { return GridWindow{channel: NewWindow(GridPeriod)} }

func (w *GridWindow) Add(candles []domain.Candle, index int) (GridSignal, error) {
	bar := candles[index]
	ohlc4 := (bar.Open + bar.High + bar.Low + bar.Close) / 4
	if math.IsNaN(ohlc4) || math.IsInf(ohlc4, 0) || ohlc4 <= 0 || bar.Low <= 0 || bar.High < bar.Low {
		return GridSignal{}, errors.New("逐笔网格收到无效日线价格")
	}
	if index == 0 {
		w.ema = ohlc4
	} else {
		w.ema += (ohlc4 - w.ema) * (2.0 / (GridPeriod + 1))
	}
	high, low := w.channel.Add(candles, index)
	return GridSignal{High: high, Low: low, EMA: w.ema}, nil
}

func ConfirmedGridSignals(candles []domain.Candle) (map[int64]GridSignal, error) {
	window := NewGridWindow()
	signals := make(map[int64]GridSignal)
	var recent [3]GridSignal
	var atr, previousClose float64
	for i, bar := range candles {
		if bar.OpenTime%GridDay != 0 || bar.CloseTime != bar.OpenTime+GridDay-1 ||
			(i > 0 && bar.OpenTime != candles[i-1].CloseTime+1) {
			return nil, errors.New("逐笔网格需要连续的完整 UTC 日线")
		}
		level, err := window.Add(candles, i)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			previousClose = bar.Close
		}
		if i < GridPeriod {
			// Wilder ATR starts with the mean of the first 14 true ranges.
			atr += ATRStep(0, bar, previousClose, GridPeriod, true)
			if i == GridPeriod-1 {
				atr /= GridPeriod
			}
		} else {
			atr = ATRStep(atr, bar, previousClose, GridPeriod, false)
		}
		level.ATR, previousClose = atr, bar.Close
		recent[0], recent[1], recent[2] = recent[1], recent[2], level
		if i < GridPeriod+1 {
			continue
		}
		lowToHigh := func(a, b GridSignal) bool {
			return a.High < b.High && a.Low < b.Low && a.EMA < b.EMA
		}
		if lowToHigh(recent[0], recent[1]) && lowToHigh(recent[1], recent[2]) {
			level.Side = 1
		} else if lowToHigh(recent[2], recent[1]) && lowToHigh(recent[1], recent[0]) {
			level.Side = -1
		}
		signals[bar.CloseTime+1] = level
	}
	return signals, nil
}

// GridAddPrice is the adverse grid level relative to the current average entry.
func GridAddPrice(side int, average, step float64) float64 {
	return average * (1 - float64(side)*step)
}

func GridStep(floor, atrDistance, entry float64) float64 {
	return max(floor, min(math.MaxFloat64, atrDistance/entry))
}

// GridEntryBounds limits a fresh breakout entry on the extended side of the band.
func GridEntryBounds(signal GridSignal, multiple float64) (floor, ceiling float64, limited bool) {
	width := signal.High - signal.Low
	extra := width * multiple
	if signal.Low <= 0 || width < 0 || multiple <= 0 || math.IsNaN(extra) || math.IsInf(extra, 0) ||
		math.IsInf(signal.High+extra, 0) {
		return 0, 0, false
	}
	return signal.Low - extra, signal.High + extra, true
}

func GridEntryAllowed(signal GridSignal, side int, price, multiple float64) bool {
	floor, ceiling, limited := GridEntryBounds(signal, multiple)
	return !limited || (side > 0 && price <= ceiling) || (side < 0 && price >= floor)
}

func GridStopLoss(side int, average, stop, quantity, fee float64) float64 {
	return quantity * (float64(side)*(average-stop) + fee*(average+stop))
}
