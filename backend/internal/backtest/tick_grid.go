package backtest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

const TickGridTrendMode = "ma14_tick_grid"

const gridDay = int64(24 * time.Hour / time.Millisecond)

type TickGridParameters struct {
	AutoGrid             bool                  `json:"autoGrid,omitempty"`
	EMAMode              machannel.GridEMAMode `json:"emaMode,omitempty"`
	ReserveAdds          int                   `json:"reserveAdds,omitempty"`
	EntryChaseMultiple   float64               `json:"entryChaseMultiple"`
	TakeProfitFraction   float64               `json:"takeProfitFraction"`
	GridStepFraction     float64               `json:"gridStepFraction"`
	ATRMultiplier        float64               `json:"atrMultiplier,omitempty"`
	BaseNotionalFraction float64               `json:"baseNotionalFraction"`
	AddMultiplier        float64               `json:"addMultiplier"`
	CooldownSeconds      int                   `json:"cooldownSeconds"`
	SlippageBps          float64               `json:"slippageBps"`
}

type GridFill struct {
	TickID   int64   `json:"tickId"`
	Time     int64   `json:"time"`
	Price    float64 `json:"price"`
	Quantity float64 `json:"quantity"`
}

type gridPosition struct {
	breakEven                       bool
	side                            int
	stop, target, qty, cost, budget float64
	step                            float64
	nextQty                         float64
	fills                           []GridFill
	initialStop                     float64
}

func (p *gridPosition) fill(tick domain.Tick, price, qty float64) {
	p.fills = append(p.fills, GridFill{TickID: tick.ID, Time: tick.Timestamp, Price: price, Quantity: qty})
	p.qty += qty
	p.cost += price * qty
}

func (p *gridPosition) updateTarget(takeProfit, fee, slip float64) {
	p.target = machannel.GridTarget(p.side, p.cost/p.qty, takeProfit, fee, p.breakEven)
	if p.breakEven {
		p.target /= 1 - float64(p.side)*slip
	}
}

func gridPnL(side int, cost, qty, exit, fee float64) float64 {
	value := qty * exit
	return float64(side)*(value-cost) - fee*(value+cost)
}

func runTickGrid(ctx context.Context, candles []domain.Candle, request MonthlyRequest, loadTicks TickLoader) (MonthlyResult, error) {
	if request.Interval != "1d" || loadTicks == nil {
		return MonthlyResult{}, errors.New("逐笔网格需要 UTC 日线和逐笔成交数据")
	}
	if request.TickGrid == nil {
		return MonthlyResult{}, errors.New("缺少逐笔网格参数")
	}
	cfg := *request.TickGrid
	if cfg.BaseNotionalFraction == 0 {
		cfg.BaseNotionalFraction = .05
	}
	if !finite(cfg.BaseNotionalFraction) || cfg.BaseNotionalFraction <= 0 || cfg.BaseNotionalFraction > 1 {
		return MonthlyResult{}, errors.New("初始仓位比例必须大于 0 且不超过 100%")
	}
	fraction := func(v float64) bool { return finite(v) && v > 0 && v < 1 }
	if !cfg.EMAMode.Valid() ||
		!fraction(cfg.TakeProfitFraction) || !fraction(cfg.GridStepFraction) ||
		!finite(cfg.ATRMultiplier) || cfg.ATRMultiplier < 0 ||
		!finite(cfg.EntryChaseMultiple) || cfg.EntryChaseMultiple < 0 || !finite(cfg.AddMultiplier) || cfg.AddMultiplier < 1 ||
		cfg.CooldownSeconds < 0 || int64(cfg.CooldownSeconds) > math.MaxInt64/1000 ||
		!finite(cfg.SlippageBps) || cfg.SlippageBps < 0 || cfg.SlippageBps >= 10000 ||
		!finite(request.FeeBps) || request.FeeBps < 0 || request.FeeBps >= 10000 ||
		!finite(request.InitialCapital) || request.InitialCapital <= 0 {
		return MonthlyResult{}, errors.New("逐笔网格参数超出有效范围")
	}
	if request.ReportStart < candles[0].OpenTime || request.ReportEnd > candles[len(candles)-1].CloseTime {
		return MonthlyResult{}, errors.New("回测区间超出所选日线数据")
	}
	signals, err := machannel.ConfirmedGridSignals(candles)
	if err != nil {
		return MonthlyResult{}, err
	}
	result := MonthlyResult{
		Symbol: request.Symbol, Interval: request.Interval, ReportStart: request.ReportStart, ReportEnd: request.ReportEnd,
		TrendMode: TickGridTrendMode, EntryMode: "tick_grid", ExitMode: "tick_grid",
		FeeBps: request.FeeBps, UsePeakEquitySizing: true, InitialCapital: request.InitialCapital,
		Trades: make([]MonthlyTrade, 0),
	}
	equity, peak := result.InitialCapital, result.InitialCapital
	fee, slip := request.FeeBps/10000, cfg.SlippageBps/10000
	cooldown := int64(cfg.CooldownSeconds) * 1000
	useBreakEven := cfg.EMAMode == machannel.GridEMABreakEven
	var position *gridPosition
	var lastTick domain.Tick
	var addCount int
	var maxDrawdown, maxDrawdownPct float64

	finish := func(tick domain.Tick, price float64, reason string) error {
		p := position
		pnl := gridPnL(p.side, p.cost, p.qty, price, fee)
		equity += pnl
		if !finite(equity) || !finite(pnl/p.budget) {
			return errors.New("逐笔网格资金超出数值范围")
		}
		peak = math.Max(peak, equity)
		maxDrawdown = max(maxDrawdown, peak-equity)
		maxDrawdownPct = max(maxDrawdownPct, (peak-equity)/peak)
		direction := "long"
		if p.side < 0 {
			direction = "short"
		}
		first := p.fills[0]
		result.Trades = append(result.Trades, MonthlyTrade{
			CandleOpenTime: first.Time, Direction: direction, EntryTime: first.Time, EntryPrice: first.Price,
			StopPrice: p.initialStop, TargetPrice: p.target, ExitTime: tick.Timestamp, ExitPrice: price,
			ExitReason: reason, PnLR: pnl / p.budget, PnL: pnl, RiskBudget: p.budget,
			EquityAfter: equity, PeakAfter: peak, FillCount: len(p.fills), GridFills: p.fills, GridStep: p.step,
		})
		position = nil
		return nil
	}

	firstDay := request.ReportStart - request.ReportStart%gridDay
sessionLoop:
	for day := firstDay; day <= request.ReportEnd; day += gridDay {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		signal := signals[day]
		if position == nil && signal.Side == 0 {
			continue
		}
		if position != nil {
			if position.side == 1 {
				position.stop = math.Max(position.stop, signal.Low)
			} else if signal.High > 0 {
				position.stop = math.Min(position.stop, signal.High)
			}
		}
		start, end := max(day, request.ReportStart), min(day+gridDay-1, request.ReportEnd)
		ticks, err := loadTicks(ctx, request.Symbol, start, end)
		if err != nil {
			return MonthlyResult{}, err
		}
		if len(ticks) == 0 {
			return MonthlyResult{}, fmt.Errorf("缺少 %s 逐笔成交", time.UnixMilli(day).UTC().Format(time.DateOnly))
		}
		waitUntilNextDay := false
		chaseBlocked := false
		for index, tick := range ticks {
			if index&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return MonthlyResult{}, err
				}
			}
			if !finite(tick.Price) || tick.Price <= 0 || tick.Timestamp < start || tick.Timestamp > end ||
				(index > 0 && (tick.Timestamp < lastTick.Timestamp || (tick.Timestamp == lastTick.Timestamp && tick.ID <= lastTick.ID))) {
				return MonthlyResult{}, errors.New("逐笔成交含有无效价格、时间或顺序")
			}
			lastTick = tick
			lastInReport := day+gridDay > request.ReportEnd && index == len(ticks)-1
			if position == nil {
				if equity <= 0 {
					break sessionLoop
				}
				if lastInReport || waitUntilNextDay || signal.Side == 0 {
					continue
				}
				side := float64(signal.Side)
				price := tick.Price * (1 + side*slip)
				stop := signal.Low
				if signal.Side < 0 {
					stop = signal.High
				}
				if side*(tick.Price-stop) <= 0 || side*(price-stop) <= 0 {
					continue
				}
				if !machannel.GridEntryAllowed(signal, signal.Side, price, cfg.EntryChaseMultiple) {
					if !chaseBlocked {
						result.Metrics.RejectedEntryLocation++
					}
					chaseBlocked = true
					continue
				}
				chaseBlocked = false
				distance := cfg.ATRMultiplier * signal.ATR
				if !finite(distance) {
					return MonthlyResult{}, errors.New("日线 ATR14 网格距离无效")
				}
				step := machannel.GridStep(cfg.GridStepFraction, distance, price)
				qty := equity * cfg.BaseNotionalFraction / price
				budget := machannel.GridStopLoss(signal.Side, price, stop*(1-side*slip), qty, fee)
				if !finite(qty) || qty <= 0 || !finite(budget) || budget <= 0 {
					return MonthlyResult{}, errors.New("逐笔网格底仓数量无效")
				}
				position = &gridPosition{side: signal.Side, stop: stop, initialStop: stop, budget: budget, nextQty: qty * cfg.AddMultiplier, step: step}
				position.fill(tick, price, qty)
				position.updateTarget(cfg.TakeProfitFraction, fee, slip)
				result.Metrics.CandidateCount++
				result.Metrics.TriggeredCount++
				result.Metrics.ActivatedCount++
				continue
			}

			p := position
			side := float64(p.side)
			price := tick.Price
			adverse := machannel.GridEMAAdverse(p.side, price, signal.EMA)
			switch {
			case side*(price-p.stop) <= 0:
				if err := finish(tick, price*(1-side*slip), "tick_grid_stop"); err != nil {
					return MonthlyResult{}, err
				}
				waitUntilNextDay = true
				continue
			case p.breakEven && side*(price-p.target) >= 0:
				if err := finish(tick, price*(1-side*slip), "tick_grid_break_even"); err != nil {
					return MonthlyResult{}, err
				}
				waitUntilNextDay = true
				continue
			case !p.breakEven && side*(price-p.target) > 0:
				if err := finish(tick, p.target, "tick_grid_target"); err != nil {
					return MonthlyResult{}, err
				}
				continue
			case signal.Side == -p.side:
				if err := finish(tick, price*(1-side*slip), "tick_grid_reverse"); err != nil {
					return MonthlyResult{}, err
				}
				continue
			}
			if useBreakEven && adverse && !p.breakEven {
				p.breakEven = true
				p.updateTarget(cfg.TakeProfitFraction, fee, slip)
				if side*(price-p.target) >= 0 {
					if err := finish(tick, price*(1-side*slip), "tick_grid_break_even"); err != nil {
						return MonthlyResult{}, err
					}
					waitUntilNextDay = true
				}
				continue
			}
			if lastInReport || signal.Side != p.side || (!useBreakEven && adverse) {
				continue
			}
			grid := machannel.GridAddPrice(p.side, p.cost/p.qty, p.step)
			if side*(price-grid) > 0 || tick.Timestamp-p.fills[len(p.fills)-1].Time < cooldown {
				continue
			}
			price *= 1 + side*slip
			if side*(price-grid) > 0 {
				continue
			}
			if !finite(p.qty+p.nextQty) || !finite(p.cost+price*p.nextQty) {
				return MonthlyResult{}, errors.New("逐笔网格加仓超出数值范围")
			}
			p.fill(tick, price, p.nextQty)
			p.updateTarget(cfg.TakeProfitFraction, fee, slip)
			p.nextQty *= cfg.AddMultiplier
			addCount++
		}
	}
	if position != nil {
		if err := finish(lastTick, lastTick.Price*(1-float64(position.side)*slip), "end_of_data"); err != nil {
			return MonthlyResult{}, err
		}
	}
	result.Metrics = calculateMetrics(result.Trades, result.ReportStart, result.ReportEnd, result.Metrics)
	result.Metrics.AddOnCount = addCount
	result.Metrics.InitialCapital, result.Metrics.FinalEquity, result.Metrics.PeakEquity = result.InitialCapital, equity, peak
	result.Metrics.NetProfit, result.Metrics.ReturnPct = equity-result.InitialCapital, equity/result.InitialCapital-1
	result.Metrics.MaxDrawdown, result.Metrics.MaxDrawdownPct = maxDrawdown, maxDrawdownPct
	return result, nil
}
