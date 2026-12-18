package longbridge

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

func TestRegularIntradayRejectsConflictingSession(t *testing.T) {
	target := parseClientTime(t, "2026-07-10T15:45:00Z")
	for _, tt := range []struct{ name, session, wantPrice string }{
		{"explicit post-market minute", `,"trade_session":2`, "104"},
		{"explicit regular minute", `,"trade_session":0`, "103"},
		{"legacy minute without a session field", "", "103"},
	} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(tt.name+"/"+entry, func(t *testing.T) {
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/intraday":
						data = fmt.Sprintf(`{"symbol":"MU.US","lines":[{"price":"103","timestamp":"%d","volume":"7"%s}]}`, target.Add(-time.Minute).Unix(), tt.session)
					case "/quote/history-candlesticks":
						data = `{"symbol":"MU.US","candlesticks":[]}`
					case "/quote/quotes":
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"104","timestamp":"%d"}]}`, target.Unix()-1)
					default:
						t.Fatalf("unexpected request: %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + data + `}`
				})
				provider := NewProviderWithExtendedTrades(client, target)
				request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
				var result []priceobservations.Observation
				var err error
				if entry == "live" {
					result, err = priceobservations.ResolveLive(t.Context(), nil, provider, request)
				} else {
					result, err = exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(t.Context(), request)
				}
				if err != nil || len(result) != 1 || result[0].Quote == nil || result[0].Quote.Price.String() != tt.wantPrice {
					t.Fatalf("expected %s USD: result=%+v err=%v", tt.wantPrice, result, err)
				}
			})
		}
	}
}

func TestRegularSnapshotGetsFullWindowAfterEmptyMinutes(t *testing.T) {
	checkRegularSnapshotBudget(t, 0, 9500*time.Millisecond)
}

func TestRegularSnapshotGetsFullWindowAfterQueueing(t *testing.T) {
	checkRegularSnapshotBudget(t, 3*time.Second, 8*time.Second)
}

func checkRegularSnapshotBudget(t *testing.T, queued, snapshotDelay time.Duration) {
	t.Helper()
	for _, entry := range []string{"live", "closing"} {
		t.Run(entry, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				timeouts := holdingrequest.DefaultTimeouts()
				ctx, cancel := context.WithTimeout(t.Context(), timeouts.Price)
				defer cancel()
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var data string
					delay := 9900 * time.Millisecond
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
						delay = snapshotDelay
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"103","timestamp":"%d"}]}`, target.Unix()-1)
					case "/quote/trades":
						delay = 0
						data = `{"symbol":"MU.US","trades":[]}`
					default:
						t.Fatalf("unexpected request: %s", req.URL.Path)
					}
					timer := time.NewTimer(delay)
					defer timer.Stop()
					select {
					case <-timer.C:
						return http.StatusOK, `{"code":0,"data":` + data + `}`
					case <-req.Context().Done():
						return http.StatusGatewayTimeout, "{}"
					}
				})
				executor := holdingrequest.NewExecutor(timeouts, nil, 1, 1)
				if queued > 0 {
					go func() {
						// Join during the last minute request and take the slot
						// before the provider queues its snapshot.
						time.Sleep(39500 * time.Millisecond)
						err := executor.WithRequest(ctx, holdingrequest.Normal, func(context.Context) error {
							time.Sleep(queued)
							return nil
						})
						if err != nil {
							t.Errorf("competing request: %v", err)
						}
					}()
				}
				requestCtx, wallet := executor.Requests(ctx, holdingrequest.Normal, nil)
				provider := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
				request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
				var result []priceobservations.Observation
				err := holdingrequest.Run(requestCtx, func(ctx context.Context) (err error) {
					if entry == "live" {
						result, err = priceobservations.ResolveLive(ctx, nil, provider, request)
					} else {
						result, err = exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(ctx, request)
					}
					return err
				})
				wallet.Finish(err)
				if err != nil || len(result) != 1 || result[0].Quote == nil || result[0].Quote.Price.String() != "103" ||
					result[0].Quote.Source != "longbridge-regular-quote" {
					t.Fatalf("expected qualified 103 USD regular snapshot: result=%+v err=%v", result, err)
				}
				deadline, _ := ctx.Deadline()
				if remaining := time.Until(deadline); remaining < 5*time.Second {
					t.Fatalf("time left to save: %v", remaining)
				}
			})
		})
	}
}
