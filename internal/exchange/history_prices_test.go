package exchange_test

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"bifrost/internal/exchange"
	"bifrost/internal/priceobservations"
)

type historicalTransport func(*http.Request) (*http.Response, error)

func (f historicalTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHistoricalClosingPriceUsesExactCandleAndHistoricalUSD(t *testing.T) {
	target := time.Date(2024, 5, 11, 15, 45, 0, 0, time.UTC)
	for _, futureFX := range []bool{false, true} {
		t.Run(fmt.Sprint(futureFX), func(t *testing.T) {
			client := &http.Client{Transport: historicalTransport(func(r *http.Request) (*http.Response, error) {
				q := r.URL.Query()
				if r.URL.Host != "api.binance.com" || r.URL.Path != "/api/v3/klines" || q.Get("interval") != "15m" ||
					q.Get("startTime") != fmt.Sprint(target.Add(-15*time.Minute).UnixMilli()) ||
					q.Get("endTime") != fmt.Sprint(target.UnixMilli()-1) {
					t.Fatalf("unexpected public history request %s", r.URL)
				}
				bar := func(end time.Time, price string) string {
					return fmt.Sprintf("[[%d,\"1\",\"1\",\"1\",%q,\"1\",%d,\"1\",1,\"1\",\"1\",\"0\"]]",
						end.Add(-15*time.Minute).UnixMilli(), price, end.UnixMilli()-1)
				}
				body := "[]"
				switch q.Get("symbol") {
				case "BTCUSDT":
					body = bar(target, "100")
				case "USDTUSD":
					end := target
					if futureFX {
						end = target.Add(15 * time.Minute)
					}
					body = bar(end, "0.98")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			source := exchange.NewHistoricalPrices(client, nil)
			results, err := source.ClosingPrices(t.Context(), priceobservations.Request{
				Instrument: "crypto:BTC", Asset: "BTC", Class: "other", Provider: "binance", TargetAt: target,
			})
			if err != nil || len(results) != 1 {
				t.Fatalf("closing prices = %+v, %v", results, err)
			}
			got := results[0]
			if futureFX {
				if got.Quote != nil || got.Reason != priceobservations.MissingFX {
					t.Fatalf("future FX was accepted: %+v", got)
				}
			} else if got.Quote == nil || got.Quote.Price.String() != "98" || got.Quote.Basis.FX.Rate.String() != "0.98" ||
				!got.Quote.Basis.FX.PricedAt.Equal(target.Add(-time.Millisecond)) || !got.Quote.Basis.PricedAt.Equal(target.Add(-time.Millisecond)) {
				t.Fatalf("quote or provenance = %+v", got.Quote)
			}
		})
	}
}

func TestHistoricalClosingPriceScopesOKXFallbackToConfirmedCandles(t *testing.T) {
	target := time.Date(2024, 5, 11, 15, 45, 0, 0, time.UTC)
	for _, tt := range []struct {
		provider, confirm string
		fallback          bool
	}{
		{"binance", "1", false},
		{"okx", "0", false},
		{"okx", "1", true},
	} {
		t.Run(tt.provider+tt.confirm, func(t *testing.T) {
			client := &http.Client{Transport: historicalTransport(func(r *http.Request) (*http.Response, error) {
				query := r.URL.Query()
				body := "[]"
				switch {
				case r.URL.Host == "api.binance.com" && r.URL.Path == "/api/v3/klines":
					if query.Get("symbol") == "USDTUSD" {
						body = fmt.Sprintf("[[%d,\"1\",\"1\",\"1\",\"1.02\",\"1\",%d,\"1\",1,\"1\",\"1\",\"0\"]]",
							target.Add(-15*time.Minute).UnixMilli(), target.UnixMilli()-1)
					}
				case r.URL.Host == "openapi.okx.com" && r.URL.Path == "/api/v5/market/history-candles" && tt.provider == "okx":
					if query.Get("instId") != "BTC-USDT" || query.Get("bar") != "15m" || query.Get("after") != fmt.Sprint(target.UnixMilli()) {
						t.Fatalf("unexpected OKX history request %s", r.URL)
					}
					body = fmt.Sprintf(`{"code":"0","data":[[%q,"1","1","1","100","1","1","1",%q]]}`,
						fmt.Sprint(target.Add(-15*time.Minute).UnixMilli()), tt.confirm)
				default:
					t.Fatalf("unexpected historical request %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			results, err := exchange.NewHistoricalPrices(client, nil).ClosingPrices(t.Context(), priceobservations.Request{
				Instrument: "crypto:BTC", Asset: "BTC", Class: "other", Provider: tt.provider, TargetAt: target,
			})
			if err != nil || len(results) == 0 || results[0].Scope != priceobservations.Shared || results[0].Quote != nil {
				t.Fatalf("shared result = %+v %v", results, err)
			}
			if tt.provider == "binance" && len(results) != 1 {
				t.Fatalf("unexpected restricted fallback result: %+v", results)
			}
			if tt.provider == "okx" {
				if len(results) != 2 || results[1].Scope != priceobservations.OKXFallback || (results[1].Quote != nil) != tt.fallback {
					t.Fatalf("fallback result = %+v", results)
				}
				if q := results[1].Quote; q != nil && (q.Price.String() != "102" || !q.Basis.PricedAt.Equal(target) ||
					q.Basis.Market != "okx_spot" || q.Basis.FX.Market != "binance_spot") {
					t.Fatalf("fallback basis = %+v", q.Basis)
				}
			}
		})
	}
}
