package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"coresatellite/backend/internal/live"
	"github.com/gorilla/websocket"
)

func TestDashboardWebSocketAuthAndStateUpdates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	engine, err := live.Open(filepath.Join(t.TempDir(), "demo.json"), "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	telemetry := live.NewTelemetry(nil, engine.SelectedSymbol, false)
	hub := newDashboardStream(ctx, engine, telemetry)
	server := httptest.NewServer(routes(engine, telemetry, hub, "operator", "demo-password"))
	defer server.Close()
	target := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"
	checkDenied := func(headers http.Header, want int) {
		t.Helper()
		conn, response, err := websocket.DefaultDialer.Dial(target, headers)
		if conn != nil {
			conn.Close()
		}
		if err == nil || response == nil {
			t.Fatalf("expected HTTP %d", want)
		}
		defer response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("got HTTP %d want %d", response.StatusCode, want)
		}
	}
	checkDenied(nil, http.StatusUnauthorized)
	headers := http.Header{"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte("operator:demo-password"))}, "Origin": {"https://untrusted.example"}}
	checkDenied(headers, http.StatusForbidden)
	headers.Set("Origin", server.URL)
	conn, _, err := websocket.DefaultDialer.Dial(target, headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var frame struct {
		Type string
		Data json.RawMessage
	}
	if err = conn.ReadJSON(&frame); err != nil || frame.Type != "status" {
		t.Fatalf("expected initial status, got %q %v", frame.Type, err)
	}
	if err = conn.ReadJSON(&frame); err != nil || frame.Type != "telemetry" {
		t.Fatalf("expected initial telemetry, got %q %v", frame.Type, err)
	}
	settings := engine.Status().Settings
	settings.RiskPercent = 2
	if err = engine.Settings(settings); err != nil {
		t.Fatal(err)
	}
	if err = conn.ReadJSON(&frame); err != nil || frame.Type != "status" {
		t.Fatalf("expected pushed status, got %q %v", frame.Type, err)
	}
	var state live.Status
	if err = json.Unmarshal(frame.Data, &state); err != nil || state.Settings.RiskPercent != 2 {
		t.Fatalf("saved risk update was not pushed: %+v %v", state.Settings, err)
	}
}
