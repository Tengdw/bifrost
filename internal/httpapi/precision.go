package httpapi

import (
	"context"
	"errors"
	"net/http"

	"bifrost/internal/precision"
	"github.com/jackc/pgx/v5"
)

// DisplayPrecision serves the last published catalog, including during an exchange outage.
func DisplayPrecision(read func(context.Context, string) (precision.Config, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		exchange := r.URL.Query().Get("exchange")
		if exchange == "" {
			problem(w, http.StatusBadRequest, "exchange_required")
			return
		}
		config, err := read(r.Context(), exchange)
		if errors.Is(err, pgx.ErrNoRows) {
			problem(w, http.StatusNotFound, "exchange_not_found")
			return
		}
		if err != nil {
			problem(w, http.StatusServiceUnavailable, "precision_unavailable")
			return
		}
		write(w, http.StatusOK, config)
	}
}
