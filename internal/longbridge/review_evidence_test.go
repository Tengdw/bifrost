package longbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

func TestStandardsEnvelopeEvidence(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, mode := range []string{"wrong-symbol-shadowed", "lines-shadowed", "candles-shadowed", "candles-shadowed-with-trade", "candles-control", "minute-row-duplicate", "minute-price-shadowed", "trades-shadowed", "trade-price-shadowed", "currency-shadowed", "calendar-shadowed", "data-shadowed", "data-case-shadowed", "missing-lines", "null-lines"} {
			t.Run(entry+"/"+mode, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				friday := parseClientTime(t, "2026-07-10T04:00:00Z")
				closed := strings.HasPrefix(mode, "candles-")
				if closed {
					target = parseClientTime(t, "2026-07-11T15:45:00Z")
				}
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
						if mode == "calendar-shadowed" {
							data = `{"trade_day":[],"trade_day":["20260710","20260713"]}`
						}
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						if mode == "currency-shadowed" {
							data = `{"secu_static_info":[{"symbol":"MU.US","currency":"EUR","currency":"USD"}]}`
						}
					case "/quote/quotes":
						data = `{"secu_quote":[{"symbol":"MU.US","post_market_quote":{"timestamp":0,"last_done":"0","volume":0}}]}`
					case "/quote/trades":
						data = `{"symbol":"MU.US","trades":[]}`
						if closed {
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"100","volume":1,"trade_session":0}]}`, friday.Add(15*time.Hour).Unix())
						}
						switch mode {
						case "trades-shadowed":
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[],"trades":[{"timestamp":%d,"price":"900","volume":1,"trade_session":0}]}`, target.Unix()-2)
						case "trade-price-shadowed":
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"100","price":"900","volume":1,"trade_session":0}]}`, target.Unix()-2)
						case "candles-shadowed-with-trade":
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"103","volume":1,"trade_session":2}]}`, friday.Add(18*time.Hour).Unix())
						}
					case "/quote/intraday":
						stamp := target.Add(-time.Minute).Unix()
						switch mode {
						case "wrong-symbol-shadowed":
							data = fmt.Sprintf(`{"symbol":"OTHER.US","lines":[{"timestamp":%d,"price":"900","volume":1}],"symbol":"MU.US"}`, stamp)
						case "lines-shadowed":
							data = fmt.Sprintf(`{"symbol":"MU.US","lines":[],"lines":[{"timestamp":%d,"price":"900","volume":1}]}`, stamp)
						case "minute-price-shadowed":
							data = fmt.Sprintf(`{"symbol":"MU.US","lines":[{"timestamp":%d,"price":"100","price":"900","volume":1}]}`, stamp)
						case "data-shadowed":
							return http.StatusOK, fmt.Sprintf(`{"code":0,"data":{"symbol":"OTHER.US","lines":[]},"data":{"symbol":"MU.US","lines":[{"timestamp":%d,"price":"900","volume":1}]}}`, stamp)
						case "data-case-shadowed":
							return http.StatusOK, fmt.Sprintf(`{"code":0,"data":{"symbol":"OTHER.US","lines":[]},"Data":{"symbol":"MU.US","lines":[{"timestamp":%d,"price":"900","volume":1}]}}`, stamp)
						case "minute-row-duplicate":
							data = fmt.Sprintf(`{"symbol":"MU.US","lines":[{"timestamp":%d,"price":"90","volume":1},{"timestamp":%d,"price":"110","volume":1}]}`, stamp, stamp)
						case "missing-lines":
							data = `{"symbol":"MU.US"}`
						case "null-lines":
							data = `{"symbol":"MU.US","lines":null}`
						}
					case "/quote/history-candlesticks":
						var args struct{ Period string }
						if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
							t.Fatal(err)
						}
						data = `{"symbol":"MU.US","candlesticks":[]}`
						if closed && args.Period == "DAY" {
							data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":%d,"close":"100","volume":42}]}`, friday.Unix())
						} else if closed {
							data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":%d,"close":"103","volume":1,"trade_session":2}]`, friday.Add(18*time.Hour).Unix())
							if strings.HasPrefix(mode, "candles-shadowed") {
								data += `,"candlesticks":[]`
							}
							data += "}"
						}
					default:
						t.Fatalf("unexpected %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + data + `}`
				})
				obs, err := resolveEquityAtCollectionEntry(t.Context(), NewProviderWithExtendedTrades(client, target), target, entry)
				if len(obs) != 1 {
					t.Fatalf("observations=%+v err=%v", obs, err)
				}
				wantQuote := mode == "candles-control" || mode == "candles-shadowed-with-trade"
				if quote := obs[0].Quote; quote != nil {
					t.Logf("quote=%s, source=%s, fallback=%s", quote.Price, quote.Source, quote.EquityFallback)
					if !wantQuote || quote.Price.String() != "103" {
						t.Error("ambiguous or malformed response produced a quote")
					}
					return
				}
				reason := obs[0].Reason
				if err != nil {
					reason = priceobservations.EquityFailureReason(err)
				}
				t.Logf("reason=%s err=%v", reason, err)
				if reason == priceobservations.MissingEquity || wantQuote {
					t.Error("unexpected missing price")
				}
			})
		}
	}
}

func TestStandardsRetryAfterPreservesUpstreamFailure(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		t.Run(entry, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				attempts := 0
				start := time.Now()
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					t.Fatalf("unexpected request %s", req.URL.Path)
					return 0, ""
				})
				client.config.Client.Transport = clientRoundTripper(func(req *http.Request) (*http.Response, error) {
					attempts++
					time.Sleep(9500 * time.Millisecond)
					header := make(http.Header)
					header.Set("Retry-After", "20")
					return &http.Response{StatusCode: 503, Header: header, Body: http.NoBody, Request: req}, nil
				})
				timeouts := holdingrequest.DefaultTimeouts()
				ctx, cancel := context.WithTimeout(t.Context(), timeouts.Price)
				defer cancel()
				priority := holdingrequest.Normal
				if entry == "closing" {
					priority = holdingrequest.Recent
				}
				execution := holdingrequest.NewExecutor(timeouts, nil, 2, 2)
				ctx, _ = execution.Requests(ctx, priority, nil)
				obs, err := resolveEquityAtCollectionEntry(ctx, NewProviderWithExtendedTrades(client, target), target, entry)
				if attempts != 1 || time.Since(start) != 9500*time.Millisecond || len(obs) != 1 || obs[0].Quote != nil {
					t.Fatalf("attempts=%d elapsed=%s observations=%+v err=%v", attempts, time.Since(start), obs, err)
				}
				reason := obs[0].Reason
				if err != nil {
					reason = priceobservations.EquityFailureReason(err)
				}
				t.Logf("attempts=%d elapsed=%s reason=%s err=%v", attempts, time.Since(start), reason, err)
				if reason != priceobservations.SourceFailed {
					t.Error("503 classified as a timeout")
				}
				wantRetryAt := start.Add(29500 * time.Millisecond)
				if err != nil {
					failure := holdingrequest.Classified(err)
					if failure.Code != holdingrequest.UpstreamUnavailable || !failure.RetryAt.Equal(wantRetryAt) {
						t.Fatalf("lost upstream failure or Retry-After: %+v", failure)
					}
				}
				routes := execution.RequestStatuses()
				if len(routes) != 1 || routes[0].State != "rate_limited" || routes[0].LastFailureReason != holdingrequest.UpstreamUnavailable ||
					routes[0].RetrySkippedReason != holdingrequest.WindowExpired || routes[0].NextRetryAt == nil || !routes[0].NextRetryAt.Equal(wantRetryAt) {
					t.Fatalf("lost upstream or retry admission diagnostics: %+v", routes)
				}
			})
		})
	}
}
