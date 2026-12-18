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

func TestRegularSnapshotGetsFullWindowAfterEmptyMinutes(t *testing.T) {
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
						delay = 9500 * time.Millisecond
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
				ctx, wallet := executor.Requests(ctx, holdingrequest.Normal, nil)
				provider := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
				request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
				var result []priceobservations.Observation
				err := holdingrequest.Run(ctx, func(ctx context.Context) (err error) {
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
