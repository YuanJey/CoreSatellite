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

const (
	EMA7SmoothedMultiAssetTrendMode = "ema7_smoothed_multi_all_in"
	multiAsset15mMS                 = int64(15 * time.Minute / time.Millisecond)
	multiAssetDayMS                 = int64(24 * time.Hour / time.Millisecond)
	multiAssetBarsPerDay            = int(multiAssetDayMS / multiAsset15mMS)
	MultiAssetCommonStartMS         = int64(1672531200000) // 2023-01-01T00:00:00Z
	MultiAssetCommonEndMS           = int64(1795996799999) // 2026-11-29T23:59:59.999Z
)

// MultiAssetSymbols 定义多币种全仓回测的固定标的顺序，首项 BTCUSDT 为同向平仓联动锚定标的。
var MultiAssetSymbols = []string{"BTCUSDT", "ETHUSDT", "SOLUSDT"}

type multiPending struct {
	dir       string
	stop, atr float64
}

type multiPosition struct {
	trade                        MonthlyTrade
	stop, initialRisk, riskBudget float64
}

// RunMultiAssetEMA7Smoothed 执行 BTC/ETH/SOL 三币种全仓共享资金池、15m 日内对齐与 BTC 同向平仓联动的 EMA7 平滑线止损回测。
func RunMultiAssetEMA7Smoothed(ctx context.Context, series map[string][]domain.Candle, request MonthlyRequest) (MonthlyResult, error) {
	if request.FeeBps < 0 {
		return MonthlyResult{}, errors.New("feeBps 不能为负数")
	}
	if decay := request.CapitalDecay; decay != nil && (!finite(*decay) || *decay < 0 || *decay > 1) {
		return MonthlyResult{}, errors.New("资金衰减系数必须介于 0 和 1")
	}
	usesCapitalSizing := request.UsePeakEquitySizing || request.CapitalDecay != nil
	if usesCapitalSizing && (!finite(request.InitialCapital) || !finite(request.RiskFraction) ||
		request.InitialCapital <= 0 || request.RiskFraction <= 0 || request.RiskFraction >= 1) {
		return MonthlyResult{}, errors.New("全仓资金定仓需要大于 0 的初始资金及介于 0 和 1 之间的总风险比例")
	}

	lossStreakMultiplier := 1.0
	if request.CapitalDecay == nil && request.LossStreakMultiplier != nil {
		lossStreakMultiplier = *request.LossStreakMultiplier
		if !finite(lossStreakMultiplier) || lossStreakMultiplier < 1 {
			return MonthlyResult{}, errors.New("连亏仓位乘数须大于或等于 1")
		}
		if lossStreakMultiplier > 1 && !request.UsePeakEquitySizing {
			return MonthlyResult{}, errors.New("连亏仓位乘数需要启用历史峰值定仓")
		}
	}
	maxMultiplier := math.Inf(1)
	if cap := request.LossStreakMaxMultiplier; request.CapitalDecay == nil && cap != nil {
		if !finite(*cap) || *cap < 1 {
			return MonthlyResult{}, errors.New("连亏仓位上限须大于或等于 1")
		}
		if !request.UsePeakEquitySizing {
			return MonthlyResult{}, errors.New("连亏仓位上限需要启用历史峰值定仓")
		}
		maxMultiplier = *cap
	}

	// 第 1 步：校验三币种 15m K 线连续性并自动提取完整 UTC 日公共重叠窗口
	var commonStart int64 = 0
	var commonEnd int64 = math.MaxInt64
	firstAlignedIdx := make(map[string]int, len(MultiAssetSymbols))
	for _, sym := range MultiAssetSymbols {
		bars := series[sym]
		if len(bars) < multiAssetBarsPerDay*19 {
			return MonthlyResult{}, fmt.Errorf("%s 15m 数据不足 19 个完整 UTC 日", sym)
		}
		for i, bar := range bars {
			if bar.OpenTime%multiAsset15mMS != 0 || bar.CloseTime != bar.OpenTime+multiAsset15mMS-1 ||
				(i > 0 && bar.OpenTime != bars[i-1].CloseTime+1) {
				return MonthlyResult{}, fmt.Errorf("%s 需要按 UTC 对齐且连续无缺口的 15m K 线", sym)
			}
			if bar.Low <= 0 || bar.Low > min(bar.Open, bar.Close) || bar.High < max(bar.Open, bar.Close) {
				return MonthlyResult{}, fmt.Errorf("%s 发现无效的 15m K 线价格", sym)
			}
		}
		first := 0
		for first < len(bars) && bars[first].OpenTime%multiAssetDayMS != 0 {
			first++
		}
		usable := ((len(bars) - first) / multiAssetBarsPerDay) * multiAssetBarsPerDay
		if usable < multiAssetBarsPerDay*19 {
			return MonthlyResult{}, fmt.Errorf("%s 完整 UTC 日线不足 19 根", sym)
		}
		last := first + usable - 1
		firstAlignedIdx[sym] = first
		if bars[first].OpenTime > commonStart {
			commonStart = bars[first].OpenTime
		}
		if bars[last].CloseTime < commonEnd {
			commonEnd = bars[last].CloseTime
		}
	}
	if commonEnd <= commonStart || (commonEnd+1-commonStart)%multiAssetDayMS != 0 {
		return MonthlyResult{}, errors.New("三币种 15m 数据集不存在有效的公共完整 UTC 日窗口")
	}

	totalBars := int((commonEnd + 1 - commonStart) / multiAsset15mMS)
	totalDays := totalBars / multiAssetBarsPerDay
	if totalDays < 19 {
		return MonthlyResult{}, errors.New("三币种公共重叠区间不足 19 个完整 UTC 日")
	}

	aligned15m := make(map[string][]domain.Candle, len(MultiAssetSymbols))
	daily := make(map[string][]domain.Candle, len(MultiAssetSymbols))
	levelsAtClose := make(map[string]func(int) (channelClose, bool), len(MultiAssetSymbols))
	for _, sym := range MultiAssetSymbols {
		bars := series[sym]
		baseIdx := firstAlignedIdx[sym]
		offset := baseIdx + int((commonStart-bars[baseIdx].OpenTime)/multiAsset15mMS)
		slice := bars[offset : offset+totalBars]
		if slice[0].OpenTime != commonStart || slice[len(slice)-1].CloseTime != commonEnd {
			return MonthlyResult{}, fmt.Errorf("%s 15m 时间轴与公共窗口未对齐", sym)
		}
		aligned15m[sym] = slice
		dayBars := aggregateUTCChannelCandles(slice, multiAsset15mMS, multiAssetDayMS)
		if len(dayBars) != totalDays {
			return MonthlyResult{}, fmt.Errorf("%s 聚合 UTC 日线数量异常", sym)
		}
		daily[sym] = dayBars
		levelsAtClose[sym] = ema7LevelsAtClose(dayBars, true)
	}

	reportStart, reportEnd := request.ReportStart, request.ReportEnd
	if reportEnd <= 0 || reportEnd > commonEnd {
		reportEnd = commonEnd
	}
	if reportStart <= 0 || reportStart < commonStart {
		reportStart = commonStart
	}
	if reportEnd <= reportStart {
		return MonthlyResult{}, errors.New("多币种回测报告时间范围无效")
	}

	result := MonthlyResult{
		Symbol:                  "BTC+ETH+SOL",
		Interval:                "1d",
		ReportStart:             reportStart,
		ReportEnd:               reportEnd,
		STPeriod:                7,
		STMultiplier:            request.STMultiplier,
		ATRPeriod:               maChannelATRPeriod,
		TargetR:                 request.TargetR,
		FeeBps:                  request.FeeBps,
		ExitMode:                "ma_channel_stop",
		EntryMode:               "trend_following",
		TrendMode:               EMA7SmoothedMultiAssetTrendMode,
		UsePeakEquitySizing:     request.UsePeakEquitySizing && request.CapitalDecay == nil,
		CapitalDecay:            request.CapitalDecay,
		InitialCapital:          request.InitialCapital,
		RiskFraction:            request.RiskFraction,
		Trades:                  make([]MonthlyTrade, 0),
		LossStreakMultiplier:    lossStreakMultiplier,
		LossStreakMaxMultiplier: request.LossStreakMaxMultiplier,
	}
	if result.CapitalDecay != nil {
		result.LossStreakMultiplier = 1
		result.LossStreakMaxMultiplier = nil
	}

	active := make(map[string]*multiPosition, len(MultiAssetSymbols))
	pending := make(map[string]multiPending, len(MultiAssetSymbols))
	losses := make(map[string]int, len(MultiAssetSymbols))
	equity, peak := request.InitialCapital, request.InitialCapital
	perAssetRisk := request.RiskFraction / float64(len(MultiAssetSymbols))
	halted := false

	settle := func(sym string, exitTime int64, exitPrice float64, reason string) error {
		pos := active[sym]
		if pos == nil {
			return nil
		}
		active[sym] = nil
		closed := finishTrade(pos.trade, exitTime, exitPrice, reason, pos.initialRisk, result.FeeBps)
		closed.Symbol = sym
		if usesCapitalSizing {
			pnl := closed.PnLR * pos.riskBudget
			equity += pnl
			if !finite(pnl) || !finite(equity) || !finite(peak-equity) {
				return errors.New("多币种全仓定仓超出数值有效范围")
			}
			if pnl < 0 {
				losses[sym]++
			} else {
				losses[sym] = 0
			}
			if equity > peak {
				peak = equity
			}
			closed.RiskBudget = pos.riskBudget
			closed.PnL = pnl
			closed.EquityAfter = equity
			closed.PeakAfter = peak
			drawdown := peak - equity
			if drawdown > result.Metrics.MaxDrawdown {
				result.Metrics.MaxDrawdown = drawdown
			}
			if peak > 0 && drawdown/peak > result.Metrics.MaxDrawdownPct {
				result.Metrics.MaxDrawdownPct = drawdown / peak
			}
			if result.CapitalDecay != nil && equity <= 0 {
				halted = true
			}
		}
		result.Trades = append(result.Trades, closed)
		return nil
	}

	// 第 2 步：按 UTC 日与每日 96 根同步 15m K 线逐步推进全仓组合状态机
	finished := false
	for dayIdx := 0; dayIdx < totalDays && !finished; dayIdx++ {
		if err := ctx.Err(); err != nil {
			return MonthlyResult{}, err
		}
		dayCandle := daily[MultiAssetSymbols[0]][dayIdx]
		if dayCandle.OpenTime > reportEnd {
			break
		}

		for step := 0; step < multiAssetBarsPerDay; step++ {
			barIdx := dayIdx*multiAssetBarsPerDay + step
			stepTime := aligned15m[MultiAssetSymbols[0]][barIdx]
			if stepTime.OpenTime > reportEnd {
				finished = true
				break
			}

			// 每日首根 15m 开盘（00:00 UTC）：空仓且昨日确认突破信号的币种按 1/3 总风险建仓
			if step == 0 && !halted && dayCandle.OpenTime >= reportStart && dayCandle.CloseTime <= reportEnd {
				for _, sym := range MultiAssetSymbols {
					p := pending[sym]
					if active[sym] != nil || p.dir == "" {
						continue
					}
					bar := aligned15m[sym][barIdx]
					result.Metrics.CandidateCount++
					isLong := p.dir == "long"
					if (isLong && bar.Open > p.stop) || (!isLong && bar.Open < p.stop) {
						var budget float64
						if usesCapitalSizing {
							capitalBase := peak
							mult := math.Min(maxMultiplier, math.Pow(lossStreakMultiplier, float64(losses[sym])))
							if decay := result.CapitalDecay; decay != nil {
								capitalBase = equity
								if equity > request.InitialCapital {
									capitalBase = request.InitialCapital + (equity-request.InitialCapital)*(1-*decay)
								}
								mult = 1.0
							}
							budget = capitalBase * perAssetRisk * mult
							if !finite(budget) || budget <= 0 {
								return MonthlyResult{}, errors.New("多币种开仓风险预算超出有效范围")
							}
						}
						initRisk := machannel.RiskDistance(bar.Open, p.stop, p.atr)
						active[sym] = &multiPosition{
							trade: MonthlyTrade{
								Symbol: sym, CandleOpenTime: dayCandle.OpenTime, Direction: p.dir,
								EntryTime: bar.OpenTime, EntryPrice: bar.Open, ExtremePrice: bar.Open,
								StopPrice: p.stop, FillCount: 1,
							},
							stop:        p.stop,
							initialRisk: initRisk,
							riskBudget:  budget,
						}
						result.Metrics.ActivatedCount++
						result.Metrics.TriggeredCount++
					} else {
						result.Metrics.RejectedEntryLocation++
					}
				}
			}

			// 阶段 A：各在场币种按 15m 粒度独立检查自身平滑止损
			btcStoppedSide := ""
			for _, sym := range MultiAssetSymbols {
				pos := active[sym]
				if pos == nil {
					continue
				}
				bar := aligned15m[sym][barIdx]
				switch pos.trade.Direction {
				case "long":
					if bar.Open <= pos.stop {
						if sym == "BTCUSDT" {
							btcStoppedSide = "long"
						}
						if err := settle(sym, bar.OpenTime, bar.Open, "ma_channel_stop_gap"); err != nil {
							return MonthlyResult{}, err
						}
					} else if bar.Low <= pos.stop {
						if sym == "BTCUSDT" {
							btcStoppedSide = "long"
						}
						if err := settle(sym, bar.CloseTime, pos.stop, "ma_channel_stop"); err != nil {
							return MonthlyResult{}, err
						}
					} else {
						pos.trade.ExtremePrice = math.Max(pos.trade.ExtremePrice, bar.High)
					}
				case "short":
					if bar.Open >= pos.stop {
						if sym == "BTCUSDT" {
							btcStoppedSide = "short"
						}
						if err := settle(sym, bar.OpenTime, bar.Open, "ma_channel_stop_gap"); err != nil {
							return MonthlyResult{}, err
						}
					} else if bar.High >= pos.stop {
						if sym == "BTCUSDT" {
							btcStoppedSide = "short"
						}
						if err := settle(sym, bar.CloseTime, pos.stop, "ma_channel_stop"); err != nil {
							return MonthlyResult{}, err
						}
					} else {
						pos.trade.ExtremePrice = math.Min(pos.trade.ExtremePrice, bar.Low)
					}
				}
			}

			// 阶段 B：若 BTCUSDT 在本根 15m 止损离场，立即按本根 15m 收盘价同步平掉同方向其他在场币种
			if btcStoppedSide != "" {
				for _, sym := range MultiAssetSymbols[1:] {
					pos := active[sym]
					if pos != nil && pos.trade.Direction == btcStoppedSide {
						bar := aligned15m[sym][barIdx]
						if err := settle(sym, bar.CloseTime, bar.Close, "btc_sync_stop"); err != nil {
							return MonthlyResult{}, err
						}
					}
				}
			}

			// 若资金衰减定仓模式下全仓权益耗尽，立即终止其余在场仓位并结束回测
			if halted {
				for _, sym := range MultiAssetSymbols {
					if active[sym] != nil {
						bar := aligned15m[sym][barIdx]
						if err := settle(sym, bar.CloseTime, bar.Close, "equity_depleted"); err != nil {
							return MonthlyResult{}, err
						}
					}
				}
				result.Metrics.ActivatedCount = len(result.Trades)
				result.Metrics.TriggeredCount = len(result.Trades)
				finished = true
				break
			}

			// 到达报告截止时间或最后一根 15m K 线时统一按收盘价平仓收尾
			isLastStep := stepTime.CloseTime >= reportEnd || (dayIdx == totalDays-1 && step == multiAssetBarsPerDay-1)
			if isLastStep {
				for _, sym := range MultiAssetSymbols {
					if active[sym] != nil {
						bar := aligned15m[sym][barIdx]
						if err := settle(sym, bar.CloseTime, bar.Close, "end_of_data"); err != nil {
							return MonthlyResult{}, err
						}
					}
				}
				finished = true
				break
			}
		}

		if finished {
			break
		}

		// UTC 日线收盘结算：持仓币种单向移动平滑止损，空仓币种按原策略生成次日突破信号
		for _, sym := range MultiAssetSymbols {
			pending[sym] = multiPending{}
			levels, confirmed := levelsAtClose[sym](dayIdx)
			if !confirmed {
				continue
			}
			if pos := active[sym]; pos != nil {
				pos.stop = machannel.Trail(pos.trade.Direction, pos.stop, levels.longStop, levels.shortStop)
			} else {
				dir, _ := machannel.Signal(daily[sym][dayIdx].Close, levels.high, levels.low)
				if dir != "" {
					st := levels.longStop
					if dir == "short" {
						st = levels.shortStop
					}
					pending[sym] = multiPending{dir: dir, stop: st, atr: levels.atr}
				}
			}
		}
	}

	result.Metrics = calculateMetrics(result.Trades, reportStart, reportEnd, result.Metrics)
	if usesCapitalSizing {
		result.Metrics.InitialCapital = request.InitialCapital
		result.Metrics.FinalEquity = equity
		result.Metrics.PeakEquity = peak
		result.Metrics.NetProfit = equity - request.InitialCapital
		result.Metrics.ReturnPct = result.Metrics.NetProfit / request.InitialCapital
	}
	return result, nil
}
