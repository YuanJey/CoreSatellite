package live

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math/rand/v2"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuanJey/nexus/pkg/models"
	"github.com/gorilla/websocket"
)

const (
	candleChannel       = "candle1Dutc"
	tickerChannel       = "tickers"
	exchangeReadTimeout = 32 * time.Second
)

type marketHeartbeat struct {
	idle, timeout, checkEvery time.Duration
}

type marketArg struct {
	Channel string `json:"channel"`
	Symbol  string `json:"instId"`
}

type marketEvent struct {
	Event   string          `json:"event"`
	Code    string          `json:"code"`
	Message string          `json:"msg"`
	Arg     marketArg       `json:"arg"`
	Data    json.RawMessage `json:"data"`
}

// RunMarketStreams follows symbol changes and keeps the candle and quote feeds
// independently connected. Orders and account reconciliation remain on Nexus/REST.
func (x *OKX) RunMarketStreams(ctx context.Context, engine *Engine, telemetry *Telemetry) {
	host := "wss://ws.okx.com"
	if x.demo {
		host = "wss://wspap.okx.com"
	}
	for ctx.Err() == nil {
		symbol := engine.SelectedSymbol()
		sub, cancel := context.WithCancel(ctx)
		var feeds sync.WaitGroup
		feeds.Go(func() {
			x.streamCandles(sub, symbol, func() {
				telemetry.RequestChart(symbol)
			}, func(c models.Candle) {
				telemetry.AcceptCandle(symbol, c)
				engine.AcceptCandle(symbol, c)
			})
		})
		feeds.Go(func() {
			arg := marketArg{Channel: tickerChannel, Symbol: symbol}
			runMarketFeed(sub, host+"/ws/v5/public", arg, nil, func(data json.RawMessage) {
				var rows []ticker
				if json.Unmarshal(data, &rows) != nil {
					return
				}
				for _, q := range rows {
					ts, err := strconv.ParseInt(q.TS, 10, 64)
					p := decimal(q.Last)
					if err == nil && ts > 0 && positive(p) {
						telemetry.AcceptQuote(symbol, p, ts)
					}
				}
			})
		})
		for ctx.Err() == nil && engine.SelectedSymbol() == symbol {
			select {
			case <-ctx.Done():
			case <-engine.SymbolChanges():
			}
		}
		cancel()
		feeds.Wait()
	}
}

func (x *OKX) streamCandles(ctx context.Context, symbol string, ready func(), receive func(models.Candle)) {
	host := "wss://ws.okx.com"
	if x.demo {
		host = "wss://wspap.okx.com"
	}
	runMarketFeed(ctx, host+"/ws/v5/business", marketArg{Channel: candleChannel, Symbol: symbol}, ready, func(data json.RawMessage) {
		var rows [][]string
		if json.Unmarshal(data, &rows) != nil {
			return
		}
		for _, fields := range rows {
			if candle, err := parseCandle(fields); err == nil {
				receive(candle)
			}
		}
	})
}

func runMarketFeed(ctx context.Context, endpoint string, arg marketArg, ready func(), receive func(json.RawMessage)) {
	runMarketFeedWithDisconnect(ctx, endpoint, arg, ready, nil, receive)
}

func runMarketFeedWithDisconnect(ctx context.Context, endpoint string, arg marketArg, ready, disconnected func(), receive func(json.RawMessage)) {
	backoff := time.Second
	for ctx.Err() == nil {
		since := time.Now()
		err := marketSession(ctx, endpoint, arg, ready, receive, marketHeartbeat{15 * time.Second, exchangeReadTimeout, time.Second})
		if disconnected != nil {
			disconnected()
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(since) > exchangeReadTimeout {
			backoff = time.Second
		}
		log.Printf("OKX %s %s: %v; reconnecting", arg.Channel, arg.Symbol, err)
		delay := backoff + time.Duration(rand.Int64N(int64(backoff/4)))
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		backoff = min(2*backoff, 30*time.Second)
	}
}

func marketSession(ctx context.Context, endpoint string, arg marketArg, ready func(), receive func(json.RawMessage), heartbeat marketHeartbeat) error {
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 8 * time.Second
	conn, response, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		if response != nil {
			response.Body.Close()
		}
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetReadLimit(1 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err = conn.WriteJSON(struct {
		Op   string      `json:"op"`
		Args []marketArg `json:"args"`
	}{"subscribe", []marketArg{arg}}); err != nil {
		return err
	}

	var lastRead atomic.Int64
	lastRead.Store(time.Now().UnixMilli())
	done := make(chan struct{})
	defer close(done)
	go func() {
		timer := time.NewTicker(heartbeat.checkEvery)
		defer timer.Stop()
		var pinged int64
		for {
			select {
			case <-done:
				return
			case now := <-timer.C:
				stamp := lastRead.Load()
				if stamp == pinged || now.Sub(time.UnixMilli(stamp)) < heartbeat.idle {
					continue
				}
				pinged = stamp
				_ = conn.SetWriteDeadline(now.Add(5 * time.Second))
				if conn.WriteMessage(websocket.TextMessage, []byte("ping")) != nil {
					conn.Close()
					return
				}
			}
		}
	}()

	subscribed := false
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		now := time.Now()
		lastRead.Store(now.UnixMilli())
		if string(raw) != "pong" {
			var msg marketEvent
			if json.Unmarshal(raw, &msg) == nil {
				if msg.Event == "error" {
					return fmt.Errorf("subscription rejected (%s): %s", msg.Code, msg.Message)
				}
				if msg.Arg == arg && (msg.Event == "subscribe" || len(msg.Data) > 0) {
					if !subscribed {
						subscribed = true
						if ready != nil {
							ready()
						}
					}
					if len(msg.Data) > 0 && ctx.Err() == nil {
						receive(msg.Data)
					}
				}
			}
		}
		if subscribed {
			_ = conn.SetReadDeadline(now.Add(heartbeat.timeout))
		}
	}
}

func parseCandle(row []string) (models.Candle, error) {
	if len(row) < 9 {
		return models.Candle{}, fmt.Errorf("OKX 日线字段不完整")
	}
	ts, err := strconv.ParseInt(row[0], 10, 64)
	if err != nil {
		return models.Candle{}, err
	}
	confirm, err := strconv.Atoi(row[8])
	if err != nil || (confirm != 0 && confirm != 1) {
		return models.Candle{}, fmt.Errorf("OKX 日线确认标记无效")
	}
	c := models.Candle{Ts: ts, Open: decimal(row[1]), High: decimal(row[2]), Low: decimal(row[3]), Close: decimal(row[4]), Confirm: confirm}
	if !validCandle(c) {
		return models.Candle{}, fmt.Errorf("OKX 日线数据无效")
	}
	return c, nil
}

func validCandle(c models.Candle) bool {
	return c.Ts > 0 && c.Ts%dayMS == 0 && positive(c.Low) && positive(c.High) &&
		positive(c.Close) && positive(c.Open) && c.High >= max(c.Open, c.Close) && c.Low <= min(c.Open, c.Close)
}
