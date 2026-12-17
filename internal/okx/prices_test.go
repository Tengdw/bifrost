package okx

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/collection"
	"github.com/shopspring/decimal"
)

func TestUSDTFallbackForOKXHoldings(t *testing.T) {
	at := observedAt.Add(-2 * time.Second)
	client := &http.Client{Transport: precisionTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/v5/market/tickers" || req.URL.RawQuery != "instType=SPOT" || req.Header.Get("OK-ACCESS-KEY") != "" {
			t.Fatalf("unexpected public market request: %v", req)
		}
		return publicResponse(http.StatusOK, fmt.Sprintf(`{"code":"0","data":[
			{"instType":"SPOT","instId":"OKB-USDT","bidPx":"9","askPx":"11","bidSz":"2","askSz":"1","ts":"%d"},
			{"instType":"SPOT","instId":"BAD-USDT","bidPx":"11","askPx":"9","bidSz":"2","askSz":"1","ts":"%d"},
			{"instType":"SWAP","instId":"BAD-USDT","bidPx":"9","askPx":"11","bidSz":"2","askSz":"1","ts":"%d"}
		]}`, at.UnixMilli(), at.UnixMilli(), at.UnixMilli())), nil
	})}
	quotes, err := LoadUSDTQuotes(t.Context(), client)
	if err != nil || len(quotes) != 1 || quotes["OKB"].ReceivedAt.IsZero() {
		t.Fatalf("quotes = %v, err = %v", quotes, err)
	}
	quotes["BTC"] = quotes["OKB"]
	book := testBook().WithOKXUSDT(quotes)
	if _, ok := book.Resolve("OKB", "other", observedAt); ok {
		t.Fatal("Binance used OKX fallback")
	}
	if q, ok := book.ResolveOKX("BTC", "other", observedAt); !ok || q.Price.String() != "99" {
		t.Fatalf("Binance priority: %v", q)
	}
	c := fixtureCollector(t, map[string]string{
		accountConfigPath: readOnlyConfig, fundingPath: `[{"ccy":"OKB","bal":"2","availBal":"2","frozenBal":"0"}]`,
		assetValuationPath: reportedAt(observedAt, "funding", "19.80"),
	})
	r, err := c.Collect(t.Context(), "funding", book)
	q := r.Quotes["OKB"]
	if err != nil || !r.Complete || q.Price.String() != "9.9" || !q.PricedAt.Equal(at) || q.Path != "OKB/USDT × USDT/USD" || q.Source != "OKX Spot book midpoint × synthetic USDT/USD" {
		t.Fatalf("result = %+v, err = %v", r, err)
	}
	fx := collection.Quote{Price: decimal.NewFromInt(1), Source: "FX", PricedAt: observedAt}
	for _, d := range []time.Duration{-6 * time.Minute, time.Second} {
		bad := quotes["OKB"]
		bad.PricedAt = observedAt.Add(d)
		b := collection.FreezePrices(nil, nil, &fx).WithOKXUSDT(map[string]collection.Quote{"OKB": bad})
		if _, ok := b.ResolveOKX("OKB", "other", observedAt); ok {
			t.Fatal("accepted invalid spot quote time")
		}
	}
	for _, rate := range []*collection.Quote{nil, {Price: fx.Price, Source: fx.Source, PricedAt: observedAt.Add(-6 * time.Minute)}} {
		b := collection.FreezePrices(nil, nil, rate).WithOKXUSDT(quotes)
		if _, ok := b.ResolveOKX("OKB", "other", observedAt); ok {
			t.Fatal("accepted missing or stale FX")
		}
	}
}
