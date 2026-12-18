package backtest

import (
	"errors"
	"math"
	"strings"

	"coresatellite/backend/internal/domain"
)

type Request struct {
	Direction         string  `json:"direction"`
	ReferencePrice    float64 `json:"referencePrice"`
	ATR               float64 `json:"atr"`
	BaseATRMultiplier float64 `json:"baseAtrMultiplier"`
	TimeWeight        float64 `json:"timeWeight"`
	CandleOpenTime    int64   `json:"candleOpenTime"`
	CandleCloseTime   int64   `json:"candleCloseTime"`
	TimeoutMS         int64   `json:"timeoutMs"`
	MinRemainingRatio float64 `json:"minRemainingRatio"`
	MaxRemainingRatio float64 `json:"maxRemainingRatio"`
}

type Event struct {
	Timestamp int64   `json:"timestamp"`
	Price     float64 `json:"price"`
	Type      string  `json:"type"`
}

type Result struct {
	Status       string  `json:"status"`
	Direction    string  `json:"direction"`
	StartTime    int64   `json:"startTime"`
	ActivatedAt  int64   `json:"activatedAt,omitempty"`
	Deadline     int64   `json:"deadline"`
	EntryTime    int64   `json:"entryTime,omitempty"`
	EntryPrice   float64 `json:"entryPrice,omitempty"`
	ExtremePrice float64 `json:"extremePrice,omitempty"`
	TriggerPrice float64 `json:"triggerPrice,omitempty"`
	Threshold    float64 `json:"threshold,omitempty"`
	Remaining    float64 `json:"remainingRatio,omitempty"`
	TicksScanned int     `json:"ticksScanned"`
	Events       []Event `json:"events"`
}

func RunTrailingEntry(ticks []domain.Tick, request Request) (Result, error) {
	direction := strings.ToLower(request.Direction)
	if direction != "long" && direction != "short" {
		return Result{}, errors.New("direction must be long or short")
	}
	if request.ReferencePrice <= 0 || request.ATR <= 0 {
		return Result{}, errors.New("referencePrice and atr must be positive")
	}
	if request.BaseATRMultiplier <= 0 || request.TimeWeight < 0 {
		return Result{}, errors.New("baseAtrMultiplier must be positive and timeWeight cannot be negative")
	}
	if request.CandleOpenTime <= 0 || request.CandleCloseTime <= request.CandleOpenTime || request.TimeoutMS <= 0 {
		return Result{}, errors.New("invalid candle time range or timeout")
	}
	if request.MinRemainingRatio < 0 || request.MaxRemainingRatio > 1 || request.MinRemainingRatio >= request.MaxRemainingRatio {
		return Result{}, errors.New("remaining ratio window must satisfy 0 <= min < max <= 1")
	}

	result := Result{
		Status:    "no_data",
		Direction: direction,
		StartTime: request.CandleOpenTime,
		Events:    make([]Event, 0, 16),
	}

	extreme := math.NaN()
	activated := false
	for _, tick := range ticks {
		if tick.Timestamp < request.CandleOpenTime || tick.Timestamp > request.CandleCloseTime {
			continue
		}
		result.TicksScanned++
		if !activated {
			result.Status = "not_activated"
			touched := direction == "long" && tick.Price <= request.ReferencePrice ||
				direction == "short" && tick.Price >= request.ReferencePrice
			if !touched {
				continue
			}
			activated = true
			extreme = tick.Price
			result.Status = "timeout"
			result.ActivatedAt = tick.Timestamp
			result.Deadline = min(tick.Timestamp+request.TimeoutMS, request.CandleCloseTime)
			result.Events = append(result.Events, Event{Timestamp: tick.Timestamp, Price: tick.Price, Type: "activated"})
		}
		if tick.Timestamp > result.Deadline {
			break
		}

		if direction == "long" {
			if tick.Price < extreme {
				extreme = tick.Price
				result.Events = updateExtremeEvent(result.Events, Event{Timestamp: tick.Timestamp, Price: tick.Price, Type: "new_low"})
			}
			remaining := remainingRatio(tick.Timestamp, request.CandleOpenTime, request.CandleCloseTime)
			threshold := request.ATR * (request.BaseATRMultiplier + request.TimeWeight*math.Sqrt(remaining))
			trigger := extreme + threshold
			result.TriggerPrice = trigger
			result.Threshold = threshold
			result.Remaining = remaining
			if remaining >= request.MinRemainingRatio && remaining <= request.MaxRemainingRatio && tick.Price >= trigger {
				result.Status = "triggered"
				result.EntryTime = tick.Timestamp
				result.EntryPrice = tick.Price
				result.ExtremePrice = extreme
				result.Events = append(result.Events, Event{Timestamp: tick.Timestamp, Price: tick.Price, Type: "triggered"})
				return result, nil
			}
		} else {
			if tick.Price > extreme {
				extreme = tick.Price
				result.Events = updateExtremeEvent(result.Events, Event{Timestamp: tick.Timestamp, Price: tick.Price, Type: "new_high"})
			}
			remaining := remainingRatio(tick.Timestamp, request.CandleOpenTime, request.CandleCloseTime)
			threshold := request.ATR * (request.BaseATRMultiplier + request.TimeWeight*math.Sqrt(remaining))
			trigger := extreme - threshold
			result.TriggerPrice = trigger
			result.Threshold = threshold
			result.Remaining = remaining
			if remaining >= request.MinRemainingRatio && remaining <= request.MaxRemainingRatio && tick.Price <= trigger {
				result.Status = "triggered"
				result.EntryTime = tick.Timestamp
				result.EntryPrice = tick.Price
				result.ExtremePrice = extreme
				result.Events = append(result.Events, Event{Timestamp: tick.Timestamp, Price: tick.Price, Type: "triggered"})
				return result, nil
			}
		}
	}

	if !math.IsNaN(extreme) {
		result.ExtremePrice = extreme
		result.Events = append(result.Events, Event{Timestamp: result.Deadline, Price: extreme, Type: "timeout"})
	}
	return result, nil
}

func remainingRatio(timestamp, openTime, closeTime int64) float64 {
	remaining := float64(closeTime-timestamp) / float64(closeTime-openTime)
	return math.Max(0, math.Min(1, remaining))
}

func updateExtremeEvent(events []Event, event Event) []Event {
	if len(events) > 0 && events[len(events)-1].Type == event.Type {
		events[len(events)-1] = event
		return events
	}
	return append(events, event)
}
