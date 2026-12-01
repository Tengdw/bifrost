package current

import (
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

type historyWindow struct {
	From     string           `json:"from"`
	To       string           `json:"to"`
	Days     []dailySummary   `json:"days"`
	PNL      *decimal.Decimal `json:"pnlUsd"`
	NetFlow  *decimal.Decimal `json:"netFlowUsd"`
	Return   *decimal.Decimal `json:"returnRate"`
	Coverage historyCoverage  `json:"coverage"`
}

type historyCalendar struct {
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
	h, err := s.loadHistory(r.Context(), from.AddDate(0, 0, -1), to, now, selected)
	if err != nil {
		log.Print("read history observations failed")
		fail(w, 503, "read_failed")
		return
	}
	if basis == "latest" && !from.After(today) && !to.Before(today) {
		h.today, err = s.loadToday(r.Context(), h, now, batchID, excludeUnhealthy == "true")
		if err != nil {
			log.Print("read today's batch observations failed")
			fail(w, 503, "read_failed")
			return
		}
	}
	if path != "/api/v1/overview" {
		if err := s.loadHistoryComparisons(r.Context(), &h, from, to, now); err != nil {
			log.Print("read comparable history observations failed")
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
