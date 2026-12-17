package binance

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestFreezeStablePricesCopiesQuotesAndFX(t *testing.T) {
	at := time.Unix(1000, 0)
	usdtUSD := Quote{Price: d("0.998"), Source: "synthetic USDT FX", Path: "USDT/USD", PricedAt: at.Add(-time.Minute)}
	usdcUSD := Quote{Price: d("1.002"), Source: "synthetic USDC FX", Path: "USDC/USD", PricedAt: at}
	usdt := map[string]Quote{
		"BTC":  {Price: d("60000"), Source: "synthetic USDT spot", PricedAt: at},
		"USDC": {Price: d("1.001"), Source: "synthetic USDT spot", PricedAt: at},
	}
	usdc := map[string]Quote{
		"BTC":  {Price: d("61000"), Source: "synthetic USDC spot", PricedAt: at},
		"ETH":  {Price: d("3000"), Source: "synthetic USDC spot", PricedAt: at.Add(-time.Minute)},
		"USDT": {Price: d("0.999"), Source: "synthetic USDC spot", PricedAt: at},
	}
	book := FreezeStablePrices(usdt, usdc, &usdtUSD, &usdcUSD)
	usdtUSD.Price = d("1")
	usdcUSD.Price = d("1")
	clear(usdt)
	clear(usdc)

	for _, tc := range []struct {
		asset, price, path, source string
		pricedAt                   time.Time
	}{
		{"BTC", "59880", "BTC/USDT × USDT/USD", "synthetic USDT spot × synthetic USDT FX", at.Add(-time.Minute)},
		{"ETH", "3006", "ETH/USDC × USDC/USD", "synthetic USDC spot × synthetic USDC FX", at.Add(-time.Minute)},
		{"USDT", "0.998", "USDT/USD", "synthetic USDT FX", at.Add(-time.Minute)},
		{"USDC", "1.002", "USDC/USD", "synthetic USDC FX", at},
		{"USD", "1", "USD", "USD", at},
	} {
		t.Run(tc.asset, func(t *testing.T) {
			q, ok := book.Resolve(tc.asset, "other", at)
			if !ok || !q.Price.Equal(d(tc.price)) || q.Path != tc.path || q.Source != tc.source || !q.PricedAt.Equal(tc.pricedAt) {
				t.Fatalf("unexpected resolved quote: %+v, ok=%t", q, ok)
			}
		})
	}
}

func TestStableRouteFallback(t *testing.T) {
	at := time.Unix(1000, 0)
	spot := Quote{Price: d("100"), Source: "synthetic spot", PricedAt: at}
	fx := Quote{Price: d("0.99"), Source: "synthetic FX", PricedAt: at}
	stale := fx
	stale.PricedAt = at.Add(-5*time.Minute - time.Second)
	future := spot
	future.PricedAt = at.Add(time.Second)
	boundary := fx
	boundary.PricedAt = at.Add(-5 * time.Minute)
	zero := spot
	zero.Price = decimal.Zero

	for _, tc := range []struct {
		name     string
		usdtSpot Quote
		usdtUSD  *Quote
		usdcUSD  *Quote
		wantPath string
	}{
		{"missing USDT spot", Quote{}, &fx, &fx, "BTC/USDC × USDC/USD"},
		{"zero USDT spot", zero, &fx, &fx, "BTC/USDC × USDC/USD"},
		{"stale USDT spot", stale, &fx, &fx, "BTC/USDC × USDC/USD"},
		{"future USDT spot", future, &fx, &fx, "BTC/USDC × USDC/USD"},
		{"missing USDT FX", spot, nil, &fx, "BTC/USDC × USDC/USD"},
		{"stale USDT FX", spot, &stale, &fx, "BTC/USDC × USDC/USD"},
		{"USDT FX at age limit", spot, &boundary, &fx, "BTC/USDT × USDT/USD"},
		{"neither route has valid FX", spot, &stale, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usdt map[string]Quote
			if tc.usdtSpot.Source != "" {
				usdt = map[string]Quote{"BTC": tc.usdtSpot}
			}
			book := FreezeStablePrices(usdt, map[string]Quote{"BTC": spot}, tc.usdtUSD, tc.usdcUSD)
			q, ok := book.Resolve("BTC", "other", at)
			if ok != (tc.wantPath != "") || q.Path != tc.wantPath || (ok && !q.Price.Equal(d("99"))) {
				t.Fatalf("unexpected resolved quote: %+v, ok=%t", q, ok)
			}
		})
	}
}

func TestStablecoinCrossRateFallback(t *testing.T) {
	at := time.Unix(1000, 0)
	cross := Quote{Price: d("1.01"), Source: "synthetic cross", PricedAt: at}
	fx := Quote{Price: d("0.998"), Source: "synthetic FX", PricedAt: at}
	stale := fx
	stale.PricedAt = at.Add(-6 * time.Minute)
	for _, tc := range []struct {
		asset string
		book  *PriceBook
		path  string
	}{
		{"USDC", FreezeStablePrices(map[string]Quote{"USDC": cross}, nil, &fx, nil), "USDC/USDT × USDT/USD"},
		{"USDT", FreezeStablePrices(nil, map[string]Quote{"USDT": cross}, &stale, &fx), "USDT/USDC × USDC/USD"},
	} {
		t.Run(tc.asset, func(t *testing.T) {
			q, ok := tc.book.Resolve(tc.asset, "other", at)
			if !ok || !q.Price.Equal(d("1.00798")) || q.Path != tc.path || q.Source != "synthetic cross × synthetic FX" {
				t.Fatalf("unexpected resolved quote: %+v, ok=%t", q, ok)
			}
		})
	}
	book := FreezeStablePrices(nil, map[string]Quote{"USDT": stale}, nil, &fx)
	if _, ok := book.Resolve("USDT", "other", at); ok {
		t.Fatal("expired cross rate accepted")
	}
	if _, ok := FreezeStablePrices(nil, nil, &fx, nil).Resolve("USDC", "other", at); ok {
		t.Fatal("implicit cross rate parity")
	}
	var empty *PriceBook
	if _, ok := empty.Resolve("USDT", "other", at); ok {
		t.Fatal("implicit stablecoin parity")
	}
}

func TestStablecoinFallbackWithReverseCross(t *testing.T) {
	at := time.Unix(1000, 0)
	cross := Quote{Price: d("0.99"), Source: "synthetic USDC/USDT", PricedAt: at.Add(-time.Minute)}
	fx := Quote{Price: d("0.9999"), Source: "synthetic USDC/USD", PricedAt: at}
	book := FreezeStablePrices(map[string]Quote{"USDC": cross}, nil, nil, &fx)
	q, ok := book.Resolve("USDT", "other", at)
	if !ok || !q.Price.Equal(d("1.01")) || q.Path != "USDC/USD ÷ USDC/USDT" ||
		q.Source != "synthetic USDC/USD ÷ synthetic USDC/USDT" || !q.PricedAt.Equal(cross.PricedAt) {
		t.Fatalf("unexpected resolved quote: %+v, ok=%t", q, ok)
	}
	if _, ok := book.Resolve("USDT", "other", at.Add(5*time.Minute)); ok {
		t.Fatal("expired reverse cross rate accepted")
	}
}

func TestFreezePricesIgnoresDirectCryptoQuotes(t *testing.T) {
	at := time.Unix(1000, 0)
	direct := map[string]Quote{"BTC": {Price: d("60000"), Source: "synthetic USD", PricedAt: at}}
	if _, ok := FreezePrices(direct, nil, nil).Resolve("BTC", "other", at); ok {
		t.Fatal("direct crypto USD quote accepted")
	}
}

func TestStockMidpointAndVerifiedClose(t *testing.T) {
	at := time.Unix(1000, 0)
	if _, ok := EquityMidpoint(d("102"), d("98"), at, "synthetic"); ok {
		t.Fatal("inverted market")
	}
	q, ok := EquityMidpoint(d("99"), d("101"), at, "synthetic")
	if !ok || q.Price.String() != "100" {
		t.Fatal(q)
	}
	book := FreezePrices(map[string]Quote{"us_equity:MU": q}, nil, nil)
	if _, ok = book.Resolve("MU", "us_equity", at.Add(6*time.Minute)); ok {
		t.Fatal("unverified close accepted")
	}
	q.VerifiedClose = true
	q.TradingDay = "1970-01-01"
	book = FreezePrices(map[string]Quote{"us_equity:MU": q}, nil, nil)
	if _, ok = book.Resolve("MU", "us_equity", at.Add(6*time.Minute)); !ok {
		t.Fatal("verified close unavailable")
	}
}

func TestAssetClassNamespacesDoNotShareTicker(t *testing.T) {
	at := time.Date(2026, 3, 6, 15, 0, 0, 0, time.UTC)
	p := FreezePrices(map[string]Quote{"MU": {Price: d("5"), Source: "crypto", PricedAt: at}}, nil, nil)
	if _, ok := p.Resolve("MU", "us_equity", at); ok {
		t.Fatal("crypto ticker priced as equity")
	}
	q := Quote{Price: d("100"), Source: "equity", PricedAt: at, MarketOpen: true}
	p = FreezePrices(map[string]Quote{"us_equity:MU": q}, nil, nil)
	if _, ok := p.Resolve("MU", "other", at); ok {
		t.Fatal("equity ticker priced as crypto")
	}
	if _, ok := p.Resolve("MU", "us_equity", at); !ok {
		t.Fatal("namespaced equity price unavailable")
	}
	q.MarketOpen = false
	p = FreezePrices(map[string]Quote{"us_equity:MU": q}, nil, nil)
	if _, ok := p.Resolve("MU", "us_equity", at); ok {
		t.Fatal("unknown session accepted")
	}
}
