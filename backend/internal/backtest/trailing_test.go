package backtest

import (
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestLongTrailingEntryTriggersAfterRebound(t *testing.T) {
	ticks := []domain.Tick{
		{Timestamp: 1_100, Price: 101},
		{Timestamp: 1_200, Price: 100},
		{Timestamp: 1_300, Price: 98},
		{Timestamp: 1_400, Price: 98.6},
	}

	result, err := RunTrailingEntry(ticks, Request{
		Direction: "long", ReferencePrice: 100, ATR: 1,
		BaseATRMultiplier: 0.5, TimeWeight: 0,
		CandleOpenTime: 1_000, CandleCloseTime: 2_000, TimeoutMS: 500,
		MinRemainingRatio: 0.15, MaxRemainingRatio: 0.80,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "triggered" {
		t.Fatalf("expected triggered, got %s", result.Status)
	}
	if result.EntryTime != 1_400 || result.ExtremePrice != 98 || result.ActivatedAt != 1_200 {
		t.Fatalf("unexpected result: %+v", result)
	}
}

func TestShortTrailingEntryTimesOut(t *testing.T) {
	ticks := []domain.Tick{
		{Timestamp: 1_000, Price: 100},
		{Timestamp: 1_100, Price: 101},
		{Timestamp: 1_200, Price: 101.1},
	}

	result, err := RunTrailingEntry(ticks, Request{
		Direction: "short", ReferencePrice: 100, ATR: 1,
		BaseATRMultiplier: 0.5, TimeWeight: 0,
		CandleOpenTime: 1_000, CandleCloseTime: 2_000, TimeoutMS: 500,
		MinRemainingRatio: 0.15, MaxRemainingRatio: 0.80,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "timeout" {
		t.Fatalf("expected timeout, got %s", result.Status)
	}
	if result.ExtremePrice != 101.1 {
		t.Fatalf("expected high 101.1, got %f", result.ExtremePrice)
	}
}

func TestTrackingDoesNotTriggerOutsideGoldenWindow(t *testing.T) {
	ticks := []domain.Tick{
		{Timestamp: 1_050, Price: 100},
		{Timestamp: 1_100, Price: 99},
		{Timestamp: 1_150, Price: 101},
	}
	result, err := RunTrailingEntry(ticks, Request{
		Direction: "long", ReferencePrice: 100, ATR: 1,
		BaseATRMultiplier: 0.5, TimeWeight: 0,
		CandleOpenTime: 1_000, CandleCloseTime: 2_000, TimeoutMS: 300,
		MinRemainingRatio: 0.15, MaxRemainingRatio: 0.80,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "timeout" {
		t.Fatalf("expected timeout before golden window, got %s", result.Status)
	}
}
