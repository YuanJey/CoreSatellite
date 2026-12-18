package live

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	nexus "github.com/YuanJey/nexus/pkg/client"
	"github.com/YuanJey/nexus/pkg/models"
)

type Credentials struct {
	Key, Secret, Passphrase string
}

type OKX struct {
	sdk         *nexus.Modules
	http        *http.Client
	credentials Credentials
	demo        bool
}

func NewOKX(credentials Credentials, demo bool) *OKX {
	sdk := nexus.New(nexus.Config{Exchange: nexus.OKX, APIKey: credentials.Key, SecretKey: credentials.Secret, Passphrase: credentials.Passphrase, Simulated: demo})
	return &OKX{sdk: sdk, http: &http.Client{Timeout: 8 * time.Second}, credentials: credentials, demo: demo}
}

func (x *OKX) Candles(ctx context.Context, symbol string) ([]models.Candle, error) {
	return x.sdk.Market.GetOHLCV(ctx, symbol, "1Dutc", 200)
}

func (x *OKX) Positions(ctx context.Context, symbol string) ([]models.Position, error) {
	return x.sdk.Position.GetPositions(ctx, symbol)
}

type orderDetails struct {
	State      string `json:"state"`
	FilledSize string `json:"accFillSz"`
	CreatedAt  int64  `json:"cTime,string"`
	FillTime   string `json:"fillTime"`
}

func (x *OKX) Order(ctx context.Context, symbol, id string) (*orderDetails, error) {
	var rows []orderDetails
	query := url.Values{"instId": {symbol}, "clOrdId": {id}}
	if err := x.call(ctx, http.MethodGet, "/api/v5/trade/order?"+query.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, fmt.Errorf("OKX 未返回对应委托")
	}
	return &rows[0], nil
}

func (x *OKX) USDTEquity(ctx context.Context) (float64, error) {
	var rows []struct {
		Details []struct {
			Currency string `json:"ccy"`
			Equity   string `json:"eq"`
		} `json:"details"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/account/balance?ccy=USDT", nil, &rows); err != nil {
		return 0, err
	}
	for _, row := range rows {
		for _, detail := range row.Details {
			if detail.Currency == "USDT" {
				return strconv.ParseFloat(detail.Equity, 64)
			}
		}
	}
	return 0, fmt.Errorf("OKX 未返回 USDT 权益")
}

func (x *OKX) ClosedPositionPnL(ctx context.Context, symbol, side string, order *orderDetails, filled float64) (float64, error) {
	if order.CreatedAt <= 0 {
		return 0, fmt.Errorf("OKX 返回无效的开仓委托时间")
	}
	entryTime := order.CreatedAt
	if order.FillTime != "" {
		fillTime, err := strconv.ParseInt(order.FillTime, 10, 64)
		if err != nil || fillTime < entryTime {
			return 0, fmt.Errorf("OKX 返回无效的开仓成交时间")
		}
		entryTime = fillTime
	}
	// A position ID can be reused after closing. Match the current round trip by
	// its close time, instrument, direction and total filled quantity.
	var rows []struct {
		Symbol     string `json:"instId"`
		Direction  string `json:"direction"`
		MarginMode string `json:"mgnMode"`
		PosSide    string `json:"posSide"`
		CloseType  string `json:"type"`
		ClosedSize string `json:"closeTotalPos"`
		UpdatedAt  int64  `json:"uTime,string"`
		PnL        string `json:"realizedPnl"`
	}
	query := url.Values{"instType": {"SWAP"}, "instId": {symbol}, "mgnMode": {"cross"}, "before": {strconv.FormatInt(entryTime-1, 10)}}
	if err := x.call(ctx, http.MethodGet, "/api/v5/account/positions-history?"+query.Encode(), nil, &rows); err != nil {
		return 0, err
	}
	var pnl float64
	found := false
	for _, row := range rows {
		if row.UpdatedAt < entryTime || row.Symbol != symbol || row.Direction != side || row.MarginMode != "cross" || row.PosSide != "net" || decimal(row.ClosedSize) != filled {
			continue
		}
		if row.CloseType != "2" && row.CloseType != "3" && row.CloseType != "6" {
			continue
		}
		if found {
			return 0, fmt.Errorf("OKX 返回多条可能匹配的平仓记录")
		}
		var err error
		pnl, err = strconv.ParseFloat(row.PnL, 64)
		if err != nil || math.IsNaN(pnl) || math.IsInf(pnl, 0) {
			return 0, fmt.Errorf("OKX 返回无效的已实现盈亏")
		}
		found = true
	}
	if !found {
		return 0, fmt.Errorf("OKX 尚未返回匹配的平仓记录")
	}
	return pnl, nil
}

func (x *OKX) SetLeverage(ctx context.Context, symbol string, leverage int) error {
	var rows []struct {
		Leverage string `json:"lever"`
	}
	err := x.call(ctx, http.MethodPost, "/api/v5/account/set-leverage", map[string]string{
		"instId": symbol, "mgnMode": "cross", "lever": strconv.Itoa(leverage),
	}, &rows)
	if err != nil {
		return fmt.Errorf("设置 OKX 全仓杠杆失败: %w", err)
	}
	if len(rows) != 1 || decimal(rows[0].Leverage) != float64(leverage) {
		return fmt.Errorf("OKX 未确认请求的全仓杠杆")
	}
	return nil
}

type instrument struct {
	MaxLeverage    string `json:"lever"`
	Symbol         string `json:"instId"`
	Category       string `json:"instCategory"`
	Tick           string `json:"tickSz"`
	Lot            string `json:"lotSz"`
	Min            string `json:"minSz"`
	CTVal          string `json:"ctVal"`
	CTMult         string `json:"ctMult"`
	ValueCurrency  string `json:"ctValCcy"`
	SettleCurrency string `json:"settleCcy"`
	Type           string `json:"ctType"`
	State          string `json:"state"`
}

func (i instrument) supportsLinearSwap(symbol string) bool {
	return i.State == "live" && i.Type == "linear" && i.SettleCurrency == "USDT" && i.ValueCurrency == strings.Split(symbol, "-")[0]
}

func (x *OKX) Instrument(ctx context.Context, symbol string) (instrument, error) {
	var rows []instrument
	err := x.call(ctx, http.MethodGet, "/api/v5/public/instruments?"+url.Values{"instType": {"SWAP"}, "instId": {symbol}}.Encode(), nil, &rows)
	if err != nil {
		return instrument{}, err
	}
	if len(rows) != 1 || !rows[0].supportsLinearSwap(symbol) {
		return instrument{}, fmt.Errorf("需要正常交易的线性 USDT 永续合约")
	}
	return rows[0], nil
}

type ticker struct {
	Bid  string `json:"bidPx"`
	Ask  string `json:"askPx"`
	Last string `json:"last"`
	TS   string `json:"ts"`
}

func (x *OKX) ticker(ctx context.Context, symbol string) (ticker, int64, error) {
	var rows []ticker
	if err := x.call(ctx, http.MethodGet, "/api/v5/market/ticker?"+url.Values{"instId": {symbol}}.Encode(), nil, &rows); err != nil {
		return ticker{}, 0, err
	}
	if len(rows) != 1 {
		return ticker{}, 0, fmt.Errorf("OKX 未返回报价")
	}
	ts, err := strconv.ParseInt(rows[0].TS, 10, 64)
	if err != nil || ts <= 0 {
		return ticker{}, 0, fmt.Errorf("OKX 报价时间无效")
	}
	return rows[0], ts, nil
}

func (x *OKX) LastPrice(ctx context.Context, symbol string) (float64, int64, error) {
	row, ts, err := x.ticker(ctx, symbol)
	if err != nil {
		return 0, 0, err
	}
	price, err := strconv.ParseFloat(row.Last, 64)
	if err != nil || !positive(price) {
		return 0, 0, fmt.Errorf("OKX 最新成交价无效")
	}
	return price, ts, nil
}

func (x *OKX) Reference(ctx context.Context, symbol, side string) (float64, error) {
	row, ts, err := x.ticker(ctx, symbol)
	if err != nil {
		return 0, err
	}
	if time.Since(time.UnixMilli(ts)) > 15*time.Second {
		return 0, fmt.Errorf("OKX 报价缺失或过期")
	}
	if side == "long" {
		return strconv.ParseFloat(row.Ask, 64)
	}
	return strconv.ParseFloat(row.Bid, 64)
}

func (x *OKX) ChartCandles(ctx context.Context, symbol string) ([]models.Candle, error) {
	var rows [][]string
	query := url.Values{"instId": {symbol}, "bar": {"1Dutc"}, "limit": {"200"}}
	if err := x.call(ctx, http.MethodGet, "/api/v5/market/candles?"+query.Encode(), nil, &rows); err != nil {
		return nil, err
	}
	candles := make([]models.Candle, 0, len(rows))
	for _, row := range rows {
		candle, err := parseCandle(row)
		if err != nil {
			return nil, err
		}
		candles = append(candles, candle)
	}
	return candles, nil
}

func (x *OKX) AccountIdentity(ctx context.Context) (string, error) {
	var rows []struct {
		Mode string `json:"posMode"`
		ID   string `json:"uid"`
	}
	if err := x.call(ctx, http.MethodGet, "/api/v5/account/config", nil, &rows); err != nil {
		return "", err
	}
	if len(rows) != 1 || rows[0].ID == "" {
		return "", fmt.Errorf("OKX 未返回账户 ID，请检查 API 凭据及账户权限")
	}
	if rows[0].Mode != "net_mode" {
		return "", fmt.Errorf("OKX 当前持仓模式为 %q，请在该账户的合约设置中切换为单向持仓 (net_mode)", rows[0].Mode)
	}
	return rows[0].ID, nil
}

type algoOrder struct {
	ID       string `json:"algoId"`
	ClientID string `json:"algoClOrdId"`
	Size     string `json:"sz"`
	Stop     string `json:"slTriggerPx"`
	Side     string `json:"side"`
	State    string `json:"state"`
}

func (x *OKX) Algos(ctx context.Context, symbol string) ([]algoOrder, error) {
	var rows []algoOrder
	err := x.call(ctx, http.MethodGet, "/api/v5/trade/orders-algo-pending?"+url.Values{"ordType": {"conditional"}, "instType": {"SWAP"}, "instId": {symbol}}.Encode(), nil, &rows)
	return rows, err
}

func (x *OKX) CheckNoOrders(ctx context.Context, symbol string) error {
	var rows []json.RawMessage
	if err := x.call(ctx, http.MethodGet, "/api/v5/trade/orders-pending?"+url.Values{"instType": {"SWAP"}, "instId": {symbol}}.Encode(), nil, &rows); err != nil {
		return err
	}
	if len(rows) > 0 {
		return fmt.Errorf("该合约有未完成普通委托，暂停新开仓")
	}
	return nil
}

func (x *OKX) Entry(ctx context.Context, symbol, side, qty, id, attachedID, stop string) error {
	return x.mutate(ctx, "/api/v5/trade/order", map[string]any{
		"instId": symbol, "tdMode": "cross", "posSide": "net", "side": side, "ordType": "market", "sz": qty, "clOrdId": id,
		"attachAlgoOrds": []map[string]string{{"attachAlgoClOrdId": attachedID, "slTriggerPx": stop, "slOrdPx": "-1", "slTriggerPxType": "last"}},
	})
}

func (x *OKX) Protect(ctx context.Context, symbol, side, qty, id, stop string) error {
	return x.mutate(ctx, "/api/v5/trade/order-algo", map[string]any{
		"instId": symbol, "tdMode": "cross", "posSide": "net", "side": side, "ordType": "conditional", "sz": qty, "algoClOrdId": id,
		"reduceOnly": true, "slTriggerPx": stop, "slOrdPx": "-1", "slTriggerPxType": "last",
	})
}

func (x *OKX) Amend(ctx context.Context, symbol, id, stop string) error {
	return x.mutate(ctx, "/api/v5/trade/amend-algos", map[string]any{
		"instId": symbol, "algoId": id, "cxlOnFail": false, "newSlTriggerPx": stop, "newSlOrdPx": "-1",
	})
}

func (x *OKX) CancelAlgo(ctx context.Context, symbol, id string) error {
	return x.mutate(ctx, "/api/v5/trade/cancel-algos", []map[string]string{{"instId": symbol, "algoId": id}})
}

func (x *OKX) CancelEntry(ctx context.Context, symbol, id string) error {
	return x.sdk.Trading.CancelOrders(ctx, []models.CancelOrderReq{{InstId: symbol, ClOrdId: id}})
}

func (x *OKX) Flatten(ctx context.Context, symbol, side, qty, id string) error {
	return x.sdk.Trading.CloseOrders(ctx, []models.PlaceOrderReq{{
		InstId: symbol, MarginMode: "cross", PosSide: "net", Side: models.OrderSide(side), OrdType: "market", Sz: qty, ClOrdId: id, ReduceOnly: true,
	}})
}

type rejected struct{ code, message string }

func (r rejected) Error() string { return fmt.Sprintf("OKX %s: %s", r.code, r.message) }

func (x *OKX) mutate(ctx context.Context, path string, body any) error {
	var rows []struct {
		Code    string `json:"sCode"`
		Message string `json:"sMsg"`
	}
	err := x.call(ctx, http.MethodPost, path, body, &rows)
	if len(rows) == 1 && rows[0].Code != "" && rows[0].Code != "0" {
		return rejected{rows[0].Code, rows[0].Message}
	}
	if err != nil {
		return err
	}
	if len(rows) != 1 || rows[0].Code != "0" {
		return fmt.Errorf("OKX 委托响应缺少确认")
	}
	return nil
}

func (x *OKX) call(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://www.okx.com"+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; CoreSatellite/1.0)")
	if x.demo {
		req.Header.Set("x-simulated-trading", "1")
	}
	if !strings.HasPrefix(path, "/api/v5/public/") && !strings.HasPrefix(path, "/api/v5/market/") {
		stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
		mac := hmac.New(sha256.New, []byte(x.credentials.Secret))
		_, _ = io.WriteString(mac, stamp+method+path+string(payload))
		req.Header.Set("OK-ACCESS-TIMESTAMP", stamp)
		req.Header.Set("OK-ACCESS-KEY", x.credentials.Key)
		req.Header.Set("OK-ACCESS-PASSPHRASE", x.credentials.Passphrase)
		req.Header.Set("OK-ACCESS-SIGN", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	}
	res, err := x.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("OKX HTTP %d", res.StatusCode)
	}
	var response struct {
		Code    string          `json:"code"`
		Message string          `json:"msg"`
		Data    json.RawMessage `json:"data"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&response); err != nil {
		return err
	}
	if len(response.Data) > 0 {
		if err = json.Unmarshal(response.Data, out); err != nil {
			return err
		}
	}
	if response.Code != "0" {
		return rejected{response.Code, response.Message}
	}
	return nil
}
