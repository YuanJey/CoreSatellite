package live

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/YuanJey/nexus/pkg/models"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

type gridAlgo struct {
	ID         string `json:"algoId"`
	ClientID   string `json:"algoClOrdId"`
	Side       string `json:"side"`
	Stop       string `json:"slTriggerPx"`
	Target     string `json:"tpTriggerPx"`
	ActualSide string `json:"actualSide"`
}

func (x *OKX) gridAccountIdentity(ctx context.Context) (string, error) {
	var rows []struct {
		ID    string `json:"uid"`
		Mode  string `json:"posMode"`
		Level string `json:"acctLv"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/account/config", nil, &rows); err != nil {
		return "", err
	}
	if len(rows) != 1 || rows[0].ID == "" {
		return "", fmt.Errorf("OKX 未返回交易账户")
	}
	if rows[0].Mode != "net_mode" || (rows[0].Level != "2" && rows[0].Level != "3") {
		return "", fmt.Errorf("全仓位 OCO 需要单向持仓，账户模式需为合约或跨币种保证金")
	}
	return rows[0].ID, nil
}

func (x *OKX) gridInventory(ctx context.Context, symbol string) ([]gridAlgo, error) {
	var all []gridAlgo
	for _, kind := range []string{"oco", "conditional"} {
		var rows []gridAlgo
		query := url.Values{"ordType": {kind}, "instType": {"SWAP"}, "instId": {symbol}}
		if err := x.call(ctx, http.MethodGet, "/api/v5/trade/orders-algo-pending?"+query.Encode(), nil, &rows); err != nil {
			return nil, err
		}
		all = append(all, rows...)
	}
	return all, nil
}

func (x *OKX) gridMaxLeverage(ctx context.Context, symbol string, spec instrument) (int, error) {
	if !positive(decimal(spec.MaxLeverage)) || decimal(spec.MaxLeverage) < 1 {
		return 0, fmt.Errorf("OKX 合约未返回有效的杠杆上限")
	}
	query := url.Values{"instType": {"SWAP"}, "instId": {symbol}, "mgnMode": {"cross"}, "posSide": {"net"}, "lever": {spec.MaxLeverage}}
	var rows []struct {
		MaxLeverage string `json:"maxLever"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/account/adjust-leverage-info?"+query.Encode(), nil, &rows); err != nil {
		return 0, fmt.Errorf("查询 OKX 账户杠杆上限失败: %w", err)
	}
	if len(rows) != 1 || !positive(decimal(rows[0].MaxLeverage)) || decimal(rows[0].MaxLeverage) < 1 {
		return 0, fmt.Errorf("OKX 未确认此账户可用的最大杠杆")
	}
	return int(min(decimal(spec.MaxLeverage), decimal(rows[0].MaxLeverage))), nil
}

// gridAdd uses IOC so a quote change cannot fill the layer on the wrong side of its grid.
func (x *OKX) gridAdd(ctx context.Context, symbol, side, qty, id, attachedID, stop, limit string) error {
	return x.mutate(ctx, "/api/v5/trade/order", map[string]any{
		"instId": symbol, "tdMode": "cross", "posSide": "net", "side": side, "ordType": "ioc", "sz": qty, "px": limit, "clOrdId": id,
		"attachAlgoOrds": []map[string]string{{"attachAlgoClOrdId": attachedID, "slTriggerPx": stop, "slOrdPx": "-1", "slTriggerPxType": "last"}},
	})
}

func (x *OKX) gridProtection(ctx context.Context, symbol, side, id, stop, target string) error {
	return x.mutate(ctx, "/api/v5/trade/order-algo", map[string]any{
		"instId": symbol, "tdMode": "cross", "posSide": "net", "side": side, "ordType": "oco",
		"algoClOrdId": id, "reduceOnly": true, "closeFraction": "1",
		"tpTriggerPx": target, "tpOrdPx": "-1", "tpTriggerPxType": "last",
		"slTriggerPx": stop, "slOrdPx": "-1", "slTriggerPxType": "last",
	})
}

func (x *OKX) gridAmend(ctx context.Context, symbol, id, stop, target string) error {
	return x.mutate(ctx, "/api/v5/trade/amend-algos", map[string]any{
		"instId": symbol, "algoId": id, "cxlOnFail": false,
		"newSlTriggerPx": stop, "newSlOrdPx": "-1", "newTpTriggerPx": target, "newTpOrdPx": "-1",
	})
}

func (x *OKX) gridExitReason(ctx context.Context, clientID string) (string, error) {
	var rows []gridAlgo
	query := url.Values{"algoClOrdId": {clientID}}
	if err := x.call(ctx, http.MethodGet, "/api/v5/trade/order-algo?"+query.Encode(), nil, &rows); err != nil {
		return "", err
	}
	if len(rows) == 1 {
		switch rows[0].ActualSide {
		case "tp":
			return "target", nil
		case "sl":
			return "stop", nil
		}
	}
	return "", fmt.Errorf("OKX 尚未确认保护单的触发方向")
}

func (x *OKX) gridCheckOrders(ctx context.Context, symbol, owner string) (int, error) {
	var rows []struct {
		ClientID string `json:"clOrdId"`
		AlgoID   string `json:"algoClOrdId"`
	}
	query := url.Values{"instType": {"SWAP"}, "instId": {symbol}}
	if err := x.call(ctx, http.MethodGet, "/api/v5/trade/orders-pending?"+query.Encode(), nil, &rows); err != nil {
		return 0, err
	}
	for _, row := range rows {
		if !gridOwned(owner, row.ClientID) && !gridOwned(owner, row.AlgoID) {
			return 0, fmt.Errorf("发现其他策略的普通委托")
		}
	}
	return len(rows), nil
}

func (x *OKX) gridTradeStream(ctx context.Context, symbol string, session, disconnected func(), tick func(float64, int64, int64)) {
	host := "wss://ws.okx.com"
	if x.demo {
		host = "wss://wspap.okx.com"
	}
	runMarketFeedWithDisconnect(ctx, host+"/ws/v5/public", marketArg{Channel: "trades", Symbol: symbol}, session, disconnected, func(data json.RawMessage) {
		var rows []struct {
			Price string `json:"px"`
			TS    int64  `json:"ts,string"`
			ID    int64  `json:"tradeId,string"`
		}
		if json.Unmarshal(data, &rows) != nil {
			return
		}
		for _, row := range rows {
			p := decimal(row.Price)
			if positive(p) && row.TS > 0 && row.ID > 0 {
				tick(p, row.TS, row.ID)
			}
		}
	})
}

// WatchGridOrders uses private notifications to prompt REST confirmation.
// Polling covers missing notifications and recovery after a reconnect.
func (x *OKX) WatchGridOrders(symbol string, wake func()) func() {
	listener := gridOrderWake{wake: wake}
	order := x.sdk.Trading.AttachOrder(listener)
	algo := x.sdk.Trading.AttachAlgoOrder(listener)
	position := x.sdk.Position.AttachPosition(symbol, listener)
	return func() { position(); algo(); order() }
}

type gridOrderWake struct{ wake func() }

func (l gridOrderWake) OnOrder(*models.OrderUpdate)    { l.wake() }
func (l gridOrderWake) OnAlgoOrder(*models.AlgoUpdate) { l.wake() }
func (l gridOrderWake) OnPosition(*models.Position)    { l.wake() }

// GridSymbols returns live linear USDT perpetuals available to the trading venue.
func (x *OKX) GridSymbols(ctx context.Context) ([]string, error) {
	var rows []struct {
		Symbol string `json:"instId"`
		Type   string `json:"ctType"`
		CCY    string `json:"settleCcy"`
		State  string `json:"state"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/public/instruments?instType=SWAP", nil, &rows); err != nil {
		return nil, err
	}
	symbols := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.State == "live" && row.Type == "linear" && row.CCY == "USDT" && strings.HasSuffix(row.Symbol, "-USDT-SWAP") {
			symbols = append(symbols, row.Symbol)
		}
	}
	sort.Strings(symbols)
	return symbols, nil
}
