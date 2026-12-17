package binance

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"
)

type fixture map[string]string

func (f fixture) Do(_ context.Context, _ string, path string, q url.Values, out any) error {
	return json.Unmarshal([]byte(f[path+q.Get("current")]), out)
}
func TestSpotFreeAndLocked(t *testing.T) {
	c := Collector{Client: fixture{"/api/v3/account": `{"balances":[{"asset":"BTC","free":"0.08","locked":"0.02"}]}`}, Now: func() time.Time { return time.Unix(1000, 0) }}
	r, e := c.Collect(context.Background(), "spot")
	if e != nil || r.Items[0].Quantity.String() != "0.1" {
		t.Fatalf("%+v %v", r, e)
	}
}

func TestFundingStockIsCountedOnceAndMismatchRemainsIncomplete(t *testing.T) {
	f := fixture{
		"/sapi/v1/equity/market/tokenized-assets": `[]`,
		"/sapi/v1/asset/get-funding-asset":        `[{"asset":"USD","free":"800","locked":"0","freeze":"0","withdrawing":"0"},{"asset":"EQ_MU","free":"2","locked":"0","freeze":"0","withdrawing":"0"}]`,
		"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[{"asset":"EQ_MU","free":"2","locked":"0","freeze":"0","withdrawing":"0"}]}]`,
		"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[{"symbol":"MU"}]}`}
	at := time.Date(2026, 3, 6, 15, 0, 0, 0, time.UTC)
	book := FreezePrices(map[string]Quote{"us_equity:MU": {Price: d("100"), Source: "synthetic", PricedAt: at, MarketOpen: true}}, nil, nil)
	c := Collector{Client: f, Prices: book, Now: func() time.Time { return at }}
	r, e := c.Collect(context.Background(), "funding")
	if e != nil || len(r.Items) != 2 || !r.Complete {
		t.Fatalf("%+v %v", r, e)
	}
	sum := d("0")
	for _, i := range r.Items {
		sum = sum.Add(*i.Value())
	}
	if sum.String() != "1000" {
		t.Fatal(sum)
	}
	f["/sapi/v1/asset/get-funding-asset"] = `[{"asset":"EQ_MU","free":"3","locked":"0"}]`
	r, e = c.Collect(context.Background(), "funding")
	if e != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Quantity.String() != "2" {
		t.Fatalf("%+v %v", r, e)
	}
}
func TestEarnPaginatesWithoutCountingRewards(t *testing.T) {
	c := Collector{Client: fixture{
		"/sapi/v1/simple-earn/flexible/position1": `{"rows":[{"productId":"F1","asset":"USDT","totalAmount":"300","cumulativeTotalRewards":"7"}],"total":2}`,
		"/sapi/v1/simple-earn/flexible/position2": `{"rows":[{"productId":"F2","asset":"USDT","totalAmount":"0"}],"total":2}`,
		"/sapi/v1/simple-earn/locked/position1":   `{"rows":[{"positionId":"12","asset":"USDT","amount":"200","status":"HOLDING"}],"total":1}`}}
	r, e := c.Collect(context.Background(), "earn")
	if e != nil {
		t.Fatal(e)
	}
	sum := d("0")
	for _, i := range r.Items {
		sum = sum.Add(i.Quantity)
	}
	if sum.String() != "500" || len(r.Items) != 2 {
		t.Fatalf("%+v", r)
	}
	c.Client = fixture{"/sapi/v1/simple-earn/flexible/position1": `{"rows":[{"productId":"F1","asset":"USDT","totalAmount":"300"}],"total":2}`}
	if _, e = c.Collect(context.Background(), "earn"); e == nil {
		t.Fatal("incomplete pagination accepted")
	}
}
func TestFuturesNotionalNeverEntersEquity(t *testing.T) {
	f := fixture{"/fapi/v1/accountConfig": `{"multiAssetsMargin":false}`, "/fapi/v3/account": `{"assets":[{"asset":"USDT","marginBalance":"2200"}]}`, "/fapi/v3/positionRisk": `[{"symbol":"BTCUSDT","positionSide":"LONG","positionAmt":"1","notional":"20000"}]`}
	c := Collector{Client: f}
	r, e := c.Collect(context.Background(), "usdm")
	if e != nil || len(r.Items) != 1 || r.Items[0].Quantity.String() != "2200" || r.Positions[0].Notional != "20000" {
		t.Fatalf("%+v %v", r, e)
	}
	f["/fapi/v1/accountConfig"] = `{"multiAssetsMargin":true}`
	f["/fapi/v3/account"] = `{"totalMarginBalance":"2195.6","assets":[{"asset":"USDT","marginBalance":"2200"}]}`
	r, e = c.Collect(context.Background(), "usdm")
	if e != nil || len(r.Items) != 1 || r.Items[0].Asset != "USD" || r.Items[0].Value().String() != "2195.6" {
		t.Fatalf("%+v %v", r, e)
	}
	f["/fapi/v1/accountConfig"] = `{}`
	if _, e = c.Collect(context.Background(), "usdm"); e == nil {
		t.Fatal("unknown mode accepted")
	}
}
func TestMissingSpotQuantityNeverBecomesZero(t *testing.T) {
	c := Collector{Client: fixture{"/api/v3/account": `{"balances":[{"asset":"BTC","free":"0"}]}`}}
	if _, err := c.Collect(context.Background(), "spot"); err == nil {
		t.Fatal("missing locked accepted as zero")
	}
}

func TestEquityQuoteRequiresVerifiedSession(t *testing.T) {
	at := time.Unix(1000, 0)
	c := Collector{Client: fixture{"/sapi/v1/equity/market/quote": `{"symbol":"MU","bidPrice":"99","askPrice":"101"}`}}
	if _, ok := c.equityQuote(context.Background(), "MU", at); ok {
		t.Fatal("missing calendar accepted")
	}
	c.MarketOpen = func(context.Context, string, time.Time) (bool, error) { return true, nil }
	q, ok := c.equityQuote(context.Background(), "MU", at)
	if !ok || q.Price.String() != "100" || q.BidPrice.String() != "99" {
		t.Fatal(q)
	}
	c.MarketOpen = func(context.Context, string, time.Time) (bool, error) { return false, nil }
	if _, ok := c.equityQuote(context.Background(), "MU", at); ok {
		t.Fatal("intraday quote accepted during closed market")
	}
}
func TestTokenizedBalanceKeepsOriginalWalletAndDoesNotBecomeShares(t *testing.T) {
	c := Collector{Client: fixture{
		"/sapi/v1/asset/get-funding-asset":        `[{"asset":"MUB","free":"5","locked":"0","freeze":"0","withdrawing":"0"}]`,
		"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[]}]`,
		"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[{"symbol":"MU"}]}`,
		"/sapi/v1/equity/market/tokenized-assets": `[{"assetCode":"MUB","underlyingEquitySymbol":"MU","multiplier":"2","multiplierValid":true}]`}}
	r, err := c.Collect(context.Background(), "funding")
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Asset != "MUB" || r.Items[0].Class != "other" || r.Items[0].Quantity.String() != "5" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestUnresolvedEarnPrincipalIsExcludedFromPricedSubtotal(t *testing.T) {
	at := time.Unix(1000, 0)
	fx := Quote{Price: d("1"), Source: "synthetic", PricedAt: at}
	c := Collector{Now: func() time.Time { return at }, Prices: FreezePrices(nil, nil, &fx), Client: fixture{
		"/sapi/v1/simple-earn/flexible/position1": `{"rows":[{"productId":"F1","asset":"USDT","totalAmount":"100","redeemingAmt":"100"}],"total":1}`,
		"/sapi/v1/simple-earn/locked/position1":   `{"rows":[],"total":0}`}}
	r, err := c.Collect(context.Background(), "earn")
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Price != nil || r.Components["flexible:F1"]["valuationBlockedReason"] == "" {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestMissingEarnTotalCannotConfirmEmptyWallet(t *testing.T) {
	c := Collector{Client: fixture{"/sapi/v1/simple-earn/flexible/position1": `{"rows":[]}`}}
	if _, err := c.Collect(context.Background(), "earn"); err == nil {
		t.Fatal("missing total accepted")
	}
}
func TestFundingDisputedPrincipalNotPriced(t *testing.T) {
	at := time.Unix(1000, 0)
	fx := Quote{Price: d("1"), Source: "synthetic", PricedAt: at}
	c := Collector{Now: func() time.Time { return at }, Prices: FreezePrices(nil, nil, &fx), Client: fixture{
		"/sapi/v1/asset/get-funding-asset":        `[{"asset":"USDT","free":"100","locked":"0","freeze":"1","withdrawing":"0"}]`,
		"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[]}]`,
		"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[]}`,
		"/sapi/v1/equity/market/tokenized-assets": `[]`}}
	r, err := c.Collect(context.Background(), "funding")
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Price != nil || r.Items[0].Quantity.String() != "100" {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestConfirmedZeroDoesNotBecomeMissingPrice(t *testing.T) {
	c := Collector{Client: fixture{"/api/v3/account": `{"balances":[{"asset":"BTC","free":"0","locked":"0"}]}`}}
	r, err := c.Collect(context.Background(), "spot")
	if err != nil || !r.Complete || len(r.Items) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}
func TestLockedPositionNumericIDKeepsExactDigits(t *testing.T) {
	c := Collector{Client: fixture{
		"/sapi/v1/simple-earn/flexible/position1": `{"rows":[],"total":0}`,
		"/sapi/v1/simple-earn/locked/position1":   `{"rows":[{"positionId":9007199254740993123,"asset":"USDT","amount":"200","status":"HOLDING"}],"total":1}`}}
	r, err := c.Collect(context.Background(), "earn")
	if err != nil || r.Items[0].Key != "locked:9007199254740993123" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestSpotIgnoresConfiguredBalancesBeforeValuation(t *testing.T) {
	c := Collector{IgnoredAssets: []string{"IGNORED"}, Client: fixture{
		"/api/v3/account": `{"balances":[{"asset":"IGNORED","free":"2","locked":"0"},{"asset":"USD","free":"3","locked":"0"}]}`,
	}, Prices: FreezePrices(nil, nil, nil)}
	r, err := c.Collect(context.Background(), "spot")
	if err != nil || !r.Complete || len(r.Items) != 1 || r.Items[0].Asset != "USD" || len(r.Components) != 1 {
		t.Fatalf("filtered balances: %+v, %v", r, err)
	}
}

type equityCloseFunc func(context.Context, string, time.Time) (Quote, bool)

func (f equityCloseFunc) CloseQuote(ctx context.Context, symbol string, at time.Time) (Quote, bool) {
	return f(ctx, symbol, at)
}

func TestFundingCloseUsesSnapshotTimeAcrossMarketClose(t *testing.T) {
	at := time.Date(2026, 11, 27, 18, 0, 0, 0, time.UTC)
	c := Collector{Client: fixture{
		"/sapi/v1/equity/market/tokenized-assets": "[]",
		"/sapi/v1/asset/get-funding-asset":        "[]",
		"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[{"asset":"EQ_MU","free":"2","locked":"0","freeze":"0","withdrawing":"0"}]}]`,
		"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[{"symbol":"MU"}]}`,
	}, Now: func() time.Time { return at.Add(time.Second) }}
	c.EquityCloses = equityCloseFunc(func(_ context.Context, symbol string, snapshot time.Time) (Quote, bool) {
		if symbol != "MU" || !snapshot.Equal(c.SnapshotAt) {
			t.Fatalf("unexpected lookup %s at %s", symbol, snapshot)
		}
		return Quote{Price: d("100.25"), PricedAt: at, TradingDay: "2026-11-27", VerifiedClose: true}, !snapshot.Before(at)
	})
	c.SnapshotAt = at.Add(-time.Second)
	r, err := c.Collect(context.Background(), "funding")
	if err != nil || r.Complete || len(r.Items) != 1 || r.Items[0].Price != nil || r.Items[0].Quantity.String() != "2" {
		t.Fatalf("pre-close batch: %+v, %v", r, err)
	}
	c.SnapshotAt = at
	r, err = c.Collect(context.Background(), "funding")
	if err != nil || !r.Complete || len(r.Items) != 1 || r.Items[0].Value().String() != "200.5" || !r.Quotes["EQ_MU"].PricedAt.Equal(at) {
		t.Fatalf("closed batch: %+v, %v", r, err)
	}
}

type equityQuoteFunc func(context.Context, string, time.Time) (Quote, bool)

func (f equityQuoteFunc) Quote(ctx context.Context, symbol string, at time.Time) (Quote, bool) {
	return f(ctx, symbol, at)
}

func TestFundingMarketDataUsesBatchTime(t *testing.T) {
	snapshot := time.Date(2026, 11, 27, 17, 59, 0, 0, time.UTC)
	observed := snapshot.Add(61 * time.Second)
	c := Collector{Client: fixture{
		"/sapi/v1/equity/market/tokenized-assets": "[]",
		"/sapi/v1/asset/get-funding-asset":        `[{"asset":"USD","free":"800","locked":"0","freeze":"0","withdrawing":"0"}]`,
		"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[{"asset":"EQ_MU","free":"2","locked":"0","freeze":"0","withdrawing":"0"}]}]`,
		"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[{"symbol":"MU"}]}`,
	}, Now: func() time.Time { return observed }, SnapshotAt: snapshot}
	c.EquityQuotes = equityQuoteFunc(func(_ context.Context, symbol string, at time.Time) (Quote, bool) {
		if symbol != "MU" || !at.Equal(snapshot) {
			t.Fatalf("unexpected quote lookup %s at %s", symbol, at)
		}
		return Quote{Price: d("101.25"), PricedAt: snapshot, Source: "longbridge-intraday-minute-close",
			Path: "MU/USD", MarketOpen: true, TradingDay: "2026-11-27"}, true
	})
	r, err := c.Collect(t.Context(), "funding")
	q := r.Quotes["EQ_MU"]
	if err != nil || !r.Complete || !r.ObservedAt.Equal(observed) || len(r.Items) != 2 ||
		q.Source != "longbridge-intraday-minute-close" || q.VerifiedClose || !q.PricedAt.Equal(snapshot) {
		t.Fatalf("intraday batch: %+v, %v", r, err)
	}
	for _, item := range r.Items {
		if item.Key == "EQ_MU" {
			if value := item.Value(); value == nil || value.String() != "202.5" {
				t.Fatalf("unexpected holding value: %+v", item)
			}
		}
	}
}

func TestFundingHynixFormerTicker(t *testing.T) {
	at := time.Date(2026, 3, 6, 15, 0, 0, 0, time.UTC)
	for _, ticker := range []string{"SKHY", "SKHYV"} {
		t.Run(ticker, func(t *testing.T) {
			c := Collector{Client: fixture{
				"/sapi/v1/equity/market/tokenized-assets": `[]`,
				"/sapi/v1/asset/get-funding-asset":        `[{"asset":"EQ_SKHY","free":"3","locked":"0","freeze":"0","withdrawing":"0"}]`,
				"/sapi/v1/asset/wallet/balance":           `[{"walletName":"Funding","assetBalances":[{"asset":"EQ_SKHYV","free":"3","locked":"0","freeze":"0","withdrawing":"0"}]}]`,
				"/sapi/v1/equity/market/exchangeInfo":     `{"symbols":[{"symbol":"` + ticker + `"}]}`,
			}, Prices: FreezePrices(map[string]Quote{"us_equity:SKHY": {Price: d("10"), Source: "synthetic", PricedAt: at, MarketOpen: true}}, nil, nil), Now: func() time.Time { return at }}
			r, err := c.Collect(context.Background(), "funding")
			if err != nil || !r.Complete || len(r.Items) != 1 {
				t.Fatalf("result = %+v, err = %v", r, err)
			}
			i := r.Items[0]
			if i.Asset != "EQ_SKHY" || i.Symbol == nil || *i.Symbol != "SKHY" || i.Class != "us_equity" || i.Value() == nil || i.Value().String() != "30" {
				t.Fatalf("holding = %+v", i)
			}
		})
	}
}
