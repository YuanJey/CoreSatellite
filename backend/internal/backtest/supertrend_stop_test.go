package backtest

import (
	"context"
	"math"
	"testing"

	"coresatellite/backend/internal/domain"
)

func TestSupertrendDynamicStopTrailsAndReentersAtNextOpen(t *testing.T) {
	const day = int64(86_400_000)
	candles := make([]domain.Candle, 10)
	for i := range candles {
		candles[i] = domain.Candle{
			OpenTime: int64(i+1) * day, CloseTime: int64(i+2)*day - 1,
			Open: 100, High: 102, Low: 98, Close: 100,
		}
	}
	// 使用自定义参数 ST(4, 1.5)：第 4 根（索引 3）收盘起预热完成，ATR(4)=4，多头初始止损线=94
	// 索引 4：开盘 101 建第 1 笔多单（初始止损 94），冲高收盘 110 使多头 Supertrend 止损上移至 97
	candles[4].Open, candles[4].High, candles[4].Low, candles[4].Close = 101, 112, 100, 110
	// 索引 5：盘中下探 96.5 触发上移后的止损 97 平仓，但收盘拉回 108 未翻转趋势（保持多头，止损线 97）
	candles[5].Open, candles[5].High, candles[5].Low, candles[5].Close = 109, 111, 96.5, 108
	// 索引 6：下一根开盘 108 同向继续建第 2 笔多单；盘中暴跌在 97 止损离场，且收盘 91 跌破确认翻空（空头止损线 115.765625）
	candles[6].Open, candles[6].High, candles[6].Low, candles[6].Close = 108, 109, 90, 91
	// 索引 7：下一根开盘 91 反手建第 3 笔空单；继续大跌收盘 74 使空头 Supertrend 止损下移至 101.69921875
	candles[7].Open, candles[7].High, candles[7].Low, candles[7].Close = 91, 92, 72, 74
	// 索引 8：盘中反弹高点 103 触发下移后的空头止损 101.69921875 平仓，收盘压回 95 保持空头未翻多
	candles[8].Open, candles[8].High, candles[8].Low, candles[8].Close = 75, 103, 75, 95
	// 索引 9：下一根开盘 95 同向继续建第 4 笔空单，持有至数据结束（收盘 85）
	candles[9].Open, candles[9].High, candles[9].Low, candles[9].Close = 95, 96, 84, 85

	decay := 0.5
	res, err := RunMonthly(context.Background(), candles, MonthlyRequest{
		Symbol: "ETHUSDT", Interval: "1d", ReportStart: day, ReportEnd: candles[9].CloseTime,
		STPeriod: 4, STMultiplier: 1.5, ATRPeriod: 14, BaseATRMultiplier: 0.5,
		TimeoutMS: 900_000, MaxRemainingRatio: 0.8, TargetR: 3, FeeBps: 5,
		TrendMode: SupertrendDynamicStopTrendMode, CapitalDecay: &decay,
		InitialCapital: 10000, RiskFraction: 0.01,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// 验证自定义 STPeriod=4 与 STMultiplier=1.5 未被篡改
	if res.STPeriod != 4 || res.STMultiplier != 1.5 || res.ATRPeriod != 4 || res.ExitMode != "supertrend_dynamic_stop" {
		t.Fatalf("custom ST parameters were overwritten: period=%d mult=%g atr=%d exit=%s", res.STPeriod, res.STMultiplier, res.ATRPeriod, res.ExitMode)
	}
	if len(res.Trades) != 4 {
		t.Fatalf("expected 4 trades across trailing stops and next-open reentries, got %d: %+v", len(res.Trades), res.Trades)
	}

	// 第 1 笔：多单初始止损 94，随 Supertrend 上移至 97 后在索引 5 触线止损
	t0 := res.Trades[0]
	if t0.Direction != "long" || t0.EntryTime != candles[4].OpenTime || t0.EntryPrice != 101 ||
		t0.StopPrice != 94 || t0.ExitTime != candles[5].CloseTime || t0.ExitPrice != 97 || t0.ExitReason != "st_dynamic_stop" {
		t.Fatalf("unexpected 1st trade (trailed long stop): %+v", t0)
	}

	// 第 2 笔：插针止损后未翻向，在索引 6 开盘 108 同向续开多单，并于当日在 97 止损离场
	t1 := res.Trades[1]
	if t1.Direction != "long" || t1.EntryTime != candles[6].OpenTime || t1.EntryPrice != 108 ||
		t1.ExitTime != candles[6].CloseTime || t1.ExitPrice != 97 || t1.ExitReason != "st_dynamic_stop" {
		t.Fatalf("unexpected 2nd trade (same-direction next-open reentry): %+v", t1)
	}

	// 第 3 笔：索引 6 收盘确认翻空后，在索引 7 开盘 91 建空单，空头止损下移至 101.69921875 后在索引 8 触线平仓
	t2 := res.Trades[2]
	const movedShortStop = 101.69921875
	if t2.Direction != "short" || t2.EntryTime != candles[7].OpenTime || t2.EntryPrice != 91 ||
		t2.ExitTime != candles[8].CloseTime || math.Abs(t2.ExitPrice-movedShortStop) > 1e-9 || t2.ExitReason != "st_dynamic_stop" {
		t.Fatalf("unexpected 3rd trade (flipped short and trailed stop): %+v", t2)
	}

	// 第 4 笔：空单插针止损后未翻多，在索引 9 开盘 95 同向续开空单并持有至数据结束
	t3 := res.Trades[3]
	if t3.Direction != "short" || t3.EntryTime != candles[9].OpenTime || t3.EntryPrice != 95 ||
		t3.ExitTime != candles[9].CloseTime || t3.ExitPrice != 85 || t3.ExitReason != "end_of_data" {
		t.Fatalf("unexpected 4th trade (short next-open reentry): %+v", t3)
	}
}
