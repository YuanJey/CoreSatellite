package backtest

import (
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestMASupertrendShortExitOrdering(t *testing.T) {
	trade := MonthlyTrade{Direction: "short", StopPrice: 110, TargetPrice: 90}
	candle := domain.Candle{OpenTime: 100, CloseTime: 199, Open: 95, High: 105, Low: 85, Close: 98}
	if _, _, reason := maSupertrendExit(candle, trade, true); reason != "" {
		t.Fatalf("the low could precede the intrabar entry, got %q", reason)
	}
	candle.Close = 89
	if _, price, reason := maSupertrendExit(candle, trade, true); price != 90 || reason != "ma_st_target" {
		t.Fatalf("a close below target confirms the exit, got %v %q", price, reason)
	}
	candle.High = 111
	if _, price, reason := maSupertrendExit(candle, trade, true); price != 110 || reason != "ma_st_stop" {
		t.Fatalf("stop must take priority, got %v %q", price, reason)
	}
	candle.Open = 112
	if time, price, reason := maSupertrendExit(candle, trade, false); time != 100 || price != 112 || reason != "ma_st_stop_gap" {
		t.Fatalf("opening gap must fill at the open, got %v %v %q", time, price, reason)
	}
}

func TestMASupertrendLongExitOrdering(t *testing.T) {
	trade := MonthlyTrade{Direction: "long", StopPrice: 90, TargetPrice: 110}
	candle := domain.Candle{OpenTime: 100, CloseTime: 199, Open: 105, High: 115, Low: 95, Close: 102}
	if _, _, reason := maSupertrendExit(candle, trade, true); reason != "" {
		t.Fatalf("the high could precede the intrabar entry, got %q", reason)
	}
	candle.Close = 111
	if _, price, reason := maSupertrendExit(candle, trade, true); price != 110 || reason != "ma_st_target" {
		t.Fatalf("a close above target confirms the exit, got %v %q", price, reason)
	}
	candle.Low = 89
	if _, price, reason := maSupertrendExit(candle, trade, true); price != 90 || reason != "ma_st_stop" {
		t.Fatalf("stop must take priority, got %v %q", price, reason)
	}
}
