package exchange

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	priceTestSymbolsURL = "https://api.binance.com/api/v3/exchangeInfo?permissions=SPOT&showPermissionSets=false&symbolStatus=TRADING"
	priceTestBookURL    = "https://api.binance.com/api/v3/ticker/bookTicker?symbolStatus=TRADING"
	priceTestSymbols    = `{"symbols":[
		{"symbol":"USDTUSD","baseAsset":"USDT","quoteAsset":"USD","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"USDCUSD","baseAsset":"USDC","quoteAsset":"USD","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"BTCUSDC","baseAsset":"BTC","quoteAsset":"USDC","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"ETHUSDC","baseAsset":"ETH","quoteAsset":"USDC","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"HALTEDUSDT","baseAsset":"HALTED","quoteAsset":"USDT","status":"HALT","isSpotTradingAllowed":true},
		{"symbol":"DISABLEDUSDT","baseAsset":"DISABLED","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":false},
		{"symbol":"ONEWAYUSDT","baseAsset":"ONEWAY","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"CROSSEDUSDT","baseAsset":"CROSSED","quoteAsset":"USDT","status":"TRADING","isSpotTradingAllowed":true},
		{"symbol":"USD1USDT","baseAsset":"USD1","quoteAsset":"USDT","status":"BREAK","isSpotTradingAllowed":true},
		{"symbol":"USDTUSD1","baseAsset":"USDT","quoteAsset":"USD1","status":"TRADING","isSpotTradingAllowed":true}
	]}`
	priceTestBook = `[
		{"symbol":"USDTUSD","bidPrice":"0.997","askPrice":"0.999","bidQty":"1","askQty":"2"},
		{"symbol":"USDCUSD","bidPrice":"1.001","askPrice":"1.003","bidQty":"1","askQty":"2"},
		{"symbol":"BTCUSDT","bidPrice":"99","askPrice":"101","bidQty":"1","askQty":"2"},
		{"symbol":"BTCUSDC","bidPrice":"109","askPrice":"111","bidQty":"1","askQty":"2"},
		{"symbol":"ETHUSDC","bidPrice":"4.99","askPrice":"5.01","bidQty":"1","askQty":"2"},
		{"symbol":"HALTEDUSDT","bidPrice":"99","askPrice":"101","bidQty":"1","askQty":"2"},
		{"symbol":"DISABLEDUSDT","bidPrice":"99","askPrice":"101","bidQty":"1","askQty":"2"},
		{"symbol":"ONEWAYUSDT","bidPrice":"99","askPrice":"101","bidQty":"1","askQty":"0","lastPrice":"100"},
		{"symbol":"CROSSEDUSDT","bidPrice":"101","askPrice":"99","bidQty":"1","askQty":"2"},
		{"symbol":"UNLISTEDUSDT","bidPrice":"99","askPrice":"101","bidQty":"1","askQty":"2"},
		{"symbol":"USDTUSD1","bidPrice":"0.99","askPrice":"1.01","bidQty":"1","askQty":"2"}
	]`
)

type priceFixture struct {
	body   string
	status int
	header http.Header
}

func priceTestClient(t *testing.T, fixtures map[string]priceFixture, beforeResponse func(*http.Request) error) *http.Client {
	t.Helper()
	return &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		fixture, ok := fixtures[req.URL.String()]
		if !ok {
			t.Errorf("unexpected public price URL %s", req.URL)
			return nil, fmt.Errorf("unexpected price request")
		}
		if req.Method != http.MethodGet || req.Body != nil || req.Header.Get("Cache-Control") != "no-cache" ||
			req.Header.Get("Authorization") != "" || req.Header.Get("X-MBX-APIKEY") != "" || req.Header.Get("Cookie") != "" {
			t.Errorf("expected unauthenticated GET with cache revalidation for %s", req.URL.Path)
		}
		if beforeResponse != nil {
			if err := beforeResponse(req); err != nil {
				return nil, err
			}
		}
		status := fixture.status
		if status == 0 {
			status = http.StatusOK
		}
		return &http.Response{
			StatusCode: status, Header: fixture.header, Body: io.NopCloser(strings.NewReader(fixture.body)),
		}, nil
	})}
}

func TestLoadPricesReadsPublicSpotBookConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	observed := time.Now().UTC().Add(-time.Second).Truncate(time.Second)
	fixtures := map[string]priceFixture{
		priceTestSymbolsURL: {body: priceTestSymbols},
		priceTestBookURL:    {body: priceTestBook, header: http.Header{"Date": {observed.Format(http.TimeFormat)}}},
	}
	var started atomic.Int32
	bothStarted := make(chan struct{})
	client := priceTestClient(t, fixtures, func(req *http.Request) error {
		if started.Add(1) == 2 {
			close(bothStarted)
		}
		select {
		case <-bothStarted:
			return nil
		case <-req.Context().Done():
			return req.Context().Err()
		}
	})
	book, err := LoadPrices(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	if started.Load() != 2 {
		t.Errorf("started %d public requests, want 2", started.Load())
	}
	for _, want := range []struct{ asset, price, path string }{
		{"USDT", "0.998", "USDT/USD"},
		{"USDC", "1.002", "USDC/USD"},
		{"BTC", "99.8", "BTC/USDT × USDT/USD"},
		{"ETH", "5.01", "ETH/USDC × USDC/USD"},
	} {
		got, ok := book.Resolve(want.asset, "other", time.Now())
		if !ok || got.Price.String() != want.price || got.Path != want.path || !got.PricedAt.Equal(observed) ||
			!strings.Contains(got.Source, "Binance.com Spot book midpoint") || got.Basis == nil ||
			!got.Basis.ReceivedAt.After(observed) || got.Basis.ReceivedAt.After(time.Now()) {
			t.Errorf("%s quote = %+v, %t", want.asset, got, ok)
		}
	}
	for _, asset := range []string{"HALTED", "DISABLED", "ONEWAY", "CROSSED", "UNLISTED"} {
		if _, ok := book.Resolve(asset, "other", time.Now()); ok {
			t.Errorf("%s was priced with an unusable spot market", asset)
		}
	}
}

func TestLoadPricesRetainsUSDCWhenUSDTUSDIsUnavailable(t *testing.T) {
	fixtures := map[string]priceFixture{
		priceTestSymbolsURL: {body: strings.Replace(priceTestSymbols,
			`"symbol":"USDTUSD","baseAsset":"USDT","quoteAsset":"USD","status":"TRADING"`,
			`"symbol":"USDTUSD","baseAsset":"USDT","quoteAsset":"USD","status":"HALT"`, 1)},
		priceTestBookURL: {body: priceTestBook},
	}
	book, err := LoadPrices(context.Background(), priceTestClient(t, fixtures, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := book.Resolve("USDT", "other", time.Now()); ok {
		t.Error("resolved USDT with a halted USD market")
	}
	if got, ok := book.Resolve("BTC", "other", time.Now()); !ok || got.Price.String() != "110.22" ||
		got.Path != "BTC/USDC × USDC/USD" {
		t.Errorf("BTC fallback quote = %+v, %t", got, ok)
	}
}

func TestLoadPricesRejectsUnavailableAndStaleBooks(t *testing.T) {
	oldDate := time.Now().UTC().Add(-6 * time.Minute).Format(http.TimeFormat)
	for _, tc := range []struct {
		name, url string
		response  priceFixture
	}{
		{"symbols failed", priceTestSymbolsURL, priceFixture{status: http.StatusServiceUnavailable}},
		{"book failed", priceTestBookURL, priceFixture{status: http.StatusTooManyRequests}},
		{"bad JSON", priceTestBookURL, priceFixture{body: "{"}},
		{"old date", priceTestBookURL, priceFixture{body: priceTestBook, header: http.Header{"Date": {oldDate}}}},
		{"old age", priceTestBookURL, priceFixture{body: priceTestBook, header: http.Header{"Age": {"360"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtures := map[string]priceFixture{
				priceTestSymbolsURL: {body: priceTestSymbols},
				priceTestBookURL:    {body: priceTestBook},
			}
			fixtures[tc.url] = tc.response
			book, err := LoadPrices(context.Background(), priceTestClient(t, fixtures, nil))
			if err != nil && book != nil {
				t.Fatalf("failed market returned a usable book: %v", err)
			}
			for _, asset := range []string{"USDT", "USDC", "BTC"} {
				if _, ok := book.Resolve(asset, "other", time.Now()); ok {
					t.Errorf("%s was priced with unavailable or expired spot quotes", asset)
				}
			}
		})
	}
}
