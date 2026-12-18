package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"coresatellite/backend/internal/live"
	"github.com/gorilla/websocket"
)

type gridEvent struct {
	Type string `json:"type"`
	Data any    `json:"data,omitempty"`
}

func gridSocket(ctx context.Context, engine *live.GridEngine, telemetry *live.Telemetry, loadSymbols func(context.Context) ([]string, error),
	recommend func(context.Context) (live.GridRecommendation, error),
	scanSymbols func(context.Context) (live.GridScan, error)) http.HandlerFunc {
	upgrader := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, CheckOrigin: sameOrigin}
	var chart atomic.Pointer[[]byte]
	publishChart := func() {
		payload, err := json.Marshal(telemetry.Snapshot())
		if err == nil {
			chart.Store(&payload)
		}
	}
	publishChart()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-telemetry.Updates():
				publishChart()
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(250 * time.Millisecond):
			}
		}
	}()
	var catalogueMu sync.Mutex
	var symbols []string
	var expires time.Time
	scanning := make(chan struct{}, 1)
	catalogue := func(ctx context.Context) ([]string, error) {
		catalogueMu.Lock()
		defer catalogueMu.Unlock()
		if time.Now().Before(expires) {
			return symbols, nil
		}
		rows, err := loadSymbols(ctx)
		if err != nil {
			return nil, err
		}
		symbols, expires = rows, time.Now().Add(5*time.Minute)
		return symbols, nil
	}
	return func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		sub, cancel := context.WithCancel(ctx)
		defer cancel()
		replies := make(chan gridEvent, 4)
		calculating := make(chan struct{}, 1)
		sendReply := func(reply gridEvent) {
			select {
			case <-sub.Done():
			case replies <- reply:
			}
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			conn.SetReadLimit(512)
			_ = conn.SetReadDeadline(time.Now().Add(40 * time.Second))
			conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(40 * time.Second)) })
			for {
				var request struct {
					Op      string `json:"op"`
					Enabled *bool  `json:"enabled"`
				}
				if err := conn.ReadJSON(&request); err != nil {
					return
				}
				var reply gridEvent
				switch {
				case request.Op == "recommend" || request.Op == "scan_symbols":
					eventType, slot := "recommendation", calculating
					timeoutLength := 8 * time.Second
					isScan := request.Op == "scan_symbols"
					if isScan {
						eventType, slot = "symbol_scan", scanning
						timeoutLength = 12 * time.Second
					}
					select {
					case slot <- struct{}{}:
						go func() {
							defer func() { <-slot }()
							timeout, stop := context.WithTimeout(sub, timeoutLength)
							defer stop()
							var result any
							var err error
							if isScan {
								result, err = scanSymbols(timeout)
							} else {
								result, err = recommend(timeout)
							}
							if err != nil {
								sendReply(gridEvent{Type: eventType + "_error", Data: err.Error()})
								return
							}
							sendReply(gridEvent{Type: eventType, Data: result})
						}()
						continue
					default:
						reply = gridEvent{Type: eventType + "_error", Data: "正在测算，请稍候"}
					}
				case request.Op == "symbols":
					timeout, stop := context.WithTimeout(sub, 8*time.Second)
					rows, err := catalogue(timeout)
					stop()
					reply = gridEvent{Type: "symbols", Data: rows}
					if err != nil {
						reply = gridEvent{Type: "catalogue_error", Data: "OKX 合约列表暂不可用，可直接输入完整合约代码"}
					}
				case request.Op == "set_enabled" && request.Enabled != nil:
					if err := engine.SetEnabled(*request.Enabled); err != nil {
						reply = gridEvent{Type: "error", Data: err.Error()}
					} else {
						reply = gridEvent{Type: "enabled", Data: *request.Enabled}
					}
				default:
					reply = gridEvent{Type: "error", Data: "不支持的控制指令"}
				}
				select {
				case <-sub.Done():
					return
				case replies <- reply:
				}
			}
		}()
		write := func(event gridEvent) error {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			return conn.WriteJSON(event)
		}
		last := engine.StatusJSON()
		lastChart := *chart.Load()
		if write(gridEvent{Type: "status", Data: json.RawMessage(last)}) != nil ||
			write(gridEvent{Type: "chart", Data: json.RawMessage(lastChart)}) != nil {
			return
		}
		updates := time.NewTicker(250 * time.Millisecond)
		defer updates.Stop()
		ping := time.NewTicker(15 * time.Second)
		defer ping.Stop()
		for {
			select {
			case <-sub.Done():
				return
			case <-done:
				return
			case reply := <-replies:
				if write(reply) != nil {
					return
				}
			case <-updates.C:
				status := engine.StatusJSON()
				if !bytes.Equal(last, status) {
					if write(gridEvent{Type: "status", Data: json.RawMessage(status)}) != nil {
						return
					}
					last = status
				}
				snapshot := *chart.Load()
				if !bytes.Equal(lastChart, snapshot) {
					if write(gridEvent{Type: "chart", Data: json.RawMessage(snapshot)}) != nil {
						return
					}
					lastChart = snapshot
				}
			case <-ping.C:
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil ||
					write(gridEvent{Type: "heartbeat"}) != nil {
					return
				}
			}
		}
	}
}
