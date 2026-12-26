package live

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

const dayMS = int64(24 * time.Hour / time.Millisecond)

const (
	StrategyMA7               = "ma7_high_low"
	StrategyEMA7Smoothed      = machannel.SmoothedEMA7Mode
	StrategyEMA7SmoothedSlope = machannel.SmoothedSlopeEMA7Mode
)

var symbolPattern = regexp.MustCompile("^[A-Z0-9]{1,16}-USDT-SWAP$")

type Settings struct {
	Symbol                  string   `json:"symbol"`
	Strategy                string   `json:"strategy"`
	Enabled                 bool     `json:"enabled"`
	RiskPercent             float64  `json:"riskPercent"`
	BaseCapital             float64  `json:"baseCapital"`
	Leverage                int      `json:"leverage"`
	Direction               string   `json:"direction"`
	LossStreakMultiplier    float64  `json:"lossStreakMultiplier"`
	LossStreakMaxMultiplier *float64 `json:"lossStreakMaxMultiplier,omitempty"`
}

type positionIntent struct {
	EntryID         string  `json:"entryId"`
	AttachedID      string  `json:"attachedId"`
	BackupID        string  `json:"backupId"`
	Side            string  `json:"side"`
	InitialStop     float64 `json:"initialStop"`
	Stop            float64 `json:"stop"`
	EntrySize       string  `json:"entrySize"`
	BackupAttempt   int64   `json:"backupAttempt,omitempty"`
	FlattenID       string  `json:"flattenId,omitempty"`
	FlattenAttempts int     `json:"flattenAttempts,omitempty"`
}

type EquityRecord struct {
	EntryID     string    `json:"entryId"`
	Symbol      string    `json:"symbol"`
	Side        string    `json:"side"`
	RecordedAt  time.Time `json:"recordedAt"`
	Equity      float64   `json:"equity"`
	Peak        float64   `json:"peak"`
	Drawdown    float64   `json:"drawdown"`
	RealizedPnL *float64  `json:"realizedPnl,omitempty"`
}

type State struct {
	AccountID     string          `json:"accountId,omitempty"`
	Settings      Settings        `json:"settings"`
	LastEntryDay  int64           `json:"lastEntryDay"`
	Intent        *positionIntent `json:"intent,omitempty"`
	EquityHistory []EquityRecord  `json:"equityHistory,omitempty"`
}

type PositionSnapshot struct {
	Side          string   `json:"side"`
	Contracts     float64  `json:"contracts"`
	AveragePrice  float64  `json:"averagePrice,omitempty"`
	UnrealizedPnL *float64 `json:"unrealizedPnl,omitempty"`
}

type Status struct {
	State
	Mode                 string            `json:"mode"`
	Connected            bool              `json:"connected"`
	CheckedAt            time.Time         `json:"checkedAt"`
	Error                string            `json:"error,omitempty"`
	Contracts            float64           `json:"contracts"`
	Position             *PositionSnapshot `json:"position,omitempty"`
	PositionChecked      bool              `json:"positionChecked"`
	ConfirmedDay         int64             `json:"confirmedDay,omitempty"`
	Signal               string            `json:"signal,omitempty"`
	HighMA               float64           `json:"highMA,omitempty"`
	LowMA                float64           `json:"lowMA,omitempty"`
	SmoothedStop         float64           `json:"smoothedStop,omitempty"`
	SmoothedSlope        float64           `json:"smoothedSlope,omitempty"`
	ATR                  float64           `json:"atr,omitempty"`
	Protection           string            `json:"protection,omitempty"`
	ProtectionPrice      float64           `json:"protectionPrice,omitempty"`
	ProtectionSize       float64           `json:"protectionSize,omitempty"`
	ConsecutiveLosses    int               `json:"consecutiveLosses"`
	NextRiskMultiplier   float64           `json:"nextRiskMultiplier,omitempty"`
	RiskEquityPeak       float64           `json:"riskEquityPeak"`
	NextRiskBudget       float64           `json:"nextRiskBudget,omitempty"`
	WaitingForEntryClose bool              `json:"waitingForEntryClose"`
}

type broker interface {
	Candles(context.Context, string) ([]models.Candle, error)
	Positions(context.Context, string) ([]models.Position, error)
	Order(context.Context, string, string) (*orderDetails, error)
	SetLeverage(context.Context, string, int) error
	USDTEquity(context.Context) (float64, error)
	ClosedPositionPnL(context.Context, string, string, *orderDetails, float64) (float64, error)
	Instrument(context.Context, string) (instrument, error)
	Reference(context.Context, string, string) (float64, error)
	AccountIdentity(context.Context) (string, error)
	Algos(context.Context, string) ([]algoOrder, error)
	CheckNoOrders(context.Context, string) error
	Entry(context.Context, string, string, string, string, string, string) error
	Protect(context.Context, string, string, string, string, string) error
	Amend(context.Context, string, string, string) error
	CancelAlgo(context.Context, string, string) error
	Flatten(context.Context, string, string, string, string) error
	CancelEntry(context.Context, string, string) error
}

type Engine struct {
	updates        chan struct{}
	symbolChanges  chan struct{}
	wake           chan struct{}
	feedMu         sync.Mutex
	feedSymbol     string
	feedClose      models.Candle
	symbol         atomic.Value
	accountChecked bool
	confirmed      dailyInfo
	mu             sync.Mutex
	status         Status
	path           string
	broker         broker
	now            func() time.Time
	entriesAfter   time.Time
}

func Open(path, mode string, gateway broker) (*Engine, error) {
	return open(path, mode, gateway, time.Now)
}

func open(path, mode string, gateway broker, now func() time.Time) (*Engine, error) {
	e := &Engine{path: path, broker: gateway, now: now, entriesAfter: now(), updates: make(chan struct{}, 1), symbolChanges: make(chan struct{}, 1), wake: make(chan struct{}, 1), status: Status{Mode: mode, State: State{Settings: Settings{
		Symbol: "ETH-USDT-SWAP", Strategy: StrategyMA7, RiskPercent: 1, BaseCapital: 1000, Leverage: 1, Direction: "both", LossStreakMultiplier: 1,
	}}}}
	payload, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(payload, &e.status.State); err != nil {
			return nil, err
		}
		var version struct {
			Settings struct {
				BaseCapital *float64 `json:"baseCapital"`
			} `json:"settings"`
		}
		if err = json.Unmarshal(payload, &version); err != nil {
			return nil, err
		}
		if version.Settings.BaseCapital == nil {
			// Existing positions keep their protection. New entries require reviewing the changed sizing basis.
			e.status.Settings.Enabled = false
			if err = e.save(); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err = validateSettings(e.status.Settings); err != nil {
		return nil, err
	}
	if gateway == nil {
		e.status.Error = "尚未配置 OKX API 凭据"
	}
	e.symbol.Store(e.status.Settings.Symbol)
	return e, nil
}

func validateSettings(s Settings) error {
	if !symbolPattern.MatchString(s.Symbol) {
		return fmt.Errorf("请输入线性 USDT 永续合约，例如 ETH-USDT-SWAP")
	}
	if s.Strategy != StrategyMA7 && s.Strategy != StrategyEMA7Smoothed && s.Strategy != StrategyEMA7SmoothedSlope {
		return fmt.Errorf("无效的交易策略")
	}
	if !positive(s.RiskPercent) || s.RiskPercent >= 100 || !positive(s.BaseCapital) {
		return fmt.Errorf("风险比例须大于 0 且小于 100，基础资金须大于 0")
	}
	if s.Leverage < 1 {
		return fmt.Errorf("交易所杠杆须为正整数")
	}
	if s.Direction != "both" && s.Direction != "long" && s.Direction != "short" {
		return fmt.Errorf("方向必须为 both、long 或 short")
	}
	if !positive(s.LossStreakMultiplier) || s.LossStreakMultiplier < 1 {
		return fmt.Errorf("连亏仓位乘数须大于或等于 1")
	}
	if cap := s.LossStreakMaxMultiplier; cap != nil && (!positive(*cap) || *cap < 1) {
		return fmt.Errorf("连亏仓位上限须大于或等于 1")
	}
	return nil
}

func (s State) consecutiveLosses() int {
	losses := 0
	for i := len(s.EquityHistory) - 1; i >= 0; i-- {
		record := s.EquityHistory[i]
		if record.Symbol != s.Settings.Symbol {
			continue
		}
		if record.RealizedPnL == nil || *record.RealizedPnL >= 0 {
			break
		}
		losses++
	}
	return losses
}

func (s Settings) riskMultiplier(losses int) float64 {
	multiplier := math.Pow(s.LossStreakMultiplier, float64(losses))
	if cap := s.LossStreakMaxMultiplier; cap != nil {
		return math.Min(multiplier, *cap)
	}
	return multiplier
}

func (s State) equityPeak() float64 {
	peak := s.Settings.BaseCapital
	if n := len(s.EquityHistory); n > 0 {
		peak = math.Max(peak, s.EquityHistory[n-1].Peak)
	}
	return peak
}

func (s State) nextTradeRisk(losses int) (peak, multiplier, budget float64) {
	peak = s.equityPeak()
	multiplier = s.Settings.riskMultiplier(losses)
	budget = peak * (s.Settings.RiskPercent / 100) * multiplier
	return
}

func (e *Engine) Settings(s Settings) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s.Strategy == "" {
		s.Strategy = e.status.Settings.Strategy
	}
	if err := validateSettings(s); err != nil {
		return err
	}
	if s.Enabled && e.broker == nil {
		return fmt.Errorf("未配置 OKX 凭据")
	}
	if s.Symbol != e.status.Settings.Symbol && (e.status.Intent != nil || e.status.Settings.Enabled || e.status.Contracts != 0) {
		return fmt.Errorf("暂停开仓并完成持仓和委托对账后才能切换合约")
	}
	strategyChanged := s.Strategy != e.status.Settings.Strategy
	if strategyChanged && (s.Enabled || e.status.Settings.Enabled || e.status.Intent != nil || e.status.Contracts != 0 ||
		(e.broker != nil && !e.status.PositionChecked)) {
		return fmt.Errorf("暂停开仓并确认空仓、完成策略委托对账后才能切换策略")
	}
	if s.LossStreakMaxMultiplier != nil {
		s.LossStreakMaxMultiplier = new(*s.LossStreakMaxMultiplier)
	}
	before := e.status.State
	e.status.Settings = s
	if err := e.save(); err != nil {
		e.status.State = before
		return err
	}
	if s.Enabled && !before.Settings.Enabled {
		e.entriesAfter = e.now()
	}
	symbolChanged := before.Settings.Symbol != s.Symbol
	if symbolChanged {
		e.symbol.Store(s.Symbol)
		notify(e.symbolChanges)
	}
	if symbolChanged || strategyChanged {
		e.confirmed = dailyInfo{}
		e.status.ConfirmedDay = 0
		e.status.Signal = ""
		e.status.HighMA, e.status.LowMA, e.status.SmoothedStop, e.status.SmoothedSlope, e.status.ATR = 0, 0, 0, 0, 0
		notify(e.wake)
	}
	notify(e.updates)
	return nil
}

func notify(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (e *Engine) Updates() <-chan struct{}       { return e.updates }
func (e *Engine) SymbolChanges() <-chan struct{} { return e.symbolChanges }

func (e *Engine) AcceptCandle(symbol string, candle models.Candle) {
	if candle.Confirm != 1 || symbol != e.SelectedSymbol() || !validCandle(candle) {
		return
	}
	e.feedMu.Lock()
	defer e.feedMu.Unlock()
	if symbol != e.SelectedSymbol() || (e.feedSymbol == symbol && candle.Ts <= e.feedClose.Ts) {
		return
	}
	e.feedSymbol, e.feedClose = symbol, candle
	notify(e.wake)
}

func (e *Engine) websocketClose(symbol string, expected int64) (models.Candle, bool) {
	e.feedMu.Lock()
	defer e.feedMu.Unlock()
	return e.feedClose, e.feedSymbol == symbol && e.feedClose.Ts == expected
}

func (e *Engine) SelectedSymbol() string {
	return e.symbol.Load().(string)
}

func (e *Engine) Status() Status {
	e.mu.Lock()
	defer e.mu.Unlock()
	result := e.status
	result.WaitingForEntryClose = result.Settings.Enabled && !e.closedAfterEntriesEnabled(result.ConfirmedDay)
	if result.Intent != nil {
		copy := *result.Intent
		result.Intent = &copy
	}
	if result.Position != nil {
		position := *result.Position
		if position.UnrealizedPnL != nil {
			position.UnrealizedPnL = new(*position.UnrealizedPnL)
		}
		result.Position = &position
	}
	if result.Settings.LossStreakMaxMultiplier != nil {
		result.Settings.LossStreakMaxMultiplier = new(*result.Settings.LossStreakMaxMultiplier)
	}
	result.EquityHistory = slices.Clone(result.EquityHistory)
	for i, record := range result.EquityHistory {
		if record.RealizedPnL != nil {
			result.EquityHistory[i].RealizedPnL = new(*record.RealizedPnL)
		}
	}
	result.ConsecutiveLosses = result.consecutiveLosses()
	peak, multiplier, budget := result.nextTradeRisk(result.ConsecutiveLosses)
	result.RiskEquityPeak = peak
	if positive(multiplier) {
		result.NextRiskMultiplier = multiplier
	}
	if positive(budget) {
		result.NextRiskBudget = budget
	}
	return result
}

func (e *Engine) save() error {
	payload, err := json.Marshal(e.status.State)
	if err != nil {
		return err
	}
	dir := filepath.Dir(e.path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(payload)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), e.path)
}

func (e *Engine) Run(ctx context.Context) {
	if e.broker == nil {
		return
	}
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		e.mu.Lock()
		deadline, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := e.step(deadline, e.now().UTC())
		cancel()
		e.status.CheckedAt = e.now().UTC()
		e.status.Error = ""
		if err != nil {
			e.status.Error = err.Error()
		}
		e.mu.Unlock()
		notify(e.updates)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-e.wake:
		}
	}
}

func (e *Engine) TestEntry(ctx context.Context, direction string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.status.Mode != "demo" || e.broker == nil {
		return fmt.Errorf("手动测试开仓仅支持已配置凭据的 OKX 模拟盘")
	}
	if direction != "long" && direction != "short" {
		return fmt.Errorf("无效的开仓方向")
	}
	if e.status.Settings.Enabled || e.status.Intent != nil {
		return fmt.Errorf("请先暂停自动开仓，并等待仓位与委托对账完成")
	}
	defer notify(e.updates)
	return e.stepEntry(ctx, e.now().UTC(), direction)
}

func (e *Engine) step(ctx context.Context, now time.Time) error {
	return e.stepEntry(ctx, now, "")
}

func (e *Engine) closedAfterEntriesEnabled(day int64) bool {
	return day > 0 && time.UnixMilli(day+dayMS).After(e.entriesAfter)
}

func (e *Engine) stepEntry(ctx context.Context, now time.Time, manual string) error {
	st := &e.status
	st.Protection, st.ProtectionPrice, st.ProtectionSize = "", 0, 0
	st.Position, st.PositionChecked = nil, false
	cfg := st.Settings
	if !e.accountChecked {
		id, err := e.broker.AccountIdentity(ctx)
		if err != nil {
			st.Connected = false
			return err
		}
		if st.AccountID != "" && st.AccountID != id {
			st.Connected = false
			return fmt.Errorf("API 凭据所属 OKX 账户与持久化账户不一致，请使用独立状态卷")
		}
		if st.AccountID == "" {
			st.AccountID = id
			if err := e.save(); err != nil {
				st.AccountID = ""
				return err
			}
		}
		e.accountChecked = true
	}
	positions, err := e.broker.Positions(ctx, cfg.Symbol)
	st.Connected = err == nil
	if err != nil {
		return err
	}
	position, err := netPosition(positions)
	if err != nil {
		return err
	}
	var size float64
	var positionSide string
	if position != nil {
		size, positionSide = position.Contracts, position.Side
	}
	st.Contracts, st.Position, st.PositionChecked = size, position, true
	if st.Intent != nil {
		// A candle closing while an intent is still active cannot also open a new trade.
		signalDay := now.Truncate(24*time.Hour).UnixMilli() - dayMS
		if signalDay > st.LastEntryDay {
			before := st.LastEntryDay
			st.LastEntryDay = signalDay
			if err := e.save(); err != nil {
				st.LastEntryDay = before
				return err
			}
		}
		return e.manage(ctx, now, size, positionSide)
	}
	if size > 0 {
		return fmt.Errorf("发现未归属本策略的持仓，暂停开仓")
	}
	info, err := e.daily(ctx, now)
	if err != nil {
		return err
	}
	direction := st.Signal
	if manual != "" {
		direction = manual
	} else if !cfg.Enabled || !e.closedAfterEntriesEnabled(info.day) || direction == "" ||
		(cfg.Direction != "both" && cfg.Direction != direction) || info.day <= st.LastEntryDay {
		return nil
	}
	stopPrice := info.longStop
	if direction == "short" {
		stopPrice = info.shortStop
	}
	_, _, budget := st.nextTradeRisk(st.consecutiveLosses())
	if !positive(budget) {
		return fmt.Errorf("风险预算超出有效范围")
	}
	if err = e.broker.CheckNoOrders(ctx, cfg.Symbol); err != nil {
		return err
	}
	algos, err := e.broker.Algos(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	if len(algos) > 0 {
		return fmt.Errorf("合约存在待触发策略委托，暂停开仓")
	}
	spec, err := e.broker.Instrument(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	if err = e.broker.SetLeverage(ctx, cfg.Symbol, cfg.Leverage); err != nil {
		return err
	}
	reference, err := e.broker.Reference(ctx, cfg.Symbol, direction)
	if err != nil {
		return err
	}
	side, exitSide := orderSides(direction)
	stop := roundStop(stopPrice, spec.Tick, direction)
	if !positive(reference) || !positive(stop) || (exitSide == "sell" && reference <= stop) || (exitSide == "buy" && reference >= stop) {
		return fmt.Errorf("参考成交价已穿过策略止损，跳过开仓")
	}
	qty, err := entrySize(spec, reference, stop, info.atr, budget)
	if err != nil {
		return err
	}
	id := fmt.Sprintf("cs%d", info.day)
	if manual != "" {
		id = "csm" + rand.Text()[:20]
	}
	intent := &positionIntent{EntryID: id + "E", AttachedID: id + "A", BackupID: id + "B", Side: direction, InitialStop: stop, Stop: stop, EntrySize: qty}
	before := st.State
	st.Intent, st.LastEntryDay = intent, max(st.LastEntryDay, info.day)
	if err = e.save(); err != nil {
		st.State = before
		return err
	}
	err = e.broker.Entry(ctx, cfg.Symbol, side, qty, intent.EntryID, intent.AttachedID, number(stop))
	if err != nil {
		// A transport or ambiguous exchange error may already have created the order.
		var denial rejected
		if errors.As(err, &denial) && definiteEntryRejection(denial.code) {
			st.Intent = nil
			if saveErr := e.save(); saveErr != nil {
				st.Intent = intent
				return saveErr
			}
			return fmt.Errorf("开仓被交易所拒绝: %w", err)
		}
		return fmt.Errorf("已记录开仓意图，需按订单 ID 核对: %w", err)
	}
	return nil
}

func (e *Engine) manage(ctx context.Context, now time.Time, size float64, side string) error {
	st := &e.status
	cfg, p := st.Settings, st.Intent
	order, orderErr := e.broker.Order(ctx, cfg.Symbol, p.EntryID)
	algos, err := e.broker.Algos(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	var owned []algoOrder
	for _, a := range algos {
		if a.ClientID == p.AttachedID || a.ClientID == p.BackupID {
			owned = append(owned, a)
		}
	}
	if size == 0 {
		if orderErr != nil {
			return fmt.Errorf("开仓结果待核对: %w", orderErr)
		}
		if order == nil || (order.State != "filled" && order.State != "canceled") {
			return fmt.Errorf("等待开仓单达到终态")
		}
		// The first position snapshot can predate an order fill.
		fresh, err := e.broker.Positions(ctx, cfg.Symbol)
		if err != nil {
			return err
		}
		remaining, err := netPosition(fresh)
		if err != nil || remaining != nil {
			return err
		}
		if err := e.broker.CheckNoOrders(ctx, cfg.Symbol); err != nil {
			return err
		}
		for _, a := range owned {
			if err = e.broker.CancelAlgo(ctx, cfg.Symbol, a.ID); err != nil {
				return err
			}
		}
		if len(owned) > 0 {
			return nil
		}
		filled, err := strconv.ParseFloat(order.FilledSize, 64)
		if err != nil || (!positive(filled) && (filled != 0 || order.State == "filled")) {
			return fmt.Errorf("OKX 返回无效的开仓单累计成交量")
		}
		before := st.State
		if filled > 0 {
			equity, err := e.broker.USDTEquity(ctx)
			if err != nil {
				return fmt.Errorf("读取平仓后权益失败，下一轮重试: %w", err)
			}
			if math.IsNaN(equity) || math.IsInf(equity, 0) {
				return fmt.Errorf("OKX 返回无效的 USDT 权益")
			}
			peak := math.Max(equity, st.equityPeak())
			drawdown := 0.0
			if peak > 0 {
				drawdown = (peak - equity) / peak
			}
			if math.IsInf(drawdown, 0) {
				return fmt.Errorf("无法计算权益回撤")
			}
			pnl, err := e.broker.ClosedPositionPnL(ctx, cfg.Symbol, p.Side, order, filled)
			if err != nil && cfg.LossStreakMultiplier > 1 {
				return fmt.Errorf("确认平仓已实现盈亏失败，下一轮重试: %w", err)
			}
			var realizedPnL *float64
			if err == nil {
				realizedPnL = &pnl
			}
			st.EquityHistory = append(st.EquityHistory, EquityRecord{
				EntryID: p.EntryID, Symbol: cfg.Symbol, Side: p.Side, RecordedAt: now.UTC(),
				Equity: equity, Peak: peak, Drawdown: drawdown, RealizedPnL: realizedPnL,
			})
		}
		st.Intent = nil
		if err = e.save(); err != nil {
			st.State = before
			return err
		}
		return nil
	}
	if side != p.Side {
		return fmt.Errorf("交易所持仓方向与策略不符，等待人工核对")
	}
	_, exitSide := orderSides(side)
	var active *algoOrder
	for i := range owned {
		a := &owned[i]
		if a.Side == exitSide && a.ID != "" && positive(decimal(a.Stop)) && math.Abs(decimal(a.Size)-size) < 1e-8 {
			if active == nil || a.ClientID == p.BackupID {
				active = a
			}
		}
	}
	if p.FlattenID != "" {
		flatOrder, err := e.broker.Order(ctx, cfg.Symbol, p.FlattenID)
		if err != nil {
			return fmt.Errorf("紧急平仓订单待核对: %w", err)
		}
		if flatOrder == nil || (flatOrder.State != "filled" && flatOrder.State != "canceled") {
			return fmt.Errorf("等待紧急平仓订单成交")
		}
		old := p.FlattenID
		p.FlattenID = ""
		if err = e.save(); err != nil {
			p.FlattenID = old
			return err
		}
	}
	if active == nil {
		if p.BackupAttempt == 0 {
			p.BackupAttempt = now.UnixMilli()
			if err = e.save(); err != nil {
				p.BackupAttempt = 0
				return err
			}
			err = e.broker.Protect(ctx, cfg.Symbol, exitSide, number(size), p.BackupID, number(p.Stop))
			if err != nil {
				return fmt.Errorf("保护单尚未确认: %w", err)
			}
			return nil
		}
		if now.UnixMilli()-p.BackupAttempt < 5000 {
			return fmt.Errorf("等待确认保护单")
		}
		// Pause new risk and close only the remaining strategy position.
		if orderErr == nil && order != nil && (order.State == "live" || order.State == "partially_filled") {
			// Cancel unfilled entry quantity so it cannot restore risk after the reduce-only close.
			_ = e.broker.CancelEntry(ctx, cfg.Symbol, p.EntryID)
		}
		return e.marketExit(ctx, cfg.Symbol, p, exitSide, size, true)
	}
	st.Protection, st.ProtectionPrice, st.ProtectionSize = active.ID, decimal(active.Stop), decimal(active.Size)
	for _, a := range owned {
		if a.ID != active.ID {
			if err = e.broker.CancelAlgo(ctx, cfg.Symbol, a.ID); err != nil {
				return err
			}
		}
	}
	info, err := e.daily(ctx, now)
	if err != nil {
		return err
	}
	current := decimal(active.Stop)
	previous := machannel.Trail(side, current, p.Stop, p.Stop)
	desired := machannel.Trail(side, previous, info.longStop, info.shortStop)
	if desired == current {
		if p.Stop != current {
			old := p.Stop
			p.Stop = current
			if err := e.save(); err != nil {
				p.Stop = old
				return err
			}
		}
		return nil
	}
	spec, err := e.broker.Instrument(ctx, cfg.Symbol)
	if err != nil {
		return err
	}
	desired = roundStop(desired, spec.Tick, side)
	if !positive(desired) {
		return fmt.Errorf("止损价格无效")
	}
	if desired == current {
		return nil
	}
	ref, err := e.broker.Reference(ctx, cfg.Symbol, map[string]string{"long": "short", "short": "long"}[side])
	if err != nil {
		return err
	}
	if !positive(ref) {
		return fmt.Errorf("OKX 平仓参考价无效")
	}
	if (side == "long" && ref <= desired) || (side == "short" && ref >= desired) {
		return e.marketExit(ctx, cfg.Symbol, p, exitSide, size, false)
	}
	// Leave the active stop in place if amendment is rejected.
	if err = e.broker.Amend(ctx, cfg.Symbol, active.ID, number(desired)); err != nil {
		return err
	}
	old := p.Stop
	p.Stop = desired
	if err = e.save(); err != nil {
		p.Stop = old
		return err
	}
	return nil
}

func (e *Engine) marketExit(ctx context.Context, symbol string, p *positionIntent, exitSide string, size float64, emergency bool) error {
	before := *p
	enabled := e.status.Settings.Enabled
	if emergency {
		e.status.Settings.Enabled = false
	}
	p.FlattenAttempts++
	p.FlattenID = fmt.Sprintf("%sF%d", p.EntryID, p.FlattenAttempts)
	if err := e.save(); err != nil {
		*p = before
		e.status.Settings.Enabled = enabled
		return err
	}
	if err := e.broker.Flatten(ctx, symbol, exitSide, number(size), p.FlattenID); err != nil {
		return fmt.Errorf("紧急减仓结果待核对: %w", err)
	}
	if emergency {
		return fmt.Errorf("已发出紧急减仓，暂停新开仓")
	}
	return nil
}

type dailyInfo struct {
	day                 int64
	high, low, atr      float64
	longStop, shortStop float64
}

func (e *Engine) daily(ctx context.Context, now time.Time) (dailyInfo, error) {
	expected := now.Truncate(24*time.Hour).UnixMilli() - dayMS
	if e.confirmed.day == expected {
		return e.confirmed, nil
	}
	rows, err := e.broker.Candles(ctx, e.status.Settings.Symbol)
	if err != nil {
		return dailyInfo{}, err
	}
	if candle, ok := e.websocketClose(e.status.Settings.Symbol, expected); ok {
		confirmed := false
		for _, row := range rows {
			if row.Ts == expected && row.Confirm == 1 {
				confirmed = true
				break
			}
		}
		if !confirmed {
			rows = append(rows, candle)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Ts < rows[j].Ts })
	var candles []domain.Candle
	for _, r := range rows {
		if r.Confirm != 1 {
			continue
		}
		if !validCandle(r) || r.Ts+dayMS > now.UnixMilli() {
			return dailyInfo{}, fmt.Errorf("OKX UTC 日线数据无效")
		}
		if len(candles) > 0 && r.Ts-candles[len(candles)-1].OpenTime != dayMS {
			return dailyInfo{}, fmt.Errorf("OKX UTC 日线有缺口或重复")
		}
		candles = append(candles, domain.Candle{OpenTime: r.Ts, Open: r.Open, Close: r.Close, High: r.High, Low: r.Low})
	}
	if len(candles) < machannel.Period {
		return dailyInfo{}, fmt.Errorf("确认日线不足")
	}
	last := candles[len(candles)-1]
	if last.OpenTime != expected {
		return dailyInfo{}, fmt.Errorf("等待最新 UTC 日线确认")
	}
	info := dailyInfo{day: last.OpenTime}
	strategy := e.status.Settings.Strategy
	useSmoothedStop := strategy == StrategyEMA7Smoothed || strategy == StrategyEMA7SmoothedSlope
	requireSlope := strategy == StrategyEMA7SmoothedSlope
	var sma machannel.Window
	ema := machannel.NewEMAWindow(machannel.Period)
	var smoothed machannel.SmoothedStopWindow
	var stopLine float64
	var stopReady bool
	for i, c := range candles {
		if useSmoothedStop {
			info.high, info.low, _ = ema.Add(c)
			stopLine, stopReady = smoothed.Add(c)
		} else {
			info.high, info.low = sma.Add(candles, i)
		}
		prev := c.Close
		if i > 0 {
			prev = candles[i-1].Close
		}
		info.atr = machannel.ATRStep(info.atr, c, prev, machannel.Period, i == 0)
	}
	info.longStop, info.shortStop = info.high, info.low
	var stopSlope float64
	if useSmoothedStop {
		if !stopReady || !positive(stopLine) {
			return dailyInfo{}, fmt.Errorf("EMA7 平滑止损需要至少 18 根有效的确认日线")
		}
		var hasSlope bool
		stopSlope, hasSlope = smoothed.Slope()
		if requireSlope && !hasSlope {
			return dailyInfo{}, fmt.Errorf("EMA7 平滑斜率同向需要至少 19 根有效的确认日线")
		}
		info.longStop, info.shortStop = stopLine, stopLine
	}
	signal, _ := machannel.Signal(last.Close, info.high, info.low)
	// 平滑斜率同向模式仅放行与平滑止损线一阶斜率严格同向的开仓信号
	if requireSlope && ((signal == "long" && stopSlope <= 0) || (signal == "short" && stopSlope >= 0)) {
		signal = ""
	}
	e.status.Signal, e.status.ConfirmedDay = signal, info.day
	e.status.HighMA, e.status.LowMA, e.status.SmoothedStop, e.status.SmoothedSlope, e.status.ATR = info.high, info.low, stopLine, stopSlope, info.atr
	e.confirmed = info
	return info, nil
}

func netPosition(positions []models.Position) (*PositionSnapshot, error) {
	var snapshot *PositionSnapshot
	for _, p := range positions {
		raw, err := strconv.ParseFloat(p.Pos, 64)
		if err != nil || math.IsNaN(raw) || math.IsInf(raw, 0) {
			return nil, fmt.Errorf("无法解析 OKX 持仓")
		}
		if raw == 0 {
			continue
		}
		if p.PosSide != "net" || snapshot != nil {
			return nil, fmt.Errorf("合约存在非单向或多条持仓")
		}
		snapshot = &PositionSnapshot{Contracts: math.Abs(raw), Side: "long"}
		if raw < 0 {
			snapshot.Side = "short"
		}
		if average := decimal(p.AvgPx); positive(average) {
			snapshot.AveragePrice = average
		}
		if upl, err := strconv.ParseFloat(p.UPL, 64); err == nil && !math.IsNaN(upl) && !math.IsInf(upl, 0) {
			snapshot.UnrealizedPnL = &upl
		}
	}
	return snapshot, nil
}

func entrySize(spec instrument, entry, stop, atr, budget float64) (string, error) {
	val, lot, minimum := decimal(spec.CTVal), decimal(spec.Lot), decimal(spec.Min)
	mult := 1.0
	if spec.CTMult != "" {
		mult = decimal(spec.CTMult)
	}
	unit := val * mult
	distance := machannel.RiskDistance(entry, stop, atr)
	if !positive(unit) || !positive(lot) || !positive(minimum) || !positive(distance) {
		return "", fmt.Errorf("合约面值、张数步长或定仓距离无效")
	}
	raw := budget / (distance * unit)
	steps := math.Floor(raw / lot)
	qty := steps * lot
	if !positive(qty) || qty < minimum {
		return "", fmt.Errorf("风险预算不足最小下单张数")
	}
	return numberToStep(qty, spec.Lot), nil
}

func roundStop(price float64, step, side string) float64 {
	tick := decimal(step)
	if !positive(price) || !positive(tick) {
		return 0
	}
	units := price / tick
	if side == "long" {
		return decimal(numberToStep(math.Ceil(units-1e-9)*tick, step))
	}
	return decimal(numberToStep(math.Floor(units+1e-9)*tick, step))
}
func orderSides(side string) (string, string) {
	if side == "long" {
		return "buy", "sell"
	}
	return "sell", "buy"
}
func decimal(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
func number(v float64) string  { return strconv.FormatFloat(v, 'f', -1, 64) }
func numberToStep(v float64, step string) string {
	precision := 0
	for i, c := range step {
		if c == '.' {
			precision = len(step) - i - 1
			break
		}
	}
	return strconv.FormatFloat(v, 'f', precision, 64)
}
func positive(x float64) bool { return x > 0 && !math.IsInf(x, 0) && !math.IsNaN(x) }

// These OKX validation and balance errors reject the original request without an order.
func definiteEntryRejection(code string) bool {
	switch code {
	case "51000", "51001", "51006", "51008", "51010", "51020", "51121":
		return true
	}
	return false
}
