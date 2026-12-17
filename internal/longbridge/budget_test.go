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

func TestTargetQuoteRetainsEvidenceWhenASourceTimesOut(t *testing.T) {
	for _, session := range []struct {
		name, target, bar, snapshot, tradesSession string
	}{
		{"closed", "2026-07-11T15:45:00Z", "2026-07-10T23:58:00Z", "/quote/quotes", "2"},
		{"post-market", "2026-07-10T23:45:00Z", "2026-07-10T23:43:00Z", "/quote/quotes", "2"},
		{"regular", "2026-07-10T15:45:00Z", "2026-07-10T15:43:00Z", "/quote/intraday", "0"},
	} {
		for _, slow := range []string{"snapshot", "minute", "short-retry", "late-retry", "late-minute-retry", "cancel", "wall-clock"} {
			if slow == "wall-clock" && session.name != "closed" {
				continue
			}
			for _, entry := range []string{"live", "closing"} {
				t.Run(session.name+"/"+slow+"/"+entry, func(t *testing.T) {
					check := func(t *testing.T) {
						target := parseClientTime(t, session.target)
						bar := parseClientTime(t, session.bar)
						timeouts := holdingrequest.DefaultTimeouts()
						prerequisiteDelay, tradesDelay := 9900*time.Millisecond, 4*time.Second
						saveReserve := 5 * time.Second
						lateRetry := strings.HasPrefix(slow, "late-")
						if lateRetry {
							prerequisiteDelay, tradesDelay = 0, 0
						}
						if slow == "wall-clock" {
							// Exercise the real context timer with a shorter configured executor window.
							timeouts.Request, timeouts.Price = 80*time.Millisecond, 800*time.Millisecond
							prerequisiteDelay, tradesDelay, saveReserve = 0, 0, 40*time.Millisecond
						}
						ctx, cancel := context.WithTimeout(t.Context(), timeouts.Price)
						defer cancel()
						slowPath := session.snapshot
						if slow == "minute" || slow == "late-minute-retry" {
							slowPath = "/quote/history-candlesticks"
						}
						client := NewClient("synthetic-key", "synthetic-secret", "synthetic-token")
						t.Cleanup(client.Close)
						var attempts, timeoutsSeen, minuteCalls int
						client.config.Client = &http.Client{Transport: clientRoundTripper(func(req *http.Request) (*http.Response, error) {
							path := req.URL.Path
							status, headers := http.StatusOK, http.Header{"Content-Type": {"application/json"}}
							var data string
							if path == "/quote/history-candlesticks" {
								minuteCalls++
							}
							switch {
							case path == slowPath && slow == "cancel":
								cancel()
								return nil, req.Context().Err()
							case path == slowPath:
								attempts++
								if (lateRetry || slow == "short-retry") && attempts == 1 {
									status = http.StatusRequestTimeout
									delay := "1"
									if lateRetry {
										delay = "53"
									}
									headers.Set("Retry-After", delay)
									data = "{}"
									break
								}
								<-req.Context().Done()
								timeoutsSeen++
								return nil, req.Context().Err()
							default:
								switch path {
								case "/quote/markets/trading-days":
									time.Sleep(prerequisiteDelay)
									data = `{"trade_day":["20260710","20260713"]}`
								case "/quote/static-info":
									time.Sleep(prerequisiteDelay)
									data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
								case "/quote/quotes":
									data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"4"}}]}`, bar.Add(-30*time.Second).Unix())
								case "/quote/trades":
									time.Sleep(tradesDelay)
									data = `{"symbol":"MU.US","trades":[]}`
								case "/quote/intraday":
									data = fmt.Sprintf(`{"symbol":"MU.US","lines":[{"price":"103","timestamp":"%d","volume":"4"}]}`, bar.Unix())
								case "/quote/history-candlesticks":
									data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"103","volume":"4","trade_session":%s}]}`, bar.Unix(), session.tradesSession)
								default:
									t.Fatalf("unexpected request %s", path)
								}
							}
							body := `{"code":0,"data":` + data + `}`
							return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
						})}
						executor := holdingrequest.NewExecutor(timeouts, nil, 1, 1)
						ctx, wallet := executor.Requests(ctx, holdingrequest.Normal, nil)
						provider := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
						request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
						var result []priceobservations.Observation
						err := holdingrequest.Run(ctx, func(ctx context.Context) (err error) {
							switch {
							case entry == "live":
								result, err = priceobservations.ResolveLive(ctx, nil, provider, request)
							case session.name == "post-market":
								q, ok, err := provider.HistoricalQuote(ctx, request.Asset, request.TargetAt)
								if ok {
									result = []priceobservations.Observation{{Quote: &q}}
								}
								return err
							default:
								result, err = exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(ctx, request)
							}
							return err
						})
						if slow == "cancel" {
							if ctx.Err() != context.Canceled || err == nil || minuteCalls != 0 {
								t.Fatalf("upstream cancellation: context=%v err=%v minutes=%d", ctx.Err(), err, minuteCalls)
							}
							return
						}
						deadline, _ := ctx.Deadline()
						if err != nil || len(result) != 1 || result[0].Quote == nil || result[0].Quote.Price.String() != "103" || minuteCalls == 0 {
							t.Fatalf("expected qualified 103 USD; result=%+v err=%v, source timeouts=%d minute requests=%d", result, err, timeoutsSeen, minuteCalls)
						}
						if remaining := time.Until(deadline); remaining < saveReserve {
							t.Fatalf("time left to save: %v", remaining)
						}
						if !lateRetry && timeoutsSeen == 0 || lateRetry && attempts != 1 || slow == "short-retry" && attempts < 2 {
							t.Fatalf("unexpected failure coverage: attempts=%d timeouts=%d", attempts, timeoutsSeen)
						}
						if retries := wallet.Finish(err).RetryCount; retries > 2 {
							t.Fatalf("executor exceeded the shared retry limit: %d", retries)
						}
					}
					if slow == "wall-clock" {
						check(t)
					} else {
						synctest.Test(t, check)
					}
				})
			}
		}
	}
}
