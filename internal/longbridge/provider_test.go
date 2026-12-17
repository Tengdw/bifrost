package longbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shopspring/decimal"
)

type marketDataStub struct {
	tradingDays func(context.Context, time.Time, time.Time) (map[string]bool, error)
	dailyClose  func(context.Context, string, time.Time) (decimal.Decimal, error)
}

func (s marketDataStub) TradingDays(ctx context.Context, start, end time.Time) (map[string]bool, error) {
	return s.tradingDays(ctx, start, end)
}

func (s marketDataStub) DailyClose(ctx context.Context, symbol string, day time.Time) (decimal.Decimal, error) {
	return s.dailyClose(ctx, symbol, day)
}

func TestCloseQuoteSessions(t *testing.T) {
	days := map[string]bool{
		"2026-03-06": false, "2026-03-09": false,
		"2026-07-02": true, "2026-07-06": false,
		"2026-10-30": false, "2026-11-02": false,
	}
	for _, tc := range []struct {
		name, at, today, closeDay, closedAt string
	}{
		{"spring weekend", "2026-03-08T14:00:00Z", "2026-03-08", "2026-03-06", "2026-03-06T21:00:00Z"},
		{"spring before open", "2026-03-09T13:29:59Z", "2026-03-09", "2026-03-06", "2026-03-06T21:00:00Z"},
		{"spring at open", "2026-03-09T13:30:00Z", "2026-03-09", "", ""},
		{"regular before close", "2026-03-09T19:59:59Z", "2026-03-09", "", ""},
		{"regular at close", "2026-03-09T20:00:00Z", "2026-03-09", "2026-03-09", "2026-03-09T20:00:00Z"},
		{"Beijing next day", "2026-03-10T00:01:00+08:00", "2026-03-09", "", ""},
		{"half day before close", "2026-07-02T16:59:59Z", "2026-07-02", "", ""},
		{"half day at close", "2026-07-02T17:00:00Z", "2026-07-02", "2026-07-02", "2026-07-02T17:00:00Z"},
		{"holiday during regular hours", "2026-07-03T16:00:00Z", "2026-07-03", "2026-07-02", "2026-07-02T17:00:00Z"},
		{"after long weekend before open", "2026-07-06T13:00:00Z", "2026-07-06", "2026-07-02", "2026-07-02T17:00:00Z"},
		{"fall before open", "2026-11-02T14:29:59Z", "2026-11-02", "2026-10-30", "2026-10-30T20:00:00Z"},
		{"fall at open", "2026-11-02T14:30:00Z", "2026-11-02", "", ""},
		{"fall at close", "2026-11-02T21:00:00Z", "2026-11-02", "2026-11-02", "2026-11-02T21:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			price := decimal.RequireFromString("100.1234")
			p := NewProvider(marketDataStub{
				tradingDays: func(_ context.Context, start, end time.Time) (map[string]bool, error) {
					checkNewYorkMidnight(t, start, end.AddDate(0, 0, -27).Format(time.DateOnly))
					checkNewYorkMidnight(t, end.AddDate(0, 0, -7), tc.today)
					return days, nil
				},
				dailyClose: func(_ context.Context, symbol string, day time.Time) (decimal.Decimal, error) {
					if symbol != "MU.US" || tc.closeDay == "" {
						t.Fatalf("unexpected close lookup %s %s", symbol, day)
					}
					checkNewYorkMidnight(t, day, tc.closeDay)
					return price, nil
				},
			})
			at := parseProviderTime(t, tc.at)
			q, ok := p.CloseQuote(t.Context(), "MU", at)
			if ok != (tc.closeDay != "") {
				t.Fatalf("quote = %+v, ok = %t", q, ok)
			}
			if !ok {
				return
			}
			if !q.VerifiedClose || q.ReceivedAt.IsZero() || q.MarketOpen || q.BidPrice != nil || q.AskPrice != nil ||
				!q.Price.Equal(price) || q.TradingDay != tc.closeDay || !q.PricedAt.Equal(parseProviderTime(t, tc.closedAt)) ||
				q.Source != "longbridge-daily-close" || q.Path != "MU/USD" {
				t.Fatalf("unexpected quote %+v", q)
			}
		})
	}
}

func TestCloseQuoteCachesByObservationDayAndSymbolCloseDay(t *testing.T) {
	var calendarCalls, closeCalls int
	p := NewProvider(marketDataStub{
		tradingDays: func(context.Context, time.Time, time.Time) (map[string]bool, error) {
			calendarCalls++
			return map[string]bool{"2026-11-06": false, "2026-11-09": false}, nil
		},
		dailyClose: func(_ context.Context, symbol string, day time.Time) (decimal.Decimal, error) {
			closeCalls++
			price := int64(100)
			if symbol == "NVDA.US" {
				price = 200
			}
			return decimal.NewFromInt(price + int64(day.Day())), nil
		},
	})
	for _, tc := range []struct {
		at, symbol string
		price      int64
	}{
		{"2026-11-08T20:00:00Z", "MU", 106},
		{"2026-11-08T21:00:00Z", "NVDA", 206},
		{"2026-11-09T14:00:00Z", "MU", 106},
		{"2026-11-09T14:30:00Z", "MU", 0},
		{"2026-11-09T21:00:00Z", "MU", 109},
		{"2026-11-09T14:00:00Z", "MU", 106},
		{"2026-11-09T21:01:00Z", "MU", 109},
	} {
		q, ok := p.CloseQuote(t.Context(), tc.symbol, parseProviderTime(t, tc.at))
		if ok != (tc.price > 0) || !q.Price.Equal(decimal.NewFromInt(tc.price)) {
			t.Fatalf("%s %s got %+v, ok=%t", tc.at, tc.symbol, q, ok)
		}
	}
	if calendarCalls != 2 || closeCalls != 3 {
		t.Fatalf("calendar calls = %d, close calls = %d", calendarCalls, closeCalls)
	}
}

func TestCloseQuoteRetriesMissingData(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(logger) })

	var calendarCalls, closeCalls int
	const rawError = "synthetic private token"
	transient := fmt.Errorf("%s: %w", rawError, context.DeadlineExceeded)
	p := NewProvider(marketDataStub{
		tradingDays: func(context.Context, time.Time, time.Time) (map[string]bool, error) {
			calendarCalls++
			switch calendarCalls {
			case 1:
				return nil, transient
			case 2:
				return nil, nil
			default:
				return map[string]bool{"2026-11-05": false, "2026-11-06": false}, nil
			}
		},
		dailyClose: func(_ context.Context, _ string, day time.Time) (decimal.Decimal, error) {
			if day.Day() == 5 {
				return decimal.NewFromInt(99), nil
			}
			closeCalls++
			switch closeCalls {
			case 1:
				return decimal.NewFromInt(100), transient
			case 2:
				return decimal.Zero, nil
			case 3:
				return decimal.NewFromInt(-1), nil
			default:
				return decimal.NewFromInt(100), nil
			}
		},
	})
	at := parseProviderTime(t, "2026-11-06T21:00:00Z")
	for i := 0; i < 5; i++ {
		if q, ok := p.CloseQuote(t.Context(), "MU", at); ok {
			t.Fatalf("attempt %d accepted unavailable latest close: %+v", i+1, q)
		}
	}
	for i := 0; i < 2; i++ {
		q, ok := p.CloseQuote(t.Context(), "MU", at)
		if !ok || q.Price.String() != "100" || q.TradingDay != "2026-11-06" {
			t.Fatalf("recovered quote = %+v, ok = %t", q, ok)
		}
	}
	if calendarCalls != 3 || closeCalls != 4 {
		t.Fatalf("calendar calls = %d, close calls = %d", calendarCalls, closeCalls)
	}
	if _, ok := p.CloseQuote(t.Context(), "MU", at.Add(-time.Hour)); ok {
		t.Fatal("accepted a close during the regular session")
	}
	if bytes.Contains(logs.Bytes(), []byte(rawError)) {
		t.Fatal("market data logs include the raw error")
	}
	decoder := json.NewDecoder(&logs)
	for _, operation := range []string{"trading_days", "daily_close"} {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil || record["operation"] != operation || record["reason"] != "timeout" {
			t.Fatalf("record = %v, error = %v, want %s timeout", record, err, operation)
		}
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		t.Fatalf("expected exactly two log records, next decode error = %v", err)
	}
}

func TestCloseQuoteCoalescesConcurrentQueries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calendarGate, closeGate := make(chan struct{}), make(chan struct{})
		var calendarCalls, closeCalls atomic.Int32
		p := NewProvider(marketDataStub{
			tradingDays: func(context.Context, time.Time, time.Time) (map[string]bool, error) {
				calendarCalls.Add(1)
				<-calendarGate
				return map[string]bool{"2026-11-06": false}, nil
			},
			dailyClose: func(context.Context, string, time.Time) (decimal.Decimal, error) {
				closeCalls.Add(1)
				<-closeGate
				return decimal.NewFromInt(100), nil
			},
		})
		at := parseProviderTime(t, "2026-11-07T00:00:00Z")
		results := make(chan bool, 3)
		request := func(ctx context.Context) {
			q, ok := p.CloseQuote(ctx, "MU", at)
			results <- ok && q.Price.String() == "100"
		}
		go request(t.Context())
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		go request(ctx)
		go request(t.Context())
		synctest.Wait()
		cancel()
		if <-results {
			t.Error("canceled waiter returned a quote")
		}
		close(calendarGate)
		synctest.Wait()
		close(closeGate)
		if first, second := <-results, <-results; !first || !second {
			t.Error("active callers missed the close")
		}
		if calendarCalls.Load() != 1 || closeCalls.Load() != 1 {
			t.Fatalf("calendar calls = %d, close calls = %d", calendarCalls.Load(), closeCalls.Load())
		}
	})
}

func TestProviderCacheEvictsOldEntries(t *testing.T) {
	cache := newProviderCache[int, int](2)
	loads := 0
	for _, key := range []int{1, 2, 2, 3, 2, 1} {
		value, ok, err := cache.get(t.Context(), key, func() (int, bool, error) {
			loads++
			return key, true, nil
		})
		if value != key || !ok || err != nil {
			t.Fatalf("key %d returned %d, ok=%t", key, value, ok)
		}
	}
	if loads != 4 || len(cache.values) != 2 {
		t.Fatalf("cache has %d entries after %d loads", len(cache.values), loads)
	}
}

func parseProviderTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func checkNewYorkMidnight(t *testing.T, at time.Time, date string) {
	t.Helper()
	if at.Location().String() != "America/New_York" || at.Format("2006-01-02 15:04:05") != date+" 00:00:00" {
		t.Fatalf("got %s in %s, want %s at midnight in New York", at, at.Location(), date)
	}
}
