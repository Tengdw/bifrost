package longbridge

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/priceobservations"
)

func TestClosedMarketUsesLastVerifiedAfterHoursTrade(t *testing.T) {
	for _, tt := range []struct {
		name, target, trade, nextOpen, tradingDay, calendar, dayStart string
	}{
		{"half-day weekend", "2026-11-28T18:00:00Z", "2026-11-27T21:58:00Z", "2026-11-30T14:30:00Z", "2026-11-27",
			`{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}`, "2026-11-27T05:00:00Z"},
		{"Thanksgiving", "2026-11-26T18:00:00Z", "2026-11-26T00:58:00Z", "2026-11-27T14:30:00Z", "2026-11-25",
			`{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}`, "2026-11-25T05:00:00Z"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := parseClientTime(t, tt.target)
			trade := parseClientTime(t, tt.trade)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = tt.calendar
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"7"}}]}`, trade.Unix())
				case "/quote/history-candlesticks":
					body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"100"}]}`, parseClientTime(t, tt.dayStart).Unix())
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, target.Add(-time.Hour))
			q, ok, err := p.LiveQuote(t.Context(), "MU", target)
			if err != nil || !ok || q.Price.String() != "103" || q.SourceSession != "post_market" ||
				q.TradingDay != tt.tradingDay || !q.PricedAt.Equal(trade) ||
				!q.ValidBefore.Equal(parseClientTime(t, tt.nextOpen)) {
				t.Fatalf("weekend quote = %+v, ok = %v, err = %v", q, ok, err)
			}
		})
	}
}

func TestEmptyExtendedSessionUsesVerifiedPreviousTrade(t *testing.T) {
	fridayTrade := parseClientTime(t, "2026-11-27T21:58:00Z")
	for _, tt := range []struct {
		name, target, overnightTrade, price, source string
		postAvailable, closeAvailable, postTrade    bool
	}{
		{"Sunday overnight before its first trade", "2026-11-30T02:00:00Z", "", "103", "longbridge-post-market-quote", true, true, true},
		{"new overnight trade", "2026-11-30T02:15:00Z", "2026-11-30T02:07:00Z", "104", "longbridge-overnight-quote", true, true, true},
		{"previous trade available only from ticks", "2026-11-30T02:00:00Z", "", "103", "longbridge-post-market-quote", false, true, true},
		{"no verified prior extension", "2026-11-30T02:00:00Z", "", "100", "longbridge-daily-close", false, true, false},
		{"no verified price", "2026-11-30T02:00:00Z", "", "", "", false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := parseClientTime(t, tt.target)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					overnight := `{"last_done":"0","timestamp":"0","volume":"0"}`
					if tt.overnightTrade != "" {
						overnight = fmt.Sprintf(`{"last_done":"104","timestamp":"%d","volume":"1"}`, parseClientTime(t, tt.overnightTrade).Unix())
					}
					post := "null"
					if tt.postAvailable {
						post = fmt.Sprintf(`{"last_done":"103","timestamp":"%d","volume":"7"}`, fridayTrade.Unix())
					}
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"over_night_quote":%s,"post_market_quote":%s}]}`, overnight, post)
				case "/quote/trades":
					at, price, session := fridayTrade, "103", 2
					if !tt.postTrade {
						at, price, session = parseClientTime(t, "2026-11-27T17:59:00Z"), "100", 0
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":%q,"timestamp":"%d","volume":"1","trade_session":%d}]}`, price, at.Unix(), session)
				case "/quote/history-candlesticks":
					if !tt.closeAvailable {
						body = `{"symbol":"MU.US","candlesticks":[]}`
						break
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"100"}]}`, parseClientTime(t, "2026-11-27T05:00:00Z").Unix())
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, target)
			results, err := priceobservations.ResolveLive(t.Context(), nil, p, priceobservations.Request{
				Instrument: "synthetic:MU", Asset: "MU", Provider: "binance", Class: "us_equity", TargetAt: target, AsOf: target,
			})
			if err != nil || len(results) != 1 {
				t.Fatalf("resolve = %+v, %v", results, err)
			}
			q := results[0].Quote
			if tt.price == "" {
				if q != nil || results[0].Reason != priceobservations.EquitySessionNoTrades {
					t.Fatalf("no eligible prior price: %+v", results[0])
				}
				return
			}
			if q == nil || q.Price.String() != tt.price || q.Source != tt.source {
				t.Fatalf("quote = %+v, want %s from %s", q, tt.price, tt.source)
			}
			if tt.price == "103" && !q.PricedAt.Equal(fridayTrade) {
				t.Fatalf("lost previous trade time: %+v", q)
			}
		})
	}
}

func TestEmptyPremarketPrefersCompletedOvernightTrade(t *testing.T) {
	target := parseClientTime(t, "2026-11-30T09:15:00Z")
	overnight := parseClientTime(t, "2026-11-30T02:07:00Z")
	friday := parseClientTime(t, "2026-11-27T21:58:00Z")
	client := clientWithHTTP(t, func(req *http.Request) (int, string) {
		var body string
		switch req.URL.Path {
		case "/quote/markets/trading-days":
			body = `{"trade_day":["20261127","20261130"],"half_trade_day":["20261127"]}`
		case "/quote/static-info":
			body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
		case "/quote/quotes":
			body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,
				"pre_market_quote":{"last_done":"0","timestamp":"0","volume":"0"},
				"over_night_quote":{"last_done":"104","timestamp":"%d","volume":"1"},
				"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"7"}}]}`, overnight.Unix(), friday.Unix())
		case "/quote/trades":
			body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"104","timestamp":"%d","volume":"1","trade_session":3}]}`, overnight.Unix())
		default:
			t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
		}
		return http.StatusOK, `{"code":0,"data":` + body + `}`
	})
	q, ok, err := NewProviderWithExtendedTrades(client, target).LiveQuote(t.Context(), "MU", target)
	if err != nil || !ok || q.Price.String() != "104" || q.SourceSession != "overnight" ||
		q.TradingDay != "2026-11-30" || !q.PricedAt.Equal(overnight) {
		t.Fatalf("overnight fallback = %+v, ok = %v, err = %v", q, ok, err)
	}
}
