package live

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

type gridBroker interface {
	gridAccountIdentity(context.Context) (string, error)
	Instrument(context.Context, string) (instrument, error)
	Positions(context.Context, string) ([]models.Position, error)
	ChartCandles(context.Context, string) ([]models.Candle, error)
	USDTEquity(context.Context) (float64, error)
	SetLeverage(context.Context, string, int) error
	gridMaxLeverage(context.Context, string, instrument) (int, error)
	Order(context.Context, string, string) (*orderDetails, error)
	Entry(context.Context, string, string, string, string, string, string) error
	gridAdd(context.Context, string, string, string, string, string, string, string) error
	Flatten(context.Context, string, string, string, string) error
	CancelEntry(context.Context, string, string) error
	CancelAlgo(context.Context, string, string) error
	Reference(context.Context, string, string) (float64, error)
	LastPrice(context.Context, string) (float64, int64, error)
	gridInventory(context.Context, string) ([]gridAlgo, error)
	gridProtection(context.Context, string, string, string, string, string) error
	gridAmend(context.Context, string, string, string, string) error
	gridExitReason(context.Context, string) (string, error)
	gridCheckOrders(context.Context, string, string) (int, error)
}

type gridTick struct {
	symbol     string
	price      float64
	stamp, id  int64
	generation uint64
	received   time.Time
}

type gridSettingChange struct {
	ctx      context.Context
	settings GridSettings
	result   chan error
}

type GridEngine struct {
	settingsMu  sync.Mutex
	changes     chan gridSettingChange
	feedSymbol  atomic.Value
	feedChanges chan struct{}
	flatSince   time.Time
	lastProbe   time.Time
	leverage    int
	cfg         GridSettings
	broker      gridBroker
	path        string
	state       gridState
	spec        instrument
	signal      machannel.GridSignal
	signalDay   int64
	lastPrice   float64
	addGate     string
	ready       bool
	reconciled  uint64
	readyAt     time.Time
	enabled     atomic.Bool
	generation  atomic.Uint64
	status      atomic.Pointer[[]byte]
	ticks       chan gridTick
	wake        chan struct{}
}

func OpenGrid(path string, cfg GridSettings, gateway *OKX) (*GridEngine, error) {
	if gateway == nil {
		return openGrid(path, cfg, nil)
	}
	return openGrid(path, cfg, gateway)
}

func openGrid(path string, cfg GridSettings, gateway gridBroker) (*GridEngine, error) {
	if cfg.EMAMode == "" {
		cfg.EMAMode = machannel.GridEMAPauseAdd
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	state, err := readGridState(path, cfg)
	if err != nil {
		return nil, err
	}
	if state.Settings != nil {
		cfg = *state.Settings
	}
	e := &GridEngine{cfg: cfg, path: path, state: state, ticks: make(chan gridTick, 2048), wake: make(chan struct{}, 1),
		changes: make(chan gridSettingChange), feedChanges: make(chan struct{}, 1)}
	e.feedSymbol.Store(cfg.Symbol)
	if gateway != nil {
		e.broker = gateway
	}
	if e.broker == nil && (state.Position != nil || state.Pending != nil || state.Protection != "") {
		return nil, errors.New("恢复已有网格状态需要 OKX 凭据")
	}
	e.publish("")
	return e, nil
}

func (e *GridEngine) SetEnabled(on bool) error {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	if on && e.broker == nil {
		return errors.New("启用前需要配置 OKX 凭据")
	}
	if !on {
		e.enabled.Store(false)
	} else {
		e.enabled.Store(true)
	}
	e.Wake()
	return nil
}

func (e *GridEngine) StatusJSON() []byte { return *e.status.Load() }
func (e *GridEngine) Wake() {
	select {
	case e.wake <- struct{}{}:
	default:
	}
}

func (e *GridEngine) Stream(ctx context.Context, okx *OKX, telemetry *Telemetry) {
	for ctx.Err() == nil {
		symbol := e.feedSymbol.Load().(string)
		sub, cancel := context.WithCancel(ctx)
		var feeds sync.WaitGroup
		telemetry.RequestChart(symbol)
		feeds.Go(func() {
			okx.streamCandles(sub, symbol, func() { telemetry.RequestChart(symbol) }, func(c models.Candle) {
				telemetry.AcceptCandle(symbol, c)
			})
		})
		feeds.Go(func() {
			if e.broker != nil {
				detach := okx.WatchGridOrders(symbol, e.Wake)
				defer detach()
			}
			invalidate := func() { e.generation.Add(1); e.Wake() }
			okx.gridTradeStream(sub, symbol, invalidate, invalidate, func(price float64, stamp, id int64) {
				tick := gridTick{symbol: symbol, price: price, stamp: stamp, id: id, generation: e.generation.Load(), received: time.Now()}
				select {
				case e.ticks <- tick:
				default:
					e.generation.Add(1)
					e.Wake()
				}
			})
		})
		for ctx.Err() == nil && e.feedSymbol.Load().(string) == symbol {
			select {
			case <-ctx.Done():
			case <-e.feedChanges:
			}
		}
		cancel()
		feeds.Wait()
	}
}

func (e *GridEngine) UpdateSettings(ctx context.Context, cfg GridSettings) error {
	change := gridSettingChange{ctx: ctx, settings: cfg, result: make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case e.changes <- change:
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-change.result:
		return err
	}
}

func (e *GridEngine) settingsUnlocked() bool {
	return !e.enabled.Load() && e.state.Position == nil && e.state.Pending == nil && e.state.Protection == "" && e.state.Halted == ""
}

func (e *GridEngine) applySettings(ctx context.Context, cfg GridSettings) error {
	e.settingsMu.Lock()
	defer e.settingsMu.Unlock()
	cfg.Mode = e.cfg.Mode
	if cfg.EMAMode == "" {
		cfg.EMAMode = e.cfg.EMAMode
	}
	if err := cfg.validate(); err != nil {
		return err
	}
	if !e.settingsUnlocked() {
		return errors.New("请先暂停开仓，并等待仓位、待确认订单和保护单全部对账为空")
	}
	if e.broker != nil {
		checkFlat := func(symbol string) error {
			rows, err := e.broker.Positions(ctx, symbol)
			if err != nil {
				return err
			}
			p, err := netPosition(rows)
			if err != nil {
				return err
			}
			orders, err := e.broker.gridCheckOrders(ctx, symbol, e.state.Owner)
			if err != nil {
				return err
			}
			algos, err := e.broker.gridInventory(ctx, symbol)
			if err != nil {
				return err
			}
			if p != nil || orders > 0 || len(algos) > 0 {
				return fmt.Errorf("%s 仍有持仓或委托", symbol)
			}
			return nil
		}
		if err := checkFlat(e.cfg.Symbol); err != nil {
			return err
		}
		if cfg.Symbol != e.cfg.Symbol {
			if _, err := e.broker.Instrument(ctx, cfg.Symbol); err != nil {
				return err
			}
			if err := checkFlat(cfg.Symbol); err != nil {
				return err
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	changed := cfg.Symbol != e.cfg.Symbol
	next := e.state
	next.Settings = &cfg
	next.Symbol = cfg.Symbol
	if changed {
		next.StoppedDay = 0
	}
	if err := writeGridState(e.path, next); err != nil {
		e.state.Halted = "设置保存失败，暂停自动交易"
		e.ready = false
		return err
	}
	e.state, e.cfg = next, cfg
	e.ready, e.leverage = false, 0
	if changed {
		e.spec = instrument{}
		e.signal = machannel.GridSignal{}
		e.signalDay = 0
		e.lastPrice = 0
		e.generation.Add(1)
		e.feedSymbol.Store(cfg.Symbol)
		notify(e.feedChanges)
	}
	return nil
}

func (e *GridEngine) publish(message string) {
	var target, gridPrice float64
	addGate := ""
	if p := e.state.Position; p != nil {
		target = e.profitTarget(p)
		gridPrice = e.addLimit(p)
		switch {
		case e.state.Pending != nil:
			addGate = "pending"
		case !e.enabled.Load():
			addGate = "paused"
		case !e.ready:
			addGate = "reconcile"
		default:
			addGate = e.addGate
		}
	}
	floor, ceiling, limited := machannel.GridEntryBounds(e.signal, e.cfg.EntryChaseMultiple)
	raw, err := json.Marshal(struct {
		EntryFloor   float64            `json:"entryFloor,omitempty"`
		EntryCeiling float64            `json:"entryCeiling,omitempty"`
		ChaseLimited bool               `json:"chaseLimited"`
		Settings     GridSettings       `json:"settings"`
		CanEdit      bool               `json:"canEdit"`
		Symbol       string             `json:"symbol"`
		Mode         string             `json:"mode"`
		Enabled      bool               `json:"enabled"`
		Ready        bool               `json:"ready"`
		Price        float64            `json:"price"`
		Direction    int                `json:"direction"`
		EMA          float64            `json:"ema14"`
		MAHigh       float64            `json:"ma14High"`
		MALow        float64            `json:"ma14Low"`
		Protection   string             `json:"protection"`
		Target       float64            `json:"target"`
		GridPrice    float64            `json:"gridPrice,omitempty"`
		AddGate      string             `json:"addGate,omitempty"`
		Leverage     int                `json:"leverage,omitempty"`
		Equity       float64            `json:"equity"`
		Peak         float64            `json:"peak"`
		Position     *gridPositionState `json:"position"`
		Pending      *gridIntent        `json:"pending"`
		Message      string             `json:"message"`
		Halted       string             `json:"halted"`
	}{floor, ceiling, limited, e.cfg, e.settingsUnlocked(), e.cfg.Symbol, e.cfg.Mode, e.enabled.Load(), e.ready, e.lastPrice, e.signal.Side, e.signal.EMA, e.signal.High, e.signal.Low, e.state.Protection, target, gridPrice, addGate, e.leverage, e.state.Equity, e.state.Peak, e.state.Position, e.state.Pending, message, e.state.Halted})
	if err == nil {
		e.status.Store(&raw)
	}
}

func (e *GridEngine) save() error {
	if err := writeGridState(e.path, e.state); err != nil {
		e.ready = false
		e.state.Halted = "状态保存失败，暂停自动交易"
		return err
	}
	return nil
}

func (e *GridEngine) halt(reason string) error {
	e.state.Halted = reason
	e.ready = false
	if err := e.save(); err != nil {
		return err
	}
	return errors.New(reason)
}

func (e *GridEngine) refreshSignal(ctx context.Context, day int64) error {
	if day == e.signalDay {
		return nil
	}
	rows, err := e.broker.ChartCandles(ctx, e.cfg.Symbol)
	if err != nil {
		return err
	}
	signal, err := gridDailySignal(rows, day)
	if err != nil {
		return err
	}
	e.signal, e.signalDay = signal, day
	return nil
}

func gridDailySignal(rows []models.Candle, day int64) (machannel.GridSignal, error) {
	candles := make([]domain.Candle, 0, len(rows))
	for _, c := range rows {
		if c.Confirm == 1 && c.Ts < day && validCandle(c) {
			candles = append(candles, domain.Candle{OpenTime: c.Ts, CloseTime: c.Ts + machannel.GridDay - 1, Open: c.Open, High: c.High, Low: c.Low, Close: c.Close})
		}
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].OpenTime < candles[j].OpenTime })
	signals, err := machannel.ConfirmedGridSignals(candles)
	if err != nil {
		return machannel.GridSignal{}, err
	}
	signal, ok := signals[day]
	if !ok {
		return machannel.GridSignal{}, errors.New("等待上一根 UTC 日线确认")
	}
	return signal, nil
}

func (e *GridEngine) Run(ctx context.Context) {
	poll := time.NewTicker(400 * time.Millisecond)
	defer poll.Stop()
	var lastSync, nextStatus time.Time
	var lastID int64
	var message string
	syncState := func() {
		lastSync = time.Now()
		epoch := e.generation.Load()
		wasReady, previousDay := e.ready, e.signalDay
		hadPosition := e.state.Position != nil
		var previousPosition gridPositionState
		if hadPosition {
			previousPosition = *e.state.Position
		}
		changedEpoch := epoch != e.reconciled
		if epoch != e.reconciled {
			lastID = 0
		}
		e.ready = false
		if e.broker == nil {
			e.reconciled = epoch
			message = "等待 OKX 凭据"
			e.publish(message)
			return
		}
		if err := e.reconcile(ctx, lastSync); err != nil {
			if message != err.Error() {
				log.Printf("grid reconciliation: %v", err)
			}
			message = err.Error()
		} else {
			message = ""
		}
		e.reconciled = epoch
		if e.ready && (!wasReady || changedEpoch || previousDay != e.signalDay ||
			hadPosition != (e.state.Position != nil) || (e.state.Position != nil && *e.state.Position != previousPosition)) {
			e.readyAt = time.Now()
		}
		e.publish(message)
	}
	syncState()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
			interval := 5 * time.Second
			if e.state.Pending != nil || (!e.ready && e.state.Position != nil && e.state.Halted == "") {
				interval = 400 * time.Millisecond
			}
			if time.Since(lastSync) >= interval || e.reconciled != e.generation.Load() {
				syncState()
			}
		case <-e.wake:
			if time.Since(lastSync) >= 200*time.Millisecond || e.reconciled != e.generation.Load() {
				syncState()
			} else {
				e.publish(message)
			}
		case change := <-e.changes:
			err := e.applySettings(change.ctx, change.settings)
			if err == nil {
				message = ""
			}
			e.publish(message)
			change.result <- err
			if err == nil {
				e.Wake()
			}
		case tick := <-e.ticks:
			if tick.symbol != e.cfg.Symbol || tick.generation != e.reconciled || tick.generation != e.generation.Load() || tick.id <= lastID || time.Since(tick.received) > 3*time.Second ||
				time.Since(time.UnixMilli(tick.stamp)) > 3*time.Second || tick.stamp > time.Now().Add(3*time.Second).UnixMilli() {
				continue
			}
			lastID = tick.id
			e.lastPrice = tick.price
			if e.ready && !tick.received.Before(e.readyAt) && e.signalDay == tick.stamp-tick.stamp%machannel.GridDay {
				if err := e.evaluate(ctx, tick); err != nil {
					e.ready = false
					message = err.Error()
					log.Printf("grid tick action: %v", err)
				}
			}
			if time.Now().After(nextStatus) {
				e.publish(message)
				nextStatus = time.Now().Add(250 * time.Millisecond)
			}
		}
	}
}

func (e *GridEngine) submit(ctx context.Context, intent gridIntent) error {
	if intent.Kind != "close" && !e.enabled.Load() {
		return nil
	}
	intent.ID = e.state.Owner + newGridSuffix()
	intent.SentAt = time.Now().UnixMilli()
	if intent.Kind == "add" {
		intent.Limit = e.addLimit(e.state.Position)
		if !positive(intent.Limit) {
			return errors.New("网格加仓限价无效")
		}
	}
	e.state.Pending = &intent
	e.ready = false
	if err := e.save(); err != nil {
		return err
	}
	entry, exit := orderSides(gridSide(intent.Side))
	size := numberToStep(intent.Size, e.spec.Lot)
	var err error
	if intent.Kind == "close" {
		err = e.broker.Flatten(ctx, e.cfg.Symbol, exit, size, intent.ID)
	} else if intent.Kind == "add" {
		err = e.broker.gridAdd(ctx, e.cfg.Symbol, entry, size, intent.ID, intent.ID+"S", number(intent.Stop), number(intent.Limit))
	} else {
		err = e.broker.Entry(ctx, e.cfg.Symbol, entry, size, intent.ID, intent.ID+"S", number(intent.Stop))
	}
	var rejection rejected
	if errors.As(err, &rejection) && intent.Kind == "add" &&
		(rejection.code == "51008" || rejection.code == "51004" || rejection.code == "51005") {
		e.state.Pending = nil
		e.addGate = "exchange_capacity"
		e.lastProbe = time.Now().Add(2 * time.Second)
		if err := e.save(); err != nil {
			return err
		}
		e.Wake()
		return nil
	}
	if errors.As(err, &rejection) && definiteEntryRejection(rejection.code) {
		e.state.Pending = nil
		if saveErr := e.save(); saveErr != nil {
			return saveErr
		}
		return e.halt(fmt.Sprintf("交易所拒绝 %s，已暂停: %v", intent.Kind, err))
	}
	e.Wake()
	return err
}

func (e *GridEngine) evaluate(ctx context.Context, tick gridTick) error {
	if !e.ready {
		return nil
	}
	p := e.state.Position
	if p != nil {
		side := float64(p.Side)
		target := p.Average * (1 + side*e.cfg.Target)
		if p.BreakEven {
			target = e.profitTarget(p)
		}
		switch {
		case side*(tick.price-p.Stop) <= 0:
			e.addGate = "protection"
			return nil // The exchange-side OCO owns the trigger.
		case side*(tick.price-target) >= 0:
			e.addGate = "protection"
			return nil
		case e.signal.Side == -p.Side:
			return e.submit(ctx, gridIntent{Kind: "close", Reason: "reverse", Side: p.Side, Size: p.Size, Stop: p.Stop})
		}
		adverse := machannel.GridEMAAdverse(p.Side, tick.price, e.signal.EMA)
		if e.cfg.EMAMode == machannel.GridEMABreakEven && adverse && !p.BreakEven {
			p.BreakEven = true
			e.ready = false
			if err := e.save(); err != nil {
				return err
			}
			e.Wake()
			return nil
		}
		if !e.enabled.Load() || e.signal.Side != p.Side {
			e.addGate = "direction"
			return nil
		}
		if e.cfg.EMAMode != machannel.GridEMABreakEven && adverse {
			e.addGate = "ema"
			return nil
		}
		if limit := e.addLimit(p); !positive(limit) || side*(tick.price-limit) > 0 {
			e.addGate = "grid"
			return nil
		}
		if tick.stamp-p.LastFill < int64(e.cfg.CooldownSeconds)*1000 {
			e.addGate = "cooldown"
			return nil
		}
		return e.enter(ctx, tick, p.Side, p)
	}
	e.addGate = ""
	if !e.enabled.Load() || e.signal.Side == 0 || e.state.StoppedDay == e.signalDay {
		return nil
	}
	return e.enter(ctx, tick, e.signal.Side, nil)
}

func (e *GridEngine) enter(ctx context.Context, tick gridTick, side int, p *gridPositionState) error {
	limitEntry := p == nil
	if limitEntry && !machannel.GridEntryAllowed(e.signal, side, tick.price, e.cfg.EntryChaseMultiple) {
		return nil
	}
	if time.Since(e.lastProbe) < 250*time.Millisecond {
		return nil
	}
	e.lastProbe = time.Now()

	direction := float64(side)
	stop := e.signal.Low
	if side < 0 {
		stop = e.signal.High
	}
	if p != nil {
		stop = p.Stop
	}
	stop = roundStop(stop, e.spec.Tick, gridSide(side))
	// Check a recent executable side of the book before risking another layer.
	price, err := e.broker.Reference(ctx, e.cfg.Symbol, gridSide(side))
	if err != nil {
		return err
	}
	if !positive(price) || !positive(stop) || direction*(price-stop) <= 0 || direction*(tick.price-stop) <= 0 ||
		!e.enabled.Load() || tick.generation != e.generation.Load() || time.Since(tick.received) > 3*time.Second {
		if p != nil {
			e.addGate = "quote"
		}
		return nil
	}
	if limitEntry && !machannel.GridEntryAllowed(e.signal, side, price, e.cfg.EntryChaseMultiple) {
		return nil
	}
	unit, lot, minimum := gridContractUnit(e.spec), decimal(e.spec.Lot), decimal(e.spec.Min)
	raw := e.state.Equity * e.cfg.Base / (price * unit)
	kind := "open"
	if p != nil {
		if e.cfg.EMAMode != machannel.GridEMABreakEven && machannel.GridEMAAdverse(side, price, e.signal.EMA) {
			e.addGate = "ema"
			return nil
		}
		if direction*(price-e.addLimit(p)) > 0 {
			e.addGate = "quote_grid"
			return nil
		}
		raw = p.Base * math.Pow(e.cfg.Multiplier, float64(p.Layer+1))
		kind = "add"
	}
	qty := decimal(numberToStep(math.Floor(raw/lot+1e-9)*lot, e.spec.Lot))
	if !positive(qty) || qty < minimum {
		if p != nil {
			e.addGate = "size"
		}
		return nil
	}
	e.addGate = ""
	intent := gridIntent{Kind: kind, Side: side, Size: qty, Stop: stop}
	if p == nil && e.cfg.ATRMultiplier > 0 {
		intent.Step = e.cfg.Step
		intent.ATRDistance = e.cfg.ATRMultiplier * e.signal.ATR
		if !gridFinite(intent.ATRDistance) {
			return errors.New("日线 ATR14 网格距离无效")
		}
	}
	return e.submit(ctx, intent)
}

func gridContractUnit(spec instrument) float64 {
	if spec.CTMult == "" {
		return decimal(spec.CTVal)
	}
	return decimal(spec.CTVal) * decimal(spec.CTMult)
}

func newGridSuffix() string { return rand.Text()[:14] }

func (e *GridEngine) addLimit(p *gridPositionState) float64 {
	step := p.Step
	if step == 0 {
		step = e.cfg.Step
	}
	grid := machannel.GridAddPrice(p.Side, p.Average, step)
	return roundStop(grid, e.spec.Tick, gridSide(-p.Side))
}

func (e *GridEngine) profitTarget(p *gridPositionState) float64 {
	target := machannel.GridTarget(p.Side, p.Average, e.cfg.Target, e.cfg.FeeBps/10000, p.BreakEven)
	return roundStop(target, e.spec.Tick, gridSide(p.Side))
}
