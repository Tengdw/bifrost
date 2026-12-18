package longbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestFutureRowsCannotSuppressEligibleTargetEvidence(t *testing.T) {
	for _, tt := range []struct {
		name, target, evidence, session string
	}{
		{"regular trades", "2026-07-10T15:45:00Z", "trades", "0"},
		{"extended trades", "2026-07-10T23:45:00Z", "trades", "2"},
		{"intraday minutes", "2026-07-10T15:45:00Z", "intraday", "0"},
		{"regular historical minutes", "2026-07-10T15:45:00Z", "history", "0"},
		{"extended historical minutes", "2026-07-10T23:45:00Z", "history", "2"},
	} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(tt.name+"/"+entry, func(t *testing.T) {
				target := parseClientTime(t, tt.target)
				future := fmt.Sprintf(`{"timestamp":"%d","price":{},"volume":[],"close":{}}`, target.Unix())
				tick := fmt.Sprintf(`{"timestamp":%d,"price":"103","volume":1,"trade_session":%s}`, target.Unix()-2, tt.session)
				minute := fmt.Sprintf(`{"timestamp":%d,"price":"103","close":"103","volume":1,"trade_session":%s}`, target.Unix()-120, tt.session)
				lines, candles, trades := "", "", ""
				switch tt.evidence {
				case "intraday":
					lines = minute + "," + future
				case "history":
					candles = minute + "," + future
				case "trades":
					trades = tick + "," + future
				}
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/intraday":
						body = `{"symbol":"MU.US","lines":[` + lines + `]}`
					case "/quote/history-candlesticks":
						body = `{"symbol":"MU.US","candlesticks":[` + candles + `]}`
					case "/quote/quotes":
						body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"last_done":"102","timestamp":%d}]}`, target.Unix()-90)
					case "/quote/trades":
						body = `{"symbol":"MU.US","trades":[` + trades + `]}`
					default:
						t.Fatalf("unexpected quote request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + body + `}`
				})
				ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
				defer cancel()
				provider := NewProviderWithExtendedTrades(client, target)
				price, err := quoteAtTestTarget(ctx, provider, target, entry)
				if err != nil || price != "103" {
					t.Fatalf("expected qualified 103 USD evidence: price=%s err=%v", price, err)
				}
			})
		}
	}
}

func TestClosedFallbackRequiresPostMarketSnapshotAndTrades(t *testing.T) {
	target := parseClientTime(t, "2026-07-11T15:45:00Z")
	friday := parseClientTime(t, "2026-07-10T04:00:00Z")
	for _, snapshot := range []string{"missing", "all-zero"} {
		for _, entry := range []string{"live", "closing"} {
			t.Run(snapshot+"/"+entry, func(t *testing.T) {
				dailyRequests := 0
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20260710","20260713"]}`
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						field := ""
						if snapshot == "all-zero" {
							field = `,"post_market_quote":{"timestamp":0,"last_done":"0","volume":0}`
						}
						body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0` + field + `}]}`
					case "/quote/trades":
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"timestamp":%d,"price":"100","volume":1,"trade_session":0}]}`, friday.Add(15*time.Hour).Unix())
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
				if snapshot == "missing" && (q != nil || dailyRequests != 0) {
					t.Errorf("unavailable post-market snapshot accepted: quote=%+v dailyRequests=%d", q, dailyRequests)
				}
				if snapshot == "all-zero" && (err != nil || q == nil || q.Price.String() != "100" || dailyRequests != 1) {
					t.Errorf("verified no-trade control expected regular close: quote=%+v dailyRequests=%d err=%v", q, dailyRequests, err)
				}
			})
		}
	}
}

// The closing collector accepts only Beijing 23:45. At other targets use the
// same provider's historical entry to exercise the extended-session policy.
func quoteAtTestTarget(ctx context.Context, provider *Provider, target time.Time, entry string) (string, error) {
	if entry == "closing" && (target.UTC().Hour() != 15 || target.UTC().Minute() != 45) {
		q, ok, err := provider.HistoricalQuote(ctx, "MU", target)
		if !ok {
			return "", err
		}
		return q.Price.String(), err
	}
	obs, err := resolveEquityAtCollectionEntry(ctx, provider, target, entry)
	if len(obs) == 1 && obs[0].Quote != nil {
		return obs[0].Quote.Price.String(), err
	}
	return "", err
}
