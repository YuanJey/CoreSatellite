package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"coresatellite/backend/internal/machannel"
	"github.com/YuanJey/nexus/pkg/models"
)

type GridRecommendation struct {
	Symbol      string  `json:"symbol"`
	Side        int     `json:"side"`
	Quote       float64 `json:"quote"`
	Price       float64 `json:"price"`
	EntryLimit  float64 `json:"entryLimit,omitempty"`
	Stop        float64 `json:"stop"`
	ATR14       float64 `json:"atr14"`
	Base        float64 `json:"base"`
	Step        float64 `json:"step"`
	EquityKnown bool    `json:"equityKnown"`
}

type gridRecommendationMarket interface {
	ChartCandles(context.Context, string) ([]models.Candle, error)
	Reference(context.Context, string, string) (float64, error)
	Instrument(context.Context, string) (instrument, error)
}

func (e *GridEngine) Recommend(ctx context.Context, market gridRecommendationMarket) (GridRecommendation, error) {
	var snapshot struct {
		Settings GridSettings
		Equity   float64
	}
	if err := json.Unmarshal(e.StatusJSON(), &snapshot); err != nil {
		return GridRecommendation{}, err
	}
	cfg := snapshot.Settings
	rows, err := market.ChartCandles(ctx, cfg.Symbol)
	if err != nil {
		return GridRecommendation{}, err
	}
	ms := time.Now().UnixMilli()
	signal, err := gridDailySignal(rows, ms-ms%machannel.GridDay)
	if err != nil {
		return GridRecommendation{}, err
	}
	if signal.Side == 0 {
		return GridRecommendation{}, errors.New("最近确认日线暂无多空共振，形成方向后可测算")
	}
	spec, err := market.Instrument(ctx, cfg.Symbol)
	if err != nil {
		return GridRecommendation{}, err
	}
	price, err := market.Reference(ctx, cfg.Symbol, gridSide(signal.Side))
	if err != nil {
		return GridRecommendation{}, err
	}
	if err := json.Unmarshal(e.StatusJSON(), &snapshot); err != nil {
		return GridRecommendation{}, err
	}
	if snapshot.Settings != cfg {
		return GridRecommendation{}, errors.New("参数已变更，请重新测算")
	}
	return recommendGrid(cfg, signal, spec, price, snapshot.Equity)
}

func recommendGrid(cfg GridSettings, signal machannel.GridSignal, spec instrument, price, equity float64) (GridRecommendation, error) {
	if !positive(price) {
		return GridRecommendation{}, errors.New("当前买卖报价无效，请稍后重试")
	}
	quote := price
	tick := decimal(spec.Tick)
	floor, ceiling, limited := machannel.GridEntryBounds(signal, cfg.EntryChaseMultiple)
	entryLimit := 0.0
	side := float64(signal.Side)
	if limited {
		entryLimit = floor
		if signal.Side > 0 {
			entryLimit = ceiling
		}
		if side*(quote-entryLimit) > 0 {
			price = roundStop(entryLimit, spec.Tick, gridSide(-signal.Side))
			// The exchange-aligned reference must stay on the permitted side.
			if side*(price-entryLimit) > 0 {
				price = roundStop(price-side*tick, spec.Tick, gridSide(-signal.Side))
			}
		}
	}
	failure := func(message string) (GridRecommendation, error) {
		if quote != price {
			return GridRecommendation{}, fmt.Errorf("当前报价 %s，追价边界 %s。按边界测算时，%s", number(quote), number(entryLimit), message)
		}
		return GridRecommendation{}, errors.New(message)
	}
	stop := signal.Low
	if signal.Side < 0 {
		stop = signal.High
	}
	stop = roundStop(stop, spec.Tick, gridSide(signal.Side))
	if !positive(price) || !positive(stop) || side*(price-stop) <= 0 {
		return failure("测算价已触及止损，暂时无法入场")
	}

	distance := cfg.ATRMultiplier * signal.ATR
	if !gridFinite(distance) {
		return failure("日线 ATR14 网格距离无效")
	}
	step := machannel.GridStep(cfg.Step, distance, price)

	equityKnown := positive(equity)
	fraction := cfg.Base
	if equityKnown {
		unit := gridContractUnit(spec)
		lot, minimum := decimal(spec.Lot), decimal(spec.Min)
		if !positive(unit) || !positive(lot) || !positive(minimum) {
			return GridRecommendation{}, errors.New("OKX 合约张数规格无效")
		}
		qty := decimal(numberToStep(math.Floor(equity*cfg.Base/(unit*price*lot)+1e-9)*lot, spec.Lot))
		if !positive(qty) || qty < minimum {
			return failure("按设置的初始仓位比例计算，张数低于合约最小下单量")
		}
		fraction = qty * unit * price / equity
	}
	return GridRecommendation{Symbol: cfg.Symbol, Side: signal.Side, Quote: quote, Price: price,
		EntryLimit: max(0, entryLimit), Stop: stop, ATR14: signal.ATR, Base: fraction, Step: step, EquityKnown: equityKnown}, nil
}
