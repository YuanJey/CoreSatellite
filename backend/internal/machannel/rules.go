package machannel

import (
	"math"

	"coresatellite/backend/internal/domain"
)

const Period = 7

type Window struct {
	period          int
	highSum, lowSum float64
}

func NewWindow(period int) Window {
	return Window{period: period}
}

func (window *Window) Add(candles []domain.Candle, index int) (high, low float64) {
	period := window.period
	if period == 0 {
		period = Period
	}
	window.highSum += candles[index].High
	window.lowSum += candles[index].Low
	if index >= period {
		window.highSum -= candles[index-period].High
		window.lowSum -= candles[index-period].Low
	}
	return window.highSum / float64(period), window.lowSum / float64(period)
}

func Signal(close, high, low float64) (side string, stop float64) {
	switch {
	case close > high:
		return "long", high
	case close < low:
		return "short", low
	default:
		return "", 0
	}
}

func Trail(side string, stop, high, low float64) float64 {
	if side == "long" {
		return math.Max(stop, high)
	}
	return math.Min(stop, low)
}

func RiskDistance(entry, stop, atr float64) float64 {
	return math.Max(math.Abs(entry-stop), atr)
}

func ATRStep(current float64, candle domain.Candle, previousClose float64, period int, first bool) float64 {
	tr := math.Max(candle.High-candle.Low, math.Max(math.Abs(candle.High-previousClose), math.Abs(candle.Low-previousClose)))
	if first {
		return tr
	}
	return (current*float64(period-1) + tr) / float64(period)
}
