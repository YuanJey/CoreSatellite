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
		if got := response.Header.Get("WWW-Authenticate"); got != "" {
			t.Fatalf("expected no WWW-Authenticate popup header, got %q", got)
		}
	}
	checkDenied(nil, http.StatusUnauthorized)

	// 验证通过网页表单登录接口获取 Cookie 后可直接建立 WebSocket 连接
	loginRes, err := http.Post(server.URL+"/api/login", "application/json", strings.NewReader(`{"username":"operator","password":"demo-password"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginRes.Body.Close()
	if loginRes.StatusCode != http.StatusOK || len(loginRes.Cookies()) == 0 {
		t.Fatalf("expected login cookie, status=%d cookies=%d", loginRes.StatusCode, len(loginRes.Cookies()))
	}
	cookieHeader := http.Header{"Cookie": {loginRes.Cookies()[0].String()}, "Origin": {server.URL}}
	cookieConn, _, err := websocket.DefaultDialer.Dial(target, cookieHeader)
	if err != nil {
		t.Fatalf("expected cookie-authenticated websocket to connect: %v", err)
	}
	cookieConn.Close()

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
