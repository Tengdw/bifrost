package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/exchange"
	"bifrost/internal/priceobservations"
)

func TestHistoricalEquityUsesRegularSessionAndRejectsFutureOrWrongSymbol(t *testing.T) {
	for _, name := range []string{"regular", "future", "wrong-symbol", "half-day-close", "weekend"} {
		t.Run(name, func(t *testing.T) {
			target := parseClientTime(t, "2026-11-27T15:45:00Z")
			if name == "half-day-close" {
				target = parseClientTime(t, "2026-11-27T18:00:00Z")
			}
			if name == "weekend" {
				target = parseClientTime(t, "2026-11-28T15:45:00Z")
			}
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					return 200, `{"code":0,"data":{"trade_day":["20261125","20261127"],"half_trade_day":["20261127"]}}`
				case "/quote/static-info":
					return 200, `{"code":0,"data":{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}}`
				case "/quote/history-candlesticks":
					var body struct {
						Symbol, Period string
						Session        int    `json:"trade_session"`
						Adjust         string `json:"adjust_type"`
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.Symbol != "MU.US" || body.Session != 0 || body.Adjust != "NO_ADJUST" {
						t.Fatalf("unexpected historical request: %+v %v", body, err)
					}
					symbol, start := "MU.US", target.Add(-15*time.Minute).Unix()
					if (name == "regular" || name == "future" || name == "wrong-symbol") && body.Period != "FIFTEEN_MINUTE" {
						t.Fatalf("unexpected candle period %q", body.Period)
					}
					switch name {
					case "future":
						start = target.Unix()
					case "wrong-symbol":
						symbol = "OTHER.US"
					case "half-day-close", "weekend":
						start = parseClientTime(t, "2026-11-27T05:00:00Z").Unix()
						if body.Period != "DAY" {
							t.Fatal("market was closed")
						}
					}
					return 200, fmt.Sprintf(`{"code":0,"data":{"symbol":%q,"candlesticks":[{"timestamp":%q,"close":"95.5","volume":"9"}]}}`, symbol, fmt.Sprint(start))
				default:
					t.Fatalf("unexpected nonhistorical request %s", req.URL.Path)
					return 0, ""
				}
			})
			q, ok, err := NewProvider(client).HistoricalQuote(t.Context(), "MU", target)
			switch name {
			case "future", "wrong-symbol":
				if ok {
					t.Fatalf("unsupported bar accepted: %+v", q)
				}
			case "regular":
				if err != nil || !ok || !q.MarketOpen || !q.PricedAt.Equal(target) || q.Price.String() != "95.5" {
					t.Fatalf("regular close = %+v, %t, %v", q, ok, err)
				}
			default:
				want := parseClientTime(t, "2026-11-27T18:00:00Z")
				if err != nil || !ok || !q.VerifiedClose || !q.PricedAt.Equal(want) || q.TradingDay != "2026-11-27" {
					t.Fatalf("verified close = %+v, %t, %v", q, ok, err)
				}
			}
		})
	}
}

func TestLiveEquityResolutionDistinguishesCalendarFailureFromMissingQuote(t *testing.T) {
	target := parseClientTime(t, "2026-11-27T15:45:00Z")
	request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity",
		Provider: "binance", TargetAt: target, AsOf: target}
	for _, tc := range []struct {
		code    int
		payload string
		want    priceobservations.Reason
	}{
		{503, `{"code":503,"message":"synthetic upstream failure"}`, priceobservations.SourceFailed},
		{200, `{"code":0,"data":{"trade_day":[],"half_trade_day":[]}}`, priceobservations.MissingEquity},
	} {
		client := clientWithHTTP(t, func(req *http.Request) (int, string) {
			if req.URL.Path != "/quote/markets/trading-days" {
				t.Fatalf("unexpected request %s", req.URL.Path)
			}
			return tc.code, tc.payload
		})
		observations, err := priceobservations.ResolveLive(t.Context(), nil, NewProvider(client), request)
		if err != nil || len(observations) != 1 || observations[0].Quote != nil || observations[0].Reason != tc.want {
			t.Errorf("HTTP %d: observations=%+v err=%v want %s", tc.code, observations, err, tc.want)
		}
	}
}

func TestHistoricalEquityUsesTargetPolicyAfterActivation(t *testing.T) {
	effective := parseClientTime(t, "2026-11-27T15:45:00Z")
	for _, tt := range []struct {
		name, target, period, wantSource, wantMarketAt string
		session                                        int
	}{
		{"regular", "2026-11-27T15:45:00Z", "ONE_MINUTE", "longbridge-regular-1m-close", "2026-11-27T15:44:00Z", 0},
		{"five minute boundary", "2026-11-27T15:45:00Z", "ONE_MINUTE", "longbridge-regular-1m-close", "2026-11-27T15:39:00Z", 0},
		{"stale plus future", "2026-11-27T15:45:00Z", "ONE_MINUTE", "", "2026-11-27T15:38:00Z", 0},
		{"weekend", "2026-11-28T15:45:00Z", "ONE_MINUTE", "longbridge-post-market-1m-close", "2026-11-27T21:59:00Z", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := parseClientTime(t, tt.target)
			marketAt := parseClientTime(t, tt.wantMarketAt)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					return 200, `{"code":0,"data":{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}}`
				case "/quote/static-info":
					return 200, `{"code":0,"data":{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}}`
				case "/quote/intraday":
					return 200, `{"code":0,"data":{"symbol":"MU.US","lines":[]}}`
				case "/quote/quotes":
					return 200, `{"code":0,"data":{"secu_quote":[{"symbol":"MU.US","trade_status":0}]}}`
				case "/quote/trades":
					return 200, `{"code":0,"data":{"symbol":"MU.US","trades":[]}}`
				case "/quote/history-candlesticks":
					var body struct {
						Period  string
						Session int `json:"trade_session"`
					}
					if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
						t.Fatal(err)
					}
					wantScope := 0
					if tt.session != 0 {
						wantScope = 100
					}
					if body.Period != tt.period || body.Session != wantScope {
						t.Fatalf("historical request = %+v, want %s scope %d", body, tt.period, wantScope)
					}
					return 200, fmt.Sprintf(`{"code":0,"data":{"symbol":"MU.US","candlesticks":[
						{"timestamp":"%d","close":"999","volume":"9","trade_session":%d},
						{"timestamp":"%d","close":"103.125","volume":"9","trade_session":%d}
					]}}`, target.Unix(), tt.session, marketAt.Unix(), tt.session)
				default:
					t.Fatalf("unexpected historical request %s", req.URL.Path)
					return 0, ""
				}
			})
			public := &http.Client{Transport: clientRoundTripper(func(req *http.Request) (*http.Response, error) {
				t.Fatalf("unexpected non-equity request: %s", req.URL.Path)
				return nil, nil
			})}
			source := exchange.NewHistoricalPrices(public, NewProviderWithExtendedTrades(client, effective))
			results, err := source.ClosingPrices(t.Context(), priceobservations.Request{
				Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target,
			})
			if err != nil || len(results) != 1 || results[0].Origin != priceobservations.Backfill ||
				!results[0].TargetAt.Equal(target) {
				t.Fatalf("historical observation = %+v, %v", results, err)
			}
			q := results[0].Quote
			if tt.wantSource == "" {
				if q != nil || results[0].Reason != priceobservations.MissingEquity {
					t.Fatalf("future or stale quote accepted: %+v", q)
				}
				return
			}
			if q == nil || q.Price.String() != "103.125" || q.Source != tt.wantSource ||
				!q.PricedAt.Equal(marketAt.Add(time.Minute)) || !q.ReceivedAt.After(q.PricedAt) || q.Basis == nil || q.Basis.Currency != "USD" {
				t.Fatalf("historical quote = %+v", q)
			}
		})
	}
}
