package live

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuanJey/nexus/pkg/models"
	"github.com/gorilla/websocket"
)

func TestMarketFeedResubscribesAfterDisconnect(t *testing.T) {
	arg := marketArg{Channel: candleChannel, Symbol: "ETH-USDT-SWAP"}
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct {
			Op   string
			Args []marketArg
		}
		if conn.ReadJSON(&req) != nil || req.Op != "subscribe" || len(req.Args) != 1 || req.Args[0] != arg {
			return
		}
		count := connections.Add(1)
		if conn.WriteJSON(marketEvent{Event: "subscribe", Arg: arg}) != nil {
			return
		}
		if count > 1 {
			_ = conn.WriteJSON(marketEvent{Arg: arg, Data: json.RawMessage(`[["1700006400000","100","104","98","103","4","1","2","1"]]`)})
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runMarketFeed(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), arg, nil, func(data json.RawMessage) {
			var rows [][]string
			if json.Unmarshal(data, &rows) == nil && len(rows) == 1 {
				if bar, err := parseCandle(rows[0]); err == nil && bar.Confirm == 1 {
					notify(got)
				}
			}
		})
	}()
	select {
	case <-got:
	case <-ctx.Done():
		t.Fatal("missing candle after reconnect")
	}
	cancel()
	<-done
	if connections.Load() < 2 {
		t.Fatal("exchange did not receive a new subscription")
	}
}

func TestMarketHeartbeatAndReadTimeout(t *testing.T) {
	arg := marketArg{Channel: tickerChannel, Symbol: "ETH-USDT-SWAP"}
	ping := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		if _, _, err = conn.ReadMessage(); err != nil {
			return
		}
		if conn.WriteJSON(marketEvent{Event: "subscribe", Arg: arg}) != nil {
			return
		}
		if _, message, err := conn.ReadMessage(); err == nil {
			ping <- string(message)
			// Deliberately withhold pong.
			_, _, _ = conn.ReadMessage()
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := marketSession(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), arg, nil, func(json.RawMessage) {},
		marketHeartbeat{idle: 20 * time.Millisecond, timeout: 120 * time.Millisecond, checkEvery: 5 * time.Millisecond})
	if err == nil || ctx.Err() != nil {
		t.Fatalf("expected a WebSocket read timeout, got %v", err)
	}
	select {
	case text := <-ping:
		if text != "ping" {
			t.Fatalf("expected OKX text ping, got %q", text)
		}
	default:
		t.Fatal("missing heartbeat")
	}
}

func TestConfirmedWebSocketBarCompletesRESTWarmup(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	symbol := e.SelectedSymbol()
	last := b.rows[len(b.rows)-1]
	unconfirmed := last
	unconfirmed.Confirm = 0
	b.rows[len(b.rows)-1] = unconfirmed
	e.AcceptCandle(symbol, unconfirmed)
	e.AcceptCandle("BTC-USDT-SWAP", last)
	if _, err := e.daily(ctx, now); err == nil {
		t.Fatal("accepted an unconfirmed or different-symbol candle")
	}
	e.AcceptCandle(symbol, last)
	info, err := e.daily(ctx, now)
	if err != nil || info.day != last.Ts || e.Status().Signal != "long" {
		t.Fatalf("confirmed websocket candle did not drive strategy: %+v, %v", info, err)
	}
}

func TestTelemetryKeepsConfirmedBarAndLatestQuote(t *testing.T) {
	symbol := "ETH-USDT-SWAP"
	tel := NewTelemetry(nil, func() string { return symbol }, false)
	bar := models.Candle{Ts: dayMS, Open: 10, High: 13, Low: 8, Close: 12, Confirm: 1}
	tel.AcceptCandle(symbol, bar)
	bar.Confirm = 0
	bar.Close = 11
	tel.AcceptCandle(symbol, bar)
	tel.AcceptQuote(symbol, 12, 200)
	tel.AcceptQuote(symbol, 11, 100)
	tel.AcceptQuote("BTC-USDT-SWAP", 1, 300)
	snapshot := tel.Snapshot()
	if snapshot.Price != 12 || len(snapshot.Bars) != 1 || !snapshot.Bars[0].Confirmed || snapshot.Bars[0].Close != 12 {
		t.Fatalf("unexpected telemetry %+v", snapshot)
	}
}
