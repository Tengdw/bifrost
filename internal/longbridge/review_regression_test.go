package longbridge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

func TestRegularRetryLeavesTimeForFallbackSnapshot(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		t.Run(entry, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()
				started := time.Now()
				intradayCalls := 0
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					delay := 9900 * time.Millisecond
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/intraday":
						intradayCalls++
						if intradayCalls == 1 {
							time.Sleep(9900 * time.Millisecond)
							return http.StatusRequestTimeout, "{}"
						}
						data = `{"symbol":"MU.US","lines":[]}`
					case "/quote/history-candlesticks":
						data = `{"symbol":"MU.US","candlesticks":[]}`
					case "/quote/quotes":
						delay = 7 * time.Second
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"103","timestamp":"%d"}]}`, target.Unix()-1)
					case "/quote/trades":
						delay = 0
						data = `{"symbol":"MU.US","trades":[]}`
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					deadline, _ := req.Context().Deadline()
					t.Logf("%s send at %s, window %s", req.URL.Path, time.Since(started), time.Until(deadline))
					select {
					case <-time.After(delay):
						return http.StatusOK, `{"code":0,"data":` + data + `}`
					case <-req.Context().Done():
						return http.StatusGatewayTimeout, "{}"
					}
				})
				executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
				requestCtx, _ := executor.Requests(ctx, holdingrequest.Normal, nil)
				provider := NewProviderWithExtendedTrades(client, target)
				request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
				var obs []priceobservations.Observation
				var err error
				if entry == "live" {
					obs, err = priceobservations.ResolveLive(requestCtx, nil, provider, request)
				} else {
					obs, err = exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(requestCtx, request)
				}
				if err != nil || len(obs) != 1 || obs[0].Quote == nil || obs[0].Quote.Price.String() != "103" {
					t.Fatalf("missing 103 USD: obs=%+v err=%v", obs, err)
				}
				if intradayCalls != 1 {
					t.Fatalf("minute retry displaced reserved fallbacks: %d intraday requests", intradayCalls)
				}
				deadline, _ := ctx.Deadline()
				if remaining := time.Until(deadline); remaining < 5*time.Second {
					t.Fatalf("time left to save: %v", remaining)
				}
			})
		})
	}
}

func TestRegularQuoteReportsPermissionFromLaterSource(t *testing.T) {
	for _, earlierStatus := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(fmt.Sprintf("%d/%s", earlierStatus, entry), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					target := parseClientTime(t, "2026-07-10T15:45:00Z")
					ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
					defer cancel()
					client := clientWithHTTP(t, func(req *http.Request) (int, string) {
						var data string
						switch req.URL.Path {
						case "/quote/markets/trading-days":
							data = `{"trade_day":["20260710","20260713"]}`
						case "/quote/static-info":
							data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						case "/quote/intraday":
							if earlierStatus != http.StatusOK {
								return earlierStatus, "{}"
							}
							data = `{"symbol":"MU.US","lines":[]}`
						case "/quote/history-candlesticks":
							data = `{"symbol":"MU.US","candlesticks":[]}`
						case "/quote/quotes":
							return http.StatusForbidden, "{}"
						case "/quote/trades":
							data = `{"symbol":"MU.US","trades":[]}`
						default:
							t.Fatalf("unexpected request %s", req.URL.Path)
						}
						return http.StatusOK, `{"code":0,"data":` + data + `}`
					})
					executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
					requestCtx, _ := executor.Requests(ctx, holdingrequest.Normal, nil)
					provider := NewProviderWithExtendedTrades(client, target)
					request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
					var actual priceobservations.Reason
					if entry == "live" {
						obs, err := priceobservations.ResolveLive(requestCtx, nil, provider, request)
						if err != nil || len(obs) != 1 || obs[0].Quote != nil {
							t.Fatalf("expected failed equity observation: %+v, %v", obs, err)
						}
						actual = obs[0].Reason
					} else {
						_, err := exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(requestCtx, request)
						if err == nil {
							t.Fatal("expected failed closing quote")
						}
						actual = priceobservations.EquityFailureReason(err)
					}
					if actual != priceobservations.PermissionDenied {
						t.Fatalf("permission denial was lost: reason=%q", actual)
					}
				})
			})
		}
	}
}

func TestClosingQuoteKeepsProviderRetryDeadline(t *testing.T) {
	for _, test := range []struct {
		name                        string
		firstStatus, snapshotStatus int
		firstRetryAfter             string
	}{
		{"history rate limited", http.StatusOK, http.StatusOK, ""},
		{"earlier upstream failure", http.StatusServiceUnavailable, http.StatusOK, ""},
		{"permission denial and independent cooldown", http.StatusServiceUnavailable, http.StatusForbidden, ""},
		{"later deadline from earlier source", http.StatusServiceUnavailable, http.StatusForbidden, "900"},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()
				var retryAt, firstRetryAt time.Time
				client := NewClient("mock-key", "mock-secret", "mock-token")
				t.Cleanup(client.Close)
				client.config.Client = &http.Client{Transport: clientRoundTripper(func(req *http.Request) (*http.Response, error) {
					status := http.StatusOK
					headers := http.Header{"Content-Type": {"application/json"}}
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"code":0,"data":{"trade_day":["20260710","20260713"]}}`
					case "/quote/static-info":
						body = `{"code":0,"data":{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}}`
					case "/quote/intraday":
						status = test.firstStatus
						if test.firstRetryAfter != "" {
							headers.Set("Retry-After", test.firstRetryAfter)
							firstRetryAt = time.Now().Add(15 * time.Minute)
						}
						body = `{"code":0,"data":{"symbol":"MU.US","lines":[]}}`
					case "/quote/history-candlesticks":
						status, body = http.StatusTooManyRequests, `{"code":429002}`
						headers.Set("Retry-After", "600")
						retryAt = time.Now().Add(10 * time.Minute)
					case "/quote/quotes":
						status = test.snapshotStatus
						body = `{"code":0,"data":{"secu_quote":[{"symbol":"MU.US","last_done":"0","timestamp":"0"}]}}`
					case "/quote/trades":
						body = `{"code":0,"data":{"symbol":"MU.US","trades":[]}}`
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}
				executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
				requestCtx, _ := executor.Requests(ctx, holdingrequest.Normal, nil)
				provider := NewProviderWithExtendedTrades(client, target)
				request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
				_, err := exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(requestCtx, request)
				if err == nil || retryAt.IsZero() {
					t.Fatalf("expected rate-limited historical quote: err=%v, retryAt=%v", err, retryAt)
				}
				for _, status := range executor.RequestStatuses() {
					if status.Route == "/quote/history-candlesticks" && (status.NextRetryAt == nil || !status.NextRetryAt.Equal(retryAt)) {
						t.Fatalf("in-memory gate lost cooldown: %+v, want %v", status, retryAt)
					}
				}
				if test.snapshotStatus == http.StatusForbidden && priceobservations.EquityFailureReason(err) != priceobservations.PermissionDenied {
					t.Fatalf("independent cooldown changed permission diagnosis: %v", err)
				}
				wantRetryAt := retryAt
				if firstRetryAt.After(wantRetryAt) {
					wantRetryAt = firstRetryAt
				}
				if got := holdingrequest.Classified(err).RetryAt; !got.Equal(wantRetryAt) {
					t.Fatalf("backfill sees retry=%v, want %v; joined error: %v", got, wantRetryAt, err)
				}
			})
		})
	}
}
