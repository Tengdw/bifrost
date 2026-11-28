package exchange

import (
	"context"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"bifrost/internal/precision"
)

const (
	displayUSDMURL    = "https://fapi.binance.com/fapi/v1/exchangeInfo"
	displaySpotSymbol = `{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","baseAssetPrecision":8,"quotePrecision":8,"filters":[
		{"filterType":"MARKET_LOT_SIZE","stepSize":"0.00001000"},
		{"filterType":"LOT_SIZE","stepSize":"0.00100000"},
		{"filterType":"PRICE_FILTER","tickSize":"0.01000000"}]}`
	displaySpotResponse = `{"symbols":[` + displaySpotSymbol + `,
		{"symbol":"币USDT","baseAsset":"币","quoteAsset":"USDT","status":"TRADING","filters":[
			{"filterType":"LOT_SIZE","stepSize":"1.00000000"},
			{"filterType":"PRICE_FILTER","tickSize":"0.00000000000000000025"}]},
		{"symbol":"HALTUSDT","baseAsset":"HALT","quoteAsset":"USDT","status":"HALT"}]}`
	displayUSDMResponse = `{"symbols":[
		{"symbol":"BTCUSDT","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","quantityPrecision":9,"pricePrecision":9,"filters":[
			{"filterType":"PRICE_FILTER","tickSize":"0.10"},
			{"filterType":"LOT_SIZE","stepSize":"1"}]},
		{"symbol":"BTCUSDT_261225","baseAsset":"BTC","quoteAsset":"USDT","status":"TRADING","filters":[
			{"filterType":"LOT_SIZE","stepSize":"0.0500"},
			{"filterType":"PRICE_FILTER","tickSize":"0.00000000"}]},
		{"symbol":"SETTLINGUSDT","baseAsset":"SETTLING","quoteAsset":"USDT","status":"SETTLING"}]}`
)

func TestLoadDisplayPrecisionReadsIndependentPublicMarkets(t *testing.T) {
	fixtures := map[string]priceFixture{
		priceTestSymbolsURL: {body: displaySpotResponse},
		displayUSDMURL:      {body: displayUSDMResponse},
	}
	client := priceTestClient(t, fixtures, nil)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	for endpoint := range fixtures {
		u, err := url.Parse(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "synthetic"}})
	}
	client.Jar = jar

	zero, one, two, three, twenty := 0, 1, 2, 3, 20
	for _, tc := range []struct {
		market string
		want   map[string]precision.Rule
	}{
		{"spot", map[string]precision.Rule{
			"BTCUSDT": {Base: "BTC", Quote: "USDT", QuantityDigits: &three, PriceDigits: &two},
			"币USDT":   {Base: "币", Quote: "USDT", QuantityDigits: &zero, PriceDigits: &twenty},
		}},
		{"usdm", map[string]precision.Rule{
			"BTCUSDT":        {Base: "BTC", Quote: "USDT", QuantityDigits: &zero, PriceDigits: &one},
			"BTCUSDT_261225": {Base: "BTC", Quote: "USDT", QuantityDigits: &two},
		}},
	} {
		t.Run(tc.market, func(t *testing.T) {
			got, err := LoadDisplayPrecision(context.Background(), client, tc.market)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("rules = %+v, want %+v", got, tc.want)
			}
		})
	}
	if client.Jar != jar {
		t.Error("loader modified the caller's cookie jar")
	}
}

func TestLoadDisplayPrecisionRejectsInvalidCatalogs(t *testing.T) {
	valid := `{"symbols":[` + displaySpotSymbol + `]}`
	for _, tc := range []struct{ name, body, wantErr string }{
		{"missing symbols", `{}`, "no active symbols"},
		{"null symbols", `{"symbols":null}`, "no active symbols"},
		{"empty symbols", `{"symbols":[]}`, "no active symbols"},
		{"inactive market", strings.ReplaceAll(valid, "TRADING", "HALT"), "no active symbols"},
		{"truncated JSON", valid[:len(valid)-1], "decode response"},
		{"trailing JSON", valid + `{}`, "decode response"},
		{"oversize response", valid + strings.Repeat(" ", maxExchangeInfoBytes), "size limit"},
		{"Binance error", `{"code":-1003,"msg":"rate limited"}`, "exchange error code -1003"},
		{"Binance error with symbols", `{"code":-1003,"symbols":[` + displaySpotSymbol + `]}`, "exchange error code -1003"},
		{"missing symbol", strings.Replace(valid, `"symbol":"BTCUSDT",`, "", 1), "invalid identity"},
		{"missing asset", strings.Replace(valid, `"quoteAsset":"USDT",`, "", 1), "invalid identity"},
		{"missing status", strings.Replace(valid, `"status":"TRADING",`, "", 1), "invalid identity or status"},
		{"missing lot filter", strings.Replace(valid, `"filterType":"LOT_SIZE"`, `"filterType":"UNKNOWN"`, 1), "LOT_SIZE stepSize"},
		{"missing tick size", strings.Replace(valid, `"tickSize":"0.01000000"`, `"minPrice":"0.01"`, 1), "incomplete PRICE_FILTER"},
		{"duplicate lot filter", strings.Replace(valid, "MARKET_LOT_SIZE", "LOT_SIZE", 1), "duplicate"},
		{"duplicate symbol", `{"symbols":[` + displaySpotSymbol + "," + displaySpotSymbol + `]}`, "duplicate symbol"},
		{"negative step", strings.Replace(valid, "0.00100000", "-0.00100000", 1), "nonnegative decimal"},
		{"exponent step", strings.Replace(valid, "0.00100000", "1e-3", 1), "nonnegative decimal"},
		{"numeric step", strings.Replace(valid, `"0.00100000"`, "0.00100000", 1), "decode response"},
		{"overprecision step", strings.Replace(valid, "0.00100000", "0.000000000000000000001", 1), "exceeds 20 digits"},
		{"overprecision tick", strings.Replace(valid, "0.01000000", "0.000000000000000000001", 1), "exceeds 20 digits"},
		{"partial catalog", `{"symbols":[` + displaySpotSymbol + `,{"symbol":"ETHUSDT","baseAsset":"ETH","quoteAsset":"USDT","status":"TRADING"}]}`, "ETHUSDT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := priceTestClient(t, map[string]priceFixture{priceTestSymbolsURL: {body: tc.body}}, nil)
			got, err := LoadDisplayPrecision(context.Background(), client, "spot")
			if got != nil || err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("rules = %+v, error = %v, want nil rules and error containing %q", got, err, tc.wantErr)
			}
		})
	}
}

func TestLoadDisplayPrecisionHandlesRequestFailures(t *testing.T) {
	fixtures := map[string]priceFixture{
		priceTestSymbolsURL: {body: displaySpotResponse},
		displayUSDMURL:      {status: http.StatusTooManyRequests, header: http.Header{"Retry-After": {"5"}}},
	}
	client := priceTestClient(t, fixtures, nil)
	ctx := context.Background()
	got, err := LoadDisplayPrecision(ctx, client, "usdm")
	var limited rateLimited
	if got != nil || !errors.As(err, &limited) || limited.RetryDelay().Seconds() != 5 {
		t.Errorf("rate limited rules = %+v, error = %v", got, err)
	}
	if got, err := LoadDisplayPrecision(ctx, client, "spot"); err != nil || len(got) != 2 {
		t.Errorf("spot rules after USD-M failure = %+v, error = %v", got, err)
	}
	if got, err := LoadDisplayPrecision(ctx, client, "coinm"); got != nil || err == nil {
		t.Errorf("unsupported market rules = %+v, error = %v", got, err)
	}

	fixtures[displayUSDMURL] = priceFixture{
		status: http.StatusFound,
		header: http.Header{"Location": {"https://example.invalid/exchangeInfo"}},
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		t.Error("loader used the caller's redirect policy")
		return nil
	}
	if got, err := LoadDisplayPrecision(ctx, client, "usdm"); got != nil || err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Errorf("redirect rules = %+v, error = %v", got, err)
	}

	ctx, cancel := context.WithCancel(ctx)
	cancel()
	client = priceTestClient(t, fixtures, func(req *http.Request) error { return req.Context().Err() })
	if got, err := LoadDisplayPrecision(ctx, client, "spot"); got != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled rules = %+v, error = %v", got, err)
	}
}
