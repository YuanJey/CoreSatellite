package live

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuanJey/nexus/pkg/models"
)

type paperBroker struct {
	broker
	rows                       []models.Candle
	pos                        []models.Position
	order                      *orderDetails
	algos                      []algoOrder
	entries, backups, flattens int
	entryErr, amendErr         error
	amended                    string
	leverage                   int
	entrySize                  string
	entryStop                  string
	equity                     float64
	equityErr                  error
	pnl                        float64
	pnlErr                     error
	longReference              float64
	shortReference             float64
}

func (b *paperBroker) Candles(context.Context, string) ([]models.Candle, error) { return b.rows, nil }
func (b *paperBroker) Positions(context.Context, string) ([]models.Position, error) {
	return b.pos, nil
}
func (b *paperBroker) Order(context.Context, string, string) (*orderDetails, error) {
	return b.order, nil
}
func (b *paperBroker) USDTEquity(context.Context) (float64, error) {
	return b.equity, b.equityErr
}
func (b *paperBroker) ClosedPositionPnL(context.Context, string, string, *orderDetails, float64) (float64, error) {
	return b.pnl, b.pnlErr
}
func (b *paperBroker) SetLeverage(_ context.Context, _ string, leverage int) error {
	b.leverage = leverage
	return nil
}
func (b *paperBroker) Instrument(context.Context, string) (instrument, error) {
	return instrument{Tick: "0.1", Lot: "1", Min: "1", CTVal: "0.1", CTMult: "1"}, nil
}
func (b *paperBroker) Reference(_ context.Context, _ string, side string) (float64, error) {
	if side == "short" && b.shortReference != 0 {
		return b.shortReference, nil
	}
	if side == "long" && b.longReference != 0 {
		return b.longReference, nil
	}
	return 124, nil
}
func (b *paperBroker) AccountIdentity(context.Context) (string, error)    { return "paper", nil }
func (b *paperBroker) CheckNoOrders(context.Context, string) error        { return nil }
func (b *paperBroker) Algos(context.Context, string) ([]algoOrder, error) { return b.algos, nil }
func (b *paperBroker) Entry(_ context.Context, _, _ string, size string, _, _, stop string) error {
	b.entrySize, b.entryStop = size, stop
	b.entries++
	return b.entryErr
}
func (b *paperBroker) Protect(context.Context, string, string, string, string, string) error {
	b.backups++
	return nil
}
func (b *paperBroker) Amend(_ context.Context, _, _, stop string) error {
	b.amended = stop
	return b.amendErr
}
func (b *paperBroker) Flatten(context.Context, string, string, string, string) error {
	b.flattens++
	return nil
}

func (b *paperBroker) CancelEntry(context.Context, string, string) error { return nil }

func newPaper(t *testing.T) (*Engine, *paperBroker, time.Time) {
	t.Helper()
	now := time.Date(2026, 11, 30, 0, 1, 0, 0, time.UTC)
	b := &paperBroker{}
	for i := 7; i > 0; i-- {
		b.rows = append(b.rows, models.Candle{Ts: now.Truncate(24 * time.Hour).Add(-time.Duration(i) * 24 * time.Hour).UnixMilli(), Open: 100, High: 101, Low: 99, Close: 100, Confirm: 1})
	}
	b.rows[6].High, b.rows[6].Close = 115, 114
	e, err := open(filepath.Join(t.TempDir(), "state.json"), "demo", b, func() time.Time { return now.Add(-2 * time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	cfg := e.Status().Settings
	cfg.Enabled = true
	if err = e.Settings(cfg); err != nil {
		t.Fatal(err)
	}
	return e, b, now
}

func TestUncertainEntrySurvivesRestartWithoutDuplicate(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	b.entryErr = errors.New("response timed out")
	if err := e.step(ctx, now); err == nil || b.entries != 1 {
		t.Fatalf("expected one uncertain entry, got %v", err)
	}
	e, err := open(e.path, "demo", b, func() time.Time { return now.Add(5 * time.Second) })
	if err != nil {
		t.Fatal(err)
	}
	if e.status.Intent == nil || e.status.LastEntryDay == 0 {
		t.Fatal("missing persisted order intent")
	}
	_ = e.step(ctx, now.Add(5*time.Second))
	if b.entries != 1 {
		t.Fatal("uncertain order was resubmitted")
	}
}

func TestRestartAndReEnableSkipPreviouslyClosedSignal(t *testing.T) {
	ctx := context.Background()
	for _, restart := range []bool{true, false} {
		name := "re-enable with WebSocket confirmation"
		if restart {
			name = "restart with REST confirmation"
		}
		t.Run(name, func(t *testing.T) {
			e, b, now := newPaper(t)
			if restart {
				var err error
				e, err = open(e.path, "demo", b, func() time.Time { return now })
				if err != nil || !e.Status().Settings.Enabled {
					t.Fatalf("could not restore enabled state: %v", err)
				}
			} else {
				cfg := e.Status().Settings
				cfg.Enabled = false
				if err := e.Settings(cfg); err != nil {
					t.Fatal(err)
				}
				if err := e.step(ctx, now); err != nil {
					t.Fatal(err)
				}
				e.now = func() time.Time { return now }
				cfg.Enabled = true
				if err := e.Settings(cfg); err != nil {
					t.Fatal(err)
				}
			}
			for _, checkAt := range []time.Time{now, now.Add(6 * time.Hour)} {
				if err := e.step(ctx, checkAt); err != nil || b.entries != 0 {
					t.Fatalf("old close must not open a trade: entries %d, %v", b.entries, err)
				}
				if status := e.Status(); !status.WaitingForEntryClose || status.Signal != "long" || status.LastEntryDay != 0 {
					t.Fatalf("expected visible but ineligible signal: %+v", status)
				}
			}
			bar := models.Candle{Ts: now.Truncate(24 * time.Hour).UnixMilli(), Open: 114, High: 125, Low: 113, Close: 120, Confirm: 1}
			if restart {
				b.rows = append(b.rows, bar)
			} else {
				unconfirmed := bar
				unconfirmed.Confirm = 0
				b.rows = append(b.rows, unconfirmed)
				e.AcceptCandle(e.SelectedSymbol(), bar)
			}
			if err := e.step(ctx, now.Add(24*time.Hour)); err != nil || b.entries != 1 || e.Status().WaitingForEntryClose {
				t.Fatalf("fresh confirmed close must open exactly one trade: entries %d, %v", b.entries, err)
			}
		})
	}
}

func TestLiveStrategySwitchAndEMA7SmoothedProtection(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		side, position, exitSide, initialStop, movedStop string
	}{
		{"long", "2", "sell", "100.2", "100.8"},
		{"short", "-2", "buy", "99.8", "99.2"},
	} {
		t.Run(test.side, func(t *testing.T) {
			e, b, now := newPaper(t)
			last := b.rows[len(b.rows)-1]
			b.rows = nil
			for i := 18; i > 1; i-- {
				b.rows = append(b.rows, models.Candle{
					Ts:   now.Truncate(24*time.Hour).UnixMilli() - int64(i)*dayMS,
					Open: 100, High: 101, Low: 99, Close: 100, Confirm: 1,
				})
			}
			if test.side == "short" {
				last.Open, last.High, last.Low, last.Close = 100, 101, 85, 86
				b.shortReference = 76
			}
			b.rows = append(b.rows, last)

			cfg := e.Status().Settings
			cfg.Enabled = false
			cfg.Strategy = StrategyEMA7Smoothed
			if err := e.Settings(cfg); err == nil {
				t.Fatal("strategy switched while the saved settings still enabled entries")
			}
			cfg.Strategy = StrategyMA7
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}
			cfg.Strategy = StrategyEMA7Smoothed
			if err := e.Settings(cfg); err == nil {
				t.Fatal("strategy switched before the position check")
			}
			if err := e.step(ctx, now); err != nil || e.status.ConfirmedDay == 0 {
				t.Fatalf("could not confirm a flat account and warm up MA7: %v", err)
			}
			if err := e.Settings(cfg); err != nil || e.status.ConfirmedDay != 0 || e.confirmed.day != 0 {
				t.Fatalf("switch must invalidate the same-day indicator cache: %v", err)
			}
			reopened, err := Open(e.path, "demo", b)
			if err != nil || reopened.Status().Settings.Strategy != StrategyEMA7Smoothed {
				t.Fatalf("strategy selection did not persist: %v", err)
			}
			cfg.Enabled = true
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}
			if err := e.step(ctx, now); err != nil || b.entries != 1 || b.entryStop != test.initialStop || e.status.Intent.Side != test.side {
				t.Fatalf("wrong EMA7 entry or attached stop: got %v, stop %q, intent %+v", err, b.entryStop, e.status.Intent)
			}
			intent := e.status.Intent
			b.pos = []models.Position{{PosSide: "net", Pos: test.position}}
			b.order = &orderDetails{State: "filled", FilledSize: "2"}
			b.algos = []algoOrder{{ID: "1", ClientID: intent.AttachedID, Size: "2", Stop: b.entryStop, Side: test.exitSide}}
			bar := models.Candle{Ts: now.Truncate(24 * time.Hour).UnixMilli(), Open: 114, High: 125, Low: 113, Close: 120, Confirm: 1}
			if test.side == "short" {
				bar.Open, bar.High, bar.Low, bar.Close = 86, 87, 75, 80
				b.longReference = 76
			}
			b.rows = append(b.rows, bar)
			if err := e.step(ctx, now.Add(24*time.Hour)); err != nil || b.amended != test.movedStop {
				t.Fatalf("EMA7 stop did not trail the smoothed line: %q, %v", b.amended, err)
			}
			cfg.Enabled = false
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}
			cfg.Strategy = StrategyMA7
			if err := e.Settings(cfg); err == nil || e.Status().Settings.Strategy != StrategyEMA7Smoothed {
				t.Fatal("strategy changed while a managed position was open")
			}
		})
	}
}

func TestExistingPositionUsesDynamicStopAndKeepsOldStopOnAmendFailure(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	if err := e.step(ctx, now); err != nil {
		t.Fatal(err)
	}
	intent := e.status.Intent
	initial := intent.Stop
	b.pos = []models.Position{{PosSide: "net", Pos: "2", AvgPx: "114.25", UPL: "-3.5"}}
	b.order = &orderDetails{State: "filled", FilledSize: "2"}
	b.algos = []algoOrder{{ID: "1", ClientID: intent.AttachedID, Size: "2", Stop: number(initial), Side: "sell"}}
	b.rows = append(b.rows, models.Candle{Ts: now.Truncate(24 * time.Hour).UnixMilli(), Open: 114, High: 125, Low: 113, Close: 120, Confirm: 1})
	now = now.Add(24 * time.Hour)
	b.amendErr = errors.New("exchange rejected amendment")
	if err := e.step(ctx, now); err == nil || intent.Stop != initial || e.status.Protection != "1" || e.status.ProtectionPrice != initial || e.status.ProtectionSize != 2 {
		t.Fatal("amend failure lost or changed the active stop")
	}
	position := e.Status().Position
	if position == nil || position.Side != "long" || position.Contracts != 2 || position.AveragePrice != 114.25 ||
		position.UnrealizedPnL == nil || *position.UnrealizedPnL != -3.5 {
		t.Fatalf("unexpected position snapshot: %+v", position)
	}

	b.amendErr = nil
	if err := e.step(ctx, now); err != nil {
		t.Fatal(err)
	}
	if intent.Stop <= initial || b.amended != number(intent.Stop) || e.Status().ProtectionPrice != initial {
		t.Fatalf("stop did not move up: %v", intent.Stop)
	}
}

func TestUnprotectedPositionRequestsBackupThenReduceOnlyExit(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	if err := e.step(ctx, now); err != nil {
		t.Fatal(err)
	}
	b.pos = []models.Position{{PosSide: "net", Pos: "1"}}
	b.order = &orderDetails{State: "partially_filled", FilledSize: "1"}
	if err := e.step(ctx, now.Add(time.Second)); err != nil || b.backups != 1 {
		t.Fatalf("expected one backup stop, got %v", err)
	}
	if err := e.step(ctx, now.Add(7*time.Second)); err == nil || b.flattens != 1 || e.status.Settings.Enabled {
		t.Fatalf("expected paused emergency exit, got %v", err)
	}
}

func TestFixedCapitalSizesFreshEntryAfterReconciliationDelay(t *testing.T) {
	e, b, now := newPaper(t)
	cfg := e.Status().Settings
	cfg.BaseCapital, cfg.RiskPercent, cfg.Leverage = 10000, 1, 5
	if err := e.Settings(cfg); err != nil {
		t.Fatal(err)
	}
	if err := e.step(context.Background(), now.Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b.entries != 1 || b.leverage != 5 || b.entrySize != "47" {
		t.Fatalf("unexpected entry: count %d, leverage %d, size %s", b.entries, b.leverage, b.entrySize)
	}
}

func TestOldStatePausesEntriesAndKeepsPositionIntent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	legacy := `{"settings":{"enabled":true,"symbol":"ETH-USDT-SWAP","direction":"both","riskPercent":2,"maxNotional":250,"entryWindowMinutes":5},"lastEntryDay":123,"intent":{"entryId":"old","stop":100}}`
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	e, err := Open(path, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	status := e.Status()
	if status.Settings.Enabled || status.Settings.RiskPercent != 2 ||
		status.Settings.Strategy != StrategyMA7 ||
		status.Settings.BaseCapital != 1000 || status.Settings.Leverage != 1 ||
		status.Settings.LossStreakMultiplier != 1 || status.NextRiskMultiplier != 1 ||
		status.Intent == nil || status.Intent.Stop != 100 || status.LastEntryDay != 123 {
		t.Fatalf("unexpected migrated state: %+v", status)
	}
}

func TestCloseEquityPersistsAndTracksPeak(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	b.order = &orderDetails{State: "filled", FilledSize: "2"}
	for i, equity := range []float64{900, 1200, 1080} {
		e.status.Intent = &positionIntent{EntryID: fmt.Sprintf("entry%d", i), Side: "long"}
		b.equity = equity
		if err := e.manage(ctx, now, 0, ""); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := Open(e.path, "demo", b)
	if err != nil {
		t.Fatal(err)
	}
	records := reopened.Status().EquityHistory
	if len(records) != 3 || reopened.Status().Intent != nil || records[0].Peak != 1000 || records[0].Drawdown != 0.1 || records[2].Equity != 1080 || records[2].Peak != 1200 || records[2].Drawdown != 0.1 {
		t.Fatalf("unexpected persisted history: %+v", records)
	}
}

func TestCloseEquityRetriesAndSkipsUnfilledCancellation(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	cfg := e.Status().Settings
	cfg.LossStreakMultiplier = 2
	if err := e.Settings(cfg); err != nil {
		t.Fatal(err)
	}
	b.order = &orderDetails{State: "canceled", FilledSize: "0"}
	e.status.Intent = &positionIntent{EntryID: "unfilled", Side: "short"}
	if err := e.manage(ctx, now, 0, ""); err != nil || len(e.Status().EquityHistory) != 0 || e.Status().Intent != nil {
		t.Fatalf("unfilled cancellation created a close record: %v", err)
	}
	b.order.FilledSize = "1"
	b.equityErr = errors.New("balance API unavailable")
	e.status.Intent = &positionIntent{EntryID: "partlyfilled", Side: "short"}
	if err := e.manage(ctx, now, 0, ""); err == nil || e.Status().Intent == nil || len(e.Status().EquityHistory) != 0 {
		t.Fatalf("equity failure should keep the close pending: %v", err)
	}
	b.equityErr = nil
	b.equity = 1234
	b.pnlErr = errors.New("waiting for position history")
	if err := e.manage(ctx, now, 0, ""); err == nil || e.Status().Intent == nil || len(e.Status().EquityHistory) != 0 {
		t.Fatalf("PnL failure should keep the close pending: %v", err)
	}
	b.pnlErr = nil
	b.pnl = -12.5
	if err := e.manage(ctx, now, 0, ""); err != nil || e.Status().Intent != nil || len(e.Status().EquityHistory) != 1 || e.Status().ConsecutiveLosses != 1 {
		t.Fatalf("partial fill close was not recorded: %v", err)
	}
}

func TestLiveEntrySizesFromCappedLossStreakAfterRestart(t *testing.T) {
	ctx := context.Background()
	e, b, now := newPaper(t)
	cfg := e.Status().Settings
	cfg.BaseCapital = 1000
	cfg.LossStreakMultiplier, cfg.LossStreakMaxMultiplier = 2, new(float64(3))
	if err := e.Settings(cfg); err != nil {
		t.Fatal(err)
	}
	b.order = &orderDetails{State: "filled", FilledSize: "2"}
	for i, result := range []struct {
		pnl        float64
		losses     int
		multiplier float64
	}{{-1, 1, 2}, {0, 0, 1}, {-2, 1, 2}, {-3, 2, 3}} {
		e.status.Intent = &positionIntent{EntryID: fmt.Sprintf("entry%d", i), Side: "long"}
		b.equity = []float64{900, 2000, 1800, 1500}[i]
		b.pnl = result.pnl
		if err := e.manage(ctx, now.Add(-time.Hour), 0, ""); err != nil {
			t.Fatal(err)
		}
		if status := e.Status(); status.ConsecutiveLosses != result.losses || status.NextRiskMultiplier != result.multiplier {
			t.Fatalf("close %d: got %d losses and %g×", i, status.ConsecutiveLosses, status.NextRiskMultiplier)
		}
	}
	reopened, err := open(e.path, "live", b, func() time.Time { return now.Add(-2 * time.Minute) })
	if err != nil {
		t.Fatal(err)
	}
	if status := reopened.Status(); status.ConsecutiveLosses != 2 || status.NextRiskMultiplier != 3 ||
		status.RiskEquityPeak != 2000 || status.NextRiskBudget != 60 {
		t.Fatalf("unexpected sizing after restart: losses %d, multiplier %g, equity peak %g, budget %g", status.ConsecutiveLosses, status.NextRiskMultiplier, status.RiskEquityPeak, status.NextRiskBudget)
	}
	if err := reopened.step(ctx, now); err != nil {
		t.Fatal(err)
	}
	if b.entries != 1 || b.entrySize != "28" {
		t.Fatalf("got %d orders of %s contracts, want one order of 28 contracts", b.entries, b.entrySize)
	}
}

func TestManualOrdersUseConfirmedMAWhileAutoPaused(t *testing.T) {
	for _, test := range []struct {
		side string
		stop float64
	}{{"long", 103}, {"short", 99}} {
		t.Run(test.side, func(t *testing.T) {
			e, b, now := newPaper(t)
			b.shortReference = 90
			cfg := e.Status().Settings
			cfg.Enabled = false
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}
			if err := e.stepEntry(context.Background(), now, test.side); err != nil {
				t.Fatal(err)
			}
			if b.entries != 1 || e.status.Intent.Side != test.side || e.status.Intent.Stop != test.stop || len(e.status.Intent.EntryID) > 28 {
				t.Fatalf("unexpected manual entry %+v", e.status.Intent)
			}
			if err := e.TestEntry(context.Background(), test.side); err == nil || b.entries != 1 {
				t.Fatal("second manual entry must be blocked while the first is pending")
			}
		})
	}
}

func TestManualEntryRejectedInLiveMode(t *testing.T) {
	e, b, _ := newPaper(t)
	e.status.Mode = "live"
	if err := e.TestEntry(context.Background(), "long"); err == nil || b.entries != 0 {
		t.Fatal("test entry reached real trading mode")
	}
}

func TestLiveEMA7SmoothedSlopeBlocksCounterSlopeAndTrailsStop(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		side, position, exitSide, initialStop, movedStop string
	}{
		{"long", "2", "sell", "99.9", "100.4"},
		{"short", "-2", "buy", "100.1", "99.6"},
	} {
		t.Run(test.side, func(t *testing.T) {
			e, b, now := newPaper(t)
			if test.side == "short" {
				b.shortReference, b.longReference = 76, 76
			}
			day0 := now.Truncate(24 * time.Hour).UnixMilli()
			mirror := func(c models.Candle) models.Candle {
				if test.side == "short" {
					c.Open, c.Close = 200-c.Open, 200-c.Close
					c.High, c.Low = 200-c.Low, 200-c.High
				}
				return c
			}

			// 暂停自动开仓并完成一次空仓对账后切换至平滑斜率同向策略
			cfg := e.Status().Settings
			cfg.Enabled = false
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}
			if err := e.step(ctx, now); err != nil {
				t.Fatal(err)
			}
			cfg.Strategy = StrategyEMA7SmoothedSlope
			if err := e.Settings(cfg); err != nil {
				t.Fatalf("switch to smoothed slope failed: %v", err)
			}
			reopened, err := Open(e.path, "demo", b)
			if err != nil || reopened.Status().Settings.Strategy != StrategyEMA7SmoothedSlope {
				t.Fatalf("smoothed slope strategy did not persist: %v", err)
			}
			cfg.Enabled = true
			if err := e.Settings(cfg); err != nil {
				t.Fatal(err)
			}

			// 构造 18 根确认日线：尚无上一根平滑值计算斜率，必须拦截并提示至少需要 19 根确认日线
			b.rows = nil
			for i := 18; i > 1; i-- {
				b.rows = append(b.rows, mirror(models.Candle{
					Ts: day0 - int64(i)*dayMS, Open: 100, High: 102, Low: 98, Close: 100, Confirm: 1,
				}))
			}
			b.rows = append(b.rows, mirror(models.Candle{
				Ts: day0 - dayMS, Open: 95, High: 99, Low: 95, Close: 99, Confirm: 1,
			}))
			if err := e.step(ctx, now); err == nil || b.entries != 0 {
				t.Fatalf("expected 19-candle warmup error on 18 candles, got entries=%d err=%v", b.entries, err)
			}

			// 第 19 根确认日线：收盘突破 EMA7 通道，但平滑止损线斜率与突破方向相反，实盘必须过滤信号不开仓
			b.rows = append(b.rows, mirror(models.Candle{
				Ts: day0, Open: 92, High: 103, Low: 91, Close: 102, Confirm: 1,
			}))
			if err := e.step(ctx, now.Add(24*time.Hour)); err != nil || b.entries != 0 || e.Status().Signal != "" {
				t.Fatalf("counter-slope breakout must be blocked: entries=%d signal=%q err=%v", b.entries, e.Status().Signal, err)
			}

			// 第 20 根确认日线：继续突破且平滑止损线斜率转为同向，实盘执行市价开仓并附带平滑止损
			b.rows = append(b.rows, mirror(models.Candle{
				Ts: day0 + dayMS, Open: 103, High: 112, Low: 102, Close: 111, Confirm: 1,
			}))
			if err := e.step(ctx, now.Add(48*time.Hour)); err != nil || b.entries != 1 || b.entryStop != test.initialStop || e.Status().Signal != test.side {
				t.Fatalf("aligned-slope breakout failed: entries=%d stop=%q signal=%q err=%v", b.entries, b.entryStop, e.Status().Signal, err)
			}

			// 第 21 根确认日线：持仓对账后沿平滑止损线单向移动止损改单
			intent := e.status.Intent
			b.pos = []models.Position{{PosSide: "net", Pos: test.position}}
			b.order = &orderDetails{State: "filled", FilledSize: "2"}
			b.algos = []algoOrder{{ID: "1", ClientID: intent.AttachedID, Size: "2", Stop: b.entryStop, Side: test.exitSide}}
			b.rows = append(b.rows, mirror(models.Candle{
				Ts: day0 + 2*dayMS, Open: 111, High: 125, Low: 110, Close: 120, Confirm: 1,
			}))
			if err := e.step(ctx, now.Add(72*time.Hour)); err != nil || b.amended != test.movedStop {
				t.Fatalf("smoothed slope strategy did not trail stop: amended=%q err=%v", b.amended, err)
			}
		})
	}
}
