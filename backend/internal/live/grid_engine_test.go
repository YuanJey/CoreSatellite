package live

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

type gridPaper struct {
	paperBroker
	t         *testing.T
	path      string
	inventory []gridAlgo
	reason    string
	quote     float64
	addPrice  string
}

func (b *gridPaper) gridMaxLeverage(context.Context, string, instrument) (int, error) { return 30, nil }

func (b *gridPaper) gridAccountIdentity(ctx context.Context) (string, error) {
	return b.AccountIdentity(ctx)
}
func (b *gridPaper) ChartCandles(context.Context, string) ([]models.Candle, error) {
	return b.rows, nil
}
func (b *gridPaper) Entry(ctx context.Context, symbol, side, size, id, attached, stop string) error {
	state, err := readGridState(b.path, GridSettings{Symbol: symbol, Mode: "demo"})
	if err != nil || state.Pending == nil || state.Pending.ID != id {
		b.t.Fatalf("missing durable intent: %+v, %v", state.Pending, err)
	}
	return b.paperBroker.Entry(ctx, symbol, side, size, id, attached, stop)
}
func (b *gridPaper) gridAdd(ctx context.Context, symbol, side, size, id, attached, stop, limit string) error {
	b.addPrice = limit
	state, err := readGridState(b.path, GridSettings{Symbol: symbol, Mode: "demo"})
	if err != nil || state.Pending == nil || state.Pending.Limit != decimal(limit) || state.Pending.Kind != "add" {
		b.t.Fatalf("missing durable add limit: %+v, %v", state.Pending, err)
	}
	return b.Entry(ctx, symbol, side, size, id, attached, stop)
}

func (b *gridPaper) LastPrice(context.Context, string) (float64, int64, error) {
	return b.quote, time.Now().UnixMilli(), nil
}
func (b *gridPaper) gridInventory(context.Context, string) ([]gridAlgo, error) {
	return append([]gridAlgo(nil), b.inventory...), nil
}
func (b *gridPaper) gridProtection(_ context.Context, symbol, side, id, stop, target string) error {
	b.inventory = append(b.inventory, gridAlgo{ID: "oco", ClientID: id, Side: side, Stop: stop, Target: target})
	return nil
}
func (b *gridPaper) gridAmend(_ context.Context, _, id, stop, target string) error {
	for i := range b.inventory {
		if b.inventory[i].ID == id {
			b.inventory[i].Stop, b.inventory[i].Target = stop, target
		}
	}
	return nil
}
func (b *gridPaper) CancelAlgo(_ context.Context, _, id string) error {
	for i := range b.inventory {
		if b.inventory[i].ID == id {
			b.inventory = append(b.inventory[:i], b.inventory[i+1:]...)
			break
		}
	}
	return nil
}
func (b *gridPaper) gridExitReason(context.Context, string) (string, error) {
	if b.reason == "" {
		return "", errors.New("algo history pending")
	}
	return b.reason, nil
}
func (b *gridPaper) gridCheckOrders(context.Context, string, string) (int, error) { return 0, nil }

func TestGridReconcilesBeforeAddingAndReopensOnlyAfterConfirmedTarget(t *testing.T) {
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour)
	ctx := context.Background()
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", Base: .05, Target: .005, Step: .01, Multiplier: 1.5, FeeBps: 5}
	fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json"), quote: 124}
	fake.equity = 10000
	for i := range 16 {
		p := 100 + float64(i)
		fake.rows = append(fake.rows, models.Candle{Ts: day.AddDate(0, 0, i-16).UnixMilli(), Open: p, High: p + 2, Low: p - 2, Close: p, Confirm: 1})
	}
	start := func() *GridEngine {
		e, err := openGrid(fake.path, cfg, fake)
		if err != nil {
			t.Fatal(err)
		}
		if err = e.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		return e
	}
	sync := func(e *GridEngine) {
		t.Helper()
		if err := e.reconcile(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	quote := func(e *GridEngine, price float64) {
		t.Helper()
		if err := e.evaluate(ctx, gridTick{price: price, stamp: now.UnixMilli(), received: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	e := start()
	sync(e)
	e.signal.EMA = 123.9
	quote(e, 124)
	if fake.entries != 1 || e.state.Pending == nil || e.state.Position != nil {
		t.Fatal("opening intent not recorded")
	}
	id := e.state.Pending.ID
	e = start()
	fake.order = &orderDetails{State: "partially_filled", FilledSize: "20"}
	fake.pos = []models.Position{{PosSide: "net", Pos: "20", AvgPx: "124"}}
	sync(e)
	if e.ready || e.state.Pending.ID != id || e.state.Position != nil || fake.entries != 1 {
		t.Fatal("partial order allowed to advance or duplicate after restart")
	}
	fake.order.State, fake.order.FilledSize = "filled", "40"
	fake.pos[0].Pos = "40"
	fake.inventory = []gridAlgo{{ID: "backup", ClientID: id + "S", Side: "sell", Stop: "106.5"}}
	sync(e)
	if e.ready || e.state.Position.Base != 40 || len(fake.inventory) != 2 {
		t.Fatal("protection was not staged")
	}
	sync(e)
	if !e.ready || len(fake.inventory) != 1 || fake.inventory[0].ID != "oco" {
		t.Fatal("OCO not verified before removal of backup")
	}
	e = start()
	sync(e)
	if !e.ready || e.state.Position.Base != 40 {
		t.Fatal("restored basket did not retain its filled base")
	}
	if fake.leverage != 30 {
		t.Fatalf("expected account-approved maximum, got %d", fake.leverage)
	}
	beforeEMA := e.signal.EMA
	e.signal.EMA = 123
	quote(e, 122)
	quote(e, 122.3)
	if fake.entries != 1 || e.addGate != "ema" {
		t.Fatal("market on the wrong EMA side placed an add")
	}
	e.signal.EMA = beforeEMA
	fake.longReference = 122.8
	quote(e, 122.3)
	if fake.entries != 1 || e.addGate != "quote_grid" {
		t.Fatal("executable ask above the grid allowed an add")
	}
	e.lastProbe = time.Time{}
	fake.longReference = 122.3
	// Its next add exceeds the available equity under the former nominal cap.
	e.state.Equity = 100

	quote(e, 122.3)
	if fake.entries != 2 || fake.entrySize != "60" || fake.addPrice != "122.7" || e.state.Position.Layer != 0 {
		t.Fatal("expected a 1.5x IOC add pending at the grid on the first eligible touch")
	}
	fake.order.State, fake.order.FilledSize = "canceled", "0"
	sync(e)
	if !e.ready || e.state.Pending != nil || e.state.Position.Layer != 0 {
		t.Fatal("unfilled IOC consumed an add layer")
	}
	e.lastProbe = time.Time{}
	quote(e, 122.3)
	if fake.entries != 3 || fake.entrySize != "60" {
		t.Fatal("an unfilled IOC prevented the same layer from retrying")
	}
	fake.order.State, fake.order.FilledSize = "canceled", "30"
	fake.pos[0].Pos, fake.pos[0].AvgPx = "70", "123.271428571"
	fake.quote = 122.3
	fake.inventory = append(fake.inventory, gridAlgo{ID: "backup2", ClientID: e.state.Pending.ID + "S", Side: "sell"})
	sync(e)
	if e.ready || e.state.Position.Layer != 1 || len(fake.inventory) != 2 {
		t.Fatal("expected add confirmation and protective amendment")
	}
	sync(e)
	if !e.ready || math.Abs(decimal(fake.inventory[0].Target)-123.9) > 1e-8 || len(fake.inventory) != 1 {
		t.Fatal("wrong target after size confirmation")
	}
	fake.pos = nil
	fake.inventory = nil
	if e.reconcile(ctx, now) == nil || e.ready || e.state.Position == nil {
		t.Fatal("flat state without a confirmed exit reason permitted reentry")
	}
	fake.reason = "target"
	sync(e)
	if !e.ready || e.state.Position != nil || e.state.StoppedDay != 0 {
		t.Fatal("target-confirmed flat state failed to rearm")
	}
}

func TestGridRefusesForeignPosition(t *testing.T) {
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", Base: .05, Target: .005, Step: .01, Multiplier: 1.5, FeeBps: 5}
	fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json")}
	fake.pos = []models.Position{{PosSide: "net", Pos: "2", AvgPx: "123"}}
	e, err := openGrid(fake.path, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.reconcile(context.Background(), time.Now()); err == nil || e.state.Halted == "" || fake.flattens != 0 {
		t.Fatal("unowned position must block the engine")
	}
}

func TestGridExchangeCapacityRejectionKeepsPositionManageable(t *testing.T) {
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", Base: .05, Target: .005, Step: .01, Multiplier: 1.5}
	fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json")}
	fake.entryErr = rejected{"51008", "insufficient margin"}
	e, err := openGrid(fake.path, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	e.spec = instrument{Tick: ".1", Lot: "1"}
	e.state.Position = &gridPositionState{Side: 1, Size: 40, Base: 40, Average: 100, Stop: 95}
	e.state.Protection = "existing-protection"
	if err := e.submit(context.Background(), gridIntent{Kind: "add", Side: 1, Size: 60, Stop: 95}); err != nil {
		t.Fatal(err)
	}
	if e.state.Pending != nil || e.state.Halted != "" || e.addGate != "exchange_capacity" ||
		e.state.Position.Layer != 0 || e.state.Protection != "existing-protection" {
		t.Fatalf("rejection interrupted protection or changed the layer: %+v", e.state)
	}
}

func TestGridEntryChecksChaseBeforeSizingAndRestoresPosition(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	day := now.Truncate(24 * time.Hour).UnixMilli()
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", EntryChaseMultiple: 1,
		Base: .05, Target: .005, Step: .03, ATRMultiplier: 1, Multiplier: 1.5, FeeBps: 5}
	fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json"), quote: 114}
	fake.equity = 10_000
	for i := range 16 {
		price := 100 + float64(i)
		fake.rows = append(fake.rows, models.Candle{Ts: day + int64(i-16)*machannel.GridDay,
			Open: price, Close: price, High: price + 2, Low: price - 2, Confirm: 1})
	}
	start := func() *GridEngine {
		t.Helper()
		e, err := openGrid(fake.path, cfg, fake)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.SetEnabled(true); err != nil {
			t.Fatal(err)
		}
		return e
	}
	sync := func(e *GridEngine) {
		t.Helper()
		if err := e.reconcile(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	tick := func(e *GridEngine, price float64) {
		t.Helper()
		if err := e.evaluate(ctx, gridTick{price: price, stamp: now.UnixMilli(), received: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	e := start()
	sync(e)
	fake.longReference = 116
	tick(e, 116)
	tick(e, 114)
	if fake.entries != 0 {
		t.Fatal("same-day reentry chased a trade or executable quote outside the channel")
	}
	e.lastProbe = time.Time{}
	fake.longReference = 114
	tick(e, 114)
	pending := e.state.Pending
	if pending == nil || pending.Size <= 0 {
		t.Fatalf("entry at fresh quote did not size the basket: %+v", pending)
	}
	if pending.Size != 43 {
		t.Fatalf("5%% of 10,000 USDT at 114 and 0.1 unit per contract should be 43 contracts: %+v", pending)
	}
	if pending.ATRDistance != 4 || pending.Step != .03 {
		t.Fatalf("opening intent did not freeze the confirmed ATR and floor: %+v", pending)
	}
	restarted := start()
	fake.order = &orderDetails{State: "filled", FilledSize: number(pending.Size)}
	fake.pos = []models.Position{{PosSide: "net", Pos: number(pending.Size), AvgPx: "114.1"}}
	sync(restarted)
	sync(restarted)
	restored := start()
	sync(restored)
	p := restored.state.Position
	restored.signal.ATR = 12
	if p == nil || math.Abs(p.Step-4/114.1) > 1e-12 || restored.addLimit(p) != 110.1 {
		t.Fatalf("restored position failed to use frozen step and actual entry fill: %+v", p)
	}
}

func TestGridBreakEvenResumesProtectionAfterRestartAndAddsPastEMA(t *testing.T) {
	for _, side := range []int{1, -1} {
		t.Run(gridSide(side), func(t *testing.T) {
			ctx := context.Background()
			now := time.Now().UTC()
			day := now.Truncate(24 * time.Hour).UnixMilli()
			mirror := func(price float64) float64 { return 110 + float64(side)*(price-110) }
			cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", EMAMode: machannel.GridEMABreakEven,
				Base: .05, Target: .005, Step: .01, Multiplier: 1.5, FeeBps: 5}
			fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json"), quote: mirror(108.7)}
			fake.equity, fake.longReference, fake.shortReference = 10_000, fake.quote, fake.quote
			for i := range 16 {
				price := 100 + float64(i)
				open, a, b := mirror(price), mirror(price+2), mirror(price-2)
				fake.rows = append(fake.rows, models.Candle{Ts: day + int64(i-16)*machannel.GridDay,
					Open: open, Close: open, High: math.Max(a, b), Low: math.Min(a, b), Confirm: 1})
			}
			open := func() *GridEngine {
				t.Helper()
				e, err := openGrid(fake.path, cfg, fake)
				if err != nil {
					t.Fatal(err)
				}
				if err := e.SetEnabled(true); err != nil {
					t.Fatal(err)
				}
				return e
			}
			sync := func(e *GridEngine) {
				t.Helper()
				if err := e.reconcile(ctx, now); err != nil {
					t.Fatal(err)
				}
			}
			tick := func(e *GridEngine) {
				t.Helper()
				if err := e.evaluate(ctx, gridTick{price: fake.quote, stamp: now.UnixMilli(), received: time.Now()}); err != nil {
					t.Fatal(err)
				}
			}
			e := open()
			e.state.Peak, e.state.Equity = 10_000, 10_000
			p := &gridPositionState{Side: side, Average: mirror(110.5), Stop: mirror(106.5), Size: 40, Base: 40}
			e.state.Position = p
			fake.pos = []models.Position{{PosSide: "net", Pos: number(40 * float64(side)), AvgPx: number(p.Average)}}
			sync(e)
			sync(e)
			ordinaryTarget := decimal(fake.inventory[0].Target)
			tick(e)
			if !p.BreakEven || e.ready || e.state.Pending != nil {
				t.Fatal("the EMA touch must persist recovery before sending another order")
			}
			e = open()
			sync(e)
			sync(e)
			armedTarget := decimal(fake.inventory[0].Target)
			if !e.ready || !e.state.Position.BreakEven || float64(side)*(ordinaryTarget-armedTarget) <= 0 {
				t.Fatal("restart did not synchronize the fee-adjusted recovery target")
			}
			tick(e)
			if e.state.Pending == nil || e.state.Pending.Kind != "add" || fake.entrySize != "60" {
				t.Fatal("expected a grid add on the adverse side of EMA")
			}
			fake.order = &orderDetails{State: "filled", FilledSize: "60"}
			fake.pos[0].Pos, fake.pos[0].AvgPx = number(100*float64(side)), number(mirror(109.42))
			sync(e)
			sync(e)
			target := decimal(fake.inventory[0].Target)
			if !e.ready || e.state.Position.Layer != 1 ||
				float64(side)*(target-armedTarget) >= 0 ||
				machannel.GridStopLoss(side, e.state.Position.Average, target, 100*.1, .0005) > 1e-8 {
				t.Fatal("confirmed add must recompute and publish the net breakeven target")
			}
			fake.pos, fake.inventory, fake.reason = nil, nil, "target"
			sync(e)
			if e.state.Position != nil || e.state.StoppedDay != day {
				t.Fatal("breakeven exit let the basket reopen on the same day")
			}
		})
	}
}

func TestGridSettingsPersistAndRequireReconciledFlatState(t *testing.T) {
	ctx := context.Background()
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", Base: .05,
		Target: .005, Step: .01, Multiplier: 1.5, FeeBps: 5}
	fake := &gridPaper{t: t, path: filepath.Join(t.TempDir(), "grid.json")}
	e, err := openGrid(fake.path, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	next := cfg
	next.Symbol, next.Target, next.CooldownSeconds = "SOL-USDT-SWAP", .008, 8
	next.EMAMode = machannel.GridEMABreakEven
	if err := e.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := e.applySettings(ctx, next); err == nil {
		t.Fatal("edited while enabled")
	}
	if err := e.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	fake.pos = []models.Position{{PosSide: "net", Pos: "1", AvgPx: "120"}}
	if err := e.applySettings(ctx, next); err == nil {
		t.Fatal("ignored the broker's open position")
	}
	fake.pos = nil
	e.state.Pending = &gridIntent{ID: "pending"}
	if err := e.applySettings(ctx, next); err == nil {
		t.Fatal("edited while waiting on an order")
	}
	e.state.Pending = nil
	e.state.Peak, e.state.StoppedDay, e.lastPrice = 10100, 99, 120
	if err := e.applySettings(ctx, next); err != nil {
		t.Fatal(err)
	}
	if e.feedSymbol.Load() != next.Symbol || e.lastPrice != 0 || e.state.StoppedDay != 0 {
		t.Fatal("stale runtime data survived symbol switch")
	}
	select {
	case <-e.feedChanges:
	default:
		t.Fatal("market subscription was not notified")
	}
	restarted, err := openGrid(fake.path, cfg, fake)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.cfg != next || restarted.state.Peak != 10100 || restarted.enabled.Load() {
		t.Fatalf("unexpected restored state: %+v", restarted.state)
	}
}

func TestGridChaseSettingMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grid.json")
	old := []byte(`{"Owner":"owned","Mode":"demo","Symbol":"SOL-USDT-SWAP","settings":{"symbol":"SOL-USDT-SWAP","mode":"demo","risk":0.12,"base":0.05,"target":0.008,"step":0.01,"confirmation":0.002,"multiplier":1.7,"leverage":1}}`)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := GridSettings{Symbol: "ETH-USDT-SWAP", Mode: "demo", EntryChaseMultiple: 1}
	state, err := readGridState(path, cfg)
	if err != nil || state.Settings.EntryChaseMultiple != 1 || state.Settings.Target != .008 || state.Settings.Symbol != "SOL-USDT-SWAP" {
		t.Fatalf("unexpected migrated settings: %+v, %v", state.Settings, err)
	}
	state.Settings.EntryChaseMultiple = 0
	if err := writeGridState(path, state); err != nil {
		t.Fatal(err)
	}
	reopened, err := readGridState(path, cfg)
	if err != nil || reopened.Settings.EntryChaseMultiple != 0 {
		t.Fatalf("explicit disable did not survive restart: %+v, %v", reopened.Settings, err)
	}
}
