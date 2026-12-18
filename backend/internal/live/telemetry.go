package live

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"sync"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

type ChartBar struct {
	Time         int64   `json:"time"`
	Open         float64 `json:"open"`
	High         float64 `json:"high"`
	Low          float64 `json:"low"`
	Close        float64 `json:"close"`
	Confirmed    bool    `json:"confirmed"`
	HighMA       float64 `json:"highMA,omitempty"`
	LowMA        float64 `json:"lowMA,omitempty"`
	HighEMA      float64 `json:"highEMA,omitempty"`
	LowEMA       float64 `json:"lowEMA,omitempty"`
	EMA          float64 `json:"ema,omitempty"`
	SmoothedStop float64 `json:"smoothedStop,omitempty"`
}

type TelemetrySnapshot struct {
	Symbol      string     `json:"symbol"`
	Price       float64    `json:"price,omitempty"`
	PriceTime   int64      `json:"priceTime,omitempty"`
	Equity      *float64   `json:"equity,omitempty"`
	EquityTime  int64      `json:"equityTime,omitempty"`
	Bars        []ChartBar `json:"bars,omitempty"`
	MarketError string     `json:"marketError,omitempty"`
	ChartError  string     `json:"chartError,omitempty"`
	EquityError string     `json:"equityError,omitempty"`
}

type telemetrySource interface {
	LastPrice(context.Context, string) (float64, int64, error)
	ChartCandles(context.Context, string) ([]models.Candle, error)
	USDTEquity(context.Context) (float64, error)
}

type Telemetry struct {
	mu             sync.Mutex
	snapshot       TelemetrySnapshot
	source         telemetrySource
	symbol         func() string
	hasCredentials bool
	refreshQuotes  bool
	buildChart     func([]models.Candle) ([]ChartBar, error)
	chartAt        time.Time
	quoteAt        time.Time
	restBars       []models.Candle
	streamBars     map[int64]models.Candle
	updates        chan struct{}
	kick           chan struct{}
}

func NewTelemetry(source telemetrySource, symbol func() string, hasCredentials bool) *Telemetry {
	t := newTelemetry(source, symbol, chartBars)
	t.refreshQuotes, t.hasCredentials = true, hasCredentials
	return t
}

func NewGridTelemetry(source telemetrySource, engine *GridEngine) *Telemetry {
	return newTelemetry(source, func() string { return engine.feedSymbol.Load().(string) }, gridChartBars)
}

func newTelemetry(source telemetrySource, symbol func() string, buildChart func([]models.Candle) ([]ChartBar, error)) *Telemetry {
	return &Telemetry{
		source: source, symbol: symbol, buildChart: buildChart,
		updates: make(chan struct{}, 1), kick: make(chan struct{}, 1),
	}
}

func (t *Telemetry) Snapshot() TelemetrySnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.snapshot
	if wanted := t.symbol(); s.Symbol != wanted {
		s.Symbol = wanted
		s.Price, s.PriceTime, s.Bars = 0, 0, nil
		s.MarketError, s.ChartError = "", ""
	}
	s.Bars = slices.Clone(s.Bars)
	return s
}

func (t *Telemetry) Updates() <-chan struct{} { return t.updates }

func (t *Telemetry) setSymbol(symbol string) {
	if t.snapshot.Symbol == symbol {
		return
	}
	t.snapshot.Symbol = symbol
	t.snapshot.Price, t.snapshot.PriceTime, t.snapshot.Bars = 0, 0, nil
	t.snapshot.MarketError, t.snapshot.ChartError = "", ""
	t.chartAt, t.quoteAt = time.Time{}, time.Time{}
	t.restBars = nil
	t.streamBars = make(map[int64]models.Candle)
}

func (t *Telemetry) RequestChart(symbol string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if symbol != t.symbol() {
		return
	}
	t.setSymbol(symbol)
	t.chartAt = time.Time{}
	notify(t.kick)
}

func (t *Telemetry) AcceptQuote(symbol string, price float64, stamp int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if symbol != t.symbol() {
		return
	}
	t.setSymbol(symbol)
	if stamp < t.snapshot.PriceTime {
		return
	}
	t.quoteAt = time.Now()
	if stamp != t.snapshot.PriceTime || price != t.snapshot.Price || t.snapshot.MarketError != "" {
		t.snapshot.Price, t.snapshot.PriceTime, t.snapshot.MarketError = price, stamp, ""
		notify(t.updates)
	}
}

func (t *Telemetry) AcceptCandle(symbol string, candle models.Candle) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if symbol != t.symbol() || !validCandle(candle) {
		return
	}
	t.setSymbol(symbol)
	previous, exists := t.streamBars[candle.Ts]
	if exists && (previous == candle || (previous.Confirm == 1 && candle.Confirm != 1)) {
		return
	}
	t.streamBars[candle.Ts] = candle
	for stamp := range t.streamBars {
		if stamp < candle.Ts-2*dayMS {
			delete(t.streamBars, stamp)
		}
	}
	t.rebuildChart()
	notify(t.updates)
}

func (t *Telemetry) rebuildChart() {
	byTime := make(map[int64]models.Candle, len(t.restBars)+len(t.streamBars))
	for _, bar := range t.restBars {
		byTime[bar.Ts] = bar
	}
	for stamp, bar := range t.streamBars {
		if prior := byTime[stamp]; prior.Confirm != 1 || bar.Confirm == 1 {
			byTime[stamp] = bar
		}
	}
	rows := make([]models.Candle, 0, len(byTime))
	for _, bar := range byTime {
		rows = append(rows, bar)
	}
	bars, err := t.buildChart(rows)
	if err != nil {
		t.snapshot.ChartError = "日线行情读取失败: " + err.Error()
		return
	}
	if len(bars) > 100 {
		bars = bars[len(bars)-100:]
	}
	t.snapshot.Bars, t.snapshot.ChartError = bars, ""
}

func (t *Telemetry) Run(ctx context.Context) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		t.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-t.kick:
		}
	}
}

func (t *Telemetry) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	symbol := t.symbol()
	t.mu.Lock()
	t.setSymbol(symbol)
	chartDue := time.Since(t.chartAt) >= 30*time.Second
	quoteDue := t.refreshQuotes && time.Since(t.quoteAt) >= 12*time.Second
	t.mu.Unlock()

	var tasks sync.WaitGroup
	if quoteDue {
		tasks.Go(func() {
			price, stamp, err := t.source.LastPrice(ctx, symbol)
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.snapshot.Symbol != symbol || t.symbol() != symbol || time.Since(t.quoteAt) < 12*time.Second {
				return
			}
			if err != nil {
				t.snapshot.MarketError = "最新成交价读取失败: " + err.Error()
				return
			}
			if stamp >= t.snapshot.PriceTime {
				t.snapshot.Price, t.snapshot.PriceTime, t.snapshot.MarketError = price, stamp, ""
			}
		})
	}
	if chartDue {
		tasks.Go(func() {
			rows, err := t.source.ChartCandles(ctx, symbol)
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.snapshot.Symbol != symbol || t.symbol() != symbol {
				return
			}
			if err != nil {
				t.snapshot.ChartError = "日线行情读取失败: " + err.Error()
				return
			}
			t.restBars = rows
			t.rebuildChart()
			if t.snapshot.ChartError == "" {
				t.chartAt = time.Now()
			}
		})
	}
	if t.hasCredentials {
		tasks.Go(func() {
			value, err := t.source.USDTEquity(ctx)
			t.mu.Lock()
			defer t.mu.Unlock()
			if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
				t.snapshot.EquityError = "USDT 权益读取失败"
				if err != nil {
					t.snapshot.EquityError += ": " + err.Error()
				}
				return
			}
			t.snapshot.Equity, t.snapshot.EquityTime, t.snapshot.EquityError = &value, time.Now().UnixMilli(), ""
		})
	}
	tasks.Wait()
	notify(t.updates)
}

func chartBars(rows []models.Candle) ([]ChartBar, error) {
	var window machannel.Window
	var ema machannel.EMAWindow
	var smoothed machannel.SmoothedStopWindow
	return dailyChartBars(rows, func(candles []domain.Candle, i int, bar *ChartBar) error {
		if i == 0 {
			window = machannel.Window{}
			ema = machannel.NewEMAWindow(machannel.Period)
			smoothed = machannel.SmoothedStopWindow{}
		}
		hi, lo := window.Add(candles, i)
		if i+1 >= machannel.Period {
			bar.HighMA, bar.LowMA = hi, lo
		}
		bar.HighEMA, bar.LowEMA, _ = ema.Add(candles[i])
		if stopLine, ready := smoothed.Add(candles[i]); ready {
			bar.SmoothedStop = stopLine
		}
		return nil
	})
}

func gridChartBars(rows []models.Candle) ([]ChartBar, error) {
	var window machannel.GridWindow
	return dailyChartBars(rows, func(candles []domain.Candle, i int, bar *ChartBar) error {
		if i == 0 {
			window = machannel.NewGridWindow()
		}
		level, err := window.Add(candles, i)
		if err != nil {
			return err
		}
		if i+1 >= machannel.GridPeriod {
			bar.HighMA, bar.LowMA, bar.EMA = level.High, level.Low, level.EMA
		}
		return nil
	})
}

func dailyChartBars(rows []models.Candle, indicators func([]domain.Candle, int, *ChartBar) error) ([]ChartBar, error) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Ts < rows[j].Ts })
	if len(rows) == 0 {
		return nil, fmt.Errorf("暂无 K 线")
	}
	result := make([]ChartBar, 0, len(rows))
	candles := make([]domain.Candle, 0, len(rows))
	for _, r := range rows {
		if !validCandle(r) {
			return nil, fmt.Errorf("K 线字段无效")
		}
		bar := ChartBar{Time: r.Ts, Open: r.Open, High: r.High, Low: r.Low, Close: r.Close, Confirmed: r.Confirm == 1}
		if bar.Confirmed {
			if len(candles) > 0 && r.Ts != candles[len(candles)-1].OpenTime+dayMS {
				candles = candles[:0]
			}
			candles = append(candles, domain.Candle{OpenTime: r.Ts, Open: r.Open, High: r.High, Low: r.Low, Close: r.Close})
			if err := indicators(candles, len(candles)-1, &bar); err != nil {
				return nil, err
			}
		}
		result = append(result, bar)
	}
	return result, nil
}
