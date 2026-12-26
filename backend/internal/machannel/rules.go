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

// FibonacciLadderStop 按 0->1 标准斐波那契坐标（0=初始对侧 MA7 止损，1=开仓价）计算纯阶梯移动止损价与阶数。
// 未触达 1.618 时保持初始止损（stage=0）；触达 1.618 移至 1.0 开仓价（stage=1）；触达 n+0.618 (n>=2) 移至 (n-1)+0.618。
func FibonacciLadderStop(entry, initialStop, extreme float64, side string) (float64, int) {
	delta := entry - initialStop
	reach := extreme - initialStop
	if side == "short" {
		delta = initialStop - entry
		reach = initialStop - extreme
	}
	if delta <= 0 || reach <= 0 {
		return initialStop, 0
	}
	level := reach / delta
	if level+1e-12 < 1.618 {
		return initialStop, 0
	}
	stage := int(math.Floor(level - 0.618 + 1e-12))
	if stage < 1 {
		return initialStop, 0
	}
	lockLevel := 1.0
	if stage >= 2 {
		lockLevel = float64(stage-1) + 0.618
	}
	if side == "short" {
		return initialStop - lockLevel*delta, stage
	}
	return initialStop + lockLevel*delta, stage
}
