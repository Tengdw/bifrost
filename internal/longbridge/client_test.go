package longbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"bifrost/internal/holdingrequest"
	"time"
)

func TestClientTradingDays(t *testing.T) {
	type window struct {
		Market string `json:"market"`
		Begin  string `json:"beg_day"`
		End    string `json:"end_day"`
	}
	var requests []window
	responses := []string{
		`{"code":0,"data":{"trade_day":["20261125"]}}`,
		`{"code":0,"data":{"trade_day":["20261127","20261130"],"half_trade_day":["20261127","20261224"]}}`,
	}
	client := clientWithHTTP(t, func(req *http.Request) (int, string) {
		if req.URL.Path != "/quote/markets/trading-days" {
			t.Fatalf("unexpected path %q", req.URL.Path)
		}
		var query window
		if err := json.NewDecoder(req.Body).Decode(&query); err != nil {
			t.Fatal(err)
		}
		if len(requests) >= len(responses) {
			t.Fatalf("unexpected extra calendar request %+v", query)
		}
		requests = append(requests, query)
		return http.StatusOK, responses[len(requests)-1]
	})
	days, err := client.TradingDays(context.Background(), parseClientTime(t, "2026-10-30T16:00:00Z"),
		parseClientTime(t, "2026-12-25T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"2026-11-25": false, "2026-11-27": true, "2026-11-30": false, "2026-12-24": true}
	if !maps.Equal(days, want) {
		t.Errorf("TradingDays = %v, want %v", days, want)
	}
	wantWindows := []window{{"US", "20261030", "20261126"}, {"US", "20261127", "20261224"}}
	if !slices.Equal(requests, wantWindows) {
		t.Errorf("requests = %v, want %v", requests, wantWindows)
	}
}

func TestClientDailyClose(t *testing.T) {
	const closePrice = "219.1234567890123456789"
	for _, tt := range []struct {
		name, requestTime, tradeDate, bars, responseSymbol string
		wantPrice                                          bool
	}{
		{"EST", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600","close":"` + closePrice + `"}]`, "MU.US", true},
		{"EDT", "2026-07-03T01:00:00Z", "20260702", `[{"timestamp":"1782964800","close":"` + closePrice + `"}]`, "MU.US", true},
		{"different day", "2026-11-29T01:00:00Z", "20261128", `[{"timestamp":"1795755600","close":"220"}]`, "MU.US", false},
		{"wrong unit", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600000","close":"220"}]`, "MU.US", false},
		{"missing close", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600"}]`, "MU.US", false},
		{"zero close", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600","close":"0"}]`, "MU.US", false},
		{"wrong symbol", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600","close":"220"}]`, "NVDA.US", false},
		{"no candles", "2026-11-28T01:00:00Z", "20261127", `[]`, "MU.US", false},
		{"duplicate", "2026-11-28T01:00:00Z", "20261127", `[{"timestamp":"1795755600","close":"220"},{"timestamp":"1795755600","close":"221"}]`, "MU.US", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := clientWithHTTP(t, func(req *http.Request) (int, string) {
				if req.URL.Path != "/quote/history-candlesticks" {
					t.Fatalf("unexpected path %q", req.URL.Path)
				}
				var query struct {
					Symbol       string `json:"symbol"`
					Period       string `json:"period"`
					QueryType    string `json:"query_type"`
					AdjustType   string `json:"adjust_type"`
					TradeSession int    `json:"trade_session"`
					DateRequest  struct {
						Start string `json:"start_date"`
						End   string `json:"end_date"`
					} `json:"date_request"`
				}
				if err := json.NewDecoder(req.Body).Decode(&query); err != nil {
					t.Fatal(err)
				}
				if query.Symbol != "MU.US" || query.Period != "DAY" || query.QueryType != "QUERY_BY_DATE" ||
					(query.AdjustType != "" && query.AdjustType != "NO_ADJUST") || query.TradeSession != 0 ||
					query.DateRequest.Start != tt.tradeDate || query.DateRequest.End != tt.tradeDate {
					t.Fatalf("unexpected daily candle request %+v", query)
				}
				return http.StatusOK, fmt.Sprintf(`{"code":0,"data":{"symbol":%q,"candlesticks":%s}}`, tt.responseSymbol, tt.bars)
			})
			price, err := client.DailyClose(context.Background(), "MU.US", parseClientTime(t, tt.requestTime))
			if tt.wantPrice {
				if err != nil || price.String() != closePrice {
					t.Fatalf("DailyClose = %s, %v", price, err)
				}
			} else if tt.bars == "[]" {
				if err != nil || !price.IsZero() {
					t.Fatalf("empty daily candles should be a normal miss: %s, %v", price, err)
				}
			} else if err == nil || !price.IsZero() {
				t.Fatalf("invalid candle accepted: %s, %v", price, err)
			}
		})
	}
}

func TestClientLifecycleAndRedaction(t *testing.T) {
	const private = "synthetic-credential-in-error"
	client := clientWithHTTP(t, func(*http.Request) (int, string) {
		return http.StatusUnauthorized, fmt.Sprintf(`{"code":401001,"message":%s}`, strconv.Quote(private))
	})
	if client.quotes != nil {
		t.Fatal("SDK initialized before first query")
	}
	day := parseClientTime(t, "2026-11-27T05:00:00Z")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DailyClose(ctx, "MU.US", day); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled query returned %v", err)
	}
	if client.quotes != nil {
		t.Fatal("canceled query initialized SDK")
	}
	_, err := client.DailyClose(context.Background(), "MU.US", day)
	if err == nil || !strings.Contains(err.Error(), "HTTP 401 (code 401001)") || strings.Contains(err.Error(), private) {
		t.Fatalf("unexpected API error %v", err)
	}
	client.Close()
	client.Close()
	if _, err := client.DailyClose(context.Background(), "MU.US", day); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed query returned %v", err)
	}
}

func parseClientTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

type clientRoundTripper func(*http.Request) (*http.Response, error)

func (f clientRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	return f(req)
}

func clientWithHTTP(t *testing.T, respond func(*http.Request) (int, string)) *Client {
	t.Helper()
	client := NewClient("example-key", "example-secret", "example-token")
	client.config.Client = &http.Client{Transport: clientRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "openapi.longbridge.com" || req.Method != http.MethodPost ||
			req.Header.Get("X-API-Key") != "example-key" || req.Header.Get("Authorization") != "example-token" ||
			req.Header.Get("X-Api-Signature") == "" {
			t.Fatal("unexpected request to Longbridge")
		}
		status, body := respond(req)
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	})}
	t.Cleanup(client.Close)
	return client
}

func TestManagedQuoteDoesNotUseSDKRateLimitRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		client := clientWithHTTP(t, func(req *http.Request) (int, string) {
			calls++
			return http.StatusOK, `{"code":459101,"message":"synthetic throttle"}`
		})
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		executor := holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), nil, 4, 4)
		ctx, _ = executor.Requests(ctx, holdingrequest.Normal, nil)
		_, err := client.DailyClose(ctx, "MU.US", parseClientTime(t, "2026-11-27T05:00:00Z"))
		if holdingrequest.Classified(err).Code != holdingrequest.RateLimited || calls != 1 {
			t.Fatalf("managed rate limit: calls=%d err=%v", calls, err)
		}
	})
}

func TestManagedQuoteUsesConfiguredRequestTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := clientWithHTTP(t, func(req *http.Request) (int, string) {
			deadline, _ := req.Context().Deadline()
			if remaining := deadline.Sub(time.Now()); remaining != 20*time.Second {
				t.Errorf("quote request deadline = %v", remaining)
			}
			return http.StatusOK, `{"code":0,"data":{"symbol":"MU.US","candlesticks":[{"timestamp":"1795755600","close":"200"}]}}`
		})
		client.config.Client.Timeout = 15 * time.Second
		budgets := holdingrequest.DefaultTimeouts()
		budgets.Request = 20 * time.Second
		executor := holdingrequest.NewExecutor(budgets, nil, 4, 4)
		ctx, _ := executor.Requests(t.Context(), holdingrequest.Normal, nil)
		price, err := client.DailyClose(ctx, "MU.US", parseClientTime(t, "2026-11-27T05:00:00Z"))
		if err != nil || price.String() != "200" {
			t.Fatalf("price=%s err=%v", price, err)
		}
	})
}
