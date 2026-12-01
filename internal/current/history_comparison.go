package current

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/shopspring/decimal"
)

type comparableEquity struct {
	total         *decimal.Decimal
	observedAt    *time.Time
	accounts      []string
	expected      scopePlan
	scopeAccounts []string
}

type dailyComparison struct {
	opening, closing comparableEquity
	excluded         []string
	empty            bool
}

type accountHistoryStart struct {
	bound, firstObservation, comparableFrom time.Time
}

func (a accountHistoryStart) awaiting(date time.Time) bool {
	return !a.bound.IsZero() && !date.Before(a.bound) && (a.comparableFrom.IsZero() || date.Before(a.comparableFrom))
}

func fullComparableEquity(day dayOverview) comparableEquity {
	var scopeAccounts []string
	if day.expected != nil {
		scopeAccounts = day.selected
		if day.batch != nil {
			scopeAccounts = day.batch.Accounts
		}
	}
	return comparableEquity{total: day.TotalUSD, observedAt: day.Quality.ObservedAt, accounts: day.Quality.Accounts,
		expected: day.expected, scopeAccounts: scopeAccounts}
}

func (s *Service) accountHistoryStarts(ctx context.Context, accounts []string, end time.Time) (map[string]accountHistoryStart, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT selected.id, LEAST(a.enabled_from, first.observed_at), first.observed_at
		FROM unnest($1::text[]) AS selected(id)
		LEFT JOIN bifrost.accounts a ON a.id=selected.id::uuid
		LEFT JOIN LATERAL (
			SELECT min(r.observed_at) AS observed_at FROM bifrost.current_runs r
			WHERE r.account_id=selected.id::uuid AND r.state IN ('succeeded','partial')
			  AND r.reason IS DISTINCT FROM $3 AND r.observed_at < $2
		) first ON true
	`, accounts, end, outsideObservationWindow)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	starts := make(map[string]accountHistoryStart)
	for rows.Next() {
		var id string
		var since, observedAt *time.Time
		if err := rows.Scan(&id, &since, &observedAt); err != nil {
			return nil, err
		}
		// 早于绑定时间的实采记录优先，兼容历史账号补录 enabled_from。
		if since != nil && since.Before(end) {
			start := accountHistoryStart{bound: dayStart(*since)}
			if observedAt != nil {
				start.firstObservation = dayStart(*observedAt)
			}
			starts[id] = start
		}
	}
	return starts, rows.Err()
}

// 首次具备可比权益后，老账号后续缺失仍按原有规则保留缺口。
func (s *Service) firstComparableDay(ctx context.Context, id string, from, to time.Time) (time.Time, error) {
	if from.IsZero() || !from.Before(to) {
		return time.Time{}, nil
	}
	var previous time.Time
	var previousPlan scopePlan
	// 优先检查首次观察后的短窗口。延迟恢复时再查看后续历史，并保留跨窗口的前值。
	for days := 7; !from.After(to); days = 90 {
		last := from.AddDate(0, 0, days-1)
		if last.After(to) {
			last = to
		}
		rows, err := s.pool.Query(ctx, historyDaysSQL+`
			SELECT d.start_at,b.expected_scopes
			`+historyPicksSQL+`
			JOIN bifrost.current_batches b ON b.id=chosen.complete_id
			ORDER BY d.start_at
		`, from, jsonList(holdings.WalletNames), []string{id}, int(last.Sub(from)/(24*time.Hour)), outsideObservationWindow, observationWindow)
		if err != nil {
			return time.Time{}, err
		}
		for rows.Next() {
			var day time.Time
			var raw []byte
			if err := rows.Scan(&day, &raw); err != nil {
				rows.Close()
				return time.Time{}, err
			}
			plan := legacyScopePlan([]string{id})
			if len(raw) > 0 {
				var recorded scopePlan
				if err := json.Unmarshal(raw, &recorded); err != nil {
					rows.Close()
					return time.Time{}, err
				}
				metadata := recorded[id]
				if !metadata.valid() {
					continue
				}
				plan[id] = metadata
			}
			if day.Equal(previous.AddDate(0, 0, 1)) && sameScopes(previousPlan, plan) {
				rows.Close()
				return dayStart(day), rows.Err()
			}
			previous, previousPlan = day, plan
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return time.Time{}, err
		}
		from = last.AddDate(0, 0, 1)
	}
	return time.Time{}, nil
}

func (s *Service) loadHistoryComparisons(ctx context.Context, h *history, from, to, now time.Time) error {
	if s.pool == nil || from.After(h.stamp) {
		return nil
	}
	accounts := make(map[string]bool)
	for _, id := range h.selected {
		accounts[id] = true
	}
	for _, close := range h.closes {
		for _, id := range close.accounts {
			accounts[id] = true
		}
	}
	if h.today != nil {
		for _, id := range h.today.selected {
			accounts[id] = true
		}
	}
	if len(accounts) == 0 {
		return nil
	}
	last := to
	if h.today != nil && to.After(h.stamp) {
		last = h.stamp
	} else if h.today == nil && !to.Before(h.stamp) {
		last = h.stamp.AddDate(0, 0, -1)
	}
	if last.Before(from) {
		return nil
	}
	end := last.AddDate(0, 0, 1)
	if now.Before(end) {
		end = now
	}
	starts, err := s.accountHistoryStarts(ctx, slices.Collect(maps.Keys(accounts)), end)
	if err != nil || len(starts) == 0 {
		return err
	}
	historicalLast := last
	if !last.Before(h.stamp) {
		historicalLast = h.stamp.AddDate(0, 0, -1)
	}
	for id, start := range starts {
		start.comparableFrom, err = s.firstComparableDay(ctx, id, start.firstObservation, historicalLast)
		if err != nil {
			return err
		}
		starts[id] = start
	}
	h.comparisons = make(map[string]dailyComparison)
	for date := from; !date.After(last); date = date.AddDate(0, 0, 1) {
		openingDate := date.AddDate(0, 0, -1)
		key := date.Format(dateLayout)
		selected := h.selected
		if close := h.closes[key]; close != nil {
			selected = close.accounts
		}
		isToday := h.today != nil && date.Equal(h.stamp)
		if isToday {
			selected = h.today.selected
		}
		openingSelected := h.selected
		if open := h.closes[openingDate.Format(dateLayout)]; open != nil {
			openingSelected = open.accounts
		}
		waiting := func(id string) bool { return starts[id].awaiting(date) }
		if !slices.ContainsFunc(selected, waiting) && !slices.ContainsFunc(openingSelected, waiting) {
			continue
		}
		opening, closing := h.overview(openingDate), h.closingOverview(date)
		eligible := selected
		if isToday && closing.batch != nil {
			eligible = closing.batch.Accounts
		}
		comparison := dailyComparison{excluded: []string{}}
		excluded := make(map[string]bool)
		for _, id := range slices.Concat(selected, openingSelected) {
			if !waiting(id) || excluded[id] {
				continue
			}
			if isToday && starts[id].bound.Before(date) && slices.Contains(eligible, id) {
				current, err := s.projectHistoryEquity(ctx, closing, date, now, []string{id})
				if err != nil {
					return err
				}
				if current.total == nil {
					excluded[id] = true
					continue
				}
				prior, err := s.projectHistoryEquity(ctx, opening, openingDate, now, []string{id})
				if err != nil {
					return err
				}
				if prior.total != nil && sameScopes(prior.expected, current.expected) {
					start := starts[id]
					start.comparableFrom = date
					starts[id] = start
					continue
				}
			}
			excluded[id] = true
		}
		if len(excluded) == 0 {
			continue
		}
		for _, id := range selected {
			if excluded[id] {
				comparison.excluded = append(comparison.excluded, id)
			}
		}
		comparableOpening := slices.DeleteFunc(slices.Clone(openingSelected), func(id string) bool { return excluded[id] })
		comparableClosing := slices.DeleteFunc(slices.Clone(eligible), func(id string) bool { return excluded[id] })
		comparison.empty = len(comparableClosing) == 0
		comparison.opening, err = s.projectHistoryEquity(ctx, opening, openingDate, now, comparableOpening)
		if err != nil {
			return err
		}
		comparison.closing, err = s.projectHistoryEquity(ctx, closing, date, now, comparableClosing)
		if err != nil {
			return err
		}
		h.comparisons[key] = comparison
	}
	return nil
}

func (s *Service) projectHistoryEquity(ctx context.Context, day dayOverview, date, now time.Time, accounts []string) (comparableEquity, error) {
	if len(accounts) == 0 {
		if day.expected != nil {
			return comparableEquity{scopeAccounts: []string{}}, nil
		}
		return comparableEquity{}, nil
	}
	if day.batch != nil {
		batch := *day.batch
		batch.Accounts = accounts
		overview, coverage, expected := currentDayEquity(batch, date, now, historyCoverage{})
		return comparableEquity{total: overview.TotalUSD, observedAt: coverage.ObservedAt, accounts: coverage.Accounts,
			expected: expected, scopeAccounts: accounts}, nil
	}
	if day.TotalUSD != nil && day.Quality.ObservedAt != nil {
		result := comparableEquity{observedAt: day.Quality.ObservedAt, expected: make(scopePlan, len(accounts)), scopeAccounts: accounts}
		values := make([]*decimal.Decimal, 0, len(accounts))
		for _, row := range day.Accounts {
			if slices.Contains(accounts, row.Account) {
				values = append(values, row.Total)
				result.accounts = append(result.accounts, row.Account)
				result.expected[row.Account] = day.expected[row.Account]
			}
		}
		if len(values) == len(accounts) {
			result.total = add(values)
			return result, nil
		}
	}
	// 全范围缺失时，为可比账号寻找当天最后一个完整同批快照。
	projected, err := s.loadHistory(ctx, date, date, now, accounts)
	if err != nil {
		return comparableEquity{}, err
	}
	return fullComparableEquity(projected.overview(date)), nil
}
