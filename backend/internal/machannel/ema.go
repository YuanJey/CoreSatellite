package machannel

import "coresatellite/backend/internal/domain"

const (
	SmoothedEMA7Mode      = "ema7_high_low_smoothed_stop"
	SmoothedSlopeEMA7Mode = "ema7_high_low_smoothed_slope"
	stopEMALength         = 5
	stopSMALength         = 14
)

type EMAWindow struct {
	period, count int
	high, low     float64
}

func NewEMAWindow(period int) EMAWindow {
	return EMAWindow{period: period}
}

func (window *EMAWindow) Add(candle domain.Candle) (high, low float64, ready bool) {
	window.count++
	if window.count <= window.period {
		window.high += candle.High
		window.low += candle.Low
		if window.count < window.period {
			return 0, 0, false
		}
		window.high /= float64(window.period)
		window.low /= float64(window.period)
	} else {
		weight := 2.0 / float64(window.period+1)
		window.high += weight * (candle.High - window.high)
		window.low += weight * (candle.Low - window.low)
	}
	return window.high, window.low, true
}

type SmoothedStopWindow struct {
	count           int
	ema, sum        float64
	prevLine, slope float64
	hasPrev         bool
	hasSlope        bool
	recentEMA       [stopSMALength]float64
}

func (window *SmoothedStopWindow) Add(candle domain.Candle) (float64, bool) {
	const weight = 2.0 / (stopEMALength + 1)
	ohlc4 := (candle.Open + candle.High + candle.Low + candle.Close) / 4
	window.count++
	if window.count == 1 {
		window.ema = ohlc4
	} else {
		window.ema = ohlc4*weight + window.ema*(1-weight)
	}
	if window.count < stopEMALength {
		return 0, false
	}
	slot := (window.count - stopEMALength) % stopSMALength
	window.sum += window.ema - window.recentEMA[slot]
	window.recentEMA[slot] = window.ema
	line := window.sum / stopSMALength
	ready := window.count >= stopEMALength+stopSMALength-1
	if ready {
		if window.hasPrev {
			window.slope = line - window.prevLine
			window.hasSlope = true
		}
		window.prevLine = line
		window.hasPrev = true
	}
	return line, ready
}

// Slope 返回当前已就绪平滑止损线的一阶差分斜率及其可用状态（第 19 根日线起可用）。
func (window *SmoothedStopWindow) Slope() (float64, bool) {
	return window.slope, window.hasSlope
}
