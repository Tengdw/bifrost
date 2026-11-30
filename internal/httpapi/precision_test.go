package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"bifrost/internal/precision"
	"github.com/jackc/pgx/v5"
)

func TestDisplayPrecision(t *testing.T) {
	for _, tc := range []struct {
		exchange string
		err      error
		status   int
	}{
		{"", nil, 400},
		{"other", pgx.ErrNoRows, 404},
		{"binance", errors.New("read failed"), 503},
		{"binance", nil, 200},
	} {
		h := DisplayPrecision(func(_ context.Context, exchange string) (precision.Config, error) {
			if exchange == "" || exchange != tc.exchange {
				t.Fatalf("unexpected store lookup %q", exchange)
			}
			return precision.Config{}, tc.err
		})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/display-precision?exchange="+tc.exchange, nil))
		if w.Code != tc.status || !json.Valid(w.Body.Bytes()) {
			t.Errorf("exchange %q: status %d, body %q", tc.exchange, w.Code, w.Body.String())
		}
	}
}

func TestOKXDisplayPrecisionUsesProductMarketKeys(t *testing.T) {
	quantity, price := 0, 2
	h := DisplayPrecision(func(_ context.Context, exchange string) (precision.Config, error) {
		if exchange != "okx" {
			t.Fatalf("unexpected store lookup %q", exchange)
		}
		return precision.Config{
			CashDigits:             map[string]int{"USD": 2},
			HoldingQuotePreference: []string{"USDT"},
			Markets: map[string]map[string]precision.Rule{
				"spot": {},
				"swap": {"BTC-USD-SWAP": {Base: "BTC", Quote: "USD", QuantityDigits: &quantity, PriceDigits: &price}},
			},
		}, nil
	})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/display-precision?exchange=okx", nil))
	var config precision.Config
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(w.Body.Bytes(), &config) != nil || config.Markets["spot"] == nil {
		t.Fatalf("unexpected response: %d %s", w.Code, w.Body)
	}
	rule := config.Markets["swap"]["BTC-USD-SWAP"]
	if rule.Base != "BTC" || rule.Quote != "USD" || rule.QuantityDigits == nil || *rule.QuantityDigits != quantity ||
		rule.PriceDigits == nil || *rule.PriceDigits != price {
		t.Fatalf("unexpected rule: %s", w.Body)
	}
}
