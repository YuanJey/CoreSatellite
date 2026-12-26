package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"coresatellite/backend/internal/backtest"
	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/marketdata"
	"coresatellite/backend/internal/store"
)

type server struct {
	candles *store.CandleStore
	market  *marketdata.Client
}

type backtestRequest struct {
	Symbol            string  `json:"symbol"`
	Direction         string  `json:"direction"`
	ReferencePrice    float64 `json:"referencePrice"`
	ATR               float64 `json:"atr"`
	BaseATRMultiplier float64 `json:"baseAtrMultiplier"`
	TimeWeight        float64 `json:"timeWeight"`
	CandleOpenTime    int64   `json:"candleOpenTime"`
	CandleCloseTime   int64   `json:"candleCloseTime"`
	TimeoutMS         int64   `json:"timeoutMs"`
	MinRemainingRatio float64 `json:"minRemainingRatio"`
	MaxRemainingRatio float64 `json:"maxRemainingRatio"`
}

type backtestResponse struct {
	backtest.Result
	Symbol      string `json:"symbol"`
	TickCount   int    `json:"tickCount"`
	TickSource  string `json:"tickSource"`
	ElapsedTime int64  `json:"elapsedMs"`
}

type monthlyBacktestRequest struct {
	TickGrid                *backtest.TickGridParameters `json:"tickGrid,omitempty"`
	DatasetFile             string                       `json:"datasetFile"`
	ReportStart             int64                        `json:"reportStart"`
	ReportEnd               int64                        `json:"reportEnd"`
	STPeriod                int                          `json:"stPeriod"`
	STMultiplier            float64                      `json:"stMultiplier"`
	ATRPeriod               int                          `json:"atrPeriod"`
	BaseATRMultiplier       float64                      `json:"baseAtrMultiplier"`
	TimeWeight              float64                      `json:"timeWeight"`
	TimeoutMS               int64                        `json:"timeoutMs"`
	MinRemainingRatio       float64                      `json:"minRemainingRatio"`
	MaxRemainingRatio       float64                      `json:"maxRemainingRatio"`
	TargetR                 float64                      `json:"targetR"`
	FeeBps                  float64                      `json:"feeBps"`
	ExitMode                string                       `json:"exitMode"`
	EntryMode               string                       `json:"entryMode"`
	TrendMode               string                       `json:"trendMode"`
	RequireEntryBeyondST    bool                         `json:"requireEntryBeyondST"`
	UsePeakEquitySizing     bool                         `json:"usePeakEquitySizing"`
	CapitalDecay            *float64                     `json:"capitalDecay,omitempty"`
	InitialCapital          float64                      `json:"initialCapital"`
	RiskFraction            float64                      `json:"riskFraction"`
	LossStreakMultiplier    *float64                     `json:"lossStreakMultiplier"`
	LossStreakMaxMultiplier *float64                     `json:"lossStreakMaxMultiplier"`
}

type monthlyBacktestResponse struct {
	backtest.MonthlyResult
	CandleCount int    `json:"candleCount"`
	TickSource  string `json:"tickSource"`
	ElapsedTime int64  `json:"elapsedMs"`
}

type capitalBacktestRequest struct {
	DatasetFile       string  `json:"datasetFile"`
	ReportStart       int64   `json:"reportStart"`
	ReportEnd         int64   `json:"reportEnd"`
	STPeriod          int     `json:"stPeriod"`
	STMultiplier      float64 `json:"stMultiplier"`
	ATRPeriod         int     `json:"atrPeriod"`
	StopATRMultiplier float64 `json:"stopAtrMultiplier"`
	InitialCapital    float64 `json:"initialCapital"`
	RiskFraction      float64 `json:"riskFraction"`
	FeeBps            float64 `json:"feeBps"`
}

type capitalBacktestResponse struct {
	backtest.CapitalResult
	CandleCount int   `json:"candleCount"`
	ElapsedTime int64 `json:"elapsedMs"`
}

func main() {
	address := flag.String("address", ":8080", "HTTP listen address")
	dataDirectory := flag.String("data", "../data", "data directory")
	flag.Parse()

	resolvedData, err := filepath.Abs(*dataDirectory)
	if err != nil {
		log.Fatal(err)
	}
	application := &server{
		candles: store.NewCandleStore(filepath.Join(resolvedData, "klines")),
		market:  marketdata.NewClient(filepath.Join(resolvedData, "ticks")),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", application.health)
	mux.HandleFunc("GET /api/candle-datasets", application.listDatasets)
	mux.HandleFunc("GET /api/candles", application.loadCandles)
	mux.HandleFunc("POST /api/backtests/trailing-entry", application.runBacktest)
	mux.HandleFunc("POST /api/backtests/monthly-supertrend", application.runMonthlyBacktest)
	mux.HandleFunc("POST /api/backtests/one-per-trend", application.runCapitalBacktest)

	httpServer := &http.Server{
		Addr:              *address,
		Handler:           cors(logging(mux)),
		ReadHeaderTimeout: 10 * time.Second,
	}

	shutdownSignal, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-shutdownSignal.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownContext)
	}()

	log.Printf("CoreSatellite API listening on %s (data: %s)", *address, resolvedData)
	if err = httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func (application *server) health(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

func (application *server) listDatasets(writer http.ResponseWriter, _ *http.Request) {
	datasets, err := application.candles.List()
	if err != nil {
		writeError(writer, http.StatusInternalServerError, err)
		return
	}
	writeJSON(writer, http.StatusOK, datasets)
}

func (application *server) loadCandles(writer http.ResponseWriter, request *http.Request) {
	dataset, err := application.candles.Load(request.URL.Query().Get("file"))
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeError(writer, status, err)
		return
	}
	writeJSON(writer, http.StatusOK, dataset)
}

func (application *server) runBacktest(writer http.ResponseWriter, request *http.Request) {
	var input backtestRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(writer, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return
	}
	input.Symbol = strings.ToUpper(input.Symbol)
	if input.CandleOpenTime <= 0 || input.CandleCloseTime <= input.CandleOpenTime || input.TimeoutMS <= 0 || input.TimeoutMS > 24*time.Hour.Milliseconds() {
		writeError(writer, http.StatusBadRequest, errors.New("invalid start time or timeout; timeout must be <= 24h"))
		return
	}

	started := time.Now()
	ticks, err := application.market.LoadAggTrades(request.Context(), input.Symbol, input.CandleOpenTime, input.CandleCloseTime)
	if err != nil {
		writeError(writer, http.StatusBadGateway, err)
		return
	}
	result, err := backtest.RunTrailingEntry(ticks, backtest.Request{
		Direction: input.Direction, ReferencePrice: input.ReferencePrice, ATR: input.ATR,
		BaseATRMultiplier: input.BaseATRMultiplier, TimeWeight: input.TimeWeight,
		CandleOpenTime: input.CandleOpenTime, CandleCloseTime: input.CandleCloseTime,
		TimeoutMS: input.TimeoutMS, MinRemainingRatio: input.MinRemainingRatio,
		MaxRemainingRatio: input.MaxRemainingRatio,
	})
	if err != nil {
		writeError(writer, http.StatusBadRequest, err)
		return
	}
	writeJSON(writer, http.StatusOK, backtestResponse{
		Result: result, Symbol: input.Symbol, TickCount: len(ticks),
		TickSource: "Binance UM Futures aggTrades daily archive", ElapsedTime: time.Since(started).Milliseconds(),
	})
}

func (application *server) runMonthlyBacktest(writer http.ResponseWriter, request *http.Request) {
	var input monthlyBacktestRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(writer, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return
	}
	if input.TrendMode == backtest.EMA7SmoothedMultiAssetTrendMode {
		datasets, loadErr := application.candles.LoadMultiAsset15m(
			backtest.MultiAssetSymbols,
			backtest.MultiAssetCommonStartMS,
			backtest.MultiAssetCommonEndMS,
		)
		if loadErr != nil {
			writeError(writer, http.StatusBadRequest, loadErr)
			return
		}
		series := make(map[string][]domain.Candle, len(datasets))
		totalCandles := 0
		for sym, ds := range datasets {
			series[sym] = ds.Candles
			totalCandles += len(ds.Candles)
		}
		started := time.Now()
		result, runErr := backtest.RunMultiAssetEMA7Smoothed(request.Context(), series, backtest.MonthlyRequest{
			Symbol: "BTC+ETH+SOL", Interval: "1d", ReportStart: input.ReportStart, ReportEnd: input.ReportEnd,
			STPeriod: input.STPeriod, STMultiplier: input.STMultiplier, ATRPeriod: 7,
			BaseATRMultiplier: input.BaseATRMultiplier, TimeWeight: input.TimeWeight, TimeoutMS: input.TimeoutMS,
			MinRemainingRatio: input.MinRemainingRatio, MaxRemainingRatio: input.MaxRemainingRatio,
			TargetR: input.TargetR, FeeBps: input.FeeBps, ExitMode: input.ExitMode, EntryMode: input.EntryMode,
			TrendMode: input.TrendMode, UsePeakEquitySizing: input.UsePeakEquitySizing, CapitalDecay: input.CapitalDecay,
			InitialCapital: input.InitialCapital, RiskFraction: input.RiskFraction,
			LossStreakMultiplier: input.LossStreakMultiplier, LossStreakMaxMultiplier: input.LossStreakMaxMultiplier,
		})
		if runErr != nil {
			writeError(writer, http.StatusBadRequest, runErr)
			return
		}
		writeJSON(writer, http.StatusOK, monthlyBacktestResponse{
			MonthlyResult: result,
			CandleCount:   totalCandles,
			TickSource:    "BTCUSDT + ETHUSDT + SOLUSDT aligned 15m execution with UTC daily EMA7 & smoothed stop (1429 days)",
			ElapsedTime:   time.Since(started).Milliseconds(),
		})
		return
	}
	dataset, err := application.candles.Load(input.DatasetFile)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err)
		return
	}
	if len(dataset.Candles) < 30 {
		writeError(writer, http.StatusBadRequest, errors.New("backtest requires at least 30 candles"))
		return
	}
	if input.TrendMode == backtest.TickGridTrendMode && strings.Contains(strings.ToLower(dataset.Exchange), "okx") {
		writeError(writer, http.StatusBadRequest, errors.New("逐笔网格使用 Binance 逐笔成交，请选择同一个市场的 UTC 日线数据集"))
		return
	}
	if backtest.IsEMA7TickReplay(input.TrendMode) && strings.Contains(strings.ToLower(dataset.Exchange), "okx") {
		writeError(writer, http.StatusBadRequest, errors.New("EMA7 逐笔回测使用 Binance 逐笔成交，请选择同一个市场的 UTC 日线数据集"))
		return
	}
	if input.EntryMode == "trailing" && dataset.Interval != "1h" && !backtest.IsMAChannel(input.TrendMode) &&
		input.TrendMode != "ma7_supertrend_short" && input.TrendMode != "ma7_supertrend" && input.TrendMode != backtest.TickGridTrendMode {
		writeError(writer, http.StatusBadRequest, errors.New("tick trailing entry currently requires a 1h dataset"))
		return
	}
	end := input.ReportEnd
	if end <= 0 {
		end = dataset.Candles[len(dataset.Candles)-1].CloseTime
	}
	start := input.ReportStart
	if start <= 0 {
		start = dataset.Candles[0].OpenTime
	}
	started := time.Now()
	result, err := backtest.RunMonthly(request.Context(), dataset.Candles, backtest.MonthlyRequest{
		Symbol: dataset.Symbol, Interval: dataset.Interval, ReportStart: start, ReportEnd: end, TickGrid: input.TickGrid,
		STPeriod: input.STPeriod, STMultiplier: input.STMultiplier, ATRPeriod: input.ATRPeriod,
		BaseATRMultiplier: input.BaseATRMultiplier, TimeWeight: input.TimeWeight, TimeoutMS: input.TimeoutMS,
		MinRemainingRatio: input.MinRemainingRatio, MaxRemainingRatio: input.MaxRemainingRatio,
		TargetR: input.TargetR, FeeBps: input.FeeBps, ExitMode: input.ExitMode, EntryMode: input.EntryMode,
		TrendMode:            input.TrendMode,
		RequireEntryBeyondST: input.RequireEntryBeyondST,
		UsePeakEquitySizing:  input.UsePeakEquitySizing, CapitalDecay: input.CapitalDecay,
		InitialCapital: input.InitialCapital, RiskFraction: input.RiskFraction,
		LossStreakMultiplier:    input.LossStreakMultiplier,
		LossStreakMaxMultiplier: input.LossStreakMaxMultiplier,
	}, application.market.LoadAggTrades)
	if err != nil {
		status := http.StatusBadGateway
		if input.CapitalDecay != nil || backtest.IsEMA7Channel(input.TrendMode) || backtest.IsSupertrendDynamicStop(input.TrendMode) || input.TrendMode == backtest.MA7OppositeFibTrendMode || input.TrendMode == backtest.EMA64HighLowTrendMode {
			status = http.StatusBadRequest
		}
		writeError(writer, status, err)
		return
	}
	writeJSON(writer, http.StatusOK, monthlyBacktestResponse{
		MonthlyResult: result, CandleCount: len(dataset.Candles),
		TickSource: func() string {
			if backtest.IsEMA7TickReplay(result.TrendMode) {
				return "Binance UM Futures aggTrades · last confirmed UTC daily EMA7 and smoothed stop"
			}
			if result.TrendMode == backtest.TickGridTrendMode {
				return "Binance UM Futures aggTrades · UTC daily signals"
			}
			if backtest.IsSupertrendDynamicStop(result.TrendMode) {
				return fmt.Sprintf("Supertrend(%d, %g) dynamic stop and next-open reentry using dataset OHLC", result.STPeriod, result.STMultiplier)
			}
			if result.TrendMode == backtest.MA7OppositeFibTrendMode {
				return "daily MA7 breakout with opposite initial stop and Fibonacci ladder trailing stop using dataset OHLC"
			}
			if result.TrendMode == backtest.EMA7SmoothedStopTrendMode {
				return "daily EMA7 breakout with SMA(14) of EMA(5, OHLC4) stop using dataset OHLC"
			}
			if result.TrendMode == backtest.EMA7SmoothedSlopeTrendMode {
				return "daily EMA7 breakout with slope-confirmed SMA(14) of EMA(5, OHLC4) stop using dataset OHLC"
			}
			if result.TrendMode == backtest.EMA7HighLowTrendMode {
				return "daily EMA7 breakout and opposite-band stop using dataset OHLC"
			}
			if result.TrendMode == backtest.EMA64HighLowTrendMode {
				return fmt.Sprintf("UTC 4h EMA64 signals, %s OHLC execution and daily ATR(7)", dataset.Interval)
			}
			if result.EntryMode == "ma_limit" {
				return "dataset OHLC limit-entry and bracket model"
			}
			if result.ExitMode == "ma_channel_stop" {
				return "dataset OHLC close-confirmation and stop-touch model"
			}
			if result.EntryMode == "trend_following" {
				return "dataset OHLC close-confirmation model"
			}
			if input.EntryMode == "supertrend_limit" {
				return "dataset OHLC limit-touch model"
			}
			return "Binance UM Futures aggTrades daily archive"
		}(), ElapsedTime: time.Since(started).Milliseconds(),
	})
}

func (application *server) runCapitalBacktest(writer http.ResponseWriter, request *http.Request) {
	var input capitalBacktestRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		writeError(writer, http.StatusBadRequest, fmt.Errorf("invalid request: %w", err))
		return
	}
	dataset, err := application.candles.Load(input.DatasetFile)
	if err != nil {
		writeError(writer, http.StatusBadRequest, err)
		return
	}
	if dataset.Interval != "4h" {
		writeError(writer, http.StatusBadRequest, errors.New("one-per-trend capital backtest requires a 4h dataset"))
		return
	}
	started := time.Now()
	result, err := backtest.RunCapital(dataset.Candles, backtest.CapitalRequest{
		Symbol: dataset.Symbol, Interval: dataset.Interval, ReportStart: input.ReportStart, ReportEnd: input.ReportEnd,
		STPeriod: input.STPeriod, STMultiplier: input.STMultiplier, ATRPeriod: input.ATRPeriod,
		StopATRMultiplier: input.StopATRMultiplier, InitialCapital: input.InitialCapital,
		RiskFraction: input.RiskFraction, FeeBps: input.FeeBps,
	})
	if err != nil {
		writeError(writer, http.StatusBadRequest, err)
		return
	}
	writeJSON(writer, http.StatusOK, capitalBacktestResponse{
		CapitalResult: result, CandleCount: len(dataset.Candles), ElapsedTime: time.Since(started).Milliseconds(),
	})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func writeError(writer http.ResponseWriter, status int, err error) {
	writeJSON(writer, status, map[string]string{"error": err.Error()})
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		started := time.Now()
		next.ServeHTTP(writer, request)
		log.Printf("%s %s %s", request.Method, request.URL.Path, time.Since(started).Round(time.Millisecond))
	})
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Access-Control-Allow-Origin", "http://localhost:5173")
		writer.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		writer.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if request.Method == http.MethodOptions {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(writer, request)
	})
}
