package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"coresatellite/backend/internal/live"
	"github.com/gorilla/websocket"
)

type dashboardStream struct {
	ctx               context.Context
	mu                sync.Mutex
	status, telemetry []byte
	clients           map[chan []byte]struct{}
}

func newDashboardStream(ctx context.Context, engine *live.Engine, telemetry *live.Telemetry) *dashboardStream {
	hub := &dashboardStream{ctx: ctx, clients: make(map[chan []byte]struct{})}
	hub.publish("status", engine.Status())
	hub.publish("telemetry", telemetry.Snapshot())
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-engine.Updates():
				hub.publish("status", engine.Status())
			}
		}
	}()
	go func() {
		// Coalesce bursts of market ticks so slow browsers do not accumulate stale charts.
		for {
			select {
			case <-ctx.Done():
				return
			case <-telemetry.Updates():
				hub.publish("telemetry", telemetry.Snapshot())
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(220 * time.Millisecond):
			}
		}
	}()
	return hub
}

func (h *dashboardStream) publish(kind string, snapshot any) {
	payload, err := json.Marshal(struct {
		Type string `json:"type"`
		Data any    `json:"data"`
	}{kind, snapshot})
	if err != nil {
		log.Printf("encode dashboard %s: %v", kind, err)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if kind == "status" {
		h.status = payload
	} else {
		h.telemetry = payload
	}
	for client := range h.clients {
		select {
		case client <- payload:
		default:
			// A reconnect receives the latest snapshot instead of a stale backlog.
			delete(h.clients, client)
			close(client)
		}
	}
}

func (h *dashboardStream) serve(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	client := make(chan []byte, 16)
	h.mu.Lock()
	h.clients[client] = struct{}{}
	client <- h.status
	client <- h.telemetry
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, client)
		h.mu.Unlock()
	}()

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		conn.SetReadLimit(512)
		_ = conn.SetReadDeadline(time.Now().Add(40 * time.Second))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(40 * time.Second))
		})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-h.ctx.Done():
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "server stopping"), time.Now().Add(time.Second))
			return
		case <-readerDone:
			return
		case message, ok := <-client:
			if !ok {
				return
			}
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if conn.WriteMessage(websocket.TextMessage, message) != nil {
				return
			}
		case <-heartbeat.C:
			deadline := time.Now().Add(5 * time.Second)
			if conn.WriteControl(websocket.PingMessage, nil, deadline) != nil {
				return
			}
			_ = conn.SetWriteDeadline(deadline)
			if conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"heartbeat"}`)) != nil {
				return
			}
		}
	}
}
