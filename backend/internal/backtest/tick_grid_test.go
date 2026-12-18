package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

func TestTickGridAddsBeyondTwoAndReopensOnNextPrint(t *testing.T) {
	const start = int64(1735689600000)
	const session = start + 16*gridDay
	for _, side := range []int{1, -1} {
		direction := "long"
		if side < 0 {
			direction = "short"
		}
		t.Run(direction, func(t *testing.T) {
			mirror := func(price float64) float64 {
				if side < 0 {
					return 220 - price
				}
				return price
			}
			var candles []domain.Candle
			for i := range 17 {
				at := start + int64(i)*gridDay
				price := 100 + float64(i)
				high, low := mirror(price+2), mirror(price-2)
				candles = append(candles, domain.Candle{
					OpenTime: at, CloseTime: at + gridDay - 1, Open: mirror(price), Close: mirror(price),
					High: math.Max(high, low), Low: math.Min(high, low),
				})
			}
			prices := []float64{120, 119.2, 118.8, 118, 117.4, 117.8, 116.5, 116.1, 115.4, 120, 120, 120}
			times := []int64{0, 5, 20, 61, 70, 90, 122, 140, 183, 184, 184, 185}
			var ticks []domain.Tick
			for i, p := range prices {
				ticks = append(ticks, domain.Tick{ID: int64(i + 1), Timestamp: session + times[i]*1000, Price: mirror(p)})
			}
			loader := func(_ context.Context, symbol string, from, to int64) ([]domain.Tick, error) {
				if symbol != "ETHUSDT" || from != session || to != session+gridDay-1 {
					t.Fatalf("unexpected tick window %s %d %d", symbol, from, to)
				}
				return ticks, nil
			}
			result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", TrendMode: TickGridTrendMode, ReportStart: session,
				ReportEnd: session + gridDay - 1, InitialCapital: 10_000, RiskFraction: .15,
				TickGrid: &TickGridParameters{TakeProfitFraction: .005, GridStepFraction: .01, BaseNotionalFraction: .5,
					AddMultiplier: 1.5, CooldownSeconds: 60},
			}, loader)
			if err != nil || len(result.Trades) != 2 {
				t.Fatalf("trades = %+v, err = %v", result.Trades, err)
			}
			first, second := result.Trades[0], result.Trades[1]
			if first.Direction != direction || first.FillCount != 4 || first.ExitReason != "tick_grid_target" ||
				second.EntryTime != first.ExitTime || second.FillCount != 1 || result.Metrics.AddOnCount != 3 {
				t.Fatalf("unexpected fills %+v, next %+v", first, second)
			}
			if math.Abs(first.GridFills[0].Quantity*first.EntryPrice-5_000) > 1e-8 {
				t.Fatal("first entry should use the configured fraction of equity")
			}
			var qty, cost float64
			for i, fill := range first.GridFills {
				if math.Abs(fill.Quantity-first.GridFills[0].Quantity*math.Pow(1.5, float64(i))) > 1e-9 {
					t.Fatalf("unexpected layer %d: %+v", i, fill)
				}
				qty += fill.Quantity
				cost += fill.Quantity * fill.Price
			}
			if first.GridFills[1].Time != session+61000 || first.GridFills[1].Price != mirror(118) ||
				math.Abs(first.ExitPrice-cost/qty*(1+float64(side)*.005)) > 1e-9 {
				t.Fatalf("unexpected cooldown or recomputed target: %+v", first)
			}
		})
	}
}

func TestTickGridChaseFilterAlsoAppliesAfterSameSideTarget(t *testing.T) {
	const start = int64(1735689600000)
	const session = start + 16*gridDay
	for _, side := range []int{1, -1} {
		direction := "long"
		if side < 0 {
			direction = "short"
		}
		t.Run(direction, func(t *testing.T) {
			mirror := func(p float64) float64 {
				if side < 0 {
					return 220 - p
				}
				return p
			}
			var daily []domain.Candle
			for i := range 17 {
				at := start + int64(i)*gridDay
				p := 100 + float64(i)
				high, low := mirror(p+2), mirror(p-2)
				daily = append(daily, domain.Candle{OpenTime: at, CloseTime: at + gridDay - 1, Open: mirror(p),
					High: math.Max(high, low), Low: math.Min(high, low), Close: mirror(p)})
			}
			var ticks []domain.Tick
			for i, price := range []float64{116, 114, 116, 116, 112.5, 112.5} {
				ticks = append(ticks, domain.Tick{ID: int64(i + 1), Timestamp: session + int64(i), Price: mirror(price)})
			}
			req := MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", TrendMode: TickGridTrendMode, ReportStart: session,
				ReportEnd: session + gridDay - 1, InitialCapital: 10_000, RiskFraction: .15,
				TickGrid: &TickGridParameters{TakeProfitFraction: .005, GridStepFraction: .01, AddMultiplier: 1.5, EntryChaseMultiple: 1},
			}
			r, err := RunMonthly(context.Background(), daily, req, func(context.Context, string, int64, int64) ([]domain.Tick, error) { return ticks, nil })
			if err != nil || len(r.Trades) != 2 || r.Trades[0].EntryPrice != mirror(114) ||
				r.Trades[0].ExitReason != "tick_grid_target" || r.Trades[1].EntryPrice != mirror(112.5) ||
				r.Metrics.RejectedEntryLocation != 2 {
				t.Fatalf("opening or reentry bypassed current chase limit: %+v, %v", r.Trades, err)
			}
			if r.Trades[0].GridStep != .01 {
				t.Fatalf("fixed step changed: %+v", r.Trades[0])
			}
			req.TickGrid.ATRMultiplier = .5
			r, err = RunMonthly(context.Background(), daily, req, func(context.Context, string, int64, int64) ([]domain.Tick, error) { return ticks, nil })
			if err != nil || len(r.Trades) != 2 {
				t.Fatalf("ATR playback failed: %+v, %v", r.Trades, err)
			}
			for _, trade := range r.Trades {
				if math.Abs(trade.GridStep-2/trade.EntryPrice) > 1e-12 {
					t.Fatalf("ATR step was not derived from that basket's fill: %+v", trade)
				}
			}

		})
	}
}

func TestTickGridBreakEvenAllowsAdverseEMAAddsAndExitsAtNetCost(t *testing.T) {
	const start = int64(1735689600000)
	const session = start + 16*gridDay
	for _, side := range []int{1, -1} {
		direction := "long"
		if side < 0 {
			direction = "short"
		}
		t.Run(direction, func(t *testing.T) {
			mirror := func(price float64) float64 { return 110 + float64(side)*(price-110) }
			var daily []domain.Candle
			for i := range 17 {
				at := start + int64(i)*gridDay
				p := 100 + float64(i)
				a, b := mirror(p+2), mirror(p-2)
				daily = append(daily, domain.Candle{OpenTime: at, CloseTime: at + gridDay - 1, Open: mirror(p),
					High: math.Max(a, b), Low: math.Min(a, b), Close: mirror(p)})
			}
			var ticks []domain.Tick
			for i, price := range []float64{110.5, 108.8, 108.7, 109.55, 109.95, 112, 112, 112} {
				ticks = append(ticks, domain.Tick{ID: int64(i + 1), Timestamp: session + int64(i)*1000, Price: mirror(price)})
			}
			req := MonthlyRequest{
				Symbol: "ETHUSDT", Interval: "1d", TrendMode: TickGridTrendMode, ReportStart: session,
				ReportEnd: session + gridDay - 1, InitialCapital: 10_000, RiskFraction: .15, FeeBps: 5,
				TickGrid: &TickGridParameters{TakeProfitFraction: .005, GridStepFraction: .01,
					AddMultiplier: 1.5, SlippageBps: 1},
			}
			load := func(context.Context, string, int64, int64) ([]domain.Tick, error) { return ticks, nil }
			baseline, err := RunMonthly(context.Background(), daily, req, load)
			if err != nil || len(baseline.Trades) == 0 || baseline.Trades[0].ExitReason != "tick_grid_target" ||
				baseline.Trades[0].FillCount != 1 {
				t.Fatalf("EMA pause mode allowed an add or changed TP: %+v, %v", baseline.Trades, err)
			}
			req.TickGrid.EMAMode = machannel.GridEMABreakEven
			result, err := RunMonthly(context.Background(), daily, req, load)
			if err != nil || len(result.Trades) != 1 {
				t.Fatalf("breakeven should exit once without reopening: %+v, %v", result.Trades, err)
			}
			trade := result.Trades[0]
			if trade.ExitReason != "tick_grid_break_even" || trade.FillCount != 2 ||
				trade.GridFills[1].Time != session+2000 || trade.ExitTime != session+4000 || trade.PnL <= 0 {
				t.Fatalf("wrong recovery fill or net exit: %+v", trade)
			}
			var cost, qty float64
			for _, fill := range trade.GridFills {
				cost += fill.Price * fill.Quantity
				qty += fill.Quantity
			}
			modeledExit := trade.TargetPrice * (1 - float64(side)*.0001)
			if math.Abs(gridPnL(side, cost, qty, modeledExit, .0005)) > 1e-9 {
				t.Fatalf("breakeven failed to cover double fees and slippage: %+v", trade)
			}
		})
	}
}
