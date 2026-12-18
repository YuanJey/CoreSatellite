package live

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

type scanMarket struct {
	quotes []gridMarketQuote
	rows   []models.Candle
}

func (m scanMarket) gridMarketQuotes(context.Context) ([]gridMarketQuote, error) {
	return m.quotes, nil
}
func (m scanMarket) ChartCandles(context.Context, string) ([]models.Candle, error) {
	return m.rows, nil
}

func TestGridScanRanksExecutableCandidates(t *testing.T) {
	now := time.Now().UTC()
	var market scanMarket
	for i := range 16 {
		p := 100 + float64(i)
		market.rows = append(market.rows, models.Candle{
			Ts:   now.Truncate(24*time.Hour).UnixMilli() + int64(i-16)*machannel.GridDay,
			Open: p, Close: p, High: p + 2, Low: p - 2, Confirm: 1,
		})
	}
	for _, fixture := range []struct {
		symbol        string
		ask, turnover float64
		stamp         time.Time
	}{
		{"ADA-USDT-SWAP", 113.5, 50_000, now}, {"ETH-USDT-SWAP", 128, 500_000, now},
		{"SOL-USDT-SWAP", 114, 100_000, now}, {"BTC-USDT-SWAP", 114, 800_000, now.Add(-time.Minute)},
	} {
		market.quotes = append(market.quotes, gridMarketQuote{
			spec: instrument{Symbol: fixture.symbol, Tick: ".1", Lot: "1", CTVal: ".1", Min: "1"},
			bid:  fixture.ask - .1, ask: fixture.ask, turnover: fixture.turnover, stamp: fixture.stamp,
		})
	}
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", EntryChaseMultiple: 1, Base: .05, Target: .005, Step: .01, Multiplier: 1.5}
	engine, err := OpenGrid(filepath.Join(t.TempDir(), "grid.json"), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.ScanSymbols(context.Background(), market)
	if err != nil || result.Scanned != 3 || result.Checked != 3 || len(result.Candidates) != 2 {
		t.Fatalf("unexpected scan %+v, %v", result, err)
	}
	first, second := result.Candidates[0], result.Candidates[1]
	if first.Symbol != "SOL-USDT-SWAP" || second.Symbol != "ADA-USDT-SWAP" ||
		first.Quote != first.Price || first.Side != 1 {
		t.Fatalf("unexpected rank or plan: %+v", result.Candidates)
	}
}
