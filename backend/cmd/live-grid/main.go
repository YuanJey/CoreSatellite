package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"coresatellite/backend/internal/chartassets"
	"coresatellite/backend/internal/live"
	"coresatellite/backend/internal/machannel"
	"golang.org/x/sys/unix"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func settings() (live.GridSettings, bool, error) {
	cfg := live.GridSettings{Symbol: env("GRID_SYMBOL", "ETH-USDT-SWAP"), Mode: env("GRID_MODE", "demo")}
	cfg.EMAMode = machannel.GridEMAMode(env("GRID_EMA_MODE", string(machannel.GridEMAPauseAdd)))
	for _, field := range []struct {
		key, def    string
		destination *float64
		percent     bool
	}{
		{"GRID_BASE_PERCENT", "5", &cfg.Base, true},
		{"GRID_TAKE_PROFIT_PERCENT", "0.5", &cfg.Target, true},
		{"GRID_STEP_PERCENT", "1", &cfg.Step, true},
		{"GRID_ATR_MULTIPLIER", "0", &cfg.ATRMultiplier, false},
		{"GRID_ENTRY_CHASE_MULTIPLE", "1", &cfg.EntryChaseMultiple, false},
		{"GRID_ADD_MULTIPLIER", "1.5", &cfg.Multiplier, false},
		{"GRID_ESTIMATED_FEE_BPS", "5", &cfg.FeeBps, false},
	} {
		value, err := strconv.ParseFloat(env(field.key, field.def), 64)
		if err != nil {
			return cfg, false, fmt.Errorf("invalid %s", field.key)
		}
		if field.percent {
			value /= 100
		}
		*field.destination = value
	}
	var err error
	cfg.CooldownSeconds, err = strconv.Atoi(env("GRID_COOLDOWN_SECONDS", "60"))
	if err != nil {
		return cfg, false, fmt.Errorf("invalid GRID_COOLDOWN_SECONDS")
	}
	enabled, err := strconv.ParseBool(env("GRID_TRADING_ENABLED", "false"))
	if err != nil {
		return cfg, false, fmt.Errorf("invalid GRID_TRADING_ENABLED")
	}
	return cfg, enabled, nil
}

func run() error {
	cfg, enabled, err := settings()
	if err != nil {
		return err
	}
	password := os.Getenv("GRID_ADMIN_PASSWORD")
	if password == "" {
		return errors.New("GRID_ADMIN_PASSWORD is required")
	}
	if cfg.Mode != "demo" && cfg.Mode != "live" {
		return errors.New("GRID_MODE must be demo or live")
	}
	dir := env("GRID_STATE_DIR", "./data/live-grid")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, cfg.Mode+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another grid process is using this state: %w", err)
	}
	keys := live.Credentials{Key: os.Getenv("OKX_API_KEY"), Secret: os.Getenv("OKX_SECRET_KEY"), Passphrase: os.Getenv("OKX_PASSPHRASE")}
	haveKeys := keys.Key != "" && keys.Secret != "" && keys.Passphrase != ""
	if !haveKeys && (enabled || cfg.Mode == "live" || keys.Key != "" || keys.Secret != "" || keys.Passphrase != "") {
		return errors.New("OKX_API_KEY, OKX_SECRET_KEY and OKX_PASSPHRASE are required")
	}
	market := live.NewOKX(keys, cfg.Mode == "demo")
	var gateway *live.OKX
	if haveKeys {
		gateway = market
	}
	engine, err := live.OpenGrid(filepath.Join(dir, cfg.Mode+".json"), cfg, gateway)
	if err != nil {
		return err
	}
	if err = engine.SetEnabled(enabled); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	telemetry := live.NewGridTelemetry(market, engine)
	done := make(chan struct{})
	feedDone := make(chan struct{})
	chartDone := make(chan struct{})
	go func() { defer close(done); engine.Run(ctx) }()
	go func() { defer close(feedDone); engine.Stream(ctx, market, telemetry) }()
	go func() { defer close(chartDone); telemetry.Run(ctx) }()
	server := &http.Server{Addr: env("GRID_ADDR", "127.0.0.1:8083"), Handler: routes(ctx, engine, telemetry, market, env("GRID_ADMIN_USER", "admin"), password),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second}
	shutdown := make(chan struct{})
	go func() {
		defer close(shutdown)
		<-ctx.Done()
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(timeout)
	}()
	log.Printf("CoreSatellite grid %s %s listening on %s (entries enabled: %t)", cfg.Mode, cfg.Symbol, server.Addr, enabled)
	err = server.ListenAndServe()
	stop()
	<-shutdown
	<-done
	<-feedDone
	<-chartDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

//go:embed dashboard.html dashboard.js
var dashboard embed.FS

func routes(ctx context.Context, engine *live.GridEngine, telemetry *live.Telemetry, market *live.OKX, user, password string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, dashboard, "dashboard.html")
	})
	mux.HandleFunc("GET /dashboard.js", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, dashboard, "dashboard.js")
	})
	mux.Handle("GET /assets/vendor/", http.FileServerFS(chartassets.Files))
	mux.HandleFunc("GET /ws", gridSocket(ctx, engine, telemetry, market.GridSymbols, func(ctx context.Context) (live.GridRecommendation, error) {
		return engine.Recommend(ctx, market)
	}, func(ctx context.Context) (live.GridScan, error) {
		return engine.ScanSymbols(ctx, market)
	}))
	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) {
			http.Error(w, "invalid request origin", http.StatusForbidden)
			return
		}
		var cfg struct {
			live.GridSettings
			LegacyRisk     *float64 `json:"risk"`
			LegacyLeverage *int     `json:"leverage"`
			LegacyReserve  *int     `json:"reserveAdds"`
			LegacyAuto     *bool    `json:"autoGrid"`
		}
		var current struct{ Settings live.GridSettings }
		if err := json.Unmarshal(engine.StatusJSON(), &current); err != nil {
			http.Error(w, "读取当前设置失败", http.StatusInternalServerError)
			return
		}
		cfg.GridSettings.Base = current.Settings.Base
		cfg.GridSettings.ATRMultiplier = current.Settings.ATRMultiplier
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "设置格式无效", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		if err := engine.UpdateSettings(ctx, cfg.GridSettings); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	userHash, passwordHash := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		u, p, ok := r.BasicAuth()
		uh, ph := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
		if !ok || subtle.ConstantTimeCompare(uh[:], userHash[:])&subtle.ConstantTimeCompare(ph[:], passwordHash[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="CoreSatellite Grid"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && origin.Host == r.Host && (origin.Scheme == "http" || origin.Scheme == "https")
}
