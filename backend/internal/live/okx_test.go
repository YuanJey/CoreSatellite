package live

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestGridReadsAccountMaximumCrossLeverage(t *testing.T) {
	client := &OKX{http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		q := req.URL.Query()
		if req.URL.Path != "/api/v5/account/adjust-leverage-info" ||
			q.Get("instId") != "ETH-USDT-SWAP" || q.Get("instType") != "SWAP" ||
			q.Get("mgnMode") != "cross" || q.Get("posSide") != "net" || q.Get("lever") != "100" {
			t.Fatalf("unexpected leverage query: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
			`{"code":"0","data":[{"maxLever":"50"}]}`))}, nil
	})}}
	leverage, err := client.gridMaxLeverage(context.Background(), "ETH-USDT-SWAP", instrument{MaxLeverage: "100"})
	if err != nil || leverage != 50 {
		t.Fatalf("unexpected leverage: %d, %v", leverage, err)
	}
}

func TestClosedPositionPnLMatchesCompleteCloseAfterEntryFill(t *testing.T) {
	client := &OKX{http: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Path {
		case "/api/v5/trade/order":
			body = `{"code":"0","data":[{"state":"canceled","accFillSz":"2","cTime":"1000","fillTime":"1005"}]}`
		case "/api/v5/account/positions-history":
			query := req.URL.Query()
			if query.Get("before") != "1004" || query.Get("instId") != "ETH-USDT-SWAP" || query.Get("mgnMode") != "cross" {
				t.Errorf("unexpected history query: %v", query)
			}
			body = `{"code":"0","data":[
				{"instId":"ETH-USDT-SWAP","direction":"long","mgnMode":"cross","posSide":"net","type":"2","closeTotalPos":"2","uTime":"1004","realizedPnl":"-99"},
				{"instId":"ETH-USDT-SWAP","direction":"long","mgnMode":"cross","posSide":"net","type":"1","closeTotalPos":"1","uTime":"1007","realizedPnl":"-6"},
				{"instId":"ETH-USDT-SWAP","direction":"long","mgnMode":"cross","posSide":"net","type":"2","closeTotalPos":"2.0","uTime":"1010","realizedPnl":"-8.25"}
			]}`
		default:
			t.Fatalf("unexpected OKX path: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	ctx := context.Background()
	order, err := client.Order(ctx, "ETH-USDT-SWAP", "entry")
	if err != nil {
		t.Fatal(err)
	}
	pnl, err := client.ClosedPositionPnL(ctx, "ETH-USDT-SWAP", "long", order, decimal(order.FilledSize))
	if err != nil || pnl != -8.25 {
		t.Fatalf("got %v, %v, want -8.25", pnl, err)
	}
}
