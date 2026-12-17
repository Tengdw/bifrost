package valuation_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/shopspring/decimal"
)

func TestTimePointValuationHTTP(t *testing.T) {
	f := setup(t, "spot")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "2.000000000000000001"))
	f.quote(t, 0, "BTC", "90000")
	f.wallet(t, 1, "spot", quantity.Failed)

	api := current.NewService(f.ctx, f.pool, nil).Handler()
	query := url.Values{"accountIds": {f.accounts[0].AccountID},
		"targetAt": {f.at.Add(15 * time.Minute).Format(time.RFC3339)},
		"asOf":     {f.at.Add(15*time.Minute + 4*time.Second).Format(time.RFC3339)}}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
	var result struct {
		Quality           string
		StrictTotalUSD    *string
		AvailableTotalUSD *string
		PricedSubtotalUSD *string
		Accounts          []struct {
			AccountID string
			Wallets   []struct {
				Wallet   string
				Holdings []struct {
					Quantity *string
					PriceUSD *string
				}
			}
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatalf("HTTP %d: %s", w.Code, w.Body)
	}
	if result.Quality != "partial" || result.StrictTotalUSD != nil || result.AvailableTotalUSD != nil ||
		result.PricedSubtotalUSD == nil || *result.PricedSubtotalUSD != "180000.00000000000009" ||
		len(result.Accounts) != 1 || result.Accounts[0].AccountID != f.accounts[0].AccountID {
		t.Fatalf("unexpected coverage or decimal representation: %s", w.Body)
	}
	row := result.Accounts[0].Wallets[0].Holdings[0]
	if row.Quantity == nil || *row.Quantity != "2.000000000000000001" || row.PriceUSD == nil || *row.PriceUSD != "90000" ||
		!strings.Contains(w.Body.String(), "quantity_attempt_failed") || strings.Contains(w.Body.String(), "synthetic collection failure") {
		t.Fatalf("unexpected holding or diagnostic: %s", w.Body)
	}
	query.Set("asOf", f.at.Format(time.RFC3339))
	w = httptest.NewRecorder()
	api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
	if w.Code != 400 {
		t.Fatalf("impossible cutoff accepted: %d %s", w.Code, w.Body)
	}
}

func TestValuationDistributionUsesOnePricedBasis(t *testing.T) {
	f := setup(t, "funding")
	cash := f.holding("USD", "800")
	stock := f.holding("EQ_MU", "2")
	stock.Class = "us_equity"
	f.wallet(t, 0, "funding", quantity.Complete, cash, stock)
	closeAt := time.Date(2026, 1, 30, 21, 0, 0, 0, time.UTC) // Friday close, before the Sunday fixture.
	quote := (collection.Quote{Price: decimal.NewFromInt(100), Source: "synthetic close", Path: "MU/USD",
		PricedAt: closeAt, ReceivedAt: f.at, VerifiedClose: true, TradingDay: "2026-01-30"}).WithUSDBasis("us_equity")
	if _, err := priceobservations.NewStore(f.pool).Write(f.ctx, priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: "instrument:" + stock.InstrumentID, Scope: priceobservations.Shared},
		TargetAt: f.at, AttemptedAt: f.at, Origin: priceobservations.Live, Quote: &quote,
	}); err != nil {
		t.Fatal(err)
	}
	f.wallet(t, 1, "funding", quantity.Complete, cash, stock)
	f.quote(t, 1, "EQ_MU", "")
	f.wallet(t, 2, "funding", quantity.Complete, cash, f.holding("BTC", "3"))
	api := current.NewService(f.ctx, f.pool, nil).Handler()

	for _, tc := range []struct {
		step         int
		total, share string
		estimated    bool
	}{{1, "1000", "0.8", true}, {2, "800", "1", false}} {
		target := f.at.Add(time.Duration(tc.step) * 15 * time.Minute)
		query := url.Values{"accountIds": {f.accounts[0].AccountID},
			"targetAt": {target.Format(time.RFC3339)}, "asOf": {target.Add(4 * time.Second).Format(time.RFC3339)}}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
		type group struct {
			Key                      string
			Share, PricedSubtotalUSD *string
			Estimated                bool
		}
		var response struct {
			PricedSubtotalUSD *string
			Distribution      struct{ Wallets, Classes, Symbols, Accounts []group }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body)
		}
		d := response.Distribution
		if response.PricedSubtotalUSD == nil || *response.PricedSubtotalUSD != tc.total {
			t.Fatalf("unexpected portfolio subtotal: %s", w.Body)
		}
		for _, check := range []struct {
			groups     []group
			key, share string
		}{{d.Wallets, "funding", "1"}, {d.Accounts, f.accounts[0].AccountID, "1"},
			{d.Classes, "other", tc.share}, {d.Symbols, "instrument:" + f.instrument + ":USD", tc.share}} {
			found := false
			for _, g := range check.groups {
				if g.Key == check.key && g.PricedSubtotalUSD != nil && (*g.PricedSubtotalUSD == "800" || *g.PricedSubtotalUSD == tc.total) && g.Share != nil && *g.Share == check.share {
					found = true
				}
			}
			if !found {
				t.Fatalf("no group on common priced basis with share %s: %+v; %s", check.share, check.groups, w.Body)
			}
		}
		for _, group := range d.Symbols {
			if group.Key == "instrument:"+f.instrument+":EQ_MU" && (!tc.estimated || !group.Estimated) {
				t.Fatalf("expected only the carried stock in step 1: %+v", group)
			}
		}
	}
}

func TestLatestValuationRetainsAccountBoundDuringSlot(t *testing.T) {
	f := setup(t, "spot")
	enabledAt := f.at.Add(time.Second)
	if _, err := f.pool.Exec(f.ctx, "UPDATE bifrost.accounts SET enabled_from=$2 WHERE id=$1", f.accounts[0].AccountID, enabledAt); err != nil {
		t.Fatal(err)
	}
	f.wallet(t, 0, "spot", quantity.Failed)
	api := current.NewService(f.ctx, f.pool, nil).Handler()
	query := url.Values{"accountIds": {f.accounts[0].AccountID},
		"targetAt": {f.at.Format(time.RFC3339)},
		"asOf":     {f.at.Add(4 * time.Second).Format(time.RFC3339)}}
	for _, basis := range []string{"", "latest"} {
		if basis != "" {
			query.Set("basis", basis)
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
		var response struct {
			PricedSubtotalUSD *string
			Accounts          []struct {
				AccountID string
				Quality   string
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.PricedSubtotalUSD != nil {
			t.Fatalf("basis %q: HTTP %d %s", basis, w.Code, w.Body)
		}
		if basis == "" && len(response.Accounts) != 0 {
			t.Fatalf("historical query included an account before binding: %s", w.Body)
		}
		if basis == "latest" && (len(response.Accounts) != 1 || response.Accounts[0].AccountID != f.accounts[0].AccountID || response.Accounts[0].Quality != "unknown") {
			t.Fatalf("current valuation did not retain the newly bound unknown account: %s", w.Body)
		}
	}
}

func TestTimePointValuationReportsSafeWalletFailureReason(t *testing.T) {
	f := setup(t, "spot")
	f.wallet(t, 0, "spot", quantity.Complete, f.holding("BTC", "1"))
	f.quote(t, 0, "BTC", "100")
	api := current.NewService(f.ctx, f.pool, nil).Handler()
	for i, tc := range []struct{ message, code string }{
		{"交易所请求超时", "timeout"},
		{"交易所拒绝请求，请检查只读权限", "permission_denied"},
		{"unrecognized private diagnostic text", ""},
	} {
		target := f.at.Add(time.Duration(i+1) * 15 * time.Minute)
		observed := target.Add(time.Second)
		scope := quantity.Scope{AccountID: f.accounts[0].AccountID, Provider: "binance", Wallet: "spot"}
		if err := quantity.NewStore(f.pool).Record(f.ctx, scope, quantity.Observation{Attempt: quantity.Attempt{
			ID: fmt.Sprintf("12345678-1234-4234-9234-%012d", i), TargetAt: target, FinishedAt: &observed, State: quantity.Failed, Reason: tc.message,
		}}); err != nil {
			t.Fatal(err)
		}
		query := url.Values{"accountIds": {scope.AccountID}, "targetAt": {target.Format(time.RFC3339)},
			"asOf": {observed.Add(time.Second).Format(time.RFC3339)}}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?"+query.Encode(), nil))
		token := `"failureReason":"` + tc.code + `"`
		if w.Code != 200 || strings.Contains(w.Body.String(), tc.message) ||
			(tc.code != "" && strings.Count(w.Body.String(), token) != 2) ||
			(tc.code == "" && strings.Contains(w.Body.String(), "failureReason")) {
			t.Fatalf("expected safe wallet and holding diagnostics %q: HTTP %d %s", tc.code, w.Code, w.Body)
		}
	}
}

func TestTimePointValuationLogsReadFailure(t *testing.T) {
	f := setup(t, "spot")
	f.pool.Close()
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	w := httptest.NewRecorder()
	api := current.NewService(f.ctx, f.pool, nil).Handler()
	api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/valuation?basis=latest", nil))
	if w.Code != 503 || !strings.Contains(w.Body.String(), "read_failed") ||
		strings.Count(logs.String(), "read time-point valuation failed") != 1 ||
		!strings.Contains(logs.String(), `"reason":"pool_closed"`) {
		t.Fatalf("HTTP %d %s, log %s", w.Code, w.Body, logs.String())
	}
}
