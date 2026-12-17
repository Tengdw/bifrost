package current

import (
	"context"
	"errors"
	"net/http"
	"time"

	"bifrost/internal/valuation"
)

// ValuationAt is shared by the asset and history readers. Callers can fix the
// account scope, target and observation cutoff for an entire calculation.
func (s *Service) ValuationAt(ctx context.Context, request valuation.Request) (valuation.Result, error) {
	return valuation.NewStore(s.pool).At(ctx, request)
}

func (s *Service) serveValuation(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for key, values := range q {
		if key != "accountIds" && (key != "targetAt" && key != "asOf" && key != "basis" || len(values) != 1) {
			fail(w, 400, "invalid_query")
			return
		}
	}
	currentScope := q.Get("basis") == "latest"
	if q.Has("basis") && !currentScope {
		fail(w, 400, "invalid_query")
		return
	}
	selected := q["accountIds"]
	seen := make(map[string]bool, len(selected))
	for _, id := range selected {
		if !validID(id) || seen[id] {
			fail(w, 400, "invalid_account")
			return
		}
		seen[id] = true
	}
	target, err := time.Parse(time.RFC3339Nano, q.Get("targetAt"))
	if err != nil {
		fail(w, 400, "invalid_time")
		return
	}
	var asOf time.Time
	if q.Has("asOf") {
		asOf, err = time.Parse(time.RFC3339Nano, q.Get("asOf"))
		if err != nil {
			fail(w, 400, "invalid_time")
			return
		}
	}
	result, err := s.ValuationAt(r.Context(), valuation.Request{TargetAt: target, AsOf: asOf, AccountIDs: selected, CurrentScope: currentScope})
	switch {
	case errors.Is(err, valuation.ErrInvalidRequest):
		fail(w, 400, "invalid_time")
	case err != nil:
		fail(w, 503, "read_failed")
	default:
		reply(w, 200, result.Overview())
	}
}
