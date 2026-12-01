package current

import (
	"time"

	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

func equityChange(open, close comparableEquity) (change, rate *decimal.Decimal) {
	diff := close.total.Sub(*open.total)
	if !open.total.IsPositive() {
		return &diff, nil
	}
	// API 使用小数比率，0.1 由看板显示为 10%。
	ratio := diff.Div(*open.total)
	return &diff, &ratio
}

func (h history) historyDays(from, to time.Time) ([]dailySummary, historyCoverage) {
	days := []dailySummary{}
	coverage := historyCoverage{Coverage: holdings.Coverage{Quality: "unavailable", Reasons: []string{}, Accounts: []string{}}}
	missing := false
	for date := from; !date.After(to); date = date.AddDate(0, 0, 1) {
		day := h.day(date)
		days = append(days, day)
		if day.ObservedAt != nil {
			coverage.ObservedAt = day.ObservedAt
			coverage.Quality = "complete"
		}
		missing = missing || day.PNL == nil
	}
	if missing {
		addHistoryReason(&coverage, "部分日期没有可比的期初和期末权益")
	}
	return days, coverage
}

func addHistoryReason(coverage *historyCoverage, reason string) {
	coverage.Reasons = append(coverage.Reasons, reason)
	if coverage.Quality == "complete" {
		coverage.Quality = "partial"
	}
}

func (h history) performance(from, to time.Time) historyWindow {
	days, coverage := h.historyDays(from, to)
	result := historyWindow{From: from.Format(dateLayout), To: to.Format(dateLayout), Days: days, Coverage: coverage}
	open, close := days[0].opening, days[len(days)-1].closing
	if open.total == nil || close.total == nil || open.observedAt == nil || close.observedAt == nil || open.observedAt.After(*close.observedAt) {
		addHistoryReason(&result.Coverage, "区间期初或期末没有可比的完整权益")
		return result
	}
	for _, day := range days {
		if day.EquityScopeChanged || !matchesPeriodScope(open.expected, day.opening) || !matchesPeriodScope(open.expected, day.closing) {
			addHistoryReason(&result.Coverage, differentPeriodScopes)
			return result
		}
	}
	result.PNL, result.Return = equityChange(open, close)
	result.Coverage.Accounts = close.accounts
	if result.Return == nil {
		addHistoryReason(&result.Coverage, nonPositiveOpening)
	}
	return result
}

func matchesPeriodScope(expected scopePlan, boundary comparableEquity) bool {
	if boundary.total != nil {
		return sameScopes(expected, boundary.expected)
	}
	// 估值有缺口时，仍检查当时已记录的账号和钱包范围。
	if boundary.scopeAccounts != nil {
		if len(boundary.scopeAccounts) != len(expected) {
			return false
		}
		for _, id := range boundary.scopeAccounts {
			if _, ok := expected[id]; !ok {
				return false
			}
		}
	}
	for id, recorded := range boundary.expected {
		if recorded.Provider != "" && !sameAccountScopes(expected[id], recorded) {
			return false
		}
	}
	return true
}

func (h history) calendar(from, to time.Time) historyCalendar {
	days, coverage := h.historyDays(from, to)
	result := historyCalendar{Month: from.Format("2006-01"), Days: days, Coverage: coverage}
	total := decimal.Zero
	var expected scopePlan
	mixedScopes := false
	for _, day := range days {
		if day.PNL == nil {
			continue
		}
		if result.PNLDays == 0 {
			expected = day.closing.expected
			result.Coverage.Accounts = day.ComparableAccountIDs
		}
		mixedScopes = mixedScopes || !sameScopes(expected, day.closing.expected)
		total = total.Add(*day.PNL)
		result.PNLDays++
	}
	result.ChangeDays = result.PNLDays
	if mixedScopes {
		result.Coverage.Accounts = []string{}
		addHistoryReason(&result.Coverage, differentPeriodScopes)
	} else if result.PNLDays > 0 {
		result.RecordedPNL, result.Change = &total, &total
	}
	return result
}
