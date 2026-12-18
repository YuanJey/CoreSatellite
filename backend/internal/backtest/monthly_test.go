package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestCandidateUsesPreviousClosedTrend(t *testing.T) {
	candles := reversalFixture()
	trend := supertrendSeries(candles, 2, 1)
	if trend[2].direction != 1 {
		t.Fatalf("expected prior closed direction long, got %d", trend[2].direction)
	}
	if trend[3].direction != -1 {
		t.Fatalf("fixture must close as first reversal candle, got %d", trend[3].direction)
	}
	if !(trend[2].direction == 1 && candles[3].Low <= trend[2].line) {
		t.Fatal("first reversal candle must be selected using the prior long trend")
	}
}

func TestResolveTradeExitsAtFirstReversalCandleClose(t *testing.T) {
	candles := reversalFixture()
	trend := supertrendSeries(candles, 2, 1)
	entry := Result{Direction: "long", EntryTime: 4_200, EntryPrice: 96, ExtremePrice: 95}
	ticks := []domain.Tick{{Timestamp: 4_200, Price: 96}, {Timestamp: 4_800, Price: 96.5}}
	loader := func(context.Context, string, int64, int64) ([]domain.Tick, error) {
		t.Fatal("entry-candle reversal must not inspect future candles")
		return nil, nil
	}
	trade, exitTime, err := resolveTrade(context.Background(), "ETHUSDT", candles, trend, 3, ticks, entry, 3, 0, "target_stop", "supertrend_reversal", loader)
	if err != nil {
		t.Fatal(err)
	}
	if exitTime != candles[3].CloseTime || trade.ExitReason != "supertrend_reversal" || trade.ExitPrice != candles[3].Close {
		t.Fatalf("unexpected close-confirmed exit: %+v", trade)
	}
}

func TestResolveTradeCandleCloseIgnoresIntrabarStop(t *testing.T) {
	candles := reversalFixture()
	trend := supertrendSeries(candles, 2, 1)
	entry := Result{Direction: "long", EntryTime: 4_200, EntryPrice: 96, ExtremePrice: 95}
	ticks := []domain.Tick{{Timestamp: 4_200, Price: 96}, {Timestamp: 4_400, Price: 94}}
	loader := func(context.Context, string, int64, int64) ([]domain.Tick, error) {
		t.Fatal("candle-close mode must not inspect later ticks or candles")
		return nil, nil
	}
	trade, exitTime, err := resolveTrade(context.Background(), "ETHUSDT", candles, trend, 3, ticks, entry, 3, 0, "candle_close", "supertrend_reversal", loader)
	if err != nil {
		t.Fatal(err)
	}
	if exitTime != candles[3].CloseTime || trade.ExitReason != "candle_close" || trade.ExitPrice != candles[3].Close {
		t.Fatalf("unexpected candle-close exit: %+v", trade)
	}
}

func TestResolveTradeTrendReversalIgnoresStopAndUsesConfirmedClose(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 4_000, CloseTime: 4_999, Open: 100, High: 102, Low: 94, Close: 101},
		{OpenTime: 5_000, CloseTime: 5_999, Open: 101, High: 102, Low: 90, Close: 90},
	}
	trend := supertrendSeries(candles, 2, 1)
	if trend[3].direction != 1 || trend[4].direction != -1 {
		t.Fatalf("invalid trend fixture: %+v", trend)
	}
	entry := Result{Direction: "long", EntryTime: 4_200, EntryPrice: 96, ExtremePrice: 95}
	ticks := []domain.Tick{{Timestamp: 4_200, Price: 96}, {Timestamp: 4_400, Price: 94}}
	loader := func(context.Context, string, int64, int64) ([]domain.Tick, error) {
		t.Fatal("trend-reversal mode must not inspect exit ticks")
		return nil, nil
	}
	trade, exitTime, err := resolveTrade(context.Background(), "ETHUSDT", candles, trend, 3, ticks, entry, 3, 0, "trend_reversal", "supertrend_reversal", loader)
	if err != nil {
		t.Fatal(err)
	}
	if exitTime != candles[4].CloseTime || trade.ExitReason != "supertrend_reversal" || trade.ExitPrice != candles[4].Close {
		t.Fatalf("unexpected trend-reversal exit: %+v", trade)
	}
}

func TestCalculateMetrics(t *testing.T) {
	trades := []MonthlyTrade{{ExitTime: 86_400_000, PnLR: 3}, {ExitTime: 172_800_000, PnLR: -1}}
	metrics := calculateMetrics(trades, 86_400_000, 172_800_000, MonthlyMetrics{})
	if metrics.TradeCount != 2 || metrics.WinRate != 0.5 || metrics.PayoffRatio != 3 || metrics.TotalR != 2 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
	if math.IsNaN(metrics.Sharpe) || metrics.MaxDrawdownR != 1 {
		t.Fatalf("invalid risk metrics: %+v", metrics)
	}
}

func TestPeakEquitySizingKeepsRiskAtHistoricalClosedPeak(t *testing.T) {
	trades := []MonthlyTrade{{PnLR: -1}, {PnLR: 2}, {PnLR: -1}}
	result, err := (MonthlyResult{
		Trades: trades, UsePeakEquitySizing: true, InitialCapital: 10_000, RiskFraction: 0.01,
	}).finalizeTrades()
	if err != nil {
		t.Fatal(err)
	}
	if trades[0].RiskBudget != 100 || trades[1].RiskBudget != 100 {
		t.Fatalf("losses must not reduce the next risk budget: %+v", trades)
	}
	if trades[2].RiskBudget != 101 {
		t.Fatalf("new closed-equity peak must raise the next risk budget, got %v", trades[2].RiskBudget)
	}
	if metrics := result.Metrics; metrics.FinalEquity != 9_999 || metrics.PeakEquity != 10_100 || metrics.MaxDrawdown != 101 {
		t.Fatalf("unexpected peak-equity metrics: %+v", metrics)
	}
}

func TestCapitalDecayUsesRetainedProfitAndCurrentEquityWithoutLossStreakSizing(t *testing.T) {
	maxMultiplier := 1.2
	for _, test := range []struct {
		decay   float64
		budgets []float64
	}{
		{0, []float64{100, 120, 84}},
		{0.5, []float64{100, 110, 87}},
		{1, []float64{100, 100, 90}},
	} {
		result, err := (MonthlyResult{
			Trades:       []MonthlyTrade{{PnLR: 20}, {PnLR: -30}, {PnLR: 1}},
			CapitalDecay: &test.decay, InitialCapital: 10_000, RiskFraction: 0.01, LossStreakMultiplier: 1.5,
			LossStreakMaxMultiplier: &maxMultiplier,
		}).finalizeTrades()
		if err != nil {
			t.Fatal(err)
		}
		if result.LossStreakMultiplier != 1 || result.LossStreakMaxMultiplier != nil {
			t.Fatalf("capital decay must ignore loss streak settings: %+v", result)
		}
		for index, want := range test.budgets {
			if got := result.Trades[index].RiskBudget; math.Abs(got-want) > 1e-9 {
				t.Errorf("decay %v, trade %d: risk budget = %v, want %v", test.decay, index+1, got, want)
			}
		}
	}
}

func TestCapitalDecayStopsFundingAtNonPositiveEquity(t *testing.T) {
	decay := 0.5
	result, err := (MonthlyResult{
		Trades:       []MonthlyTrade{{PnLR: -110}, {PnLR: 20}},
		CapitalDecay: &decay, InitialCapital: 10_000, RiskFraction: 0.01,
		Metrics: MonthlyMetrics{CandidateCount: 2, ActivatedCount: 2, TriggeredCount: 2},
	}).finalizeTrades()
	if err != nil {
		t.Fatal(err)
	}
	metrics := result.Metrics
	if len(result.Trades) != 1 || metrics.TradeCount != 1 || metrics.TriggeredCount != 1 ||
		metrics.WinCount != 0 || metrics.TotalR != -110 || metrics.FinalEquity != -1_000 {
		t.Fatalf("expected funding and performance to stop at the first non-positive equity: %+v", result)
	}
}

func TestEntryBeyondSupertrend(t *testing.T) {
	for _, test := range []struct {
		direction string
		entry     float64
		line      float64
		want      bool
	}{
		{"long", 99, 100, true}, {"long", 101, 100, false}, {"long", 100, 100, false},
		{"short", 101, 100, true}, {"short", 99, 100, false}, {"short", 100, 100, false},
	} {
		if got := entryBeyondSupertrend(test.direction, test.entry, test.line); got != test.want {
			t.Fatalf("entryBeyondSupertrend(%q, %v, %v) = %v, want %v", test.direction, test.entry, test.line, got, test.want)
		}
	}
}

func TestSupertrendLimitEntryUsesKnownLineAndATR(t *testing.T) {
	candle := domain.Candle{OpenTime: 1_000, CloseTime: 1_999}
	candle.High = 101
	candle.Low = 99
	result := runSupertrendLimitEntry("long", 100, 5, candle)
	if result.Status != "triggered" || result.EntryTime != 1_000 || result.EntryPrice != 100 || result.ExtremePrice != 95 {
		t.Fatalf("unexpected limit fill: %+v", result)
	}
	short := runSupertrendLimitEntry("short", 100, 5, candle)
	if short.EntryTime != 1_000 || short.EntryPrice != 100 || short.ExtremePrice != 105 {
		t.Fatalf("unexpected short limit fill: %+v", short)
	}
}

func TestRollingBreakoutUsesPreviousWindowExtremesAndCloseTimeConfirmation(t *testing.T) {
	candles := []domain.Candle{
		{High: 101, Low: 99, Close: 100},
		{High: 102, Low: 98, Close: 101},
		{High: 104, Low: 100, Close: 102}, // High breaks the preceding window.
		{High: 105, Low: 101, Close: 104},
		{High: 104, Low: 97, Close: 100}, // Low breaks the preceding window.
		{High: 101, Low: 96, Close: 97},
		{High: 110, Low: 90, Close: 108}, // Both sides break; OHLC order is unknown.
	}
	trend := rollingBreakoutSeries(candles, 2)
	if trend[2].direction != 1 || trend[2].line != 98 {
		t.Fatalf("expected high-extreme breakout with prior-window low 98, got %+v", trend[2])
	}
	if trend[4].direction != -1 || trend[4].line != 105 {
		t.Fatalf("expected low-extreme reversal with prior-window high 105, got %+v", trend[4])
	}
	if trend[6].direction != -1 {
		t.Fatalf("two-sided breakout must preserve the prior direction, got %+v", trend[6])
	}
}

func TestRollingBreakoutTrendFollowingEntersNextOpenAndExitsReversalClose(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 102, Low: 99, Close: 101},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 101, High: 104, Low: 100, Close: 103},
		{OpenTime: 4_000, CloseTime: 4_999, Open: 103, High: 105, Low: 102, Close: 104},
		{OpenTime: 5_000, CloseTime: 5_999, Open: 104, High: 104, Low: 101, Close: 102},
		{OpenTime: 6_000, CloseTime: 6_999, Open: 102, High: 103, Low: 95, Close: 95},
	}
	result, err := RunMonthly(context.Background(), candles, MonthlyRequest{
		Symbol: "ETHUSDT", Interval: "4h", ReportStart: 1_000, ReportEnd: 6_999,
		STPeriod: 2, STMultiplier: 1, ATRPeriod: 2,
		BaseATRMultiplier: .5, TimeoutMS: 1_000, MinRemainingRatio: .1, MaxRemainingRatio: .9,
		TargetR: 3, FeeBps: 0, ExitMode: "trend_reversal", EntryMode: "trend_following",
		TrendMode: "rolling_breakout",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Trades) != 1 {
		t.Fatalf("expected one completed trend trade, got %+v", result.Trades)
	}
	trade := result.Trades[0]
	if trade.EntryTime != candles[3].OpenTime || trade.EntryPrice != candles[3].Open {
		t.Fatalf("confirmed breakout must enter at the next open, got %+v", trade)
	}
	if trade.ExitTime != candles[5].CloseTime || trade.ExitPrice != candles[5].Close || trade.ExitReason != "rolling_breakout_reversal" {
		t.Fatalf("reversal must exit at its confirming close, got %+v", trade)
	}
}

func TestResonanceRequiresEverySupertrendDirection(t *testing.T) {
	series := [][]trendPoint{
		{{direction: 1, line: 90}, {direction: 1, line: 91}, {direction: -1, line: 110}},
		{{direction: 1, line: 92}, {direction: -1, line: 109}, {direction: -1, line: 108}},
		{{direction: 1, line: 94}, {direction: 1, line: 93}, {direction: -1, line: 106}},
		{{direction: 1, line: 96}, {direction: 1, line: 95}, {direction: -1, line: 104}},
	}
	resonance := resonanceSeries(series...)
	if resonance[0].direction != 1 || resonance[0].line != 93 {
		t.Fatalf("all bullish indicators must produce bullish resonance, got %+v", resonance[0])
	}
	if resonance[1].direction != 0 {
		t.Fatalf("one reversed indicator must break resonance, got %+v", resonance[1])
	}
	if resonance[2].direction != -1 || resonance[2].line != 107 {
		t.Fatalf("all bearish indicators must produce bearish resonance, got %+v", resonance[2])
	}
}

func TestResonanceExitTriggersWhenAnyIndicatorBreaksAlignment(t *testing.T) {
	if !trendExitConfirmed(0, 1, "supertrend_resonance_break") {
		t.Fatal("loss of consensus must close a long position")
	}
	if !trendExitConfirmed(-1, 1, "supertrend_resonance_break") {
		t.Fatal("full opposite consensus must close a long position")
	}
	if trendExitConfirmed(1, 1, "supertrend_resonance_break") {
		t.Fatal("unchanged bullish consensus must keep a long position open")
	}
	if trendExitConfirmed(0, 1, "supertrend_reversal") {
		t.Fatal("ordinary trend modes must preserve their existing zero-state behavior")
	}
}

func TestResonanceTradeWaitsThroughLosingBreakAndExitsOnProfitableBreak(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 101, Low: 94, Close: 96},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 96, High: 97, Low: 92, Close: 94},
		{OpenTime: 4_000, CloseTime: 4_999, Open: 94, High: 111, Low: 93, Close: 110},
		{OpenTime: 5_000, CloseTime: 5_999, Open: 110, High: 111, Low: 107, Close: 108},
	}
	consensus := []trendPoint{{direction: 1}, {direction: 1}, {}, {direction: 1}, {}}
	addOnTrend := []trendPoint{
		{direction: 1, line: 95}, {direction: 1, line: 95},
		{direction: 1, line: 95}, {direction: 1, line: 95}, {direction: 1, line: 95},
	}
	riskTrend := []trendPoint{
		{direction: 1, line: 90}, {direction: 1, line: 90},
		{direction: 1, line: 90}, {direction: 1, line: 90}, {direction: 1, line: 90},
	}
	entry := Result{Direction: "long", EntryTime: candles[1].OpenTime, EntryPrice: 100, ExtremePrice: 90}

	trade, exitTime, err := resolveResonanceTrade(
		context.Background(), candles, consensus, [][]trendPoint{addOnTrend, addOnTrend, addOnTrend, riskTrend}, addOnTrend, riskTrend, 1, entry, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if trade.FillCount != 2 || trade.AddOnTime != candles[1].OpenTime || trade.AddOnPrice != 95 {
		t.Fatalf("expected the losing initial leg to add at the known 2.618 line, got %+v", trade)
	}
	if trade.StopPrice != 90 {
		t.Fatalf("initial risk must use the prior confirmed ST(7,3.272) line, got %+v", trade)
	}
	if exitTime != candles[4].CloseTime || trade.ExitReason != "resonance_break_profit" || trade.ExitPrice != 108 {
		t.Fatalf("a losing break must hold, restored consensus must hold, and a profitable break must exit, got %+v", trade)
	}
	if math.Abs(trade.PnLR-1.7) > 1e-9 {
		t.Fatalf("each half-risk leg must use its distance to ST(7,3.272), got %v", trade.PnLR)
	}
}

func TestResonanceTradeWithoutAddOnExitsProfitableBreakAtHalfRisk(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 101, Low: 96, Close: 98},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 98, High: 111, Low: 97, Close: 110},
	}
	consensus := []trendPoint{{direction: 1}, {direction: 1}, {}}
	addOnTrend := []trendPoint{
		{direction: 1, line: 95}, {direction: 1, line: 80}, {direction: 1, line: 80},
	}
	riskTrend := []trendPoint{
		{direction: 1, line: 90}, {direction: 1, line: 90}, {direction: 1, line: 90},
	}
	entry := Result{Direction: "long", EntryTime: candles[1].OpenTime, EntryPrice: 100, ExtremePrice: 90}

	trade, exitTime, err := resolveResonanceTrade(
		context.Background(), candles, consensus, [][]trendPoint{addOnTrend, addOnTrend, addOnTrend, riskTrend}, addOnTrend, riskTrend, 1, entry, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if trade.FillCount != 1 || trade.AddOnTime != 0 || trade.AddOnPrice != 0 {
		t.Fatalf("trade must remain a single half-risk leg, got %+v", trade)
	}
	if exitTime != candles[2].CloseTime || trade.ExitReason != "resonance_break_profit" {
		t.Fatalf("a profitable single-leg trade must exit when any indicator breaks resonance, got %+v", trade)
	}
	if math.Abs(trade.PnLR-0.5) > 1e-9 {
		t.Fatalf("a 1R price gain on the half-size initial leg must be 0.5R, got %v", trade.PnLR)
	}
}

func TestResonanceTradeExitsLosingPositionWhen3272Reverses(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 101, Low: 96, Close: 98},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 98, High: 99, Low: 89, Close: 90},
	}
	consensus := []trendPoint{{direction: 1}, {direction: 1}, {}}
	addOnTrend := []trendPoint{
		{direction: 1, line: 80}, {direction: 1, line: 80}, {direction: -1, line: 110},
	}
	riskTrend := []trendPoint{
		{direction: 1, line: 90}, {direction: 1, line: 90}, {direction: -1, line: 110},
	}
	entry := Result{Direction: "long", EntryTime: candles[1].OpenTime, EntryPrice: 100, ExtremePrice: 90}

	trade, exitTime, err := resolveResonanceTrade(
		context.Background(), candles, consensus, [][]trendPoint{addOnTrend, addOnTrend, addOnTrend, riskTrend}, addOnTrend, riskTrend, 1, entry, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if exitTime != candles[2].CloseTime || trade.ExitReason != "resonance_risk_reversal" || trade.PnLR >= 0 {
		t.Fatalf("ST(7,3.272) reversal must close the position even at a loss, got %+v", trade)
	}
}

func TestResonanceTradeAddsAtNextOpenAfterProfitableFourLineAdvance(t *testing.T) {
	candles := []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 99, High: 101, Low: 98, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 111, Low: 99, Close: 110},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 111, High: 113, Low: 110, Close: 112},
	}
	consensus := []trendPoint{{direction: 1}, {direction: 1}, {}}
	components := [][]trendPoint{
		{{direction: 1, line: 91}, {direction: 1, line: 92}, {direction: 1, line: 92}},
		{{direction: 1, line: 90}, {direction: 1, line: 91}, {direction: 1, line: 91}},
		{{direction: 1, line: 89}, {direction: 1, line: 90}, {direction: 1, line: 90}},
		{{direction: 1, line: 88}, {direction: 1, line: 89}, {direction: 1, line: 89}},
	}
	entry := Result{Direction: "long", EntryTime: candles[1].OpenTime, EntryPrice: 100, ExtremePrice: 90}

	trade, _, err := resolveResonanceTrade(
		context.Background(), candles, consensus, components, components[2], components[3], 1, entry, 0,
	)
	if err != nil {
		t.Fatal(err)
	}
	if trade.FillCount != 2 || trade.AddOnTime != candles[2].OpenTime || trade.AddOnPrice != candles[2].Open || trade.AddOnReason != "profit_trend_continuation" {
		t.Fatalf("profitable four-line continuation must add the remaining half at the next open, got %+v", trade)
	}
}

func TestResonanceLinesAdvancingSupportsFallingShortLines(t *testing.T) {
	components := make([][]trendPoint, 4)
	for index := range components {
		components[index] = []trendPoint{{direction: -1, line: 110}, {direction: -1, line: 109}}
	}
	if !resonanceLinesAdvancing(components, 0, 1, -1) {
		t.Fatal("four falling bearish lines must qualify as short continuation")
	}
	components[2][1].line = 110
	if resonanceLinesAdvancing(components, 0, 1, -1) {
		t.Fatal("a flat bearish line must not qualify as continued decline")
	}
}

func reversalFixture() []domain.Candle {
	return []domain.Candle{
		{OpenTime: 1_000, CloseTime: 1_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 2_000, CloseTime: 2_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 3_000, CloseTime: 3_999, Open: 100, High: 101, Low: 99, Close: 100},
		{OpenTime: 4_000, CloseTime: 4_999, Open: 100, High: 101, Low: 90, Close: 90},
	}
}

func TestPeakEquitySizingResetsAfterNonLossBelowPeak(t *testing.T) {
	trades := []MonthlyTrade{{PnLR: -1}, {PnLR: -1}, {PnLR: 1}, {PnLR: -1}, {PnLR: 0}, {PnLR: -1}}
	maxMultiplier := 1.2
	if _, err := (MonthlyResult{
		Trades: trades, UsePeakEquitySizing: true, InitialCapital: 10_000, RiskFraction: 0.01,
		LossStreakMultiplier: 1.1, LossStreakMaxMultiplier: &maxMultiplier,
	}).finalizeTrades(); err != nil {
		t.Fatal(err)
	}
	for index, expected := range []float64{100, 110, 120, 100, 110, 100} {
		if got := trades[index].RiskBudget; math.Abs(got-expected) > 1e-9 {
			t.Errorf("trade %d risk budget: got %v, want %v", index, got, expected)
		}
	}
	if trades[2].EquityAfter >= trades[2].PeakAfter || trades[4].EquityAfter >= trades[4].PeakAfter {
		t.Fatalf("expected both resets to occur below the historical peak: %+v", trades)
	}
}
