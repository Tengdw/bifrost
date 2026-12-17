package current

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/priceobservations"
)

var unknownHistoryInstrument = regexp.MustCompile(`^unknown_instrument:[0-9a-f]{16}$`)

type priceHistoryRow struct {
	priceTaskEvidence
	TargetAt time.Time `json:"targetAt"`
}

type priceHistory struct {
	AsOf time.Time         `json:"asOf"`
	Rows []priceHistoryRow `json:"rows"`
}

func (s *Service) servePriceHistory(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	instrument := query.Get("instrument")
	scope := priceobservations.Scope(query.Get("scope"))
	unknown := unknownHistoryInstrument.MatchString(instrument)
	if err != nil || len(query) != 2 || len(query["instrument"]) != 1 || len(query["scope"]) != 1 ||
		(!unknown && !diagnosticInstrument.MatchString(instrument)) ||
		(scope != priceobservations.Shared && scope != priceobservations.OKXFallback) {
		fail(w, http.StatusBadRequest, "invalid_query")
		return
	}
	result, err := s.readPriceHistory(r.Context(), instrument, scope, unknown, s.now().UTC())
	if err != nil {
		slog.WarnContext(r.Context(), "read price history failed", "reason", applog.FailureReason(err))
		fail(w, http.StatusServiceUnavailable, "read_failed")
		return
	}
	reply(w, http.StatusOK, result)
}

func (s *Service) readPriceHistory(ctx context.Context, instrument string, scope priceobservations.Scope, unknown bool, asOf time.Time) (priceHistory, error) {
	result := priceHistory{AsOf: asOf, Rows: []priceHistoryRow{}}
	match := "p.instrument = $4"
	if unknown {
		// 与明细相同的脱敏标识允许展开未知标的。
		match = "'unknown_instrument:' || encode(substr(sha256(convert_to(p.instrument,'UTF8')),1,8),'hex') = $4"
	}
	query := priceTaskEvidenceQuery + `
		WHERE p.target_at BETWEEN $3::timestamptz - interval '24 hours' AND $3::timestamptz
		  AND q.scope=$5 AND q.state IS NOT NULL AND ` + match + `
		ORDER BY p.target_at DESC`
	rows, err := s.pool.Query(ctx, query, true, false, asOf, instrument, scope)
	if err != nil {
		return result, fmt.Errorf("query price history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		target, row, err := s.readPriceTaskEvidence(rows, true)
		if err != nil {
			return result, err
		}
		result.Rows = append(result.Rows, priceHistoryRow{priceTaskEvidence: row.priceTaskEvidence, TargetAt: target})
	}
	return result, rows.Err()
}
