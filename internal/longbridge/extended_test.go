package longbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
)

func TestExtendedQuoteUsesTargetForActivationAndTradeCutoff(t *testing.T) {
	effective := parseClientTime(t, "2026-07-08T08:00:00Z")
	trade := effective.Add(-10 * time.Minute)
	client := clientWithHTTP(t, func(req *http.Request) (int, string) {
		var body string
		switch req.URL.Path {
		case "/quote/markets/trading-days":
			body = `{"trade_day":["20260707","20260708","20260709"]}`
		case "/quote/static-info":
			body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
		case "/quote/trades":
			body = `{"symbol":"MU.US","trades":[]}`
		case "/quote/history-candlesticks":
			day := parseClientTime(t, "2026-07-07T04:00:00Z")
			body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"100"}]}`, day.Unix())
		case "/quote/quotes":
			body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"pre_market_quote":{"last_done":"103.123456789012345678","timestamp":"%d","volume":"7"},"over_night_quote":{"last_done":"102.123456789012345678","timestamp":"%d","volume":"5"}}]}`,
				effective.Add(10*time.Minute).Unix(), trade.Unix())
		default:
			t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
		}
		return http.StatusOK, `{"code":0,"data":` + body + `}`
	})
	for _, tt := range []struct {
		name, price, source string
		target              time.Time
	}{
		{"old target with late request", "100", "longbridge-daily-close", effective.Add(-15 * time.Minute)},
		{"activate on target boundary", "", "", effective},
		{"sparse pre-market trade", "103.123456789012345678", "longbridge-pre-market-quote", effective.Add(30 * time.Minute)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewProviderWithExtendedTrades(client, effective)
			result, err := priceobservations.ResolveLive(t.Context(), nil, p, priceobservations.Request{
				Asset: "MU", Instrument: "synthetic:MU", Provider: "binance", Class: "us_equity",
				TargetAt: tt.target, AsOf: effective.Add(31 * time.Minute),
			})
			if err != nil || len(result) != 1 {
				t.Fatalf("resolve = %+v, err = %v", result, err)
			}
			q := result[0].Quote
			if tt.price == "" {
				if q != nil || result[0].Reason != priceobservations.EquitySessionUnverified {
					t.Fatalf("future trade must fail without falling back: %+v", result[0])
				}
				return
			}
			if q == nil || q.Price.String() != tt.price || q.Source != tt.source || q.ReceivedAt.IsZero() {
				t.Fatalf("quote = %+v, want %s from %s", q, tt.price, tt.source)
			}
			if tt.source == "longbridge-pre-market-quote" &&
				(q.TradingDay != "2026-07-08" || !q.PricedAt.Equal(effective.Add(10*time.Minute))) {
				t.Fatalf("incorrect trade evidence: %+v", q)
			}
		})
	}
}

func TestExtendedQuoteUsesNewYorkSessions(t *testing.T) {
	for _, tt := range []struct {
		name, target, trade, field, session, day, end string
	}{
		{"summer pre-market", "2026-07-07T08:15:00Z", "2026-07-07T08:01:00Z", "pre_market_quote", "pre_market", "2026-07-07", "2026-07-07T13:30:00Z"},
		{"winter post-market", "2026-11-25T21:30:00Z", "2026-11-25T21:01:00Z", "post_market_quote", "post_market", "2026-11-25", "2026-11-26T01:00:00Z"},
		{"half-day post-market", "2026-11-27T18:30:00Z", "2026-11-27T18:01:00Z", "post_market_quote", "post_market", "2026-11-27", "2026-11-27T22:00:00Z"},
		{"Sunday night belongs to Monday", "2026-11-30T02:00:00Z", "2026-11-30T01:01:00Z", "over_night_quote", "overnight", "2026-11-30", "2026-11-30T09:00:00Z"},
		{"overnight trade survives New York midnight", "2026-11-30T08:45:00Z", "2026-11-30T01:01:00Z", "over_night_quote", "overnight", "2026-11-30", "2026-11-30T09:00:00Z"},
		{"holiday eve has no overnight session", "2026-11-26T02:00:00Z", "", "", "", "", ""},
		{"Friday evening has no overnight session", "2026-11-28T02:00:00Z", "", "", "", "", ""},
		{"half-day post-market ends at 17 Eastern", "2026-11-27T22:00:00Z", "", "", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target := parseClientTime(t, tt.target)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					if target.Month() == time.July {
						body = `{"trade_day":["20260706","20260707","20260708"]}`
					} else {
						body = `{"trade_day":["20261124","20261125","20261127","20261130"],"half_trade_day":["20261127"]}`
					}
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					if tt.field == "" {
						body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0}]}`
						break
					}
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,%q:{"last_done":"103","timestamp":"%d","volume":"7"}}]}`, tt.field, parseClientTime(t, tt.trade).Unix())
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
				case "/quote/history-candlesticks":
					var args struct{ Period string }
					if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
						t.Fatal(err)
					}
					if tt.field != "" && args.Period != "ONE_MINUTE" {
						t.Fatalf("open extended session requested %s", args.Period)
					}
					body = `{"symbol":"MU.US","candlesticks":[]}`
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, target)
			q, ok, err := p.LiveQuote(t.Context(), "MU", target)
			if err != nil || ok != (tt.field != "") {
				t.Fatalf("quote = %+v, ok = %v, err = %v", q, ok, err)
			}
			if ok && (q.TradingDay != tt.day || string(q.SourceSession) != tt.session ||
				!q.ValidBefore.Equal(parseClientTime(t, tt.end)) || !q.PricedAt.Equal(parseClientTime(t, tt.trade))) {
				t.Fatalf("incorrect session evidence: %+v", q)
			}
		})
	}
}

func TestExtendedQuoteRejectsUnverifiedTrades(t *testing.T) {
	target := parseClientTime(t, "2026-11-30T06:00:00Z")
	trade := parseClientTime(t, "2026-11-30T01:01:00Z")
	for _, tt := range []struct {
		name, symbol, currency, timestamp, price, volume string
		status                                           int
		missing                                          bool
	}{
		{name: "wrong symbol", symbol: "OTHER.US"},
		{name: "wrong currency", currency: "HKD"},
		{name: "prior session", timestamp: fmt.Sprint(trade.Add(-time.Hour).Unix())},
		{name: "future trade", timestamp: fmt.Sprint(target.Add(time.Second).Unix())},
		{name: "zero price", price: "0"},
		{name: "no trade volume", volume: "0"},
		{name: "permission denied", status: http.StatusForbidden},
		{name: "overnight unverified", missing: true},
		{name: "all-zero session does not establish eligibility", timestamp: "0", price: "0", volume: "0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			or := func(a, b string) string {
				if a != "" {
					return a
				}
				return b
			}
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20261127","20261130"],"half_trade_day":["20261127"]}`
				case "/quote/static-info":
					body = fmt.Sprintf(`{"secu_static_info":[{"symbol":"MU.US","currency":%q}]}`, or(tt.currency, "USD"))
				case "/quote/quotes":
					if tt.status != 0 {
						return tt.status, `{"code":403,"message":"synthetic upstream detail"}`
					}
					point := fmt.Sprintf(`{"last_done":%q,"timestamp":%q,"volume":%q}`,
						or(tt.price, "103"), or(tt.timestamp, fmt.Sprint(trade.Unix())), or(tt.volume, "7"))
					if tt.missing {
						point = "null"
					}
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":%q,"trade_status":0,"over_night_quote":%s}]}`, or(tt.symbol, "MU.US"), point)
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
				case "/quote/history-candlesticks":
					body = `{"symbol":"MU.US","candlesticks":[]}`
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, target)
			q, ok, err := p.LiveQuote(t.Context(), "MU", target)
			if ok || err == nil {
				t.Fatalf("unverified quote = %+v, ok = %v, err = %v", q, ok, err)
			}
		})
	}
}

func TestHistoricalQuoteKeepsPreActivationCloseOnly(t *testing.T) {
	target := parseClientTime(t, "2026-11-27T18:45:00Z")
	client := clientWithHTTP(t, func(req *http.Request) (int, string) {
		var body string
		switch req.URL.Path {
		case "/quote/markets/trading-days":
			body = `{"trade_day":["20261125","20261127"],"half_trade_day":["20261127"]}`
		case "/quote/static-info":
			body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
		case "/quote/quotes":
			body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0}]}`
		case "/quote/trades":
			body = `{"symbol":"MU.US","trades":[]}`
		case "/quote/history-candlesticks":
			body = `{"symbol":"MU.US","candlesticks":[{"timestamp":"1795755600","close":"100","volume":"7"}]}`
		default:
			t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
		}
		return http.StatusOK, `{"code":0,"data":` + body + `}`
	})
	p := NewProviderWithExtendedTrades(client, target)
	if q, ok, err := p.HistoricalQuote(t.Context(), "MU", target.Add(-15*time.Minute)); err != nil || !ok || !q.VerifiedClose {
		t.Fatalf("legacy backfill = %+v, ok = %v, err = %v", q, ok, err)
	}
	if q, ok, err := p.HistoricalQuote(t.Context(), "MU", target); !errors.Is(err, collection.ErrEquitySessionUnverified) || ok {
		t.Fatalf("historical extended target has no eligible trade: %+v, ok = %v, err = %v", q, ok, err)
	}
}

func TestFutureExtendedQuoteUsesLatestEligibleTick(t *testing.T) {
	target := parseClientTime(t, "2026-07-08T08:15:00Z")
	latest := target.Add(time.Second)
	eligible := target.Add(-time.Second)
	for _, tc := range []struct {
		name, symbol string
		session      int
		wantPrice    bool
	}{
		{"matching earlier trade", "MU.US", 1, true},
		{"wrong session", "MU.US", 2, false},
		{"wrong symbol", "OTHER.US", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260707","20260708","20260709"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"pre_market_quote":{"last_done":"104","timestamp":"%d","volume":"7"}}]}`, latest.Unix())
				case "/quote/trades":
					older := ""
					if tc.session == 1 {
						older = fmt.Sprintf(`,{"price":"101","timestamp":"%d","volume":"1","trade_session":1}`, eligible.Add(-time.Second).Unix())
					}
					body = fmt.Sprintf(`{"symbol":%q,"trades":[{"price":"104","timestamp":"%d","volume":"1","trade_session":1}%s,{"price":"103","timestamp":"%d","volume":"1","trade_session":%d}]}`, tc.symbol, latest.Unix(), older, eligible.Unix(), tc.session)
				case "/quote/history-candlesticks":
					body = `{"symbol":"MU.US","candlesticks":[]}`
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			result, err := priceobservations.ResolveLive(t.Context(), nil, NewProviderWithExtendedTrades(client, target), priceobservations.Request{
				Asset: "MU", Instrument: "synthetic:MU", Provider: "binance", Class: "us_equity", TargetAt: target, AsOf: latest,
			})
			if err != nil || len(result) != 1 {
				t.Fatalf("resolve = %+v, %v", result, err)
			}
			q := result[0].Quote
			if !tc.wantPrice {
				if q != nil || result[0].Reason != priceobservations.EquitySessionUnverified {
					t.Fatalf("unverified trade accepted: %+v", result[0])
				}
				return
			}
			if q == nil || q.Price.String() != "103" || q.SourceSession != "pre_market" || !q.PricedAt.Equal(eligible) {
				t.Fatalf("incorrect trade at target: %+v", q)
			}
		})
	}
}

func TestResolveLiveRetainsTargetSessionAcrossRequestBoundary(t *testing.T) {
	for _, tt := range []struct {
		name, target, asOf, field, session, lateSnapshot string
		tickSession                                      int
	}{
		{"overnight to premarket", "2026-07-08T07:45:00Z", "2026-07-08T08:00:10Z", "over_night_quote", "overnight", "", 3},
		{"premarket to regular", "2026-07-08T13:15:00Z", "2026-07-08T13:30:01Z", "pre_market_quote", "pre_market", "", 1},
		{"postmarket to next trading day", "2026-07-08T23:45:00Z", "2026-07-09T04:01:00Z", "post_market_quote", "post_market", "", 2},
		{"postmarket snapshot replaced the next day", "2026-07-08T23:45:00Z", "2026-07-09T23:50:00Z", "post_market_quote", "post_market", "2026-07-09T23:48:00Z", 2},
		{"overnight snapshot missing after midnight", "2026-07-08T03:45:00Z", "2026-07-08T04:01:00Z", "over_night_quote", "overnight", "missing", 3},
		{"overnight recoverable only from minutes after midnight", "2026-07-08T03:45:00Z", "2026-07-08T04:01:00Z", "over_night_quote", "overnight", "minute only", 3},
		{"half-day postmarket recoverable only from minutes the next day", "2026-11-27T21:45:00Z", "2026-11-28T15:45:00Z", "post_market_quote", "post_market", "minute only", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			target, asOf := parseClientTime(t, tt.target), parseClientTime(t, tt.asOf)
			trade := target.Add(-time.Second)
			for _, requestAt := range []time.Time{target, asOf} {
				minuteOnly := requestAt.Equal(asOf) && tt.lateSnapshot == "minute only"
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20260707","20260708","20260709"]}`
						if target.Month() == time.November {
							body = `{"trade_day":["20261125","20261127","20261130"],"half_trade_day":["20261127"]}`
						}
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						point := fmt.Sprintf(`{"last_done":"103","timestamp":"%d","volume":"7"}`, trade.Unix())
						if requestAt.Equal(asOf) && tt.lateSnapshot != "" {
							point = "null"
							if tt.lateSnapshot != "missing" && !minuteOnly {
								point = fmt.Sprintf(`{"last_done":"104","timestamp":"%d","volume":"7"}`, parseClientTime(t, tt.lateSnapshot).Unix())
							}
						}
						body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,%q:%s}]}`, tt.field, point)
					case "/quote/trades":
						price, tradedAt := "103", trade
						if minuteOnly {
							price, tradedAt = "104", target
						}
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":%q,"timestamp":"%d","volume":"1","trade_session":%d}]}`, price, tradedAt.Unix(), tt.tickSession)
					case "/quote/history-candlesticks":
						body = `{"symbol":"MU.US","candlesticks":[]}`
						if minuteOnly {
							body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[
								{"close":"103","timestamp":"%d","volume":"1","trade_session":%d},
								{"close":"104","timestamp":"%d","volume":"1","trade_session":%d}]}`,
								target.Add(-time.Minute).Unix(), tt.tickSession, target.Unix(), tt.tickSession)
						}
					default:
						t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + body + `}`
				})
				p := NewProviderWithExtendedTrades(client, target)
				result, err := priceobservations.ResolveLive(t.Context(), nil, p, priceobservations.Request{
					Asset: "MU", Instrument: "synthetic:MU", Provider: "binance", Class: "us_equity", TargetAt: target, AsOf: requestAt,
				})
				if err != nil || len(result) != 1 {
					t.Fatalf("resolve = %+v, %v", result, err)
				}
				q := result[0].Quote
				marketAt := trade
				if minuteOnly {
					marketAt = target
				}
				if q == nil || q.Price.String() != "103" || string(q.SourceSession) != tt.session || !q.PricedAt.Equal(marketAt) ||
					!result[0].AttemptedAt.Equal(requestAt) || q.ReceivedAt.IsZero() {
					t.Fatalf("request at %s: lost original quote: %+v, quote %+v", requestAt, result[0], q)
				}
				history, ok, err := p.HistoricalQuote(t.Context(), "MU", target)
				if err != nil || !ok || !history.Price.Equal(q.Price) || !history.PricedAt.Equal(q.PricedAt) ||
					history.Source != q.Source || history.SourceSession != q.SourceSession || !history.ValidBefore.Equal(q.ValidBefore) {
					t.Fatalf("backfill at %s: quote = %+v, %v, %v; live = %+v", requestAt, history, ok, err, q)
				}
				if q.ApplicableEquityPrice(q.ValidBefore) {
					t.Fatalf("quote incorrectly valid at end of session: %+v", q)
				}
			}
		})
	}
}

func TestResolveLiveKeepsRegularTargetAfterClose(t *testing.T) {
	target := parseClientTime(t, "2026-07-08T19:45:00Z")
	closeAt := parseClientTime(t, "2026-07-08T20:00:00Z")
	for _, tt := range []struct {
		name, request      string
		minute, wantSource string
	}{
		{"at target", "2026-07-08T19:45:00Z", "target", "longbridge-intraday-minute-close"},
		{"late in regular session", "2026-07-08T19:52:00Z", "both", "longbridge-intraday-minute-close"},
		{"after close", "2026-07-08T20:00:01Z", "target", "longbridge-intraday-minute-close"},
		{"queued across close", "2026-07-08T19:59:59Z", "missing", "longbridge-regular-1m-close"},
		{"next trading day", "2026-07-09T19:50:00Z", "next", "longbridge-regular-1m-close"},
		{"history minute supersedes a stale intraday minute", "2026-07-08T19:45:00Z", "older", "longbridge-regular-1m-close"},
		{"history preferred to eligible latest quote", "2026-07-08T19:45:00Z", "missing", "longbridge-regular-1m-close"},
		{"trades recover a missing minute and late snapshot", "2026-07-08T19:52:00Z", "trades", "longbridge-regular-trade"},
		{"future and wrong-session evidence only", "2026-07-08T19:52:00Z", "no eligible", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			asOf := parseClientTime(t, tt.request)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260707","20260708","20260709"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/intraday":
					lines := ""
					if tt.minute == "target" || tt.minute == "both" {
						lines = fmt.Sprintf(`{"price":"103","timestamp":%d,"volume":1}`, target.Add(-time.Minute).Unix())
					}
					if tt.minute == "both" {
						lines += fmt.Sprintf(`,{"price":"104","timestamp":%d,"volume":1}`, asOf.Add(-time.Minute).Unix())
					}
					if tt.minute == "older" {
						lines = fmt.Sprintf(`{"price":"100","timestamp":%d,"volume":1}`, target.Add(-5*time.Minute).Unix())
					}
					if tt.minute == "next" {
						lines = fmt.Sprintf(`{"price":"104","timestamp":%d,"volume":1}`, target.AddDate(0, 0, 1).Unix())
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","lines":[%s]}`, lines)
				case "/quote/quotes":
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","last_done":"104","timestamp":"%d","volume":"1","trade_status":0}]}`, asOf.Add(-time.Second).Unix())
				case "/quote/history-candlesticks":
					minute := ""
					if tt.minute != "trades" && tt.minute != "no eligible" {
						minute = fmt.Sprintf(`,{"close":"103","timestamp":"%d","volume":"1","trade_session":0}`, target.Add(-time.Minute).Unix())
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"close":"105","timestamp":"%d","volume":"1","trade_session":0}%s]}`, target.Unix(), minute)
				case "/quote/trades":
					trade := ""
					if tt.minute == "trades" {
						trade = fmt.Sprintf(`,{"price":"103","timestamp":"%d","volume":"1","trade_session":0}`, target.Add(-time.Second).Unix())
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"105","timestamp":"%d","volume":"1","trade_session":0},{"price":"106","timestamp":"%d","volume":"1","trade_session":2}%s]}`,
						target.Unix(), target.Add(-time.Second).Unix(), trade)
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			provider := NewProviderWithExtendedTrades(client, target)
			result, err := priceobservations.ResolveLive(t.Context(), nil, provider, priceobservations.Request{
				Asset: "MU", Instrument: "synthetic:MU", Class: "us_equity", TargetAt: target, AsOf: asOf,
			})
			if err != nil || len(result) != 1 {
				t.Fatalf("resolve = %+v, %v", result, err)
			}
			if tt.wantSource == "" {
				if result[0].Quote != nil || result[0].Reason != priceobservations.MissingEquity {
					t.Fatalf("unverified prices must remain missing: %+v", result)
				}
				return
			}
			marketAt := target
			if tt.minute == "trades" {
				marketAt = marketAt.Add(-time.Second)
			}
			if q := result[0].Quote; q == nil || q.Price.String() != "103" || q.Source != tt.wantSource || q.SourceSession != collection.EquityRegular ||
				!q.PricedAt.Equal(marketAt) || !q.ValidBefore.Equal(closeAt) || q.ReceivedAt.IsZero() ||
				!result[0].AttemptedAt.Equal(asOf) || q.ApplicableEquityPrice(closeAt) {
				t.Fatalf("wrong quote at %s: %+v, %+v", asOf, result[0], q)
			}
			historical, ok, err := NewProviderWithExtendedTrades(client, target).HistoricalQuote(t.Context(), "MU", target)
			if err != nil || !ok || historical.Price.String() != "103" || !historical.PricedAt.Equal(marketAt) || historical.Source != tt.wantSource {
				t.Fatalf("backfill lost verified target price: %+v, %t, %v", historical, ok, err)
			}
			if tt.minute == "both" {
				legacy, ok, err := provider.LiveQuoteAt(t.Context(), "MU", target.Add(-15*time.Minute), asOf)
				if err != nil || !ok || legacy.Price.String() != "104" || !legacy.PricedAt.Equal(asOf) || legacy.SourceSession != "" {
					t.Fatalf("pre-effective target lost legacy pricing: %+v, %t, %v", legacy, ok, err)
				}
			}
		})
	}
}

func TestExtendedTargetBeforeFirstTradeUsesPreviousSession(t *testing.T) {
	target := parseClientTime(t, "2026-07-08T08:00:00Z")
	nightTrade := target.Add(-2 * time.Minute)
	for _, tt := range []struct {
		name                                        string
		firstTrade, requestAt                       string
		historyReachesPreviousSession, wantFallback bool
	}{
		{"covered since session start", "2026-07-08T08:00:01Z", "2026-07-08T08:00:10Z", true, true},
		{"ticks only cover trades after target", "2026-07-08T08:00:01Z", "2026-07-08T08:00:10Z", false, false},
		{"snapshot timestamp outside premarket", "2026-07-08T13:30:01Z", "2026-07-08T13:31:00Z", true, false},
		{"snapshot belongs to next trading day", "2026-07-09T08:00:01Z", "2026-07-09T08:00:10Z", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			firstTrade := parseClientTime(t, tt.firstTrade)
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260707","20260708","20260709"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"pre_market_quote":{"last_done":"104","timestamp":"%d","volume":"7"}}]}`, firstTrade.Unix())
				case "/quote/trades":
					earlier := ""
					if tt.historyReachesPreviousSession {
						earlier = fmt.Sprintf(`,{"price":"103","timestamp":"%d","volume":"1","trade_session":3}`, nightTrade.Unix())
					}
					session := 1
					if tt.name == "snapshot timestamp outside premarket" {
						session = 0
					}
					body = fmt.Sprintf(`{"symbol":"MU.US","trades":[{"price":"104","timestamp":"%d","volume":"1","trade_session":%d}%s]}`, firstTrade.Unix(), session, earlier)
				case "/quote/history-candlesticks":
					body = `{"symbol":"MU.US","candlesticks":[]}`
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			q, ok, err := NewProviderWithExtendedTrades(client, target).LiveQuoteAt(t.Context(), "MU", target, parseClientTime(t, tt.requestAt))
			if !tt.wantFallback {
				if ok || !errors.Is(err, collection.ErrEquitySessionUnverified) {
					t.Fatalf("unverified gap produced %+v, %v, %v", q, ok, err)
				}
				return
			}
			if err != nil || !ok || q.Price.String() != "103" || q.SourceSession != collection.EquityOvernight ||
				q.EquityFallback != collection.EquityNoTrades || !q.PricedAt.Equal(nightTrade) || q.TradingDay != "2026-07-08" {
				t.Fatalf("previous trade = %+v, %v, %v", q, ok, err)
			}
		})
	}
}
