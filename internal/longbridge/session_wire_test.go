package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/exchange"
	"bifrost/internal/priceobservations"
)

func TestEquityEvidenceRequiresMatchingWireSession(t *testing.T) {
	for _, tc := range []struct{ name, target, endpoint, tag, want string }{
		{"regular-intraday-numeric-conflict", "2026-07-10T15:45:00Z", "intraday", `"trade_session":2`, ""},
		{"regular-intraday-camel-conflict", "2026-07-10T15:45:00Z", "intraday", `"tradeSession":2`, ""},
		{"regular-history-camel-conflict", "2026-07-10T15:45:00Z", "minute", `"tradeSession":"POST_TRADE"`, ""},
		{"daily-numeric-conflict", "2026-07-11T15:45:00Z", "daily", `"trade_session":2`, ""},
		{"daily-camel-conflict", "2026-07-11T15:45:00Z", "daily", `"tradeSession":"POST_TRADE"`, ""},
		{"premarket-minute-numeric", "2026-07-10T12:45:00Z", "minute", `"trade_session":1`, "103"},
		{"premarket-minute-protojson", "2026-07-10T12:45:00Z", "minute", `"tradeSession":"PRE_TRADE"`, "103"},
		{"premarket-tick-numeric", "2026-07-10T12:45:00Z", "tick", `"trade_session":1`, "103"},
		{"premarket-tick-protojson", "2026-07-10T12:45:00Z", "tick", `"tradeSession":"PRE_TRADE"`, "103"},
		{"regular-intraday-omitted", "2026-07-10T15:45:00Z", "intraday", "", "103"},
		{"regular-intraday-explicit", "2026-07-10T15:45:00Z", "intraday", `"tradeSession":"NORMAL_TRADE"`, "103"},
		{"regular-minute-null", "2026-07-10T15:45:00Z", "minute", `"tradeSession":null`, "103"},
		{"regular-minute-unknown-enum", "2026-07-10T15:45:00Z", "minute", `"tradeSession":99`, ""},
		{"regular-minute-unknown-name", "2026-07-10T15:45:00Z", "minute", `"tradeSession":"UNKNOWN_TRADE"`, ""},
		{"regular-intraday-conflicting-aliases", "2026-07-10T15:45:00Z", "intraday", `"trade_session":0,"tradeSession":2`, ""},
		{"regular-history-repeated-key", "2026-07-10T15:45:00Z", "minute", `"tradeSession":2,"tradeSession":0`, ""},
		{"daily-omitted", "2026-07-11T15:45:00Z", "daily", "", "103"},
		{"daily-explicit-regular", "2026-07-11T15:45:00Z", "daily", `"tradeSession":"NORMAL_TRADE"`, "103"},
		{"premarket-minute-omitted", "2026-07-10T12:45:00Z", "minute", "", ""},
		{"premarket-tick-omitted", "2026-07-10T12:45:00Z", "tick", "", ""},
		{"premarket-tick-null", "2026-07-10T12:45:00Z", "tick", `"tradeSession":null`, ""},
		{"premarket-tick-conflicting-aliases", "2026-07-10T12:45:00Z", "tick", `"trade_session":1,"tradeSession":"POST_TRADE"`, ""},
		{"regular-snapshot-protojson", "2026-07-10T15:45:00Z", "quote", `"tradeStatus":"NORMAL"`, "103"},
		{"regular-snapshot-conflicting-status", "2026-07-10T15:45:00Z", "quote", `"trade_status":0,"tradeStatus":1`, ""},
		{"regular-snapshot-conflicting-session", "2026-07-10T15:45:00Z", "quote", `"tradeSession":"POST_TRADE"`, ""},
		{"premarket-snapshot-protojson", "2026-07-10T12:45:00Z", "preQuote", "", "103"},
		{"premarket-snapshot-conflicting-session", "2026-07-10T12:45:00Z", "preQuote", `"tradeSession":"POST_TRADE"`, ""},
		{"premarket-snapshot-conflicting-price", "2026-07-10T12:45:00Z", "preQuote", `"last_done":"999"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := parseClientTime(t, tc.target)
			stamp := target.Add(-time.Minute).Unix()
			day := parseClientTime(t, "2026-07-10T04:00:00Z")
			fields := tc.tag
			if fields != "" {
				fields = "," + fields
			}
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260709","20260710","20260713"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":"0","timestamp":0,"volume":0}}]}`
					if tc.endpoint == "quote" {
						body = fmt.Sprintf(`{"secuQuote":[{"symbol":"MU.US","lastDone":"103","timestamp":"%d"%s}]}`, stamp, fields)
					}
					if tc.endpoint == "preQuote" {
						body = fmt.Sprintf(`{"secuQuote":[{"symbol":"MU.US","tradeStatus":"NORMAL","preMarketQuote":{"lastDone":"103","timestamp":"%d","volume":"7"%s}}]}`, stamp, fields)
					}
				case "/quote/intraday":
					body = `{"symbol":"MU.US","lines":[]}`
					if tc.endpoint == "intraday" {
						body = fmt.Sprintf(`{"symbol":"MU.US","lines":[{"price":"103","timestamp":"%d","volume":"7"%s}]}`, stamp, fields)
					}
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
					if tc.endpoint == "daily" {
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"100","timestamp":"%d","volume":"1","trade_session":0}]}`, day.Add(15*time.Hour).Unix())
					}
					if tc.endpoint == "tick" {
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"103","timestamp":"%d","volume":"7"%s}]}`, stamp, fields)
					}
				case "/quote/history-candlesticks":
					var args struct{ Period string }
					if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
						t.Fatal(err)
					}
					body = `{"symbol":"MU.US","candlesticks":[]}`
					if tc.endpoint == "minute" && args.Period == "ONE_MINUTE" {
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"close":"103","timestamp":"%d","volume":"7"%s}]}`, stamp, fields)
					}
					if tc.endpoint == "daily" && args.Period == "DAY" {
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"close":"103","timestamp":"%d","volume":"7"%s}]}`, day.Unix(), fields)
					}
				default:
					t.Fatalf("unexpected request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, target)
			for _, entry := range []string{"live", "historical"} {
				var q collection.Quote
				var ok bool
				var err error
				req := priceobservations.Request{
					Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance",
					TargetAt: target, AsOf: target,
				}
				var obs []priceobservations.Observation
				if entry == "live" {
					obs, err = priceobservations.ResolveLive(t.Context(), nil, p, req)
				} else if target.UTC().Hour() == 15 {
					obs, err = exchange.NewHistoricalPrices(&http.Client{}, p).ClosingPrices(t.Context(), req)
				} else {
					q, ok, err = p.HistoricalQuote(t.Context(), "MU", target)
				}
				if len(obs) == 1 && obs[0].Quote != nil {
					q, ok = *obs[0].Quote, true
				}
				var got string
				if ok {
					got = q.Price.String()
				}
				if got != tc.want {
					t.Errorf("%s: got price %q, source %q, err %v, want price %q", entry, got, q.Source, err, tc.want)
				}
			}
		})
	}
}
