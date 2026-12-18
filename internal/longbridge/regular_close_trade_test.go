package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/collection"
)

func TestSpecPriorRegularLastTradeBeforeDailyClose(t *testing.T) {
	friday := parseClientTime(t, "2026-07-10T04:00:00Z")
	for _, market := range []struct {
		name, calendar, afterClose string
		closeHour                  int
	}{
		{"regular", `{"trade_day":["20260710","20260713"]}`, "2026-07-10T20:00:30Z", 16},
		{"half-day", `{"half_trade_day":["20260710"],"trade_day":["20260713"]}`, "2026-07-10T17:00:30Z", 13},
	} {
		for _, evidence := range []string{"final-second", "earlier-trade", "snapshot-only", "conflicting-final-second", "legacy"} {
			closeAt := friday.Add(time.Duration(market.closeHour) * time.Hour)
			lastTrade := closeAt.Add(-time.Second)
			if evidence == "earlier-trade" || evidence == "snapshot-only" {
				lastTrade = closeAt.Add(-time.Minute)
			}
			for _, when := range []string{market.afterClose, "2026-07-11T15:45:00Z"} {
				for _, entry := range []string{"live", "closing"} {
					if when == market.afterClose && entry == "closing" {
						continue
					}
					for _, hasDaily := range []bool{true, false} {
						t.Run(fmt.Sprintf("%s/%s/%s/%s/daily=%t", market.name, evidence, when, entry, hasDaily), func(t *testing.T) {
							target := parseClientTime(t, when)
							dailyRequests := 0
							client := clientWithHTTP(t, func(req *http.Request) (int, string) {
								var data string
								switch req.URL.Path {
								case "/quote/markets/trading-days":
									data = market.calendar
								case "/quote/static-info":
									data = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
								case "/quote/quotes":
									stamp := lastTrade
									if evidence == "snapshot-only" {
										stamp = closeAt.Add(-time.Second)
									}
									data = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","last_done":"103","timestamp":%d,"volume":10,"post_market_quote":{"timestamp":0,"last_done":"0","volume":0}}]}`, stamp.Unix())
								case "/quote/trades":
									rows := fmt.Sprintf(`{"timestamp":%d,"price":"103","volume":1,"trade_session":0}`, lastTrade.Unix())
									if evidence == "conflicting-final-second" {
										rows += fmt.Sprintf(`,{"timestamp":%d,"price":"104","volume":1,"trade_session":0},{"timestamp":%d,"price":"102","volume":1,"trade_session":0}`,
											lastTrade.Unix(), closeAt.Add(-time.Minute).Unix())
									}
									data = `{"symbol":"MU.US","trades":[` + rows + `]}`
								case "/quote/history-candlesticks":
									var args struct{ Period string }
									if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
										t.Fatal(err)
									}
									data = `{"symbol":"MU.US","candlesticks":[]}`
									if args.Period == "DAY" {
										dailyRequests++
									}
									if args.Period == "DAY" && hasDaily {
										data = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":%d,"close":"100","volume":42,"trade_session":0}]}`, friday.Unix())
									}
								default:
									t.Fatalf("unexpected request %s", req.URL.Path)
								}
								return http.StatusOK, `{"code":0,"data":` + data + `}`
							})
							effectiveAt := target
							if evidence == "legacy" {
								effectiveAt = target.Add(time.Second)
							}
							obs, err := resolveEquityAtCollectionEntry(t.Context(), NewProviderWithExtendedTrades(client, effectiveAt), target, entry)
							if err != nil || len(obs) != 1 {
								t.Fatalf("observations=%+v err=%v", obs, err)
							}
							quote := obs[0].Quote
							switch {
							case evidence == "final-second":
								fallback := collection.EquityMarketClosed
								if when == market.afterClose {
									fallback = collection.EquityNoTrades
								}
								if quote == nil || quote.Price.String() != "103" || !quote.PricedAt.Equal(lastTrade) ||
									quote.Source != "longbridge-regular-trade" || quote.SourceSession != collection.EquityRegular ||
									quote.TradingDay != "2026-07-10" || quote.EquityFallback != fallback || quote.ReceivedAt.IsZero() ||
									!quote.ValidBefore.Equal(parseClientTime(t, "2026-07-13T13:30:00Z")) ||
									quote.MarketOpen || quote.VerifiedClose || dailyRequests != 0 {
									t.Fatalf("expected verified regular trade at %s, got %+v, daily calls=%d", lastTrade, quote, dailyRequests)
								}
							case hasDaily:
								if quote == nil || quote.Price.String() != "100" || !quote.PricedAt.Equal(closeAt) || !quote.VerifiedClose {
									t.Fatalf("expected verified daily close at %s, got %+v", closeAt, quote)
								}
							default:
								if quote != nil {
									t.Fatalf("expected missing price, got %+v", quote)
								}
							}
						})
					}
				}
			}
		}
	}
}
