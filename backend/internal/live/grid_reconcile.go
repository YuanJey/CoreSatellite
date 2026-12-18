package live

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"coresatellite/backend/internal/machannel"
)

func (e *GridEngine) reconcile(ctx context.Context, now time.Time) error {
	e.ready = false
	if e.state.Halted != "" {
		return errors.New(e.state.Halted)
	}
	symbol := e.cfg.Symbol
	if e.spec.Tick == "" {
		account, err := e.broker.gridAccountIdentity(ctx)
		if err != nil {
			return err
		}
		if e.state.Account != "" && account != e.state.Account {
			return e.halt("OKX 账户与状态文件不匹配")
		}
		spec, err := e.broker.Instrument(ctx, symbol)
		if err != nil {
			return err
		}
		if !(positive(gridContractUnit(spec)) && positive(decimal(spec.Tick)) && positive(decimal(spec.Lot)) && positive(decimal(spec.Min))) {
			return errors.New("OKX 合约参数无效")
		}
		e.state.Account = account
		if err = e.save(); err != nil {
			return err
		}
		e.spec = spec
	}
	rows, err := e.broker.Positions(ctx, symbol)
	if err != nil {
		return err
	}
	position, err := netPosition(rows)
	if err != nil {
		return e.halt(err.Error())
	}
	day := now.UnixMilli() - now.UnixMilli()%machannel.GridDay
	if e.state.Pending != nil {
		if err = e.resolve(ctx, position, now); err != nil {
			return err
		}
		if e.state.Pending != nil {
			return nil
		}
	}
	if position != nil && e.state.Position == nil {
		return e.halt("存在未归属高频策略的净持仓")
	}
	if position != nil && (position.Side != gridSide(e.state.Position.Side) || !positive(position.AveragePrice)) {
		return e.halt("交易所持仓方向或均价与高频状态不符")
	}
	inventory, err := e.broker.gridInventory(ctx, symbol)
	if err != nil {
		return err
	}
	var active gridAlgo
	for _, order := range inventory {
		if !gridOwned(e.state.Owner, order.ClientID) || order.ID == "" {
			return e.halt("发现未归属高频策略的条件委托")
		}
		if order.ClientID == e.state.Protection {
			active = order
		}
	}
	if position == nil {
		flat, err := e.reconcileFlat(ctx, now, day, inventory)
		if err != nil || !flat {
			return err
		}
		if err = e.refreshSignal(ctx, day); err != nil {
			return err
		}
		if e.enabled.Load() && e.state.Equity > 0 {
			e.ready = true
		}
		return nil
	}
	e.flatSince = time.Time{}
	p := e.state.Position
	if math.Abs(position.Contracts-p.Size) > 1e-8 || math.Abs(position.AveragePrice-p.Average) > p.Average*1e-7 {
		if position.Contracts < p.Size && e.state.Protection != "" && active.ID == "" {
			reason, why := e.broker.gridExitReason(ctx, e.state.Protection)
			if why == nil {
				return e.submit(ctx, gridIntent{Kind: "close", Reason: reason, Side: p.Side, Size: position.Contracts, Stop: p.Stop})
			}
		}
		return e.halt("持仓张数或均价发生外部变化，等待人工核对")
	}
	if count, err := e.broker.gridCheckOrders(ctx, symbol, e.state.Owner); err != nil {
		return err
	} else if count > 0 {
		return nil
	}
	signalErr := e.refreshSignal(ctx, day)
	if err = e.syncGridProtection(ctx, now, active, inventory); err != nil {
		return err
	}
	if signalErr != nil {
		e.ready = false
		return signalErr
	}
	return nil
}

func (e *GridEngine) reconcileFlat(ctx context.Context, now time.Time, day int64, inventory []gridAlgo) (bool, error) {
	if count, err := e.broker.gridCheckOrders(ctx, e.cfg.Symbol, e.state.Owner); err != nil {
		return false, err
	} else if count > 0 {
		return false, nil
	}
	if e.state.Position != nil {
		reason := e.state.CloseReason
		if reason == "" && e.state.Protection != "" {
			var err error
			reason, err = e.broker.gridExitReason(ctx, e.state.Protection)
			if err != nil {
				if e.flatSince.IsZero() {
					e.flatSince = now
				}
				if now.Sub(e.flatSince) < 10*time.Second {
					return false, err
				}
			}
		}
		if reason != "reverse" && (reason != "target" || e.state.Position.BreakEven) {
			e.state.StoppedDay = day
		}
		e.state.Position = nil
		e.flatSince = time.Time{}
		e.state.CloseReason = ""
	}
	for _, order := range inventory {
		if err := e.broker.CancelAlgo(ctx, e.cfg.Symbol, order.ID); err != nil {
			return false, err
		}
	}
	if len(inventory) > 0 {
		// Verify the cancellations on the next reconciliation before opening.
		return false, e.save()
	}
	e.state.Protection = ""
	e.state.ProtectionSentAt = 0
	equity, err := e.broker.USDTEquity(ctx)
	if err != nil {
		return false, err
	}
	if !gridFinite(equity) {
		return false, errors.New("OKX 权益无效")
	}
	if equity != e.state.Equity || equity > e.state.Peak {
		e.state.Equity, e.state.Peak = equity, math.Max(e.state.Peak, equity)
	}
	if e.enabled.Load() && e.leverage == 0 {
		lever, err := e.broker.gridMaxLeverage(ctx, e.cfg.Symbol, e.spec)
		if err != nil {
			return false, err
		}
		if err = e.broker.SetLeverage(ctx, e.cfg.Symbol, lever); err != nil {
			return false, fmt.Errorf("设置 OKX 最大杠杆失败: %w", err)
		}
		e.leverage = lever
	}
	return true, e.save()
}

func (e *GridEngine) resolve(ctx context.Context, snapshot *PositionSnapshot, now time.Time) error {
	intent := e.state.Pending
	order, err := e.broker.Order(ctx, e.cfg.Symbol, intent.ID)
	if err != nil {
		if intent.Kind == "close" && snapshot == nil {
			if count, checkErr := e.broker.gridCheckOrders(ctx, e.cfg.Symbol, e.state.Owner); checkErr == nil && count == 0 {
				// An unknown reduce-only command cannot establish a position.
				e.state.Pending = nil
				return e.save()
			}
		}
		return fmt.Errorf("等待委托 %s 对账: %w", intent.ID, err)
	}
	switch order.State {
	case "live", "partially_filled":
		if now.UnixMilli()-intent.SentAt > 3000 {
			if err = e.broker.CancelEntry(ctx, e.cfg.Symbol, intent.ID); err != nil {
				return err
			}
		}
		return nil
	case "filled", "canceled":
	default:
		return fmt.Errorf("未知委托状态 %q", order.State)
	}
	filled := decimal(order.FilledSize)
	if !gridFinite(filled) || filled < 0 || filled > intent.Size+1e-8 || (order.State == "filled" && filled <= 0) {
		return e.halt("OKX 返回无效的累计成交张数")
	}
	p := e.state.Position
	switch {
	case intent.Kind == "close":
		if snapshot == nil {
			if filled > 0 {
				e.state.CloseReason = intent.Reason
			}
		} else {
			if p == nil || snapshot.Side != gridSide(p.Side) || snapshot.Contracts > p.Size+1e-8 {
				return e.halt("减仓成交后出现未归属持仓")
			}
			if filled > 0 && snapshot.Contracts > p.Size-filled+1e-8 {
				return errors.New("等待持仓同步减仓成交")
			}
			p.Size = snapshot.Contracts
			if positive(snapshot.AveragePrice) {
				p.Average = snapshot.AveragePrice
			}
		}
	case filled > 0 && snapshot == nil:
		// The attached stop may already have flattened a completed entry.
		if now.UnixMilli()-intent.SentAt < 5000 {
			return errors.New("等待持仓同步开仓成交")
		}
		if count, err := e.broker.gridCheckOrders(ctx, e.cfg.Symbol, e.state.Owner); err != nil || count != 0 {
			return errors.New("等待成交后的订单对账")
		}
		e.state.StoppedDay = now.UnixMilli() - now.UnixMilli()%machannel.GridDay
	case filled > 0:
		expected := filled
		if p != nil {
			expected += p.Size
		}
		if snapshot.Side != gridSide(intent.Side) || !positive(snapshot.AveragePrice) || math.Abs(snapshot.Contracts-expected) > 1e-8 {
			return errors.New("等待交易所持仓与累计成交一致")
		}
		if p == nil {
			step := machannel.GridStep(intent.Step, intent.ATRDistance, snapshot.AveragePrice)
			p = &gridPositionState{Side: intent.Side, Base: filled, Stop: intent.Stop, Step: step}
			e.state.Position = p
		} else {
			p.Layer++
		}
		p.Size, p.Average = snapshot.Contracts, snapshot.AveragePrice
		p.LastFill = int64(decimal(order.FillTime))
		if p.LastFill <= 0 {
			p.LastFill = now.UnixMilli()
		}
	}
	e.state.Pending = nil
	return e.save()
}

func (e *GridEngine) syncGridProtection(ctx context.Context, now time.Time, active gridAlgo, inventory []gridAlgo) error {
	p := e.state.Position
	side := float64(p.Side)
	_, exit := orderSides(gridSide(p.Side))
	stop := p.Stop
	if p.Side > 0 && positive(e.signal.Low) {
		stop = math.Max(stop, roundStop(e.signal.Low, e.spec.Tick, "long"))
	}
	if p.Side < 0 && positive(e.signal.High) {
		stop = math.Min(stop, roundStop(e.signal.High, e.spec.Tick, "short"))
	}
	// A take-profit is rounded away from the entry, preserving its minimum distance.
	target := e.profitTarget(p)
	if !positive(stop) || !positive(target) || side*(target-p.Average) < 0 ||
		(!p.BreakEven && target == p.Average) {
		return e.halt("止盈止损价无效")
	}
	if active.ID != "" && active.Side != exit {
		return e.halt("交易所保护单方向不符")
	}
	if active.ID != "" && decimal(active.Stop) > 0 {
		stop = machannel.Trail(gridSide(p.Side), stop, decimal(active.Stop), decimal(active.Stop))
	}
	if active.ID == "" || decimal(active.Stop) != stop || decimal(active.Target) != target {
		price, ts, err := e.broker.LastPrice(ctx, e.cfg.Symbol)
		if err != nil {
			return err
		}
		if !positive(price) || now.Sub(time.UnixMilli(ts)) > 5*time.Second || ts > now.Add(5*time.Second).UnixMilli() {
			return errors.New("等待有效行情确认保护单")
		}
		if side*(price-stop) <= 0 {
			return e.submit(ctx, gridIntent{Kind: "close", Reason: "stop", Side: p.Side, Size: p.Size, Stop: stop})
		}
		if side*(price-target) >= 0 {
			reason := "target"
			if p.BreakEven {
				reason = "break_even"
			}
			return e.submit(ctx, gridIntent{Kind: "close", Reason: reason, Side: p.Side, Size: p.Size, Stop: stop})
		}
		if active.ID == "" {
			if e.state.Protection != "" {
				if now.UnixMilli()-e.state.ProtectionSentAt < 5000 {
					return nil
				}
				reason, err := e.broker.gridExitReason(ctx, e.state.Protection)
				if err != nil {
					reason = "protection"
				}
				return e.submit(ctx, gridIntent{Kind: "close", Reason: reason, Side: p.Side, Size: p.Size, Stop: stop})
			}
			e.state.Protection = e.state.Owner + newGridSuffix()
			e.state.ProtectionSentAt = now.UnixMilli()
			if err = e.save(); err != nil {
				return err
			}
			return e.broker.gridProtection(ctx, e.cfg.Symbol, exit, e.state.Protection, number(stop), number(target))
		}
		return e.broker.gridAmend(ctx, e.cfg.Symbol, active.ID, number(stop), number(target))
	}
	for _, order := range inventory {
		// Cancel the attached stop only after verifying the whole-position OCO.
		if order.ID != active.ID {
			if err := e.broker.CancelAlgo(ctx, e.cfg.Symbol, order.ID); err != nil {
				return err
			}
		}
	}
	if p.Stop != stop {
		p.Stop = stop
		if err := e.save(); err != nil {
			return err
		}
	}
	e.ready = true
	return nil
}
