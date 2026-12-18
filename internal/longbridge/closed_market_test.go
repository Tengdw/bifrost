package longbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/exchange"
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
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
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
		{"previous trade available only from ticks", "2026-11-30T02:00:00Z", "", "103", "longbridge-post-market-trade", false, true, true},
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
					post := `{"last_done":"0","timestamp":"0","volume":"0"}`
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
		case "/quote/history-candlesticks":
			body = `{"symbol":"MU.US","candlesticks":[]}`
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

func TestUnverifiedCompletedOvernightCannotUseOlderPostMarketQuote(t *testing.T) {
	target := parseClientTime(t, "2026-11-30T09:15:00Z")
	overnight := parseClientTime(t, "2026-11-30T02:07:00Z")
	friday := parseClientTime(t, "2026-11-27T21:58:00Z")
	for _, tt := range []struct {
		name, ticks, minutes, wantPrice string
	}{
		{"conflicting overnight evidence",
			fmt.Sprintf(`{"price":"104","timestamp":"%d","volume":"1","trade_session":2}`, overnight.Unix()),
			fmt.Sprintf(`{"close":"104","timestamp":"%d","volume":"1"}`, overnight.Unix()), ""},
		{"independent overnight minute",
			fmt.Sprintf(`{"price":"104","timestamp":"%d","volume":"1","trade_session":2}`, overnight.Unix()),
			fmt.Sprintf(`{"close":"104","timestamp":"%d","volume":"1","trade_session":3}`, overnight.Unix()), "104"},
		{"snapshot and coverage confirm no overnight trades", "", "", "103"},
	} {
		for _, entry := range []string{"live", "historical"} {
			t.Run(tt.name+"/"+entry, func(t *testing.T) {
				client := clientWithHTTP(t, func(req *http.Request) (int, string) {
					var body string
					switch req.URL.Path {
					case "/quote/markets/trading-days":
						body = `{"trade_day":["20261127","20261130"],"half_trade_day":["20261127"]}`
					case "/quote/static-info":
						body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
					case "/quote/quotes":
						snapshot := `{"last_done":"0","timestamp":"0","volume":"0"}`
						if tt.ticks != "" {
							snapshot = fmt.Sprintf(`{"timestamp":"%d","volume":"1"}`, overnight.Unix())
						}
						body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,
							"pre_market_quote":{"last_done":"0","timestamp":"0","volume":"0"},
							"over_night_quote":%s,
							"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"7"}}]}`, snapshot, friday.Unix())
					case "/quote/trades":
						ticks := fmt.Sprintf(`{"price":"103","timestamp":"%d","volume":"7","trade_session":2}`, friday.Unix())
						if tt.ticks != "" {
							ticks = tt.ticks + "," + ticks
						}
						body = fmt.Sprintf(`{"symbol":"MU.US","trades":[%s]}`, ticks)
					case "/quote/history-candlesticks":
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[%s]}`, tt.minutes)
					default:
						t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
					}
					return http.StatusOK, `{"code":0,"data":` + body + `}`
				})
				provider := NewProviderWithExtendedTrades(client, target)
				read := provider.LiveQuote
				if entry == "historical" {
					read = provider.HistoricalQuote
				}
				q, ok, err := read(t.Context(), "MU", target)
				if tt.wantPrice == "" {
					if ok || !errors.Is(err, collection.ErrEquitySessionUnverified) {
						t.Fatalf("unverified overnight evidence produced %+v, ok=%v, err=%v", q, ok, err)
					}
				} else if err != nil || !ok || q.Price.String() != tt.wantPrice {
					t.Fatalf("quote=%+v, ok=%v, err=%v, want %s USD", q, ok, err, tt.wantPrice)
				}
			})
		}
	}
}

func TestClosedMarketWithoutSnapshotUsesVerifiedTradeEvidence(t *testing.T) {
	target := parseClientTime(t, "2026-07-11T15:45:00Z")
	trade := parseClientTime(t, "2026-07-10T23:58:00Z")
	for _, tt := range []struct {
		name, tickSymbol string
		tickSession      int
		tickOffset       time.Duration
		candleAvailable  bool
		snapshot         string
		snapshotFailure  string
		wantPrice        string
	}{
		{"live ticks and historical candles", "MU.US", 2, 0, true, "", "", "103"},
		{"denied snapshot uses verified ticks", "MU.US", 2, 0, false, "", "denied", "103"},
		{"only verified snapshot", "MU.US", 0, -4 * time.Hour, false, "103", "", "103"},
		{"tick newer than snapshot", "MU.US", 2, 0, false, "101", "", "103"},
		{"minute newer than snapshot and ticks", "MU.US", 2, -5 * time.Minute, true, "101", "", "103"},
		{"future tick cannot displace historical evidence", "MU.US", 2, 24 * time.Hour, true, "", "", "103"},
		{"wrong session cannot displace historical evidence", "MU.US", 1, 0, true, "", "", "103"},
		{"wrong symbol cannot displace historical evidence", "OTHER.US", 2, 0, true, "", "", "103"},
		{"denied snapshot uses historical minute", "MU.US", 0, -4 * time.Hour, true, "", "denied", "103"},
		{"halted snapshot uses historical minute", "MU.US", 0, -4 * time.Hour, true, "", "halted", "103"},
		{"timed-out snapshot uses historical minute", "MU.US", 0, -4 * time.Hour, true, "", "timeout", "103"},
		{"wrong snapshot symbol uses historical minute", "MU.US", 0, -4 * time.Hour, true, "", "wrong symbol", "103"},
		{"invalid snapshot is not proof of no trades", "MU.US", 0, -4 * time.Hour, false, "", "zero volume", ""},
		{"invalid snapshot uses verified minute", "MU.US", 0, -4 * time.Hour, true, "", "zero volume", "103"},
		{"regular close only after checking extension", "MU.US", 0, -4 * time.Hour, false, "", "", "100"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					body = `{"trade_day":["20260710","20260713"]}`
				case "/quote/static-info":
					body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
				case "/quote/quotes":
					switch tt.snapshotFailure {
					case "denied":
						return http.StatusForbidden, "{}"
					case "halted":
						return http.StatusOK, `{"code":0,"data":{"secu_quote":[{"symbol":"MU.US","trade_status":1}]}}`
					case "timeout":
						return http.StatusGatewayTimeout, "{}"
					case "zero volume":
						return http.StatusOK, fmt.Sprintf(`{"code":0,"data":{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":"103","timestamp":"%d","volume":"0"}}]}}`, trade.Unix())
					case "wrong symbol":
						return http.StatusOK, `{"code":0,"data":{"secu_quote":[{"symbol":"OTHER.US","trade_status":0}]}}`
					}
					body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0}]}`
					if tt.wantPrice == "100" {
						body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":"0","timestamp":"0","volume":"0"}}]}`
					}
					if tt.snapshot != "" {
						body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":{"last_done":%q,"timestamp":"%d","volume":"1"}}]}`, tt.snapshot, trade.Add(-time.Minute).Unix())
					}
				case "/quote/trades":
					tickPrice := "999"
					if tt.tickSession == 2 && tt.tickSymbol == "MU.US" && tt.tickOffset == 0 {
						tickPrice = "103"
					}
					body = fmt.Sprintf(`{"symbol":%q,"trades":[{"price":%q,"timestamp":"%d","volume":"1","trade_session":%d}]}`, tt.tickSymbol, tickPrice, trade.Add(tt.tickOffset).Unix(), tt.tickSession)
				case "/quote/history-candlesticks":
					var args struct{ Period string }
					if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
						t.Fatal(err)
					}
					switch {
					case args.Period == "DAY":
						if tt.wantPrice == "" {
							t.Error("an invalid extended trade must not permit a regular close lookup")
						}
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"100","volume":"7"}]}`, parseClientTime(t, "2026-07-10T04:00:00Z").Unix())
					case tt.candleAvailable:
						body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[{"timestamp":"%d","close":"103","volume":"7","trade_session":2}]}`, trade.Unix())
					default:
						body = `{"symbol":"MU.US","candlesticks":[]}`
					}
				default:
					t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			provider := NewProviderWithExtendedTrades(client, target)
			live, ok, err := provider.LiveQuoteAt(t.Context(), "MU", target, target.Add(48*time.Hour))
			if tt.wantPrice == "" {
				if ok || !errors.Is(err, collection.ErrEquitySessionUnverified) {
					t.Errorf("live = %+v, %v, %v", live, ok, err)
				}
				history, found, err := NewProviderWithExtendedTrades(client, target).HistoricalQuote(t.Context(), "MU", target)
				if found || !errors.Is(err, collection.ErrEquitySessionUnverified) {
					t.Errorf("history = %+v, %v, %v", history, found, err)
				}
				return
			}
			if err != nil || !ok || live.Price.String() != tt.wantPrice || live.EquityFallback != "market_closed" || live.TradingDay != "2026-07-10" {
				t.Fatalf("live = %+v, %v, %v", live, ok, err)
			}
			if tt.name == "live ticks and historical candles" && (!live.PricedAt.Equal(trade) || live.SourceSession != "post_market") {
				t.Fatalf("missing original trade evidence: %+v", live)
			}
			switch tt.name {
			case "denied snapshot uses verified ticks", "live ticks and historical candles":
				if live.Source != "longbridge-post-market-trade" {
					t.Fatalf("actual source of selected trade = %q", live.Source)
				}
			case "only verified snapshot":
				if live.Source != "longbridge-post-market-quote" {
					t.Fatalf("actual source of selected snapshot = %q", live.Source)
				}
			}
			history, ok, err := NewProviderWithExtendedTrades(client, target).HistoricalQuote(t.Context(), "MU", target)
			if err != nil || !ok || !history.Price.Equal(live.Price) || history.SourceSession != live.SourceSession ||
				!history.ValidBefore.Equal(live.ValidBefore) || history.Source != live.Source || !history.PricedAt.Equal(live.PricedAt) {
				t.Fatalf("history = %+v, %v, %v, live = %+v", history, ok, err, live)
			}
		})
	}
}

func TestClosedMarketRequiresVerifiableEvidenceBeforeDailyFallback(t *testing.T) {
	target := parseClientTime(t, "2026-07-11T15:45:00Z")
	trade := parseClientTime(t, "2026-07-10T23:58:00Z")
	day := parseClientTime(t, "2026-07-10T04:00:00Z")
	regularTick := fmt.Sprintf(`{"timestamp":%d,"price":"100","volume":1,"trade_session":0}`, trade.Add(-4*time.Hour).Unix())
	for _, tt := range []struct {
		name, snapshot, ticks, minutes, daily, wantPrice string
	}{
		{name: "all-zero snapshot and empty trade and minute lists"},
		{name: "trade history reaches regular session and daily session field omitted",
			ticks: regularTick, wantPrice: "100"},
		{name: "qualified minute with all-zero snapshot and empty trades",
			minutes: fmt.Sprintf(`{"timestamp":%d,"close":"103","volume":7,"trade_session":2}`, trade.Unix()), wantPrice: "103"},
		{name: "post-market snapshot omitted", snapshot: "omitted"},
		{name: "empty-looking snapshot volume omitted", snapshot: `{"timestamp":0,"last_done":"0"}`},
		{name: "empty-looking snapshot timestamp omitted", snapshot: `{"volume":0,"last_done":"0"}`},
		{name: "explicit regular daily candle", ticks: regularTick, daily: `,"trade_session":0`, wantPrice: "100"},
		{name: "post-market daily candle", ticks: regularTick, daily: `,"trade_session":2`},
		{name: "minute session missing", minutes: fmt.Sprintf(`{"timestamp":%d,"close":"103","volume":7}`, trade.Unix())},
		{name: "minute session conflicts with timestamp", minutes: fmt.Sprintf(`{"timestamp":%d,"close":"103","volume":7,"trade_session":1}`, trade.Unix())},
		{name: "minute price missing", minutes: fmt.Sprintf(`{"timestamp":%d,"volume":7,"trade_session":2}`, trade.Unix())},
		{name: "minute volume missing", minutes: fmt.Sprintf(`{"timestamp":%d,"close":"103","trade_session":2}`, trade.Unix())},
		{name: "minute timestamp missing", minutes: `{"close":"103","volume":7,"trade_session":2}`},
		{name: "confirmed zero minute volume", ticks: regularTick, minutes: fmt.Sprintf(`{"timestamp":%d,"close":"100","volume":0,"trade_session":2}`, trade.Unix()), wantPrice: "100"},
		{name: "unrelated regular minute", ticks: regularTick, minutes: fmt.Sprintf(`{"timestamp":%d,"close":"100","volume":7,"trade_session":0}`, trade.Add(-4*time.Hour).Unix()), wantPrice: "100"},
		{name: "trades session conflicts with timestamp", ticks: fmt.Sprintf(`{"timestamp":%d,"price":"103","volume":1,"trade_session":1}`, trade.Unix())},
		{name: "post-market tick during regular session", ticks: fmt.Sprintf(`{"timestamp":%d,"price":"103","volume":1,"trade_session":2}`, trade.Add(-4*time.Hour).Unix())},
		{name: "post-market minute during regular session", minutes: fmt.Sprintf(`{"timestamp":%d,"close":"103","volume":7,"trade_session":2}`, trade.Add(-4*time.Hour).Unix())},
		{name: "snapshot price missing", snapshot: fmt.Sprintf(`{"timestamp":%d,"volume":7}`, trade.Unix())},
		{name: "snapshot clock conflicts with session", snapshot: fmt.Sprintf(`{"timestamp":%d,"last_done":"103","volume":7}`, trade.Add(-4*time.Hour).Unix())},
		{name: "a verified minute survives incomplete snapshot and conflicting tick",
			snapshot: fmt.Sprintf(`{"timestamp":%d,"volume":7}`, trade.Unix()),
			ticks:    fmt.Sprintf(`{"timestamp":%d,"price":"999","volume":1,"trade_session":1}`, trade.Unix()),
			minutes:  fmt.Sprintf(`{"timestamp":%d,"close":"103","volume":7,"trade_session":2}`, trade.Unix()), wantPrice: "103"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, entry := range []string{"live", "closing"} {
				t.Run(entry, func(t *testing.T) {
					client := clientWithHTTP(t, func(req *http.Request) (int, string) {
						var body string
						switch req.URL.Path {
						case "/quote/markets/trading-days":
							body = `{"trade_day":["20260710","20260713"]}`
						case "/quote/static-info":
							body = `{"secu_static_info":[{"symbol":"MU.US","currency":"USD"}]}`
						case "/quote/quotes":
							snapshot := tt.snapshot
							if snapshot == "" {
								snapshot = `{"timestamp":0,"volume":0,"last_done":"0"}`
							}
							if snapshot == "omitted" {
								body = `{"secu_quote":[{"symbol":"MU.US","trade_status":0}]}`
							} else {
								body = fmt.Sprintf(`{"secu_quote":[{"symbol":"MU.US","trade_status":0,"post_market_quote":%s}]}`, snapshot)
							}
						case "/quote/trades":
							body = fmt.Sprintf(`{"symbol":"MU.US","trades":[%s]}`, tt.ticks)
						case "/quote/history-candlesticks":
							var args struct{ Period string }
							if err := json.NewDecoder(req.Body).Decode(&args); err != nil {
								t.Fatal(err)
							}
							candles := tt.minutes
							if args.Period == "DAY" {
								candles = fmt.Sprintf(`{"timestamp":%d,"close":"100"%s}`, day.Unix(), tt.daily)
							}
							body = fmt.Sprintf(`{"symbol":"MU.US","candlesticks":[%s]}`, candles)
						default:
							t.Fatalf("unexpected Longbridge request %s", req.URL.Path)
						}
						return http.StatusOK, `{"code":0,"data":` + body + `}`
					})
					provider := NewProviderWithExtendedTrades(client, target)
					request := priceobservations.Request{Instrument: "synthetic:MU", Asset: "MU", Class: "us_equity", Provider: "binance", TargetAt: target, AsOf: target}
					var observations []priceobservations.Observation
					var err error
					if entry == "live" {
						observations, err = priceobservations.ResolveLive(t.Context(), nil, provider, request)
					} else {
						observations, err = exchange.NewHistoricalPrices(&http.Client{}, provider).ClosingPrices(t.Context(), request)
					}
					if len(observations) != 1 {
						t.Fatalf("observations = %+v, err = %v", observations, err)
					}
					result := observations[0]
					if tt.wantPrice == "" {
						reason := result.Reason
						if entry == "closing" && err != nil {
							reason = priceobservations.EquityFailureReason(err)
						}
						if result.Quote != nil || reason != priceobservations.EquitySessionUnverified {
							t.Fatalf("expected unverified session, got %+v, err = %v", result, err)
						}
					} else if err != nil || result.Quote == nil || result.Quote.Price.String() != tt.wantPrice {
						t.Fatalf("expected %s USD, got %+v, err = %v", tt.wantPrice, result, err)
					}
				})
			}
		})
	}
}
