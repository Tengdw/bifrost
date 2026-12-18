package longbridge

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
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
		{"pre-market", "2026-07-10T12:45:00Z", "2026-07-10T12:43:00Z", "/quote/quotes", "1"},
		{"post-market", "2026-07-10T23:45:00Z", "2026-07-10T23:43:00Z", "/quote/quotes", "2"},
		{"regular", "2026-07-10T15:45:00Z", "2026-07-10T15:43:00Z", "/quote/intraday", "0"},
	} {
		for _, slow := range []string{"snapshot", "minute", "short-retry", "late-retry", "late-minute-retry", "slow-minute-after-timeout", "slow-minute-after-retry", "endpoint-rate-limit", "ip-rate-limit", "gateway-rate-limit", "gateway-duration-rate-limit", "unknown-rate-limit", "parallel-minutes", "parallel-retries", "cancel", "wall-clock"} {
			if strings.HasPrefix(slow, "parallel-") && session.name != "regular" ||
				slow == "wall-clock" && session.name != "closed" ||
				slow == "slow-minute-after-retry" && session.name != "pre-market" ||
				session.name == "pre-market" && !strings.HasPrefix(slow, "slow-minute") {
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
						lateRetry := strings.HasPrefix(slow, "late-") || slow == "slow-minute-after-retry"
						rateLimit := strings.HasSuffix(slow, "rate-limit")
						if strings.HasPrefix(slow, "late-") {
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
						parallel := strings.HasPrefix(slow, "parallel-")
						parallelRetries := slow == "parallel-retries"
						minuteStarted := make(chan struct{})
						intradayStarted := make(chan struct{})
						var overlap bool
						var historyInFlight atomic.Bool
						var waitingDuringHistory bool
						var limitedAt time.Time
						client.config.Client = &http.Client{Transport: clientRoundTripper(func(req *http.Request) (*http.Response, error) {
							path := req.URL.Path
							status, headers := http.StatusOK, http.Header{"Content-Type": {"application/json"}}
							var data string
							code := "0"
							if path == "/quote/history-candlesticks" {
								minuteCalls++
								if parallel && minuteCalls == 1 {
									close(minuteStarted)
									<-intradayStarted
								}
								if parallelRetries {
									historyInFlight.Store(true)
									time.Sleep(2500 * time.Millisecond)
									historyInFlight.Store(false)
									headers.Set("Retry-After", "1")
									return &http.Response{StatusCode: http.StatusRequestTimeout, Header: headers, Body: io.NopCloser(strings.NewReader("{}"))}, nil
								}
								if strings.HasPrefix(slow, "slow-minute") || slow == "wall-clock" {
									delay := 9500 * time.Millisecond
									if slow == "wall-clock" {
										delay = 45 * time.Millisecond
									}
									timer := time.NewTimer(delay)
									defer timer.Stop()
									select {
									case <-timer.C:
									case <-req.Context().Done():
										return nil, req.Context().Err()
									}
								}
							}
							switch {
							case path == slowPath && parallelRetries:
								attempts++
								if attempts == 1 {
									close(intradayStarted)
									<-minuteStarted
								}
								status, data = http.StatusRequestTimeout, "{}"
								headers.Set("Retry-After", "1")
							case path == slowPath && parallel:
								if attempts > 0 {
									<-req.Context().Done()
									return nil, req.Context().Err()
								}
								attempts++
								close(intradayStarted)
								select {
								case <-minuteStarted:
									overlap = true
									data = `{"symbol":"MU.US","lines":[]}`
								case <-req.Context().Done():
									return nil, req.Context().Err()
								}
							case path == slowPath && slow == "cancel":
								cancel()
								return nil, req.Context().Err()
							case path == slowPath:
								attempts++
								if rateLimit {
									status = http.StatusTooManyRequests
									headers.Set("Retry-After", "53")
									data = "{}"
									switch slow {
									case "endpoint-rate-limit":
										code = "429002"
									case "ip-rate-limit":
										code = "429001"
									case "gateway-rate-limit", "gateway-duration-rate-limit":
										status, code = http.StatusOK, `"459101"`
										if slow == "gateway-duration-rate-limit" {
											limitedAt = time.Now()
											headers.Set("Retry-After", "90s")
										}
									}
									break
								}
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
							body := `{"code":` + code + `,"data":` + data + `}`
							return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
						})}
						slots := 1
						if parallel {
							slots = 2
						}
						executor := holdingrequest.NewExecutor(timeouts, nil, slots, 1)
						ctx, wallet := executor.Requests(ctx, holdingrequest.Normal, func(progress holdingrequest.Progress) {
							if parallelRetries && historyInFlight.Load() && progress.RequestPhase != nil && *progress.RequestPhase == holdingrequest.Waiting {
								waitingDuringHistory = true
							}
						})
						provider := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
						request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
						var result []priceobservations.Observation
						err := holdingrequest.Run(ctx, func(ctx context.Context) (err error) {
							switch {
							case entry == "live":
								result, err = priceobservations.ResolveLive(ctx, nil, provider, request)
							case session.name == "post-market" || session.name == "pre-market":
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
						if parallelRetries {
							if waitingDuringHistory {
								t.Error("running history request was counted as waiting for retry")
							}
							if retries := wallet.Finish(err).RetryCount; retries != 2 || attempts+minuteCalls != 4 {
								t.Fatalf("parallel minutes did not share two retries: retries=%d intraday=%d history=%d", retries, attempts, minuteCalls)
							}
							return
						}
						if rateLimit && slow != "endpoint-rate-limit" {
							for _, observation := range result {
								if observation.Quote != nil {
									t.Fatalf("shared rate limit produced a quote: %+v", observation)
								}
							}
							if minuteCalls != 0 || attempts != 1 {
								t.Fatalf("violated shared Retry-After: limited requests=%d minute requests=%d", attempts, minuteCalls)
							}
							if slow == "gateway-duration-rate-limit" {
								want := limitedAt.Add(90 * time.Second)
								for _, status := range executor.RequestStatuses() {
									if status.NextRetryAt == nil || !status.NextRetryAt.Equal(want) {
										t.Fatalf("gateway Retry-After = %v, want %v (%s)", status.NextRetryAt, want, status.Route)
									}
								}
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
						if parallel && !overlap {
							t.Fatal("independent minute requests did not overlap with two available request slots")
						}
						if !lateRetry && !rateLimit && !parallel && timeoutsSeen == 0 || (lateRetry || rateLimit) && attempts != 1 || slow == "short-retry" && attempts < 2 {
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
