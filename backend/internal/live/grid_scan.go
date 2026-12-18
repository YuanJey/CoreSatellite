package live

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

const gridScanLimit = 20

type GridCandidate struct {
	GridRecommendation
	Turnover float64 `json:"turnover"`
}

type GridScan struct {
	Candidates []GridCandidate `json:"candidates"`
	Scanned    int             `json:"scanned"`
	Checked    int             `json:"checked"`
}

type gridMarketQuote struct {
	spec               instrument
	bid, ask, turnover float64
	stamp              time.Time
}

type gridScanMarket interface {
	gridMarketQuotes(context.Context) ([]gridMarketQuote, error)
	ChartCandles(context.Context, string) ([]models.Candle, error)
}

func (x *OKX) gridMarketQuotes(ctx context.Context) ([]gridMarketQuote, error) {
	var instruments []instrument
	if err := x.call(ctx, http.MethodGet, "/api/v5/public/instruments?instType=SWAP", nil, &instruments); err != nil {
		return nil, err
	}
	specs := make(map[string]instrument, len(instruments))
	for _, spec := range instruments {
		if strings.HasSuffix(spec.Symbol, "-USDT-SWAP") && spec.supportsLinearSwap(spec.Symbol) &&
			(spec.Category == "" || spec.Category == "1") && positive(decimal(spec.Tick)) &&
			positive(gridContractUnit(spec)) && positive(decimal(spec.Lot)) && positive(decimal(spec.Min)) {
			specs[spec.Symbol] = spec
		}
	}
	var tickers []struct {
		ticker
		Symbol     string `json:"instId"`
		BaseVolume string `json:"volCcy24h"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/market/tickers?instType=SWAP", nil, &tickers); err != nil {
		return nil, err
	}
	quotes := make([]gridMarketQuote, 0, len(tickers))
	for _, row := range tickers {
		spec, ok := specs[row.Symbol]
		stamp, err := strconv.ParseInt(row.TS, 10, 64)
		bid, ask := decimal(row.Bid), decimal(row.Ask)
		turnover := decimal(row.Last) * decimal(row.BaseVolume)
		if ok && err == nil && positive(bid) && ask >= bid && positive(ask) && positive(turnover) {
			quotes = append(quotes, gridMarketQuote{spec: spec, bid: bid, ask: ask, turnover: turnover, stamp: time.UnixMilli(stamp)})
		}
	}
	return quotes, nil
}

func (e *GridEngine) ScanSymbols(ctx context.Context, market gridScanMarket) (GridScan, error) {
	var snapshot struct {
		Settings GridSettings
		Equity   float64
	}
	if err := json.Unmarshal(e.StatusJSON(), &snapshot); err != nil {
		return GridScan{}, err
	}
	cfg := snapshot.Settings
	quotes, err := market.gridMarketQuotes(ctx)
	if err != nil {
		return GridScan{}, err
	}
	quotes = slices.DeleteFunc(quotes, func(q gridMarketQuote) bool {
		age := time.Since(q.stamp)
		return age > 15*time.Second || age < -5*time.Second
	})
	slices.SortFunc(quotes, func(a, b gridMarketQuote) int {
		if a.turnover != b.turnover {
			if a.turnover > b.turnover {
				return -1
			}
			return 1
		}
		return strings.Compare(a.spec.Symbol, b.spec.Symbol)
	})
	quotes = quotes[:min(gridScanLimit, len(quotes))]
	now := time.Now().UnixMilli()
	day := now - now%machannel.GridDay
	signals := make([]machannel.GridSignal, len(quotes))
	checked := make([]bool, len(quotes))
	var jobs sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i, quote := range quotes {
		jobs.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			rows, err := market.ChartCandles(ctx, quote.spec.Symbol)
			if err != nil {
				return
			}
			signal, err := gridDailySignal(rows, day)
			if err == nil {
				signals[i], checked[i] = signal, true
			}
		})
	}
	jobs.Wait()
	if err := ctx.Err(); err != nil {
		return GridScan{}, err
	}
	if err := json.Unmarshal(e.StatusJSON(), &snapshot); err != nil {
		return GridScan{}, err
	}
	if snapshot.Settings != cfg {
		return GridScan{}, errors.New("参数已变更，请重新筛选")
	}
	result := GridScan{Scanned: len(quotes), Candidates: make([]GridCandidate, 0, 5)}
	for i, q := range quotes {
		if !checked[i] {
			continue
		}
		result.Checked++
		signal := signals[i]
		if signal.Side == 0 || time.Since(q.stamp) > 15*time.Second || len(result.Candidates) == 5 {
			continue
		}
		price := q.ask
		if signal.Side < 0 {
			price = q.bid
		}
		if !machannel.GridEntryAllowed(signal, signal.Side, price, cfg.EntryChaseMultiple) {
			continue
		}
		settings := cfg
		settings.Symbol = q.spec.Symbol
		if recommendation, err := recommendGrid(settings, signal, q.spec, price, snapshot.Equity); err == nil {
			result.Candidates = append(result.Candidates, GridCandidate{recommendation, q.turnover})
		}
	}
	return result, nil
}
