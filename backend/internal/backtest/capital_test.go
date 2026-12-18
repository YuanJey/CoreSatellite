package backtest

import "testing"

func TestStopSizingKeepsRiskAtPeakBudget(t *testing.T) {
	position := &openCapitalPosition{direction: 1, fills: []CapitalFill{{EntryPrice: 100, RiskReference: 90, Quantity: 10, RiskBudget: 100}}}
	trade := closeCapitalPosition(position, 1, 90, "stop", 10_000, 10_000, 0)
	if trade.PnL != -100 || trade.EquityAfter != 9_900 || trade.PeakAfter != 10_000 {
		t.Fatalf("unexpected first stop: %+v", trade)
	}
	nextRisk := trade.PeakAfter * 0.01
	if nextRisk != 100 {
		t.Fatalf("risk must remain based on peak equity, got %v", nextRisk)
	}
}

func TestStopSizingIncludesFees(t *testing.T) {
	entry, stop, feeRate, budget := 100.0, 90.0, 0.0005, 100.0
	quantity := budget / ((entry - stop) + feeRate*(entry+stop))
	position := &openCapitalPosition{direction: 1, fills: []CapitalFill{{EntryPrice: entry, RiskReference: stop, Quantity: quantity, RiskBudget: budget}}}
	trade := closeCapitalPosition(position, 1, stop, "stop", 10_000, 10_000, feeRate)
	if mathAbs(trade.PnL+budget) > 1e-9 {
		t.Fatalf("stop loss including fees = %v, want -%v", trade.PnL, budget)
	}
}

func mathAbs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func TestPyramidRequiresNewFavorableLevelAndFloatingProfit(t *testing.T) {
	position := &openCapitalPosition{
		direction: 1,
		fills:     []CapitalFill{{EntryPrice: 100, Quantity: 10, RiskBudget: 100}},
		levels:    map[int64]struct{}{capitalLevelKey(100): {}},
	}
	if canAddCapitalFill(position, 100, 0) {
		t.Fatal("the same price level must not fill twice")
	}
	if canAddCapitalFill(position, 99, 0) {
		t.Fatal("a long position must not add at a lower trend line")
	}
	if !canAddCapitalFill(position, 101, 0) {
		t.Fatal("a new higher level with floating profit should be eligible")
	}
	if canAddCapitalFill(position, 100.05, 0.0005) {
		t.Fatal("fees must be included when checking floating profit")
	}
}

func TestBreakevenPriceCoversBothFees(t *testing.T) {
	for _, direction := range []int{1, -1} {
		entry, feeRate := 100.0, 0.0005
		exit := capitalBreakevenPrice(entry, direction, feeRate)
		position := &openCapitalPosition{
			direction: direction,
			fills:     []CapitalFill{{EntryPrice: entry, Quantity: 10, RiskBudget: 100}},
		}
		trade := closeCapitalPosition(position, 1, exit, "breakeven", 10_000, 10_000, feeRate)
		if mathAbs(trade.PnL) > 1e-9 {
			t.Fatalf("direction %d breakeven pnl = %v", direction, trade.PnL)
		}
	}
}
