package backtest

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"coresatellite/backend/internal/domain"
	"coresatellite/backend/internal/machannel"
)

type TickLoader func(context.Context, string, int64, int64) ([]domain.Tick, error)

type MonthlyRequest struct {
	TickGrid                *TickGridParameters `json:"tickGrid,omitempty"`
	Symbol                  string              `json:"symbol"`
	Interval                string              `json:"interval"`
	ReportStart             int64               `json:"reportStart"`
	ReportEnd               int64               `json:"reportEnd"`
	STPeriod                int                 `json:"stPeriod"`
	STMultiplier            float64             `json:"stMultiplier"`
	ATRPeriod               int                 `json:"atrPeriod"`
	BaseATRMultiplier       float64             `json:"baseAtrMultiplier"`
	TimeWeight              float64             `json:"timeWeight"`
	TimeoutMS               int64               `json:"timeoutMs"`
	MinRemainingRatio       float64             `json:"minRemainingRatio"`
	MaxRemainingRatio       float64             `json:"maxRemainingRatio"`
	TargetR                 float64             `json:"targetR"`
	FeeBps                  float64             `json:"feeBps"`
	ExitMode                string              `json:"exitMode"`
	EntryMode               string              `json:"entryMode"`
	TrendMode               string              `json:"trendMode"`
	RequireEntryBeyondST    bool                `json:"requireEntryBeyondST"`
	UsePeakEquitySizing     bool                `json:"usePeakEquitySizing"`
	CapitalDecay            *float64            `json:"capitalDecay,omitempty"`
	InitialCapital          float64             `json:"initialCapital"`
	RiskFraction            float64             `json:"riskFraction"`
	LossStreakMultiplier    *float64            `json:"lossStreakMultiplier,omitempty"`
	LossStreakMaxMultiplier *float64            `json:"lossStreakMaxMultiplier,omitempty"`
}

type ReversalAddOn struct {
	Time       int64   `json:"time"`
	Price      float64 `json:"price"`
	Multiplier float64 `json:"multiplier"`
	PnLR       float64 `json:"pnlR"`
}

type MonthlyTrade struct {
	Symbol         string          `json:"symbol,omitempty"`
	GridFills      []GridFill      `json:"gridFills,omitempty"`
	GridStep       float64         `json:"gridStep,omitempty"`
	ReversalAddOns []ReversalAddOn `json:"reversalAddOns,omitempty"`
	CandleOpenTime int64           `json:"candleOpenTime"`
	Direction      string          `json:"direction"`
	EntryTime      int64           `json:"entryTime"`
	EntryPrice     float64         `json:"entryPrice"`
	ExtremePrice   float64         `json:"extremePrice"`
	StopPrice      float64         `json:"stopPrice"`
	TargetPrice    float64         `json:"targetPrice"`
	ExitTime       int64           `json:"exitTime"`
	ExitPrice      float64         `json:"exitPrice"`
	ExitReason     string          `json:"exitReason"`
	PnLR           float64         `json:"pnlR"`
	RiskBudget     float64         `json:"riskBudget"`
	PnL            float64         `json:"pnl"`
	EquityAfter    float64         `json:"equityAfter"`
	PeakAfter      float64         `json:"peakAfter"`
	FillCount      int             `json:"fillCount"`
	AddOnTime      int64           `json:"addOnTime,omitempty"`
	AddOnPrice     float64         `json:"addOnPrice,omitempty"`
	AddOnReason    string          `json:"addOnReason,omitempty"`
}

type MonthlyMetrics struct {
	CandidateCount        int     `json:"candidateCount"`
	ActivatedCount        int     `json:"activatedCount"`
	TriggeredCount        int     `json:"triggeredCount"`
	TimeoutCount          int     `json:"timeoutCount"`
	NotActivated          int     `json:"notActivatedCount"`
	NoDataCount           int     `json:"noDataCount"`
	SkippedOverlap        int     `json:"skippedOverlap"`
	RejectedEntryLocation int     `json:"rejectedEntryLocation"`
	AddOnCount            int     `json:"addOnCount"`
	TradeCount            int     `json:"tradeCount"`
	WinCount              int     `json:"winCount"`
	LossCount             int     `json:"lossCount"`
	WinRate               float64 `json:"winRate"`
	AvgWinR               float64 `json:"avgWinR"`
	AvgLossR              float64 `json:"avgLossR"`
	PayoffRatio           float64 `json:"payoffRatio"`
	ProfitFactor          float64 `json:"profitFactor"`
	ExpectancyR           float64 `json:"expectancyR"`
	TotalR                float64 `json:"totalR"`
	Sharpe                float64 `json:"sharpe"`
	MaxDrawdownR          float64 `json:"maxDrawdownR"`
	TradingDays           int     `json:"tradingDays"`
	InitialCapital        float64 `json:"initialCapital"`
	FinalEquity           float64 `json:"finalEquity"`
	PeakEquity            float64 `json:"peakEquity"`
	NetProfit             float64 `json:"netProfit"`
	ReturnPct             float64 `json:"returnPct"`
	MaxDrawdown           float64 `json:"maxDrawdown"`
	MaxDrawdownPct        float64 `json:"maxDrawdownPct"`
}

type MonthlyResult struct {
	Symbol                  string         `json:"symbol"`
	Interval                string         `json:"interval"`
	ReportStart             int64          `json:"reportStart"`
	ReportEnd               int64          `json:"reportEnd"`
	STPeriod                int            `json:"stPeriod"`
	STMultiplier            float64        `json:"stMultiplier"`
	ATRPeriod               int            `json:"atrPeriod"`
	TargetR                 float64        `json:"targetR"`
	FeeBps                  float64        `json:"feeBps"`
	SlippageBps             float64        `json:"slippageBps,omitempty"`
	ExitMode                string         `json:"exitMode"`
	EntryMode               string         `json:"entryMode"`
	TrendMode               string         `json:"trendMode"`
	RequireEntryBeyondST    bool           `json:"requireEntryBeyondST"`
	UsePeakEquitySizing     bool           `json:"usePeakEquitySizing"`
	CapitalDecay            *float64       `json:"capitalDecay,omitempty"`
	InitialCapital          float64        `json:"initialCapital"`
	RiskFraction            float64        `json:"riskFraction"`
	Metrics                 MonthlyMetrics `json:"metrics"`
	Trades                  []MonthlyTrade `json:"trades"`
	LossStreakMultiplier    float64        `json:"lossStreakMultiplier,omitempty"`
	LossStreakMaxMultiplier *float64       `json:"lossStreakMaxMultiplier,omitempty"`
}

type trendPoint struct {
	direction int
	line      float64
}

const resonancePeriod = 7

var resonanceMultipliers = []float64{1.272, 1.618, 2.618, 3.272}

func RunMonthly(ctx context.Context, candles []domain.Candle, request MonthlyRequest, loadTicks TickLoader) (MonthlyResult, error) {
	if len(candles) == 0 {
		return MonthlyResult{}, errors.New("candles cannot be empty")
	}
	if request.Symbol == "" {
		return MonthlyResult{}, errors.New("symbol is required")
	}
	if request.ReportStart <= 0 || request.ReportEnd <= request.ReportStart {
		return MonthlyResult{}, errors.New("invalid report time range")
	}
	if decay := request.CapitalDecay; decay != nil {
		if !IsMAChannel(request.TrendMode) && !IsSupertrendDynamicStop(request.TrendMode) {
			return MonthlyResult{}, errors.New("资金衰减定仓需要 High/Low 突破或 Supertrend 动态止损策略")
		}
		if !finite(*decay) || *decay < 0 || *decay > 1 {
			return MonthlyResult{}, errors.New("资金衰减系数必须介于 0 和 1")
		}
	}
	if request.TrendMode == TickGridTrendMode {
		return runTickGrid(ctx, candles, request, loadTicks)
	}
	if request.STPeriod < 2 || request.STMultiplier <= 0 || request.ATRPeriod < 2 {
		return MonthlyResult{}, errors.New("invalid indicator parameters")
	}
	if request.BaseATRMultiplier <= 0 || request.TimeWeight < 0 || request.TimeoutMS <= 0 {
		return MonthlyResult{}, errors.New("invalid trailing parameters")
	}
	if request.MinRemainingRatio < 0 || request.MaxRemainingRatio > 1 || request.MinRemainingRatio >= request.MaxRemainingRatio {
		return MonthlyResult{}, errors.New("remaining ratio window must satisfy 0 <= min < max <= 1")
	}
	if request.TargetR <= 0 || request.FeeBps < 0 {
		return MonthlyResult{}, errors.New("targetR must be positive and feeBps cannot be negative")
	}
	if request.ExitMode == "" {
		request.ExitMode = "target_stop"
	}
	if request.ExitMode != "target_stop" && request.ExitMode != "candle_close" && request.ExitMode != "trend_reversal" {
		return MonthlyResult{}, errors.New("exitMode must be target_stop, candle_close, or trend_reversal")
	}
	if request.EntryMode == "" {
		request.EntryMode = "trailing"
	}
	if request.EntryMode != "trailing" && request.EntryMode != "supertrend_limit" && request.EntryMode != "trend_following" {
		return MonthlyResult{}, errors.New("entryMode must be trailing, supertrend_limit, or trend_following")
	}
	if request.TrendMode == "" {
		request.TrendMode = "supertrend"
	}
	reversal := request.TrendMode == "supertrend_reversal" || request.TrendMode == "supertrend_reversal_first_only"
	maChannel := IsMAChannel(request.TrendMode)
	stDynamicStop := IsSupertrendDynamicStop(request.TrendMode)
	if request.TrendMode == "ma7_supertrend_short" {
		request.TrendMode = "ma7_supertrend"
	}
	maSupertrend := request.TrendMode == "ma7_supertrend"
	if !maSupertrend && !maChannel && !stDynamicStop && !reversal && request.TrendMode != "supertrend" && request.TrendMode != "rolling_breakout" && request.TrendMode != "supertrend_resonance" {
		return MonthlyResult{}, errors.New("trendMode must be supertrend, supertrend_dynamic_stop, rolling_breakout, supertrend_resonance, supertrend_reversal, supertrend_reversal_first_only, ma7_high_low, ma7_high_low_opposite_fib, ma8_high_low, ema7_high_low_opposite, ema7_high_low_smoothed_stop, ema7_high_low_smoothed_slope, ema7_smoothed_intraday_tick, ema7_smoothed_close_tick, ema64_4h_high_low, or ma7_supertrend")
	}
	if reversal || maChannel || request.TrendMode == "supertrend_resonance" {
		request.STPeriod = resonancePeriod
		request.EntryMode = "trend_following"
		request.ExitMode = "trend_reversal"
	}
	if maSupertrend {
		request.STPeriod, request.STMultiplier = maSupertrendSTPeriod, maSupertrendSTMultiplier
		request.EntryMode, request.ExitMode = "ma_limit", "ma_st_bracket"
		request.RequireEntryBeyondST = false
	}
	if stDynamicStop {
		request.EntryMode, request.ExitMode = "trend_following", "trend_reversal"
	}
	if request.EntryMode == "trend_following" && request.ExitMode != "trend_reversal" {
		return MonthlyResult{}, errors.New("trend_following entry requires trend_reversal exit")
	}
	if request.EntryMode == "trailing" && loadTicks == nil {
		return MonthlyResult{}, errors.New("tick loader is required for trailing entry")
	}
	usesCapitalSizing := request.UsePeakEquitySizing || request.CapitalDecay != nil
	if usesCapitalSizing && (!finite(request.InitialCapital) || !finite(request.RiskFraction) ||
		request.InitialCapital <= 0 || request.RiskFraction <= 0 || request.RiskFraction >= 1) {
		return MonthlyResult{}, errors.New("equity sizing requires positive capital and a risk fraction between 0 and 1")
	}

	lossStreakMultiplier := 1.0
	if request.CapitalDecay == nil && request.LossStreakMultiplier != nil {
		lossStreakMultiplier = *request.LossStreakMultiplier
		if !finite(lossStreakMultiplier) || lossStreakMultiplier < 1 {
			return MonthlyResult{}, errors.New("lossStreakMultiplier must be at least 1")
		}
		if lossStreakMultiplier > 1 && ((!maChannel && !stDynamicStop) || !request.UsePeakEquitySizing) {
			return MonthlyResult{}, errors.New("lossStreakMultiplier requires a High/Low breakout or Supertrend dynamic-stop strategy and equity sizing")
		}
	}

	if cap := request.LossStreakMaxMultiplier; request.CapitalDecay == nil && cap != nil {
		if !finite(*cap) || *cap < 1 {
			return MonthlyResult{}, errors.New("lossStreakMaxMultiplier must be at least 1")
		}
		if (!maChannel && !stDynamicStop) || !request.UsePeakEquitySizing {
			return MonthlyResult{}, errors.New("lossStreakMaxMultiplier requires a High/Low breakout or Supertrend dynamic-stop strategy and equity sizing")
		}
	}

	if maChannel {
		request.ATRPeriod = maChannelATRPeriod
		request.ExitMode = "ma_channel_stop"
		request.RequireEntryBeyondST = false
	}
	if stDynamicStop {
		request.ATRPeriod = request.STPeriod
		request.EntryMode = "trend_following"
		request.ExitMode = "supertrend_dynamic_stop"
		request.RequireEntryBeyondST = false
	}
	if reversal {
		request.STMultiplier = resonanceMultipliers[0]
		request.RequireEntryBeyondST = false
	}
	result := MonthlyResult{
		Symbol: request.Symbol, Interval: request.Interval, ReportStart: request.ReportStart, ReportEnd: request.ReportEnd,
		STPeriod: request.STPeriod, STMultiplier: request.STMultiplier, ATRPeriod: request.ATRPeriod,
		TargetR: request.TargetR, FeeBps: request.FeeBps, ExitMode: request.ExitMode, EntryMode: request.EntryMode,
		TrendMode:            request.TrendMode,
		RequireEntryBeyondST: request.RequireEntryBeyondST, Trades: make([]MonthlyTrade, 0),
		UsePeakEquitySizing: request.UsePeakEquitySizing && request.CapitalDecay == nil, CapitalDecay: request.CapitalDecay,
		InitialCapital: request.InitialCapital, RiskFraction: request.RiskFraction,
	}
	if maSupertrend {
		return runMASupertrend(ctx, candles, result)
	}
	if stDynamicStop {
		result.LossStreakMultiplier = lossStreakMultiplier
		result.LossStreakMaxMultiplier = request.LossStreakMaxMultiplier
		return runSupertrendDynamicStop(ctx, candles, result)
	}
	if maChannel {
		result.LossStreakMultiplier = lossStreakMultiplier
		result.LossStreakMaxMultiplier = request.LossStreakMaxMultiplier
		switch result.TrendMode {
		case MA7OppositeFibTrendMode:
			return runMA7OppositeFib(ctx, candles, result)
		case EMA7HighLowTrendMode, EMA7SmoothedStopTrendMode, EMA7SmoothedSlopeTrendMode:
			return runEMA7Channel(ctx, candles, result)
		case EMA7SmoothedCloseTickMode, EMA7SmoothedIntradayTickMode:
			return runEMA7TickReplay(ctx, candles, result, loadTicks)
		case EMA64HighLowTrendMode:
			return runEMA64Channel(ctx, candles, result)
		default:
			return runMAChannel(ctx, candles, result, maChannelPeriod(result.TrendMode))
		}
	}
	if reversal {
		return runSupertrendReversal(ctx, candles, result)
	}
	atr := atrSeries(candles, request.ATRPeriod)
	trend := trendSeries(candles, request.TrendMode, request.STPeriod, request.STMultiplier)
	var resonanceComponents [][]trendPoint
	var resonanceAddOnTrend, resonanceRiskTrend []trendPoint
	if request.TrendMode == "supertrend_resonance" {
		resonanceComponents = resonanceComponentSeries(candles)
		resonanceAddOnTrend = resonanceComponents[2]
		resonanceRiskTrend = resonanceComponents[3]
	}
	lastExit := int64(0)
	for index := 1; index < len(candles); index++ {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		candle := candles[index]
		if candle.OpenTime < request.ReportStart || candle.OpenTime > request.ReportEnd {
			continue
		}
		previous := trend[index-1]
		if previous.direction == 0 || !finite(atr[index-1]) {
			continue
		}
		longCandidate := previous.direction == 1 && candle.Low <= previous.line
		shortCandidate := previous.direction == -1 && candle.High >= previous.line
		if request.EntryMode == "trend_following" {
			priorDirection := 0
			if index >= 2 {
				priorDirection = trend[index-2].direction
			}
			longCandidate = previous.direction == 1 && priorDirection != 1
			shortCandidate = previous.direction == -1 && priorDirection != -1
		}
		if !longCandidate && !shortCandidate {
			continue
		}
		result.Metrics.CandidateCount++
		direction := "short"
		if longCandidate {
			direction = "long"
		}
		if candle.OpenTime <= lastExit {
			result.Metrics.SkippedOverlap++
			continue
		}
		var ticks []domain.Tick
		var err error
		if request.EntryMode == "trailing" {
			ticks, err = loadTicks(ctx, request.Symbol, candle.OpenTime, candle.CloseTime)
			if err != nil {
				return MonthlyResult{}, err
			}
		}
		var entryResult Result
		if request.EntryMode == "trend_following" {
			entryResult = runTrendFollowingEntry(direction, atr[index-1], candle)
		} else if request.EntryMode == "supertrend_limit" {
			entryResult = runSupertrendLimitEntry(direction, previous.line, atr[index-1], candle)
		} else {
			entryResult, err = RunTrailingEntry(ticks, Request{
				Direction: direction, ReferencePrice: previous.line, ATR: atr[index-1],
				BaseATRMultiplier: request.BaseATRMultiplier, TimeWeight: request.TimeWeight,
				CandleOpenTime: candle.OpenTime, CandleCloseTime: candle.CloseTime,
				TimeoutMS: request.TimeoutMS, MinRemainingRatio: request.MinRemainingRatio, MaxRemainingRatio: request.MaxRemainingRatio,
			})
		}
		if err != nil {
			return MonthlyResult{}, err
		}
		switch entryResult.Status {
		case "triggered":
			result.Metrics.ActivatedCount++
			result.Metrics.TriggeredCount++
		case "timeout":
			result.Metrics.ActivatedCount++
			result.Metrics.TimeoutCount++
		case "not_activated":
			result.Metrics.NotActivated++
		default:
			result.Metrics.NoDataCount++
		}
		if entryResult.Status != "triggered" {
			continue
		}
		if request.EntryMode == "trailing" && request.RequireEntryBeyondST {
			if !entryBeyondSupertrend(direction, entryResult.EntryPrice, previous.line) {
				result.Metrics.RejectedEntryLocation++
				continue
			}
		}
		reversalReason := "supertrend_reversal"
		if request.TrendMode == "rolling_breakout" {
			reversalReason = "rolling_breakout_reversal"
		} else if request.TrendMode == "supertrend_resonance" {
			reversalReason = "supertrend_resonance_break"
		}
		var trade MonthlyTrade
		var exitTime int64
		if request.TrendMode == "supertrend_resonance" {
			trade, exitTime, err = resolveResonanceTrade(ctx, candles, trend, resonanceComponents, resonanceAddOnTrend, resonanceRiskTrend, index, entryResult, request.FeeBps)
		} else {
			trade, exitTime, err = resolveTrade(ctx, request.Symbol, candles, trend, index, ticks, entryResult, request.TargetR, request.FeeBps, request.ExitMode, reversalReason, loadTicks)
		}
		if err != nil {
			return MonthlyResult{}, err
		}
		if trade.EntryPrice == 0 || exitTime == 0 {
			continue
		}
		result.Trades = append(result.Trades, trade)
		lastExit = exitTime
	}
	return result.finalizeTrades()
}

func runTrendFollowingEntry(direction string, atr float64, candle domain.Candle) Result {
	result := Result{
		Status: "triggered", Direction: direction, StartTime: candle.OpenTime,
		ActivatedAt: candle.OpenTime, Deadline: candle.CloseTime, EntryTime: candle.OpenTime,
		EntryPrice: candle.Open, Events: []Event{{Timestamp: candle.OpenTime, Price: candle.Open, Type: "trend_confirmed"}},
	}
	result.ExtremePrice = candle.Open - atr
	if direction == "short" {
		result.ExtremePrice = candle.Open + atr
	}
	return result
}

func runSupertrendLimitEntry(direction string, line, atr float64, candle domain.Candle) Result {
	result := Result{
		Status: "not_activated", Direction: direction, StartTime: candle.OpenTime,
		Deadline: candle.CloseTime, Events: make([]Event, 0, 1),
	}
	filled := direction == "long" && candle.Low <= line || direction == "short" && candle.High >= line
	if !filled {
		return result
	}
	result.Status = "triggered"
	result.ActivatedAt = candle.OpenTime
	result.EntryTime = candle.OpenTime
	result.EntryPrice = line
	result.ExtremePrice = line - atr
	if direction == "short" {
		result.ExtremePrice = line + atr
	}
	result.Events = append(result.Events, Event{Timestamp: candle.OpenTime, Price: line, Type: "limit_filled"})
	return result
}

func entryBeyondSupertrend(direction string, entryPrice, supertrendLine float64) bool {
	return direction == "long" && entryPrice < supertrendLine ||
		direction == "short" && entryPrice > supertrendLine
}

func resolveTrade(ctx context.Context, symbol string, candles []domain.Candle, trend []trendPoint, entryIndex int, entryTicks []domain.Tick, entry Result, targetR, feeBps float64, exitMode, reversalReason string, loadTicks TickLoader) (MonthlyTrade, int64, error) {
	risk := math.Abs(entry.EntryPrice - entry.ExtremePrice)
	if risk <= 0 || !finite(risk) {
		return MonthlyTrade{}, 0, nil
	}
	direction := strings.ToLower(entry.Direction)
	stop := entry.ExtremePrice
	target := entry.EntryPrice + targetR*risk
	if direction == "short" {
		target = entry.EntryPrice - targetR*risk
	}
	trade := MonthlyTrade{
		CandleOpenTime: candles[entryIndex].OpenTime, Direction: direction, EntryTime: entry.EntryTime,
		EntryPrice: entry.EntryPrice, ExtremePrice: entry.ExtremePrice, StopPrice: stop, TargetPrice: target,
		FillCount: 1,
	}
	if exitMode == "candle_close" {
		candle := candles[entryIndex]
		return finishTrade(trade, candle.CloseTime, candle.Close, "candle_close", risk, feeBps), candle.CloseTime, nil
	}
	if exitMode == "trend_reversal" {
		if trendExitConfirmed(trend[entryIndex].direction, trend[entryIndex-1].direction, reversalReason) {
			candle := candles[entryIndex]
			return finishTrade(trade, candle.CloseTime, candle.Close, reversalReason, risk, feeBps), candle.CloseTime, nil
		}
		for index := entryIndex + 1; index < len(candles); index++ {
			if err := ctx.Err(); err != nil {
				return MonthlyTrade{}, 0, err
			}
			if trendExitConfirmed(trend[index].direction, trend[entryIndex-1].direction, reversalReason) {
				candle := candles[index]
				return finishTrade(trade, candle.CloseTime, candle.Close, reversalReason, risk, feeBps), candle.CloseTime, nil
			}
		}
		last := candles[len(candles)-1]
		return finishTrade(trade, last.CloseTime, last.Close, "end_of_data", risk, feeBps), last.CloseTime, nil
	}
	if exit, ok := firstTickExit(entryTicks, entry.EntryTime, stop, target, direction); ok {
		return finishTrade(trade, exit.Timestamp, exit.Price, exit.Type, risk, feeBps), exit.Timestamp, nil
	}
	if trend[entryIndex].direction != 0 && trend[entryIndex].direction != trend[entryIndex-1].direction {
		candle := candles[entryIndex]
		return finishTrade(trade, candle.CloseTime, candle.Close, reversalReason, risk, feeBps), candle.CloseTime, nil
	}
	for index := entryIndex + 1; index < len(candles); index++ {
		if err := ctx.Err(); err != nil {
			return MonthlyTrade{}, 0, err
		}
		candle := candles[index]
		stopHit, targetHit := candleTouches(candle, stop, target, direction)
		if stopHit && targetHit {
			ticks, err := loadTicks(ctx, symbol, candle.OpenTime, candle.CloseTime)
			if err != nil {
				return MonthlyTrade{}, 0, err
			}
			if exit, ok := firstTickExit(ticks, candle.OpenTime, stop, target, direction); ok {
				return finishTrade(trade, exit.Timestamp, exit.Price, exit.Type, risk, feeBps), exit.Timestamp, nil
			}
		} else if stopHit {
			return finishTrade(trade, candle.CloseTime, stop, "stop", risk, feeBps), candle.CloseTime, nil
		} else if targetHit {
			return finishTrade(trade, candle.CloseTime, target, "target", risk, feeBps), candle.CloseTime, nil
		}
		// The current candle can be the first reversal candle. It was traded using
		// the previous direction, and only this close is allowed to confirm exit.
		if trend[index].direction != 0 && trend[index].direction != trend[entryIndex-1].direction {
			return finishTrade(trade, candle.CloseTime, candle.Close, reversalReason, risk, feeBps), candle.CloseTime, nil
		}
	}
	last := candles[len(candles)-1]
	return finishTrade(trade, last.CloseTime, last.Close, "end_of_data", risk, feeBps), last.CloseTime, nil
}

type resonanceFill struct {
	entryTime    int64
	entryPrice   float64
	riskDistance float64
	riskShare    float64
}

func resolveResonanceTrade(
	ctx context.Context,
	candles []domain.Candle,
	consensus []trendPoint,
	components [][]trendPoint,
	addOnTrend, riskTrend []trendPoint,
	entryIndex int,
	entry Result,
	feeBps float64,
) (MonthlyTrade, int64, error) {
	directionName := strings.ToLower(entry.Direction)
	direction := 1
	if directionName == "short" {
		direction = -1
	}
	if entryIndex == 0 || riskTrend[entryIndex-1].direction != direction {
		return MonthlyTrade{}, 0, nil
	}
	entryRiskLine := riskTrend[entryIndex-1].line
	entryRisk := math.Abs(entry.EntryPrice - entryRiskLine)
	if entryRisk <= 0 || !finite(entryRisk) {
		return MonthlyTrade{}, 0, nil
	}
	fills := []resonanceFill{{
		entryTime: entry.EntryTime, entryPrice: entry.EntryPrice,
		riskDistance: entryRisk, riskShare: 0.5,
	}}
	trade := MonthlyTrade{
		CandleOpenTime: candles[entryIndex].OpenTime, Direction: directionName,
		EntryTime: entry.EntryTime, EntryPrice: entry.EntryPrice,
		ExtremePrice: entryRiskLine, StopPrice: entryRiskLine, FillCount: 1,
	}
	for index := entryIndex; index < len(candles); index++ {
		if err := ctx.Err(); err != nil {
			return MonthlyTrade{}, 0, err
		}
		candle := candles[index]
		if len(fills) == 1 && index >= 2 &&
			consensus[index-1].direction == direction &&
			resonancePnLR(fills, candles[index-1].Close, direction, feeBps) > 0 &&
			resonanceLinesAdvancing(components, index-2, index-1, direction) {
			addOnPrice := candle.Open
			addOnRisk := math.Abs(addOnPrice - riskTrend[index-1].line)
			if addOnRisk > 0 && finite(addOnRisk) {
				fills = append(fills, resonanceFill{
					entryTime: candle.OpenTime, entryPrice: addOnPrice,
					riskDistance: addOnRisk, riskShare: 0.5,
				})
				trade.FillCount = 2
				trade.AddOnTime = candle.OpenTime
				trade.AddOnPrice = addOnPrice
				trade.AddOnReason = "profit_trend_continuation"
			}
		}
		if len(fills) == 1 && index > 0 &&
			consensus[index-1].direction == direction && addOnTrend[index-1].direction == direction &&
			riskTrend[index-1].direction == direction {
			addOnPrice := addOnTrend[index-1].line
			addOnRisk := math.Abs(addOnPrice - riskTrend[index-1].line)
			isLosingAtAddOn := resonancePnLR(fills, addOnPrice, direction, feeBps) < 0
			touched := direction == 1 && candle.Low <= addOnPrice || direction == -1 && candle.High >= addOnPrice
			if isLosingAtAddOn && touched && addOnRisk > 0 && finite(addOnRisk) {
				fills = append(fills, resonanceFill{
					entryTime: candle.OpenTime, entryPrice: addOnPrice,
					riskDistance: addOnRisk, riskShare: 0.5,
				})
				trade.FillCount = 2
				trade.AddOnTime = candle.OpenTime
				trade.AddOnPrice = addOnPrice
				trade.AddOnReason = "loss_2618_touch"
			}
		}

		if riskTrend[index].direction != direction {
			return finishResonanceTrade(trade, fills, candle.CloseTime, candle.Close, "resonance_risk_reversal", direction, feeBps), candle.CloseTime, nil
		}
		if consensus[index].direction != direction && resonancePnLR(fills, candle.Close, direction, feeBps) > 0 {
			return finishResonanceTrade(trade, fills, candle.CloseTime, candle.Close, "resonance_break_profit", direction, feeBps), candle.CloseTime, nil
		}
	}
	last := candles[len(candles)-1]
	return finishResonanceTrade(trade, fills, last.CloseTime, last.Close, "end_of_data", direction, feeBps), last.CloseTime, nil
}

func resonanceLinesAdvancing(components [][]trendPoint, previousIndex, currentIndex, direction int) bool {
	if len(components) != len(resonanceMultipliers) || previousIndex < 0 || currentIndex <= previousIndex {
		return false
	}
	for _, component := range components {
		if currentIndex >= len(component) || component[previousIndex].direction != direction || component[currentIndex].direction != direction {
			return false
		}
		previousLine, currentLine := component[previousIndex].line, component[currentIndex].line
		if !finite(previousLine) || !finite(currentLine) || direction == 1 && currentLine <= previousLine || direction == -1 && currentLine >= previousLine {
			return false
		}
	}
	return true
}

func resonancePnLR(fills []resonanceFill, exitPrice float64, direction int, feeBps float64) float64 {
	feeRate := feeBps / 10_000
	pnlR := 0.0
	for _, fill := range fills {
		if fill.riskDistance <= 0 || !finite(fill.riskDistance) {
			continue
		}
		legPnL := float64(direction)*(exitPrice-fill.entryPrice) - feeRate*(fill.entryPrice+exitPrice)
		pnlR += fill.riskShare * legPnL / fill.riskDistance
	}
	return pnlR
}

func finishResonanceTrade(trade MonthlyTrade, fills []resonanceFill, exitTime int64, exitPrice float64, reason string, direction int, feeBps float64) MonthlyTrade {
	trade.ExitTime = exitTime
	trade.ExitPrice = exitPrice
	trade.ExitReason = reason
	trade.PnLR = resonancePnLR(fills, exitPrice, direction, feeBps)
	return trade
}

func trendExitConfirmed(currentDirection, entryDirection int, reversalReason string) bool {
	if reversalReason == "supertrend_resonance_break" {
		return currentDirection != entryDirection
	}
	return currentDirection != 0 && currentDirection != entryDirection
}

type tickExit struct {
	Timestamp int64
	Price     float64
	Type      string
}

func firstTickExit(ticks []domain.Tick, start int64, stop, target float64, direction string) (tickExit, bool) {
	for _, tick := range ticks {
		if tick.Timestamp < start {
			continue
		}
		if direction == "long" {
			if tick.Price <= stop {
				return tickExit{tick.Timestamp, stop, "stop"}, true
			}
			if tick.Price >= target {
				return tickExit{tick.Timestamp, target, "target"}, true
			}
		} else {
			if tick.Price >= stop {
				return tickExit{tick.Timestamp, stop, "stop"}, true
			}
			if tick.Price <= target {
				return tickExit{tick.Timestamp, target, "target"}, true
			}
		}
	}
	return tickExit{}, false
}

func candleTouches(candle domain.Candle, stop, target float64, direction string) (bool, bool) {
	if direction == "long" {
		return candle.Low <= stop, candle.High >= target
	}
	return candle.High >= stop, candle.Low <= target
}

func finishTrade(trade MonthlyTrade, exitTime int64, exitPrice float64, reason string, risk, feeBps float64) MonthlyTrade {
	direction := 1.0
	if trade.Direction == "short" {
		direction = -1
	}
	fees := (feeBps / 10000) * (trade.EntryPrice + exitPrice)
	trade.ExitTime = exitTime
	trade.ExitPrice = exitPrice
	trade.ExitReason = reason
	trade.PnLR = (direction*(exitPrice-trade.EntryPrice) - fees) / risk
	return trade
}

func calculateMetrics(trades []MonthlyTrade, reportStart, reportEnd int64, metrics MonthlyMetrics) MonthlyMetrics {
	metrics.TradeCount = len(trades)
	if len(trades) == 0 {
		return metrics
	}
	var winSum, lossSum, total float64
	daily := make(map[string]float64)
	for _, trade := range trades {
		if trade.FillCount > 1 {
			metrics.AddOnCount++
		}
		total += trade.PnLR
		daily[time.UnixMilli(trade.ExitTime).UTC().Format("2006-01-02")] += trade.PnLR
		if trade.PnLR > 0 {
			metrics.WinCount++
			winSum += trade.PnLR
		} else if trade.PnLR < 0 {
			metrics.LossCount++
			lossSum += trade.PnLR
		}
	}
	metrics.WinRate = float64(metrics.WinCount) / float64(metrics.TradeCount)
	if metrics.WinCount > 0 {
		metrics.AvgWinR = winSum / float64(metrics.WinCount)
	}
	if metrics.LossCount > 0 {
		metrics.AvgLossR = lossSum / float64(metrics.LossCount)
	}
	if metrics.AvgLossR < 0 {
		metrics.PayoffRatio = metrics.AvgWinR / math.Abs(metrics.AvgLossR)
	}
	if lossSum < 0 {
		metrics.ProfitFactor = winSum / math.Abs(lossSum)
	}
	metrics.ExpectancyR = total / float64(metrics.TradeCount)
	metrics.TotalR = total
	startDay := time.UnixMilli(reportStart).UTC().Truncate(24 * time.Hour)
	endDay := time.UnixMilli(reportEnd).UTC().Truncate(24 * time.Hour)
	dailyValues := make([]float64, 0)
	for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
		dailyValues = append(dailyValues, daily[day.Format("2006-01-02")])
	}
	metrics.TradingDays = len(dailyValues)
	if len(dailyValues) > 1 {
		mean := 0.0
		for _, value := range dailyValues {
			mean += value
		}
		mean /= float64(len(dailyValues))
		variance := 0.0
		for _, value := range dailyValues {
			variance += (value - mean) * (value - mean)
		}
		stddev := math.Sqrt(variance / float64(len(dailyValues)-1))
		if stddev > 0 {
			metrics.Sharpe = mean / stddev * math.Sqrt(365)
		}
	}
	equity, peak := 0.0, 0.0
	for _, trade := range trades {
		equity += trade.PnLR
		if equity > peak {
			peak = equity
		}
		if drawdown := peak - equity; drawdown > metrics.MaxDrawdownR {
			metrics.MaxDrawdownR = drawdown
		}
	}
	return metrics
}

func (result MonthlyResult) finalizeTrades() (MonthlyResult, error) {
	if result.UsePeakEquitySizing || result.CapitalDecay != nil {
		if err := result.applyEquitySizing(); err != nil {
			return MonthlyResult{}, err
		}
	}
	result.Metrics = calculateMetrics(result.Trades, result.ReportStart, result.ReportEnd, result.Metrics)
	return result, nil
}

func (result *MonthlyResult) applyEquitySizing() error {
	if result.CapitalDecay != nil {
		result.LossStreakMultiplier = 1
		result.LossStreakMaxMultiplier = nil
	}
	lossMultiplier := math.Max(1, result.LossStreakMultiplier)
	maxMultiplier := math.Inf(1)
	if result.LossStreakMaxMultiplier != nil {
		maxMultiplier = *result.LossStreakMaxMultiplier
	}
	initial := result.InitialCapital
	equity, peak := initial, initial
	metrics := &result.Metrics
	consecutiveLosses := 0
	for index := range result.Trades {
		trade := &result.Trades[index]
		capitalBase := peak
		if decay := result.CapitalDecay; decay != nil {
			capitalBase = equity
			if equity > initial {
				capitalBase = initial + (equity-initial)*(1-*decay)
			}
		}
		riskBudget := capitalBase * result.RiskFraction * math.Min(maxMultiplier, math.Pow(lossMultiplier, float64(consecutiveLosses)))
		pnl := trade.PnLR * riskBudget
		equity += pnl
		if !finite(riskBudget) || !finite(equity) || !finite(peak-equity) {
			return errors.New("position sizing exceeds the numeric range")
		}
		if pnl < 0 {
			consecutiveLosses++
		} else {
			consecutiveLosses = 0
		}
		if equity > peak {
			peak = equity
		}
		trade.RiskBudget = riskBudget
		trade.PnL = pnl
		trade.EquityAfter = equity
		trade.PeakAfter = peak
		drawdown := peak - equity
		if drawdown > metrics.MaxDrawdown {
			metrics.MaxDrawdown = drawdown
		}
		if peak > 0 && drawdown/peak > metrics.MaxDrawdownPct {
			metrics.MaxDrawdownPct = drawdown / peak
		}
		if result.CapitalDecay != nil && equity <= 0 {
			result.Trades = result.Trades[:index+1]
			metrics.ActivatedCount = len(result.Trades)
			metrics.TriggeredCount = len(result.Trades)
			break
		}
	}
	metrics.InitialCapital = initial
	metrics.FinalEquity = equity
	metrics.PeakEquity = peak
	metrics.NetProfit = equity - initial
	metrics.ReturnPct = metrics.NetProfit / initial
	return nil
}

func atrSeries(candles []domain.Candle, period int) []float64 {
	result := make([]float64, len(candles))
	for index := range result {
		result[index] = math.NaN()
	}
	if len(candles) == 0 {
		return result
	}
	current := 0.0
	for index, candle := range candles {
		previousClose := candle.Close
		if index > 0 {
			previousClose = candles[index-1].Close
		}
		current = machannel.ATRStep(current, candle, previousClose, period, index == 0)
		if index >= period-1 {
			result[index] = current
		}
	}
	return result
}

func trendSeries(candles []domain.Candle, mode string, period int, multiplier float64) []trendPoint {
	if mode == "rolling_breakout" {
		return rollingBreakoutSeries(candles, period)
	}
	if mode == "supertrend_resonance" {
		return resonanceSeries(resonanceComponentSeries(candles)...)
	}
	return supertrendSeries(candles, period, multiplier)
}

func resonanceComponentSeries(candles []domain.Candle) [][]trendPoint {
	series := make([][]trendPoint, 0, len(resonanceMultipliers))
	for _, resonanceMultiplier := range resonanceMultipliers {
		series = append(series, supertrendSeries(candles, resonancePeriod, resonanceMultiplier))
	}
	return series
}

func resonanceSeries(series ...[]trendPoint) []trendPoint {
	if len(series) == 0 {
		return nil
	}
	result := make([]trendPoint, len(series[0]))
	for index := range result {
		direction := series[0][index].direction
		if direction == 0 {
			continue
		}
		lineSum := series[0][index].line
		aligned := true
		for seriesIndex := 1; seriesIndex < len(series); seriesIndex++ {
			if index >= len(series[seriesIndex]) || series[seriesIndex][index].direction != direction {
				aligned = false
				break
			}
			lineSum += series[seriesIndex][index].line
		}
		if aligned {
			result[index] = trendPoint{direction: direction, line: lineSum / float64(len(series))}
		}
	}
	return result
}

// rollingBreakoutSeries compares each candle's extremes with the preceding
// period's extremes. The new state is confirmed only after that candle closes,
// so callers trade it from the following candle. If both sides break in one
// OHLC candle, their order is unknowable and the existing state is preserved.
func rollingBreakoutSeries(candles []domain.Candle, period int) []trendPoint {
	result := make([]trendPoint, len(candles))
	direction := 0
	line := math.NaN()
	for index := period; index < len(candles); index++ {
		upper := candles[index-period].High
		lower := candles[index-period].Low
		for lookback := index - period + 1; lookback < index; lookback++ {
			upper = math.Max(upper, candles[lookback].High)
			lower = math.Min(lower, candles[lookback].Low)
		}

		previousDirection := direction
		breaksUpper := candles[index].High > upper
		breaksLower := candles[index].Low < lower
		if breaksUpper && !breaksLower {
			direction = 1
		} else if breaksLower && !breaksUpper {
			direction = -1
		}
		if direction == 0 {
			continue
		}
		if direction != previousDirection || !finite(line) {
			if direction == 1 {
				line = lower
			} else {
				line = upper
			}
		} else if direction == 1 {
			line = math.Max(line, lower)
		} else {
			line = math.Min(line, upper)
		}
		result[index] = trendPoint{direction: direction, line: line}
	}
	return result
}

func supertrendSeries(candles []domain.Candle, period int, multiplier float64) []trendPoint {
	atr := atrSeries(candles, period)
	result := make([]trendPoint, len(candles))
	direction := 1
	finalUpper, finalLower := 0.0, 0.0
	for index, candle := range candles {
		if !finite(atr[index]) {
			continue
		}
		middle := (candle.High + candle.Low) / 2
		basicUpper := middle + multiplier*atr[index]
		basicLower := middle - multiplier*atr[index]
		if index == 0 || result[index-1].direction == 0 {
			finalUpper, finalLower = basicUpper, basicLower
		} else {
			previous := candles[index-1]
			if basicUpper < finalUpper || previous.Close > finalUpper {
				finalUpper = basicUpper
			}
			if basicLower > finalLower || previous.Close < finalLower {
				finalLower = basicLower
			}
			if direction == -1 && candle.Close > finalUpper {
				direction = 1
			} else if direction == 1 && candle.Close < finalLower {
				direction = -1
			}
		}
		line := finalUpper
		if direction == 1 {
			line = finalLower
		}
		result[index] = trendPoint{direction: direction, line: line}
	}
	return result
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
