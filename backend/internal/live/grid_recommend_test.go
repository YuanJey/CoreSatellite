package live

import (
	"strings"
	"testing"

	"coresatellite/backend/internal/machannel"
)

func TestGridRecommendationUsesConfiguredBase(t *testing.T) {
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", EMAMode: machannel.GridEMAPauseAdd, Step: .03, Base: .05, Multiplier: 1.5, FeeBps: 5}
	spec := instrument{Tick: "0.1", Lot: "1", Min: "1", CTVal: "0.1"}
	for _, side := range []int{1, -1} {
		signal := machannel.GridSignal{Side: side, High: 130, Low: 70, ATR: 3, EMA: 100 - float64(side)*5}
		one, err := recommendGrid(cfg, signal, spec, 100, 10_000)
		if err != nil || !one.EquityKnown || one.Base <= 0 {
			t.Fatalf("unexpected plan %+v, %v", one, err)
		}
		if result, err := recommendGrid(cfg, signal, spec, 100, 0); err != nil || result.EquityKnown || result.Base != cfg.Base {
			t.Fatalf("expected configured base without balance: %+v, %v", result, err)
		}
	}
}

func TestGridRecommendationProjectsOutsideQuotesAtEntryBoundary(t *testing.T) {
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", EntryChaseMultiple: .251, Step: .12, Base: .05, Multiplier: 1.5, FeeBps: 5}
	spec := instrument{Tick: "0.1", Lot: "1", Min: "1", CTVal: "0.1"}
	for _, tc := range []struct {
		side                         int
		quote, limit, reference, ema float64
	}{{1, 150, 145.06, 145, 95}, {-1, 50, 54.94, 55, 105}} {
		signal := machannel.GridSignal{Side: tc.side, High: 130, Low: 70, ATR: 6, EMA: tc.ema}
		if machannel.GridEntryAllowed(signal, tc.side, tc.quote, cfg.EntryChaseMultiple) {
			t.Fatal("fixture quote must fail the entry gate")
		}
		got, err := recommendGrid(cfg, signal, spec, tc.quote, 100_000)
		if err != nil {
			t.Fatal(err)
		}
		want, err := recommendGrid(cfg, signal, spec, tc.reference, 100_000)
		if err != nil {
			t.Fatal(err)
		}
		if got.Quote != tc.quote || got.EntryLimit != tc.limit || got.Price != tc.reference ||
			got.Base != want.Base || got.Step != want.Step {
			t.Fatalf("outside quote did not use the in-range, tick-aligned reference: %+v, want base and step from %+v", got, want)
		}
		tooLarge := cfg
		tooLarge.Base = .0000001
		if _, err := recommendGrid(tooLarge, signal, spec, tc.quote, 100_000); err == nil ||
			!strings.Contains(err.Error(), "追价边界") || !strings.Contains(err.Error(), "最小下单量") {
			t.Fatalf("infeasible projection must explain the boundary and layer constraint: %v", err)
		}
	}
}
