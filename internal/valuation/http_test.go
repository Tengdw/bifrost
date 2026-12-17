package valuation_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"bifrost/internal/current"
	"bifrost/internal/quantity"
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
