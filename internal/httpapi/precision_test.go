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
