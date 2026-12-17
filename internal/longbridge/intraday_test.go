package longbridge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestProviderIntradayHTTP(t *testing.T) {
	// 感恩节后的半日市。北京时间已经是次日，美东仍是 11 月 27 日。
	at := parseClientTime(t, "2026-11-28T01:59:00+08:00")
	open := parseClientTime(t, "2026-11-27T14:30:00Z")
	minute := func(offset time.Duration, price string, volume int) string {
		return fmt.Sprintf(`{"timestamp":"%d","price":%q,"volume":%d}`, at.Add(offset).Unix(), price, volume)
	}
	intraday := func(symbol string, lines ...string) string {
		return fmt.Sprintf(`{"symbol":%q,"lines":[%s]}`, symbol, strings.Join(lines, ","))
	}
	quote := func(symbol string, timestamp time.Time, price, status string) string {
		return fmt.Sprintf(`{"secu_quote":[{"symbol":%q,"timestamp":"%d","last_done":%q,"trade_status":%s,"pre_market_quote":{"last_done":"999","timestamp":"%d"},"post_market_quote":{"last_done":"999","timestamp":"%d"}}]}`,
			symbol, timestamp.Unix(), price, status, at.Unix(), at.Unix())
	}
	goodQuote := quote("MU.US", at.Add(-13*time.Second), "101.9876543210987654321", "0")
	noMinute := intraday("MU.US", minute(0, "999", 10), minute(-7*time.Minute, "998", 10))
	for _, tt := range []struct {
		name, symbol, currency, lines, quote, source, price string
		offset, snapshotOffset                              time.Duration
	}{
		{
			name: "newest completed minute", symbol: "MU.US", currency: "USD",
			lines: intraday("MU.US", minute(0, "999", 10), minute(-time.Minute, "102.1234567890123456789", 5),
				minute(-2*time.Minute, "101", 6), minute(time.Minute, "997", 10)),
			source: "longbridge-intraday-minute-close", price: "102.1234567890123456789",
		},
		{
			name: "five minute age boundary", symbol: "MU.US", currency: "USD",
			lines:  intraday("MU.US", minute(-6*time.Minute, "102", 1)),
			source: "longbridge-intraday-minute-close", price: "102", offset: -5 * time.Minute,
		},
		{
			name: "mixed number encodings and malformed lines", symbol: "MU.US", currency: "USD",
			lines: intraday("MU.US",
				`{"timestamp":"","price":"999","volume":"10"}`,
				fmt.Sprintf(`{"timestamp":%d,"price":"999","volume":""}`, at.Add(-time.Minute).Unix()),
				`"malformed line"`,
				fmt.Sprintf(`{"timestamp":%d,"price":102.1234567890123456789,"volume":"10"}`, at.Add(-2*time.Minute).Unix()),
				minute(-3*time.Minute, "101", 10)),
			source: "longbridge-intraday-minute-close", price: "102.1234567890123456789", offset: -time.Minute,
		},
		{
			name: "quote fallback", symbol: "MU.US", currency: "USD", lines: noMinute, quote: goodQuote,
			source: "longbridge-regular-quote", price: "101.9876543210987654321", offset: -13 * time.Second,
		},
		{
			name: "mismatched minute symbol falls back to quote", symbol: "MU.US", currency: "USD",
			lines: intraday("AAPL.US", minute(-time.Minute, "999", 10)), quote: goodQuote,
			source: "longbridge-regular-quote", price: "101.9876543210987654321", offset: -13 * time.Second,
		},
		{name: "future and stale prices", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("MU.US", at.Add(time.Second), "102", "0")},
		{name: "same second as fractional snapshot", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("MU.US", at, "102", "0"), snapshotOffset: 800 * time.Millisecond},
		{name: "previous second ended before fractional snapshot", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("MU.US", at.Add(-time.Second), "102", "0"), snapshotOffset: 800 * time.Millisecond,
			source: "longbridge-regular-quote", price: "102", offset: -time.Second},
		{name: "previous second ended at snapshot", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote:  quote("MU.US", at.Add(-time.Second), "102", "0"),
			source: "longbridge-regular-quote", price: "102", offset: -time.Second},
		{name: "stale and zero volume", symbol: "MU.US", currency: "USD",
			lines: intraday("MU.US", minute(-time.Minute, "102", 0), minute(-7*time.Minute, "101", 1)),
			quote: quote("MU.US", at.Add(-5*time.Minute-time.Second), "102", "0")},
		{name: "prior session", symbol: "MU.US", currency: "USD",
			lines: intraday("MU.US", minute(-24*time.Hour, "102", 1)),
			quote: quote("MU.US", open.Add(-time.Second), "102", "0")},
		{name: "invalid quote symbol", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("AAPL.US", at.Add(-time.Second), "102", "0")},
		{name: "halted quote", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("MU.US", at.Add(-time.Second), "102", "1")},
		{name: "invalid quote price", symbol: "MU.US", currency: "USD", lines: noMinute,
			quote: quote("MU.US", at.Add(-time.Second), "0", "0")},
		{name: "wrong static symbol", symbol: "AAPL.US", currency: "USD"},
		{name: "non USD", symbol: "MU.US", currency: "HKD"},
		{name: "missing currency", symbol: "MU.US", currency: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var paths []string
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				paths = append(paths, req.URL.Path)
				var query struct {
					Symbol  json.RawMessage
					EndDate string `json:"end_day"`
				}
				if err := json.NewDecoder(req.Body).Decode(&query); err != nil {
					t.Fatal(err)
				}
				var body string
				switch req.URL.Path {
				case "/quote/markets/trading-days":
					if query.EndDate != "20261204" {
						t.Fatalf("wrong calendar end day %q", query.EndDate)
					}
					body = `{"trade_day":["20261125","20261127"],"half_trade_day":["20261127"]}`
				case "/quote/static-info":
					body = fmt.Sprintf(`{"secu_static_info":[{"symbol":%q,"currency":%q}]}`, tt.symbol, tt.currency)
				case "/quote/intraday":
					body = tt.lines
				case "/quote/quotes":
					body = tt.quote
				case "/quote/history-candlesticks":
					body = `{"symbol":"MU.US","candlesticks":[]}`
				case "/quote/trades":
					body = `{"symbol":"MU.US","trades":[]}`
				default:
					t.Fatalf("unexpected intraday path %q", req.URL.Path)
				}
				if req.URL.Path != "/quote/markets/trading-days" {
					expected := `["MU.US"]`
					if req.URL.Path == "/quote/intraday" || req.URL.Path == "/quote/history-candlesticks" || req.URL.Path == "/quote/trades" {
						expected = `"MU.US"`
					}
					if string(query.Symbol) != expected || body == "" {
						t.Fatalf("unexpected request %s %s", req.URL.Path, query.Symbol)
					}
				}
				return http.StatusOK, `{"code":0,"data":` + body + `}`
			})
			p := NewProviderWithExtendedTrades(client, open)
			snapshot := at.Add(tt.snapshotOffset)
			q, ok := p.Quote(t.Context(), "MU", snapshot)
			if ok != (tt.source != "") {
				t.Fatalf("quote = %+v, ok = %t", q, ok)
			}
			wantPaths := []string{"/quote/markets/trading-days", "/quote/static-info"}
			if tt.lines != "" {
				wantPaths = append(wantPaths, "/quote/intraday")
			}
			if tt.lines != "" {
				wantPaths = append(wantPaths, "/quote/history-candlesticks")
			}
			if tt.quote != "" {
				wantPaths = append(wantPaths, "/quote/quotes")
				if tt.source == "" || tt.offset < -time.Second {
					wantPaths = append(wantPaths, "/quote/trades")
				}
			}
			if !slices.Equal(paths, wantPaths) {
				t.Fatalf("paths = %v, want %v", paths, wantPaths)
			}
			if !ok {
				return
			}
			if q.Source != tt.source || q.Price.String() != tt.price || !q.PricedAt.Equal(at.Add(tt.offset)) ||
				q.TradingDay != "2026-11-27" || q.SourceSession != "regular" || q.Path != "MU/USD" || !q.MarketOpen || q.VerifiedClose ||
				q.BidPrice != nil || q.AskPrice != nil {
				t.Fatalf("unexpected quote %+v", q)
			}
			if _, ok := p.Quote(t.Context(), "MU", snapshot.UTC()); !ok || len(paths) != len(wantPaths) {
				t.Fatalf("same snapshot should reuse verified price: %v", paths)
			}
		})
	}
}
