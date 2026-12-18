package backtest

import (
	"errors"
	"math"

	"coresatellite/backend/internal/domain"
)

type CapitalRequest struct {
	Symbol            string  `json:"symbol"`
	Interval          string  `json:"interval"`
	ReportStart       int64   `json:"reportStart"`
	ReportEnd         int64   `json:"reportEnd"`
	STPeriod          int     `json:"stPeriod"`
	STMultiplier      float64 `json:"stMultiplier"`
	ATRPeriod         int     `json:"atrPeriod"`
	StopATRMultiplier float64 `json:"stopAtrMultiplier"`
	InitialCapital    float64 `json:"initialCapital"`
	RiskFraction      float64 `json:"riskFraction"`
	FeeBps            float64 `json:"feeBps"`
}

type CapitalTrade struct {
	Direction   string        `json:"direction"`
	EntryTime   int64         `json:"entryTime"`
	EntryPrice  float64       `json:"entryPrice"`
	StopPrice   float64       `json:"stopPrice"`
	ExitTime    int64         `json:"exitTime"`
	ExitPrice   float64       `json:"exitPrice"`
	ExitReason  string        `json:"exitReason"`
	Quantity    float64       `json:"quantity"`
	RiskBudget  float64       `json:"riskBudget"`
	PnL         float64       `json:"pnl"`
	PnLR        float64       `json:"pnlR"`
	EquityAfter float64       `json:"equityAfter"`
	PeakAfter   float64       `json:"peakAfter"`
	FillCount   int           `json:"fillCount"`
	Fills       []CapitalFill `json:"fills"`
}

type CapitalFill struct {
	EntryTime     int64   `json:"entryTime"`
	EntryPrice    float64 `json:"entryPrice"`
	RiskReference float64 `json:"riskReference"`
	Quantity      float64 `json:"quantity"`
	RiskBudget    float64 `json:"riskBudget"`
}

type CapitalMetrics struct {
	TradeCount     int     `json:"tradeCount"`
	FillCount      int     `json:"fillCount"`
	AddOnCount     int     `json:"addOnCount"`
	WinCount       int     `json:"winCount"`
	LossCount      int     `json:"lossCount"`
	WinRate        float64 `json:"winRate"`
	AverageWin     float64 `json:"averageWin"`
	AverageLoss    float64 `json:"averageLoss"`
	PayoffRatio    float64 `json:"payoffRatio"`
	ProfitFactor   float64 `json:"profitFactor"`
	SharpeRatio    float64 `json:"sharpeRatio"`
	InitialCapital float64 `json:"initialCapital"`
	FinalEquity    float64 `json:"finalEquity"`
	PeakEquity     float64 `json:"peakEquity"`
	NetProfit      float64 `json:"netProfit"`
	ReturnPct      float64 `json:"returnPct"`
	MaxDrawdown    float64 `json:"maxDrawdown"`
	MaxDrawdownPct float64 `json:"maxDrawdownPct"`
	StoppedCount   int     `json:"stoppedCount"`
	ReversalCount  int     `json:"reversalCount"`
	EndOfDataCount int     `json:"endOfDataCount"`
	BreakevenCount int     `json:"breakevenCount"`
	Halted         bool    `json:"halted"`
	HaltReason     string  `json:"haltReason,omitempty"`
	HaltTime       int64   `json:"haltTime,omitempty"`
}

type CapitalResult struct {
	Symbol            string         `json:"symbol"`
	Interval          string         `json:"interval"`
	ReportStart       int64          `json:"reportStart"`
	ReportEnd         int64          `json:"reportEnd"`
	STPeriod          int            `json:"stPeriod"`
	STMultiplier      float64        `json:"stMultiplier"`
	ATRPeriod         int            `json:"atrPeriod"`
	StopATRMultiplier float64        `json:"stopAtrMultiplier"`
	RiskFraction      float64        `json:"riskFraction"`
	FeeBps            float64        `json:"feeBps"`
	Metrics           CapitalMetrics `json:"metrics"`
	Trades            []CapitalTrade `json:"trades"`
}

type openCapitalPosition struct {
	direction      int
	trend          int
	fills          []CapitalFill
	levels         map[int64]struct{}
	breakevenArmed bool
}

func RunCapital(candles []domain.Candle, request CapitalRequest) (CapitalResult, error) {
	if len(candles) < 2 {
		return CapitalResult{}, errors.New("at least two candles are required")
	}
	if request.ReportStart <= 0 || request.ReportEnd <= request.ReportStart {
		return CapitalResult{}, errors.New("invalid report time range")
	}
	if request.STPeriod < 2 || request.STMultiplier <= 0 || request.ATRPeriod < 2 || request.StopATRMultiplier <= 0 {
		return CapitalResult{}, errors.New("invalid indicator or stop parameters")
	}
	if request.InitialCapital <= 0 || request.RiskFraction <= 0 || request.RiskFraction >= 1 || request.FeeBps < 0 {
		return CapitalResult{}, errors.New("invalid capital, risk, or fee parameters")
	}

	trend := supertrendSeries(candles, request.STPeriod, request.STMultiplier)
	atr := atrSeries(candles, request.ATRPeriod)
	result := CapitalResult{
		Symbol: request.Symbol, Interval: request.Interval, ReportStart: request.ReportStart, ReportEnd: request.ReportEnd,
		STPeriod: request.STPeriod, STMultiplier: request.STMultiplier, ATRPeriod: request.ATRPeriod,
		StopATRMultiplier: request.StopATRMultiplier, RiskFraction: request.RiskFraction, FeeBps: request.FeeBps,
		Trades: make([]CapitalTrade, 0),
	}
	equity, peak := request.InitialCapital, request.InitialCapital
	feeRate := request.FeeBps / 10_000
	decisionTrend := 0
	blockedThisTrend := false
	halted := false
	haltReason := ""
	haltTime := int64(0)
	observationCount := 0
	var position *openCapitalPosition

	for index := 1; index < len(candles); index++ {
		candle := candles[index]
		if candle.OpenTime < request.ReportStart || candle.OpenTime > request.ReportEnd {
			continue
		}
		observationCount++
		previous := trend[index-1]
		if previous.direction == 0 || !finite(atr[index-1]) {
			continue
		}
		if decisionTrend != previous.direction {
			decisionTrend = previous.direction
			blockedThisTrend = false
		}
		if position != nil && position.breakevenArmed && len(position.fills) == 1 {
			breakeven := capitalBreakevenPrice(position.fills[0].EntryPrice, position.direction, feeRate)
			hit := position.direction == 1 && candle.Low <= breakeven ||
				position.direction == -1 && candle.High >= breakeven
			if hit {
				exitPrice := breakeven
				if position.direction == 1 && candle.Open < breakeven || position.direction == -1 && candle.Open > breakeven {
					exitPrice = candle.Open
				}
				trade := closeCapitalPosition(position, candle.OpenTime, exitPrice, "breakeven", equity, peak, feeRate)
				equity, peak = trade.EquityAfter, trade.PeakAfter
				result.Trades = append(result.Trades, trade)
				position = nil
				blockedThisTrend = true
			}
		}
		if !halted && !blockedThisTrend && (position == nil || position.direction == previous.direction) {
			touched := previous.direction == 1 && candle.Low <= previous.line ||
				previous.direction == -1 && candle.High >= previous.line
			if touched && (position == nil || canAddCapitalFill(position, previous.line, feeRate)) {
				entry := previous.line
				riskReference := entry - request.StopATRMultiplier*atr[index-1]
				if previous.direction == -1 {
					riskReference = entry + request.StopATRMultiplier*atr[index-1]
				}
				riskBudget := peak * request.RiskFraction
				if riskBudget > equity {
					halted = true
					haltReason = "risk_budget_exceeds_available_equity"
					haltTime = candle.OpenTime
				} else {
					riskPerUnit := math.Abs(entry-riskReference) + feeRate*(entry+riskReference)
					if riskPerUnit > 0 {
						if position == nil {
							position = &openCapitalPosition{
								direction: previous.direction, trend: previous.direction,
								fills: make([]CapitalFill, 0, 4), levels: make(map[int64]struct{}),
							}
						}
						fill := CapitalFill{
							EntryTime: candle.OpenTime, EntryPrice: entry, RiskReference: riskReference,
							Quantity: riskBudget / riskPerUnit, RiskBudget: riskBudget,
						}
						position.fills = append(position.fills, fill)
						position.levels[capitalLevelKey(entry)] = struct{}{}
					}
				}
			}
		}
		if position == nil {
			continue
		}

		if trend[index].direction != 0 && trend[index].direction != position.trend {
			trade := closeCapitalPosition(position, candle.CloseTime, candle.Close, "supertrend_reversal", equity, peak, feeRate)
			equity, peak = trade.EquityAfter, trade.PeakAfter
			result.Trades = append(result.Trades, trade)
			position = nil
			if halted {
				break
			}
		} else if len(position.fills) == 1 && openCapitalPnL(position, candle.Close, feeRate) > 0 {
			position.breakevenArmed = true
		}
	}
	if position != nil {
		last := candles[len(candles)-1]
		trade := closeCapitalPosition(position, last.CloseTime, last.Close, "end_of_data", equity, peak, feeRate)
		result.Trades = append(result.Trades, trade)
	}
	result.Metrics = calculateCapitalMetrics(result.Trades, request.InitialCapital, observationCount)
	result.Metrics.Halted = halted
	result.Metrics.HaltReason = haltReason
	result.Metrics.HaltTime = haltTime
	return result, nil
}

func closeCapitalPosition(position *openCapitalPosition, exitTime int64, exitPrice float64, reason string, equity, peak, feeRate float64) CapitalTrade {
	pnl, quantity, riskBudget, weightedEntry, weightedReference := 0.0, 0.0, 0.0, 0.0, 0.0
	for _, fill := range position.fills {
		pnl += float64(position.direction)*(exitPrice-fill.EntryPrice)*fill.Quantity -
			feeRate*(fill.EntryPrice+exitPrice)*fill.Quantity
		quantity += fill.Quantity
		riskBudget += fill.RiskBudget
		weightedEntry += fill.EntryPrice * fill.Quantity
		weightedReference += fill.RiskReference * fill.Quantity
	}
	entryPrice, riskReference := 0.0, 0.0
	if quantity > 0 {
		entryPrice = weightedEntry / quantity
		riskReference = weightedReference / quantity
	}
	equity += pnl
	if equity > peak {
		peak = equity
	}
	return CapitalTrade{
		Direction: directionName(position.direction), EntryTime: position.fills[0].EntryTime, EntryPrice: entryPrice,
		StopPrice: riskReference, ExitTime: exitTime, ExitPrice: exitPrice, ExitReason: reason,
		Quantity: quantity, RiskBudget: riskBudget, PnL: pnl, PnLR: pnl / riskBudget,
		EquityAfter: equity, PeakAfter: peak, FillCount: len(position.fills), Fills: append([]CapitalFill(nil), position.fills...),
	}
}

func canAddCapitalFill(position *openCapitalPosition, price, feeRate float64) bool {
	if len(position.fills) == 0 {
		return true
	}
	if _, exists := position.levels[capitalLevelKey(price)]; exists {
		return false
	}
	last := position.fills[len(position.fills)-1].EntryPrice
	if position.direction == 1 && price <= last || position.direction == -1 && price >= last {
		return false
	}
	return openCapitalPnL(position, price, feeRate) > 0
}

func openCapitalPnL(position *openCapitalPosition, price, feeRate float64) float64 {
	pnl := 0.0
	for _, fill := range position.fills {
		pnl += float64(position.direction)*(price-fill.EntryPrice)*fill.Quantity -
			feeRate*(fill.EntryPrice+price)*fill.Quantity
	}
	return pnl
}

func capitalLevelKey(price float64) int64 {
	return int64(math.Round(price * 1e8))
}

func capitalBreakevenPrice(entryPrice float64, direction int, feeRate float64) float64 {
	if direction == 1 {
		return entryPrice * (1 + feeRate) / (1 - feeRate)
	}
	return entryPrice * (1 - feeRate) / (1 + feeRate)
}

func calculateCapitalMetrics(trades []CapitalTrade, initialCapital float64, observationCount int) CapitalMetrics {
	metrics := CapitalMetrics{TradeCount: len(trades), InitialCapital: initialCapital, FinalEquity: initialCapital, PeakEquity: initialCapital}
	var grossProfit, grossLoss float64
	returns := make([]float64, 0, len(trades))
	previousEquity := initialCapital
	peak, maximumDrawdown, maximumDrawdownPct := initialCapital, 0.0, 0.0
	for _, trade := range trades {
		metrics.FillCount += trade.FillCount
		metrics.FinalEquity = trade.EquityAfter
		if previousEquity > 0 {
			returns = append(returns, trade.PnL/previousEquity)
		}
		previousEquity = trade.EquityAfter
		metrics.PeakEquity = math.Max(metrics.PeakEquity, trade.PeakAfter)
		peak = math.Max(peak, trade.PeakAfter)
		drawdown := peak - trade.EquityAfter
		if drawdown > maximumDrawdown {
			maximumDrawdown = drawdown
		}
		if peak > 0 && drawdown/peak > maximumDrawdownPct {
			maximumDrawdownPct = drawdown / peak
		}
		pnlTolerance := 1e-9 * math.Max(1, trade.RiskBudget)
		if trade.PnL > pnlTolerance {
			metrics.WinCount++
			grossProfit += trade.PnL
		} else if trade.PnL < -pnlTolerance {
			metrics.LossCount++
			grossLoss += trade.PnL
		}
		switch trade.ExitReason {
		case "stop":
			metrics.StoppedCount++
		case "supertrend_reversal":
			metrics.ReversalCount++
		case "end_of_data":
			metrics.EndOfDataCount++
		case "breakeven":
			metrics.BreakevenCount++
		}
	}
	metrics.AddOnCount = metrics.FillCount - metrics.TradeCount
	if metrics.TradeCount > 0 {
		metrics.WinRate = float64(metrics.WinCount) / float64(metrics.TradeCount)
	}
	if metrics.WinCount > 0 {
		metrics.AverageWin = grossProfit / float64(metrics.WinCount)
	}
	if metrics.LossCount > 0 {
		metrics.AverageLoss = grossLoss / float64(metrics.LossCount)
		metrics.ProfitFactor = grossProfit / math.Abs(grossLoss)
		metrics.PayoffRatio = metrics.AverageWin / math.Abs(metrics.AverageLoss)
	}
	metrics.NetProfit = metrics.FinalEquity - initialCapital
	metrics.ReturnPct = metrics.NetProfit / initialCapital
	metrics.MaxDrawdown = maximumDrawdown
	metrics.MaxDrawdownPct = maximumDrawdownPct
	if observationCount > 1 && len(returns) > 0 {
		mean := 0.0
		for _, value := range returns {
			mean += value
		}
		mean /= float64(observationCount)
		variance := 0.0
		for _, value := range returns {
			delta := value - mean
			variance += delta * delta
		}
		variance += float64(observationCount-len(returns)) * mean * mean
		stddev := math.Sqrt(variance / float64(observationCount-1))
		if stddev > 0 {
			metrics.SharpeRatio = mean / stddev * math.Sqrt(6*365)
		}
	}
	return metrics
}

func directionName(direction int) string {
	if direction == 1 {
		return "long"
	}
	return "short"
}
