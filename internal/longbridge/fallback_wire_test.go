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
	"bifrost/internal/exchange"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"

	quotev1 "github.com/longbridge/openapi-protobufs/gen/go/quote"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestRegularRetryLeavesTimeForFallbackTrade(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, retry := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/retry=%v", entry, retry), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					target := parseClientTime(t, "2026-07-10T15:45:00Z")
					ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
					defer cancel()
					started := time.Now()
					intradayCalls := 0
					client := clientWithHTTP(t, func(req *http.Request) (int, string) {
						delay := 9900 * time.Millisecond
						status := http.StatusOK
						var data string
						switch req.URL.Path {
						case "/quote/markets/trading-days":
							delay = 8900 * time.Millisecond
							data = `{"trade_day":["20260710","20260713"]}`
						case "/quote/static-info":
							delay = 8900 * time.Millisecond
							data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						case "/quote/intraday":
							intradayCalls++
							data = `{"symbol":"MU.US","lines":[]}`
							if intradayCalls == 1 {
								delay = 2 * time.Second
								if retry {
									status = http.StatusRequestTimeout
								}
							}
						case "/quote/history-candlesticks":
							data = `{"symbol":"MU.US","candlesticks":[]}`
						case "/quote/quotes":
							data = `{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"0","timestamp":"0"}]}`
						case "/quote/trades":
							delay = 7 * time.Second
							data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":"%d","price":"103","volume":"1","trade_session":0}]}`, target.Unix()-1)
						default:
							t.Fatalf("unexpected request %s", req.URL.Path)
						}
						deadline, _ := req.Context().Deadline()
						t.Logf("%s sent at %s, window %s", req.URL.Path, time.Since(started), time.Until(deadline))
						select {
						case <-time.After(delay):
							return status, `{"code":0,"data":` + data + `}`
						case <-req.Context().Done():
							return http.StatusGatewayTimeout, "{}"
						}
					})
					executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
					ctx, _ = executor.Requests(ctx, holdingrequest.Normal, nil)
					provider := NewProviderWithExtendedTrades(client, target)
					obs, err := resolveEquityAtCollectionEntry(ctx, provider, target, entry)
					if err != nil || len(obs) != 1 || obs[0].Quote == nil ||
						obs[0].Quote.Price.String() != "103" || obs[0].Quote.Source != "longbridge-regular-trade" {
						t.Fatalf("missing qualified 103 USD trade: obs=%+v err=%v", obs, err)
					}
				})
			})
		}
	}
}

func TestRegularHistoricalMinuteRejectsPostMarketAliases(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		for _, alias := range []string{`"trade_session":2`, `"tradeSession":2`, `"tradeSession":"POST_TRADE"`} {
			t.Run(entry+"/"+alias, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-10T15:45:00Z")
				history := fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"999","volume":"1",%s}]}`, target.Add(-time.Minute).Unix(), alias)
				var sdk quotev1.SecurityCandlestickResponse
				if err := protojson.Unmarshal([]byte(history), &sdk); err != nil || len(sdk.Candlesticks) != 1 || sdk.Candlesticks[0].TradeSession != quotev1.TradeSession_POST_TRADE {
					t.Fatalf("locked SDK protobuf can't decode explicit post-market evidence: %s %v", history, err)
				}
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
						data = history
					case "/quote/quotes":
						data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"103","timestamp":"%d"}]}`, target.Unix()-1)
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + data + `}`
				})
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()
				executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
				ctx, _ = executor.Requests(ctx, holdingrequest.Normal, nil)
				provider := NewProviderWithExtendedTrades(client, target)
				obs, err := resolveEquityAtCollectionEntry(ctx, provider, target, entry)
				if err != nil || len(obs) != 1 || obs[0].Quote == nil {
					t.Fatalf("missing regular quote: obs=%+v err=%v", obs, err)
				}
				if got := obs[0].Quote.Price.String(); got != "103" {
					t.Fatalf("selected post-market minute as regular: got %s USD from %s, want 103 USD", got, obs[0].Quote.Source)
				}
			})
		}
	}
}

func resolveEquityAtCollectionEntry(ctx context.Context, provider *Provider, target time.Time, entry string) ([]priceobservations.Observation, error) {
	request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
	if entry == "live" {
		return priceobservations.ResolveLive(ctx, nil, provider, request)
	}
	return exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(ctx, request)
}

func TestClosedMarketShortMinuteRetryLeavesTimeForRegularClose(t *testing.T) {
	for _, entry := range []string{"live", "closing"} {
		t.Run(entry, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				target := parseClientTime(t, "2026-07-11T15:45:00Z")
				day := parseClientTime(t, "2026-07-10T04:00:00Z")
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()
				minuteCalls := 0
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					delay := 9900 * time.Millisecond
					status := http.StatusOK
					var data string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						data = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						delay = 8700 * time.Millisecond
						data = `{"secu_quote":[{"symbol":"MU.US","postMarketQuote":{"lastDone":"0","timestamp":0,"volume":0}}]}`
					case "/quote/trades":
						delay = 8700 * time.Millisecond
						data = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"100","timestamp":"%d","volume":"1","tradeSession":"NORMAL_TRADE"}]}`, day.Add(15*time.Hour).Unix())
					case "/quote/history-candlesticks":
						var args struct{ Period string }
						if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
							t.Fatal(err)
						}
						switch args.Period {
						case "ONE_MINUTE":
							minuteCalls++
							delay = 4 * time.Second
							data = `{"symbol":"MU.US","candlesticks":[]}`
							if minuteCalls == 1 {
								delay, status = time.Second, http.StatusRequestTimeout
							}
						case "DAY":
							data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"close":"100","timestamp":"%d","volume":"7","tradeSession":"NORMAL_TRADE"}]}`, day.Unix())
						default:
							t.Fatalf("unexpected period %s", args.Period)
						}
					default:
						t.Fatalf("unexpected request %s", req.URL.Path)
					}
					select {
					case <-time.After(delay):
						return status, `{"code":0,"data":` + data + `}`
					case <-req.Context().Done():
						return http.StatusGatewayTimeout, "{}"
					}
				})
				executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 1, 1)
				requestCtx, _ := executor.Requests(ctx, holdingrequest.Normal, nil)
				obs, err := resolveEquityAtCollectionEntry(requestCtx, NewProviderWithExtendedTrades(client, target), target, entry)
				if err != nil || len(obs) != 1 || obs[0].Quote == nil || obs[0].Quote.Price.String() != "100" ||
					obs[0].Quote.Source != "longbridge-daily-close" || minuteCalls != 2 {
					t.Fatalf("short minute retry did not leave time for verified close: obs=%+v err=%v minutes=%d", obs, err, minuteCalls)
				}
				if deadline, _ := ctx.Deadline(); time.Until(deadline) < 5*time.Second {
					t.Fatalf("time left to save: %v", time.Until(deadline))
				}
			})
		})
	}
}

func TestClosedMarketRequiresCalendarVerifiedTradeCoverage(t *testing.T) {
	target := parseClientTime(t, "2026-07-11T15:45:00Z")
	friday := parseClientTime(t, "2026-07-10T04:00:00Z")
	for _, tt := range []struct {
		name, tradeAt, row string
		session            int
		verified           bool
	}{
		{"regular before close", "2026-07-10T19:00:00Z", "", 0, true},
		{"overnight on its trading date", "2026-07-10T02:00:00Z", "", 3, true},
		{"overnight label during regular hours", "2026-07-10T19:00:00Z", "", 3, false},
		{"overnight label after an actual close at 4am", "2026-07-10T08:05:00Z", "", 3, false},
		{"overnight on Saturday", "2026-07-04T06:00:00Z", "", 3, false},
		{"regular on Sunday", "2026-07-05T19:00:00Z", "", 0, false},
		{"regular during the previous half-day post-market", "2026-07-09T19:00:00Z", "", 0, false},
		{"post-market during the previous half-day post-market", "2026-07-09T19:00:00Z", "", 2, true},
		{"post-market after the previous half-day closes at 5pm", "2026-07-09T22:00:00Z", "", 2, false},
		{"missing trade volume", "2026-07-10T19:00:00Z", `,"volume":null`, 0, false},
		{"trade after target", "2026-07-11T16:00:00Z", "", 0, false},
	} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(tt.name+"/"+entry, func(t *testing.T) {
				dailyRequests := 0
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20260710","20260713"],"half_trade_day":["20260709"]}`
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"timestamp":0,"last_done":"0","volume":0}}]}`
					case "/quote/trades":
						volume := tt.row
						if volume == "" {
							volume = `,"volume":1`
						}
						tradedAt := parseClientTime(t, tt.tradeAt)
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"100","trade_session":%d%s}]}`, tradedAt.Unix(), tt.session, volume)
					case "/quote/history-candlesticks":
						var args struct{ Period string }
						if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
							t.Fatal(err)
						}
						body = `{"symbol":"MU.US","candlesticks":[]}`
						if args.Period == "DAY" {
							dailyRequests++
							body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":%d,"close":"100","volume":42}]}`, friday.Unix())
						}
					default:
						t.Fatalf("unexpected quote request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + body + `}`
				})
				p := NewProviderWithExtendedTrades(client, target)
				obs, err := resolveEquityAtCollectionEntry(t.Context(), p, target, entry)
				if len(obs) != 1 {
					t.Fatalf("obs=%+v err=%v", obs, err)
				}
				q := obs[0].Quote
				unverified := obs[0].Reason == priceobservations.EquitySessionUnverified
				if entry == "closing" {
					unverified = errors.Is(err, collection.ErrEquitySessionUnverified)
				}
				if !tt.verified && (q != nil || dailyRequests != 0 || !unverified) {
					t.Errorf("trade did not verify post-market coverage: obs=%+v dailyRequests=%d err=%v", obs, dailyRequests, err)
				}
				if tt.verified && (err != nil || q == nil || q.Price.String() != "100" || dailyRequests != 1) {
					t.Errorf("verified no-trade control expected regular close: quote=%+v dailyRequests=%d err=%v", q, dailyRequests, err)
				}
			})
		}
	}
}
