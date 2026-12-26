package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func buildSynthetic15mDays(days int, open, high, low, closePrice float64) []domain.Candle {
	bars := make([]domain.Candle, 0, days*multiAssetBarsPerDay)
	start := MultiAssetCommonStartMS
	for d := 0; d < days; d++ {
		for s := 0; s < multiAssetBarsPerDay; s++ {
			t := start + int64(d*multiAssetBarsPerDay+s)*multiAsset15mMS
			bars = append(bars, domain.Candle{
				OpenTime: t, CloseTime: t + multiAsset15mMS - 1,
				Open: open, High: high, Low: low, Close: closePrice, Volume: 10,
			})
		}
	}
	return bars
}

func setDay15mBar(bars []domain.Candle, day, step int, open, high, low, closePrice float64) {
	idx := day*multiAssetBarsPerDay + step
	bars[idx].Open = open
	bars[idx].High = high
	bars[idx].Low = low
	bars[idx].Close = closePrice
}

func TestMultiAssetEMA7SmoothedSyncsSameSideOnBTCStopAndSplitsRisk(t *testing.T) {
	const totalDays = 21
	btc := buildSynthetic15mDays(totalDays, 100, 102, 98, 100)
	eth := buildSynthetic15mDays(totalDays, 100, 102, 98, 100)
	sol := buildSynthetic15mDays(totalDays, 100, 102, 98, 100)

	// 第 18 天（索引 17，预热满 18 根日线）：
	// BTC 与 ETH 在末根 15m 收盘突破 EMA7 High 做多；SOL 末根 15m 跌破 EMA7 Low 做空（反向持仓）
	setDay15mBar(btc, 17, 95, 100, 112, 100, 110)
	setDay15mBar(eth, 17, 95, 100, 112, 100, 110)
	setDay15mBar(sol, 17, 95, 100, 100, 88, 90)

	// 第 19 天（索引 18）：三币在 step=0 开盘同时建仓（BTC 多 @111, ETH 多 @111, SOL 空 @89）
	for s := 0; s < multiAssetBarsPerDay; s++ {
		setDay15mBar(btc, 18, s, 111, 112, 110, 111)
		setDay15mBar(eth, 18, s, 111, 114, 109, 113)
		setDay15mBar(sol, 18, s, 89, 90, 87, 88)
	}
	// 在第 19 天 step=10（02:30-02:45 UTC），BTC 闪崩触及平滑止损线（约 100.06），
	// 同向的 ETH 当根 15m 未触及自身止损（Low=106 > 100.06），必须按该 15m 收盘价 107.5 同步联动平仓；
	// 反向做空的 SOL（High=91 < 99.94）不受 BTC 多单平仓影响，继续持有空单！
	setDay15mBar(btc, 18, 10, 111, 111, 99.0, 99.5)
	setDay15mBar(eth, 18, 10, 113, 113, 106.0, 107.5)
	setDay15mBar(sol, 18, 10, 88, 91.0, 87.5, 88.0)

	// 第 19 天后续 K 线：BTC 维持在通道内（不再触发信号），ETH 收盘依然高于 EMA7 High（114）触发次日独立重开！
	for s := 11; s < multiAssetBarsPerDay; s++ {
		setDay15mBar(btc, 18, s, 99.5, 100.5, 99.2, 100.0)
		setDay15mBar(eth, 18, s, 108, 115, 108, 114)
		setDay15mBar(sol, 18, s, 88, 89, 86, 87)
	}

	// 第 20、21 天（索引 19..20）：ETH 在第 20 天开盘重开多单，与 SOL 空单一起持有至数据结束
	for d := 19; d < totalDays; d++ {
		for s := 0; s < multiAssetBarsPerDay; s++ {
			setDay15mBar(btc, d, s, 100, 101, 99.5, 100)
			setDay15mBar(eth, d, s, 114, 118, 113, 117)
			setDay15mBar(sol, d, s, 87, 88, 84, 85)
		}
	}

	decay := 0.5
	res, err := RunMultiAssetEMA7Smoothed(context.Background(), map[string][]domain.Candle{
		"BTCUSDT": btc,
		"ETHUSDT": eth,
		"SOLUSDT": sol,
	}, MonthlyRequest{
		FeeBps:         5,
		TrendMode:      EMA7SmoothedMultiAssetTrendMode,
		CapitalDecay:   &decay,
		InitialCapital: 9000,
		RiskFraction:   0.03, // 三币总风险 3%，单币种首轮各分配 1% = 90 USDT 风险预算
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res.Trades) != 4 {
		t.Fatalf("expected 4 trades (BTC stop + ETH sync stop + ETH reopen EOD + SOL short EOD), got %d: %+v", len(res.Trades), res.Trades)
	}

	// 核验第 1 笔（BTC 自身平滑止损）与第 2 笔（ETH 同根 15m 同向联动平仓）及三币 1/3 均分风险预算
	btcTrade, ethSync := res.Trades[0], res.Trades[1]
	if btcTrade.Symbol != "BTCUSDT" || btcTrade.ExitReason != "ma_channel_stop" || math.Abs(btcTrade.RiskBudget-90) > 1e-9 {
		t.Fatalf("unexpected BTC stop trade: %+v", btcTrade)
	}
	expectedSyncTime := btc[18*multiAssetBarsPerDay+10].CloseTime
	if ethSync.Symbol != "ETHUSDT" || ethSync.ExitReason != "btc_sync_stop" ||
		ethSync.ExitTime != expectedSyncTime || math.Abs(ethSync.ExitPrice-107.5) > 1e-9 ||
		math.Abs(ethSync.RiskBudget-90) > 1e-9 {
		t.Fatalf("unexpected ETH sync-stop trade: %+v", ethSync)
	}

	// 核验第 3、4 笔：ETH 在 BTC 空仓时按原策略次日重开并持有至结束；SOL 反向空单未被误平并全程持有至结束
	ethReopen, solShort := res.Trades[2], res.Trades[3]
	reopenTime := eth[19*multiAssetBarsPerDay].OpenTime
	firstEntryTime := sol[18*multiAssetBarsPerDay].OpenTime
	if ethReopen.Symbol != "ETHUSDT" || ethReopen.EntryTime != reopenTime || ethReopen.ExitReason != "end_of_data" {
		t.Fatalf("expected ETH next-day reopen while BTC flat, got %+v", ethReopen)
	}
	if solShort.Symbol != "SOLUSDT" || solShort.Direction != "short" || solShort.EntryTime != firstEntryTime ||
		solShort.ExitReason != "end_of_data" || math.Abs(solShort.RiskBudget-90) > 1e-9 {
		t.Fatalf("expected opposite SOL short to survive BTC long stop, got %+v", solShort)
	}
}
