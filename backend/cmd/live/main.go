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
	"strings"
	"syscall"
	"time"

	"coresatellite/backend/internal/chartassets"
	"coresatellite/backend/internal/live"
	"golang.org/x/sys/unix"
)

//go:embed index.html assets
var dashboard embed.FS

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	mode := env("CORE_LIVE_MODE", "demo")
	if mode != "demo" && mode != "live" {
		return fmt.Errorf("CORE_LIVE_MODE must be demo or live")
	}
	user, password := env("CORE_ADMIN_USER", "admin"), os.Getenv("CORE_ADMIN_PASSWORD")
	if password == "" {
		return fmt.Errorf("CORE_ADMIN_PASSWORD is required")
	}
	dir := env("CORE_LIVE_DATA", "./data/live")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, mode+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("another %s engine is using this state directory: %w", mode, err)
	}
	path := filepath.Join(dir, mode+".json")
	keys := live.Credentials{Key: os.Getenv("OKX_API_KEY"), Secret: os.Getenv("OKX_SECRET_KEY"), Passphrase: os.Getenv("OKX_PASSPHRASE")}
	var engine *live.Engine
	okx := live.NewOKX(keys, mode == "demo")
	if keys.Key == "" && keys.Secret == "" && keys.Passphrase == "" && mode == "demo" {
		engine, err = live.Open(path, mode, nil)
	} else if keys.Key == "" || keys.Secret == "" || keys.Passphrase == "" {
		return fmt.Errorf("OKX_API_KEY, OKX_SECRET_KEY and OKX_PASSPHRASE are all required for trading")
	} else {
		engine, err = live.Open(path, mode, okx)
	}
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	telemetry := live.NewTelemetry(okx, engine.SelectedSymbol, keys.Key != "")
	stream := newDashboardStream(ctx, engine, telemetry)
	marketDone := make(chan struct{})
	go func() { defer close(marketDone); okx.RunMarketStreams(ctx, engine, telemetry) }()
	telemetryDone := make(chan struct{})
	go func() { defer close(telemetryDone); telemetry.Run(ctx) }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		engine.Run(ctx)
	}()
	server := &http.Server{
		Addr: env("CORE_LIVE_ADDR", ":8081"), Handler: routes(engine, telemetry, stream, user, password),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second,
	}
	go func() {
		<-ctx.Done()
		grace, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_ = server.Shutdown(grace)
	}()
	log.Printf("CoreSatellite OKX %s dashboard listening on %s", mode, server.Addr)
	err = server.ListenAndServe()
	cancel()
	<-done
	<-telemetryDone
	<-marketDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func routes(engine *live.Engine, telemetry *live.Telemetry, stream *dashboardStream, user, password string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, dashboard, "index.html")
	})
	mux.Handle("GET /assets/", http.FileServerFS(dashboard))
	mux.Handle("GET /assets/vendor/", http.FileServerFS(chartassets.Files))
	mux.HandleFunc("GET /ws", stream.serve)

	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, engine.Status())
	})
	mux.HandleFunc("GET /api/telemetry", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, telemetry.Snapshot())
	})

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) || strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源或格式无效"})
			return
		}
		settings := live.Settings{LossStreakMultiplier: 1}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&settings); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "参数格式无效"})
			return
		}
		if err := engine.Settings(settings); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, engine.Status())
	})
	mux.HandleFunc("POST /api/test-entry", func(w http.ResponseWriter, r *http.Request) {
		if !sameOrigin(r) || strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0]) != "application/json" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请求来源或格式无效"})
			return
		}
		var request struct {
			Direction string `json:"direction"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "参数格式无效"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		if err := engine.TestEntry(ctx, request.Direction); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, engine.Status())
	})

	userHash, passwordHash := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.URL.Path != "/healthz" {
			u, p, ok := r.BasicAuth()
			uh, ph := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
			if !ok || subtle.ConstantTimeCompare(uh[:], userHash[:])&subtle.ConstantTimeCompare(ph[:], passwordHash[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Basic realm="CoreSatellite Trade", charset="UTF-8"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && strings.EqualFold(parsed.Host, r.Host)
}

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
