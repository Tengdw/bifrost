package current

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"bifrost/internal/applog"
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
	now := s.now()
	var target, asOf time.Time
	if currentScope && !q.Has("targetAt") && !q.Has("asOf") {
		asOf = now.UTC()
		target = asOf.Truncate(collectionInterval)
	} else {
		var err error
		target, err = time.Parse(time.RFC3339Nano, q.Get("targetAt"))
		if err != nil {
			fail(w, 400, "invalid_time")
			return
		}
		asOf = target
		if q.Has("asOf") {
			asOf, err = time.Parse(time.RFC3339Nano, q.Get("asOf"))
			if err != nil || asOf.IsZero() {
				fail(w, 400, "invalid_time")
				return
			}
		}
		if currentScope && asOf.After(now) {
			fail(w, 400, "invalid_time")
			return
		}
	}
	completedClosing := !currentScope && target.Equal(asOf) &&
		target.Equal(closingTarget(dayStart(target))) && dayStart(target).Before(dayStart(now))
	request := valuation.Request{TargetAt: target, AsOf: asOf, AccountIDs: selected, CurrentScope: currentScope, CompletedClosing: completedClosing}
	key := newValuationAnchorKey(target, asOf, selected)
	if currentScope {
		if pin, ok := s.valuationAnchors.get(key, now); ok {
			reply(w, 200, pin.response())
			return
		}
	}
	result, err := s.ValuationAt(r.Context(), request)
	switch {
	case errors.Is(err, valuation.ErrInvalidRequest):
		fail(w, 400, "invalid_time")
	case err != nil:
		slog.WarnContext(r.Context(), "read time-point valuation failed", "reason", applog.FailureReason(err))
		fail(w, 503, "read_failed")
	case currentScope:
		pin := s.valuationAnchors.save(key, result, s.now())
		reply(w, 200, pin.response())
	default:
		reply(w, 200, result.Overview())
	}
}
