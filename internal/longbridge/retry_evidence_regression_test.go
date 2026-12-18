package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

func TestTargetSourcesRetryImmediateTimeoutAndKeepLaterWindows(t *testing.T) {
	for _, tt := range []struct {
		name, target, retrySource string
	}{
		{"calendar", "2026-07-10T15:45:00Z", "calendar"},
		{"currency", "2026-07-10T15:45:00Z", "currency"},
		{"regular intraday", "2026-07-10T15:45:00Z", "intraday"},
		{"regular history", "2026-07-10T15:45:00Z", "minute"},
		{"regular snapshot", "2026-07-10T15:45:00Z", "snapshot"},
		{"regular trades", "2026-07-10T15:45:00Z", "trades"},
		// Monday premarket can still need today's overnight and Friday's
		// post-market minutes before reaching the regular day candle.
		{"extended currency", "2026-07-13T12:45:00Z", "currency"},
		{"extended snapshot", "2026-07-13T12:45:00Z", "snapshot"},
		{"extended trades", "2026-07-13T12:45:00Z", "trades"},
		{"extended minute", "2026-07-13T12:45:00Z", "minute"},
		{"closed market daily candle", "2026-07-11T15:45:00Z", "daily"},
	} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(tt.name+"/"+entry, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					target := parseClientTime(t, tt.target)
					friday := parseClientTime(t, "2026-07-10T04:00:00Z")
					regular := tt.target == "2026-07-10T15:45:00Z"
					started := time.Now()
					var attempts int
					client := clientWithHTTP(t, func(req *http.Request) (int, string) {
						var source, data string
						var delay time.Duration
						switch req.URL.Path {
						case "/quote/markets/trading-days":
							source = "calendar"
							data = `{"trade_day":["20260710","20260713"]}`
							if !regular {
								delay = 4900 * time.Millisecond
							}
						case "/quote/static-info":
							source = "currency"
							data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						case "/quote/intraday":
							source = "intraday"
							data = `{"symbol":"MU.US","lines":[]}`
						case "/quote/history-candlesticks":
							var args struct{ Period string }
							if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
								t.Fatal(err)
							}
							source = "minute"
							data = `{"symbol":"MU.US","candlesticks":[]}`
							if args.Period == "DAY" {
								source = "daily"
								delay = 9500 * time.Millisecond
								data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":%d,"close":"103"}]}`, friday.Unix())
							}
						case "/quote/quotes":
							source = "snapshot"
							data = `{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"0","timestamp":0,
								"pre_market_quote":{"last_done":"0","timestamp":0,"volume":0},
								"post_market_quote":{"last_done":"0","timestamp":0,"volume":0},
								"over_night_quote":{"last_done":"0","timestamp":0,"volume":0}}]}`
						case "/quote/trades":
							source = "trades"
							tradedAt := friday.Add(15 * time.Hour)
							if regular {
								tradedAt = target.Add(-2 * time.Second)
								delay = 9500 * time.Millisecond
							}
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"103","volume":1,"trade_session":0}]}`, tradedAt.Unix())
						default:
							t.Fatalf("unexpected request %s", req.URL.Path)
						}
						if source == tt.retrySource {
							attempts++
							if attempts == 1 {
								return http.StatusRequestTimeout, "{}"
							}
						}
						select {
						case <-time.After(delay):
							return http.StatusOK, `{"code":0,"data":` + data + `}`
						case <-req.Context().Done():
							return http.StatusGatewayTimeout, "{}"
						}
					})
					timeouts := holdingrequest.DefaultTimeouts()
					ctx, cancel := context.WithTimeout(t.Context(), timeouts.Price)
					defer cancel()
					executor := holdingrequest.NewExecutor(timeouts, nil, 2, 2)
					priority := holdingrequest.Normal
					if entry == "closing" {
						priority = holdingrequest.Recent
					}
					ctx, _ = executor.Requests(ctx, priority, nil)
					provider := NewProviderWithExtendedTrades(client, target)
					price, err := quoteAtTestTarget(ctx, provider, target, entry)
					if err != nil || price != "103" ||
						attempts < 2 || time.Since(started) > timeouts.Price-5*time.Second {
						t.Fatalf("expected retry and 103 USD within the price window: attempts=%d elapsed=%s price=%s err=%v",
							attempts, time.Since(started), price, err)
					}
				})
			})
		}
	}
}

func TestRequiredSourcesRetryAfterFullRequestTimeout(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, tt := range []struct {
			name, route string
			queued      bool
		}{
			{"calendar", "/quote/markets/trading-days", false},
			{"calendar after queueing", "/quote/markets/trading-days", true},
			{"currency", "/quote/static-info", false},
		} {
			t.Run(entry+"/"+tt.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					target := parseClientTime(t, "2026-07-10T15:45:00Z")
					started := time.Now()
					attempts := 0
					client := clientWithHTTP(t, func(req *http.Request) (int, string) {
						var data string
						switch req.URL.Path {
						case "/quote/markets/trading-days":
							if tt.route == "/quote/static-info" {
								time.Sleep(9900 * time.Millisecond)
							}
							data = `{"trade_day":["20260710","20260713"]}`
						case "/quote/static-info":
							data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						case "/quote/intraday":
							data = `{"symbol":"MU.US","lines":[]}`
						case "/quote/history-candlesticks":
							data = `{"symbol":"MU.US","candlesticks":[]}`
						case "/quote/quotes":
							select {
							case <-time.After(9500 * time.Millisecond):
							case <-req.Context().Done():
								return http.StatusGatewayTimeout, "{}"
							}
							data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"103","timestamp":"%d"}]}`, target.Unix()-1)
						default:
							t.Fatalf("unexpected request %s", req.URL.Path)
						}
						return http.StatusOK, `{"code":0,"data":` + data + `}`
					})
					successful := client.config.Client.Transport
					client.config.Client.Transport = clientRoundTripper(func(req *http.Request) (*http.Response, error) {
						if req.URL.Path == tt.route {
							attempts++
							if attempts == 1 {
								<-req.Context().Done()
								return nil, req.Context().Err()
							}
							select {
							case <-time.After(2 * time.Second):
							case <-req.Context().Done():
								return nil, req.Context().Err()
							}
						}
						return successful.RoundTrip(req)
					})
					timeouts := holdingrequest.DefaultTimeouts()
					ctx, cancel := context.WithTimeout(t.Context(), timeouts.Price)
					defer cancel()
					executor := holdingrequest.NewExecutor(timeouts, nil, 2, 2)
					if tt.queued {
						for range 2 {
							go func() {
								err := executor.WithRequest(ctx, holdingrequest.Normal, func(context.Context) error {
									time.Sleep(7 * time.Second)
									return nil
								})
								if err != nil {
									t.Errorf("competing request: %v", err)
								}
							}()
						}
						synctest.Wait()
					}
					priority := holdingrequest.Normal
					if entry == "closing" {
						priority = holdingrequest.Recent
					}
					ctx, _ = executor.Requests(ctx, priority, nil)
					provider := NewProviderWithExtendedTrades(client, target)
					obs, err := resolveEquityAtCollectionEntry(ctx, provider, target, entry)
					if err != nil || len(obs) != 1 || obs[0].Quote == nil || obs[0].Quote.Price.String() != "103" || attempts != 2 ||
						time.Since(started) > timeouts.Price-5*time.Second {
						t.Fatalf("expected 103 USD after a request deadline with time to persist: attempts=%d, elapsed=%s, obs=%+v, err=%v",
							attempts, time.Since(started), obs, err)
					}
				})
			})
		}
	}
}

func TestMalformedRegularSnapshotReportsDecodeFailure(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, tt := range []struct {
			name, price, stamp string
			trade              bool
		}{
			{"zero", `"0"`, "0", false},
			{"invalid price", `{"invalid":true}`, "0", false},
			{"invalid timestamp", `"103"`, `{"invalid":true}`, false},
			{"verified fallback trade", `{"invalid":true}`, "0", true},
		} {
			t.Run(entry+"/"+tt.name, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/intraday":
						data = `{"symbol":"MU.US","lines":[]}`
					case "/quote/history-candlesticks":
						data = `{"symbol":"MU.US","candlesticks":[]}`
					case "/quote/quotes":
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":%s,"timestamp":%s}]}`, tt.price, tt.stamp)
					case "/quote/trades":
						data = `{"symbol":"MU.US","trades":[]}`
						if tt.trade {
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"103","volume":1,"trade_session":0}]}`, target.Unix()-2)
						}
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + data + `}`
				})
				executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
				ctx, _ := executor.Requests(t.Context(), holdingrequest.Normal, nil)
				obs, err := resolveEquityAtCollectionEntry(ctx, NewProviderWithExtendedTrades(client, target), target, entry)
				if len(obs) != 1 {
					t.Fatalf("expected one observation: obs=%+v err=%v", obs, err)
				}
				if tt.trade {
					if err != nil || obs[0].Quote == nil || obs[0].Quote.Price.String() != "103" {
						t.Fatalf("expected verified trade: obs=%+v err=%v", obs, err)
					}
					return
				}
				if obs[0].Quote != nil {
					t.Fatalf("expected absent quote: obs=%+v err=%v", obs, err)
				}
				switch {
				case tt.name == "zero":
					if err != nil || obs[0].Reason != priceobservations.MissingEquity {
						t.Fatalf("expected missing quote: obs=%+v err=%v", obs, err)
					}
				case entry == "live":
					if err != nil || obs[0].Reason != priceobservations.SourceFailed {
						t.Fatalf("expected source failure: obs=%+v err=%v", obs, err)
					}
				case holdingrequest.Classified(err).Code != holdingrequest.InvalidResponse:
					t.Fatalf("expected invalid response: obs=%+v err=%v", obs, err)
				}
			})
		}
	}
}

func TestRegularInvalidEvidenceReportsFailureUnlessAnotherSourcePrices(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, scenario := range []string{"empty", "snapshot-null", "intraday-unreadable", "mislabelled-trade", "independent-trade"} {
			t.Run(entry+"/"+scenario, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/intraday":
						lines := ""
						if scenario == "intraday-unreadable" || scenario == "independent-trade" {
							lines = fmt.Sprintf(`{"price":{},"timestamp":%d,"volume":2}`, target.Unix()-60)
						}
						data = `{"symbol":"MU.US","lines":[` + lines + `]}`
					case "/quote/history-candlesticks":
						data = `{"symbol":"MU.US","candlesticks":[]}`
					case "/quote/quotes":
						price := `"0"`
						if scenario == "snapshot-null" {
							price = "null"
						}
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":%s,"timestamp":%d}]}`, price, target.Unix()-30)
					case "/quote/trades":
						trade := ""
						switch scenario {
						case "mislabelled-trade":
							trade = fmt.Sprintf(`{"price":"103","timestamp":%d,"volume":1,"trade_session":1}`, target.Unix()-2)
						case "independent-trade":
							trade = fmt.Sprintf(`{"price":"103","timestamp":%d,"volume":1,"trade_session":0}`, target.Unix()-2)
						}
						data = `{"symbol":"MU.US","trades":[` + trade + `]}`
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + data + `}`
				})
				obs, err := resolveEquityAtCollectionEntry(t.Context(), NewProviderWithExtendedTrades(client, target), target, entry)
				if len(obs) != 1 {
					t.Fatalf("obs=%+v err=%v", obs, err)
				}
				if scenario == "independent-trade" {
					if err != nil || obs[0].Quote == nil || obs[0].Quote.Price.String() != "103" {
						t.Fatalf("valid trade control: obs=%+v err=%v", obs, err)
					}
					return
				}
				if obs[0].Quote != nil {
					t.Fatal("unexpected quote")
				}
				if scenario == "empty" {
					if err != nil || obs[0].Reason != priceobservations.MissingEquity {
						t.Fatalf("empty control: obs=%+v err=%v", obs, err)
					}
					return
				}
				if scenario == "mislabelled-trade" {
					if entry == "live" && obs[0].Reason != priceobservations.EquitySessionUnverified ||
						entry == "closing" && !errors.Is(err, collection.ErrEquitySessionUnverified) {
						t.Fatalf("expected unverified session: obs=%+v err=%v", obs, err)
					}
				} else if entry == "live" && obs[0].Reason != priceobservations.SourceFailed ||
					entry == "closing" && holdingrequest.Classified(err).Code != holdingrequest.InvalidResponse {
					t.Fatalf("expected invalid response: obs=%+v err=%v", obs, err)
				}
			})
		}
	}
}
