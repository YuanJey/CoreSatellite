package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"coresatellite/backend/internal/live"
	"github.com/YuanJey/nexus/pkg/models"
	"github.com/gorilla/websocket"
)

func TestGridWebSocketSendsStatusAndReceivesControls(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := live.GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", Base: .05, Target: .005, Step: .01, Multiplier: 1.5}
	engine, err := live.OpenGrid(filepath.Join(t.TempDir(), "state.json"), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	telemetry := live.NewGridTelemetry(nil, engine)
	bar := models.Candle{Ts: 86_400_000, Open: 99, High: 105, Low: 98, Close: 100}
	telemetry.AcceptCandle(cfg.Symbol, bar)
	handler := gridSocket(ctx, engine, telemetry, func(context.Context) ([]string, error) { return []string{"ETH-USDT-SWAP", "ZEC-USDT-SWAP"}, nil },
		func(_ context.Context) (live.GridRecommendation, error) {
			return live.GridRecommendation{Symbol: cfg.Symbol, Side: 1, Base: .1, Step: .01}, nil
		}, func(_ context.Context) (live.GridScan, error) {
			return live.GridScan{Scanned: 2, Checked: 2, Candidates: []live.GridCandidate{{GridRecommendation: live.GridRecommendation{Symbol: "ZEC-USDT-SWAP"}}}}, nil
		})
	srv := httptest.NewServer(handler)
	defer srv.Close()
	address := "ws" + strings.TrimPrefix(srv.URL, "http")
	if c, r, err := websocket.DefaultDialer.Dial(address, http.Header{"Origin": {"https://example.test"}}); err == nil {
		c.Close()
		t.Fatal("accepted a cross-origin socket")
	} else if r == nil || r.StatusCode != http.StatusForbidden {
		t.Fatalf("origin rejected unexpectedly: %v %v", r, err)
	}
	conn, _, err := websocket.DefaultDialer.Dial(address, http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	read := func(want string) json.RawMessage {
		t.Helper()
		var event struct {
			Type string
			Data json.RawMessage
		}
		if err := conn.ReadJSON(&event); err != nil || event.Type != want {
			t.Fatalf("got %+v, want %s, err %v", event, want, err)
		}
		return event.Data
	}
	if !strings.Contains(string(read("status")), "ETH-USDT-SWAP") {
		t.Fatal("missing initial snapshot")
	}
	var chart live.TelemetrySnapshot
	if err := json.Unmarshal(read("chart"), &chart); err != nil || chart.Symbol != cfg.Symbol || len(chart.Bars) != 1 ||
		chart.Bars[0].Close != 100 || chart.Bars[0].Confirmed {
		t.Fatalf("unexpected initial chart %+v, %v", chart, err)
	}
	if err = conn.WriteJSON(map[string]any{"op": "symbols"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(read("symbols")), "ZEC-USDT-SWAP") {
		t.Fatal("missing ZEC")
	}
	if err = conn.WriteJSON(map[string]any{"op": "set_enabled", "enabled": true}); err != nil {
		t.Fatal(err)
	}
	read("error")
	if err = conn.WriteJSON(map[string]any{"op": "set_enabled", "enabled": false}); err != nil {
		t.Fatal(err)
	}
	if string(read("enabled")) != "false" {
		t.Fatal("pause was not acknowledged")
	}
	bar.Close, bar.Confirm = 103, 1
	telemetry.AcceptCandle("ZEC-USDT-SWAP", bar)
	telemetry.AcceptCandle(cfg.Symbol, bar)
	if err := json.Unmarshal(read("chart"), &chart); err != nil || chart.Symbol != cfg.Symbol || len(chart.Bars) != 1 ||
		chart.Bars[0].Close != 103 || !chart.Bars[0].Confirmed {
		t.Fatalf("unexpected chart update %+v, %v", chart, err)
	}
	if err = conn.WriteJSON(map[string]any{"op": "recommend", "adds": 3}); err != nil {
		t.Fatal(err)
	}
	var result live.GridRecommendation
	if err := json.Unmarshal(read("recommendation"), &result); err != nil || result.Symbol != cfg.Symbol ||
		result.Base != .1 {
		t.Fatalf("unexpected recommendation %+v, %v", result, err)
	}
	if err := conn.WriteJSON(map[string]any{"op": "scan_symbols", "adds": 4}); err != nil {
		t.Fatal(err)
	}
	var scan live.GridScan
	if err := json.Unmarshal(read("symbol_scan"), &scan); err != nil || scan.Checked != 2 ||
		len(scan.Candidates) != 1 || scan.Candidates[0].Symbol != "ZEC-USDT-SWAP" {
		t.Fatalf("unexpected scan %+v, %v", scan, err)
	}
}
