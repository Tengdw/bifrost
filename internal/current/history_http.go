package current

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type historyWindow struct {
	Independent bool               `json:"independentSnapshots,omitempty"`
	Comparison  *historyComparison `json:"comparison,omitempty"`
	From        string             `json:"from"`
	To          string             `json:"to"`
	Days        []dailySummary     `json:"days"`
	PNL         *decimal.Decimal   `json:"pnlUsd"`
	NetFlow     *decimal.Decimal   `json:"netFlowUsd"`
	Return      *decimal.Decimal   `json:"returnRate"`
	Coverage    historyCoverage    `json:"coverage"`
}

type historyPeriodValues struct {
	PNL     *decimal.Decimal `json:"pnlUsd"`
	Return  *decimal.Decimal `json:"returnRate"`
	NetFlow *decimal.Decimal `json:"netFlowUsd"`
}

type historyCalendar struct {
	Independent bool               `json:"independentSnapshots,omitempty"`
	Comparison  *historyComparison `json:"comparison,omitempty"`
	*historyPeriodValues
	Month       string           `json:"month"`
	Days        []dailySummary   `json:"days"`
	RecordedPNL *decimal.Decimal `json:"recordedPnlSumUsd"`
	Change      *decimal.Decimal `json:"recordedChangeSumUsd"`
	PNLDays     int              `json:"pnlDays"`
	ChangeDays  int              `json:"changeDays"`
	Coverage    historyCoverage  `json:"coverage"`
}

func (s *Service) serveHistory(w http.ResponseWriter, r *http.Request, selected []string, now time.Time) {
	path := r.URL.Path
	q := r.URL.Query()
	allowed := map[string]bool{"accountIds": true, "basis": true}
	basis := q.Get("basis")
	if basis != "" && basis != "day_close" && (basis != "latest" || path == "/api/v1/overview") {
		fail(w, 400, "invalid_basis")
		return
	}
	var batchID string
	excludeUnhealthy := q.Get("excludeUnhealthy")
	if basis == "latest" {
		allowed["batchId"] = true
		if s.IndependentSnapshots {
			allowed["targetAt"], allowed["asOf"], allowed["valuationId"] = true, true, true
		}
		allowed["excludeUnhealthy"] = true
		if q.Has("excludeUnhealthy") && excludeUnhealthy != "true" && excludeUnhealthy != "false" {
			fail(w, 400, "invalid_query")
			return
		}
		if values, ok := q["batchId"]; ok {
			if len(values) != 1 || !validID(values[0]) {
				fail(w, 400, "invalid_batch")
				return
			}
			batchID = values[0]
		}
	}
	today := dayStart(now)
	last := today.AddDate(0, 0, -1)
	from, to := last, last
	switch path {
	case "/api/v1/overview":
	case "/api/v1/performance":
		allowed["days"] = true
		days := 30
		if _, ok := q["days"]; ok {
			var err error
			days, err = strconv.Atoi(q.Get("days"))
			if err != nil || (days != 7 && days != 30 && days != 90) {
				fail(w, 400, "invalid_days")
				return
			}
		}
		if basis == "latest" {
			to = today
		}
		from = to.AddDate(0, 0, 1-days)
	case "/api/v1/calendar":
		allowed["month"] = true
		month := q.Get("month")
		var err error
		from, err = time.ParseInLocation("2006-01", month, beijing)
		if err != nil || from.Year() < 1 || from.Format("2006-01") != month {
			fail(w, 400, "invalid_month")
			return
		}
		to = from.AddDate(0, 1, -1)
	default:
		input := strings.TrimPrefix(path, "/api/v1/calendar/")
		var err error
		from, err = time.ParseInLocation(dateLayout, input, beijing)
		if err != nil || from.Year() < 1 || from.Format(dateLayout) != input {
			fail(w, 400, "invalid_date")
			return
		}
		to = from
	}
	for key, values := range q {
		if !allowed[key] || (key != "accountIds" && len(values) != 1) {
			fail(w, 400, "invalid_query")
			return
		}
	}
	if s.IndependentSnapshots {
		s.serveIndependentHistory(w, r, from, to, now, selected, batchID)
		return
	}
	h, err := s.loadHistory(r.Context(), from.AddDate(0, 0, -1), to, now, selected)
	if err != nil {
		slog.WarnContext(r.Context(), "read history observations failed", "path", r.URL.Path, "reason", applog.FailureReason(err))
		fail(w, 503, "read_failed")
		return
	}
	if basis == "latest" && !from.After(today) && !to.Before(today) {
		h.today, err = s.loadToday(r.Context(), h, now, batchID, excludeUnhealthy == "true")
		if err != nil {
			slog.WarnContext(r.Context(), "read today's batch observations failed", "path", r.URL.Path, "reason", applog.FailureReason(err))
			fail(w, 503, "read_failed")
			return
		}
	}
	if path != "/api/v1/overview" {
		if err := s.loadHistoryComparisons(r.Context(), &h, from, to, now); err != nil {
			slog.WarnContext(r.Context(), "read comparable history observations failed", "path", r.URL.Path, "reason", applog.FailureReason(err))
			fail(w, 503, "read_failed")
			return
		}
	}
	switch path {
	case "/api/v1/overview":
		reply(w, 200, h.overview(last))
	case "/api/v1/performance":
		reply(w, 200, h.performance(from, to))
	case "/api/v1/calendar":
		reply(w, 200, h.calendar(from, to))
	default:
		reply(w, 200, h.day(from))
	}
}

func (s *Service) serveIndependentHistory(w http.ResponseWriter, r *http.Request, from, to, now time.Time, selected []string, batchID string) {
	today := dayStart(now)
	q := r.URL.Query()
	var anchor *historyAnchor
	var pinned *valuation.Result
	if q.Has("targetAt") || q.Has("asOf") || q.Has("valuationId") {
		target, targetErr := time.Parse(time.RFC3339Nano, q.Get("targetAt"))
		asOf := target
		var cutoffErr error
		if q.Has("asOf") {
			asOf, cutoffErr = time.Parse(time.RFC3339Nano, q.Get("asOf"))
		}
		if targetErr != nil || cutoffErr != nil || asOf.Before(target) || asOf.After(now) || batchID != "" {
			fail(w, 400, "invalid_time")
			return
		}
		// 前一日打开的页面只能查询该日的标准日终，不能把旧锚点当作今日。
		if !target.Before(today) {
			anchor = &historyAnchor{target, asOf}
			if pin, ok := s.valuationAnchors.get(newValuationAnchorKey(target, asOf, selected), now); ok &&
				(!q.Has("valuationId") || pin.id == q.Get("valuationId")) {
				pinned = &pin.result
			}
		}
		if q.Has("valuationId") {
			if !validID(q.Get("valuationId")) || !q.Has("asOf") {
				fail(w, 400, "invalid_query")
				return
			}
			if pinned == nil {
				fail(w, 409, "valuation_anchor_expired")
				return
			}
		}
	} else if q.Get("basis") == "latest" {
		target := now.Truncate(15 * time.Minute)
		if batchID != "" && s.pool != nil {
			err := s.pool.QueryRow(r.Context(), `SELECT requested_at FROM bifrost.current_batches WHERE id=$1`, batchID).Scan(&target)
			if errors.Is(err, pgx.ErrNoRows) {
				target = time.Time{}
			} else if err != nil {
				slog.WarnContext(r.Context(), "read history reference batch failed", "path", r.URL.Path, "reason", applog.FailureReason(err))
				fail(w, 503, "read_failed")
				return
			}
		}
		if !target.Before(today) && !target.After(now) {
			cutoff := target.Add(observationWindow)
			if now.Before(cutoff) {
				cutoff = now
			}
			anchor = &historyAnchor{target, cutoff}
		}
	}
	h, err := s.loadIndependentHistory(r.Context(), from.AddDate(0, 0, -1), to, today, anchor, pinned, selected, r.URL.Path == "/api/v1/overview")
	if err != nil {
		slog.WarnContext(r.Context(), "read independent history valuations failed", "path", r.URL.Path, "reason", applog.FailureReason(err))
		fail(w, 503, "read_failed")
		return
	}
	switch r.URL.Path {
	case "/api/v1/overview":
		reply(w, 200, h.overview(to))
	case "/api/v1/performance":
		reply(w, 200, h.performance(from, to))
	case "/api/v1/calendar":
		reply(w, 200, h.calendar(from, to))
	default:
		reply(w, 200, h.day(from))
	}
}
