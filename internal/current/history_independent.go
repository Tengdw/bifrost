package current

import (
	"context"
	"maps"
	"slices"
	"time"

	"bifrost/internal/holdings"
	"bifrost/internal/valuation"

	"github.com/shopspring/decimal"
)

type historyAnchor struct {
	TargetAt time.Time `json:"targetAt"`
	AsOf     time.Time `json:"asOf"`
}

type valuationPoint struct {
	historyAnchor
	valuation.Totals
	QuantityStaleness      string   `json:"quantityStaleness,omitempty"`
	PriceStaleness         string   `json:"priceStaleness,omitempty"`
	BackfilledPriceSources []string `json:"backfilledPriceSources,omitempty"`
	ManualAccountIDs       []string `json:"manualEstimateAccountIds,omitempty"`
}

type historyAccountPoint struct {
	scope AccountMetadata
	valuation.Totals
}

type independentPoint struct {
	valuationPoint
	accounts   map[string]historyAccountPoint
	overview   holdings.Overview
	observedAt *time.Time
}

type excludedHistoryAccount struct {
	AccountID      string   `json:"accountId"`
	Reason         string   `json:"reason"`
	OpeningWallets []string `json:"openingWallets,omitempty"`
	ClosingWallets []string `json:"closingWallets,omitempty"`
}

type historyComparison struct {
	OpeningAt            *time.Time               `json:"openingAt"`
	ClosingAt            *time.Time               `json:"closingAt"`
	ComparableAccountIDs []string                 `json:"comparableAccountIds"`
	ExcludedAccounts     []excludedHistoryAccount `json:"excludedAccounts"`
	Estimated            bool                     `json:"estimated"`
}

type manualHistoryEstimate struct {
	total      *decimal.Decimal
	scope      AccountMetadata
	observedAt *time.Time
	snapshot   holdings.Snapshot
}

type independentHistory struct {
	points map[string]independentPoint
	today  time.Time
}

func (s *Service) loadIndependentHistory(ctx context.Context, from, to, today time.Time, anchor *historyAnchor, pinned *valuation.Result, selected []string, overview bool) (independentHistory, error) {
	h := independentHistory{points: make(map[string]independentPoint), today: today}
	if s.pool == nil {
		return h, nil
	}
	last := today.AddDate(0, 0, -1)
	if to.Before(last) {
		last = to
	}
	manual, err := s.loadManualHistory(ctx, from, last, today, selected)
	if err != nil {
		return h, err
	}
	for date := from; !date.After(last); date = date.AddDate(0, 0, 1) {
		target := closingTarget(date)
		key := date.Format(dateLayout)
		request := valuation.Request{TargetAt: target, AsOf: target, AccountIDs: selected, CompletedClosing: true}
		point, err := s.readIndependentPoint(ctx, request, manual[key], overview && date.Equal(to))
		if err != nil {
			return h, err
		}
		h.points[key] = point
	}
	if anchor != nil && !today.Before(from) && !today.After(to) {
		request := valuation.Request{TargetAt: anchor.TargetAt, AsOf: anchor.AsOf, AccountIDs: selected, CurrentScope: true}
		if pinned == nil {
			result, err := s.ValuationAt(ctx, request)
			if err != nil {
				return h, err
			}
			pinned = &result
		}
		h.points[today.Format(dateLayout)] = independentPointFrom(*pinned, true, nil, false)
	}
	return h, nil
}

// 逐账号验证既有人工回补的适用条件。组合内其他账号的缺口不取消已核对的样本。
func (s *Service) loadManualHistory(ctx context.Context, from, to, today time.Time, selected []string) (map[string]map[string]manualHistoryEstimate, error) {
	result := make(map[string]map[string]manualHistoryEstimate)
	if from.After(to) {
		return result, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT estimated_at,account_id::text FROM bifrost.historical_estimates
		WHERE estimated_at >= $1 AND estimated_at < $2
		  AND (coalesce(cardinality($3::text[]),0)=0 OR account_id::text=ANY($3))`, from, to.AddDate(0, 0, 1), selected)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type candidate struct {
		at      time.Time
		account string
	}
	var candidates []candidate
	for rows.Next() {
		var entry candidate
		if err := rows.Scan(&entry.at, &entry.account); err != nil {
			return nil, err
		}
		candidates = append(candidates, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, entry := range candidates {
		date := dayStart(entry.at)
		h, err := s.loadHistory(ctx, date, date, today, []string{entry.account})
		if err != nil {
			return nil, err
		}
		day := h.overview(date)
		if day.EstimatedAt == nil || day.TotalUSD == nil || day.ObservedAt == nil {
			continue
		}
		scope := day.expected[entry.account]
		snapshot := day.expected.snapshot(entry.account, day.CloseBatch, *day.ObservedAt)
		snapshot.Wallets = scope.Scopes
		snapshot.Items = day.manualItems[entry.account]
		if result[day.CloseDate] == nil {
			result[day.CloseDate] = make(map[string]manualHistoryEstimate)
		}
		result[day.CloseDate][entry.account] = manualHistoryEstimate{day.TotalUSD, scope, day.ObservedAt, snapshot}
	}
	return result, nil
}

func (s *Service) readIndependentPoint(ctx context.Context, request valuation.Request, manual map[string]manualHistoryEstimate, withOverview bool) (independentPoint, error) {
	result, err := s.ValuationAt(ctx, request)
	if err != nil {
		return independentPoint{}, err
	}
	return independentPointFrom(result, request.CurrentScope, manual, withOverview), nil
}

func independentPointFrom(result valuation.Result, currentScope bool, manual map[string]manualHistoryEstimate, withOverview bool) independentPoint {
	anchor := historyAnchor{TargetAt: result.TargetAt, AsOf: result.AsOf}
	stalenessAt := anchor.TargetAt
	if currentScope {
		stalenessAt = anchor.AsOf
	}
	point := independentPoint{valuationPoint: valuationPoint{historyAnchor: anchor, Totals: result.Totals},
		accounts: make(map[string]historyAccountPoint, len(result.Accounts))}
	var snapshots []holdings.Snapshot
	for _, account := range result.Accounts {
		scope := valuationAccountScope(account)
		entry := historyAccountPoint{scope: scope, Totals: account.Totals}
		if sample, found := manual[account.AccountID]; found && sameAccountScopes(scope, sample.scope) {
			entry.Totals = valuation.Totals{AvailableUSD: sample.total, SubtotalUSD: sample.total, Estimated: true, Quality: "estimated"}
			point.ManualAccountIDs = append(point.ManualAccountIDs, account.AccountID)
			point.noteObservation(sample.observedAt)
			if withOverview {
				snapshots = append(snapshots, sample.snapshot)
			}
		} else {
			for _, wallet := range account.Wallets {
				point.observeSource(&point.QuantityStaleness, wallet.QuantitySource, stalenessAt)
				for _, holding := range wallet.Holdings {
					point.observeSource(&point.QuantityStaleness, holding.QuantitySource, stalenessAt)
					point.observeSource(&point.PriceStaleness, holding.PriceSource, stalenessAt)
					if holding.PriceSource.State == valuation.Backfilled &&
						!slices.Contains(point.BackfilledPriceSources, holding.PriceSource.QuoteSource) {
						point.BackfilledPriceSources = append(point.BackfilledPriceSources, holding.PriceSource.QuoteSource)
					}
				}
			}
			if withOverview {
				snapshots = append(snapshots, account.Snapshot(anchor.TargetAt))
			}
		}
		point.accounts[account.AccountID] = entry
	}
	slices.Sort(point.BackfilledPriceSources)
	if len(point.ManualAccountIDs) > 0 {
		point.Totals = historyPointTotals(point.accounts)
	}
	if withOverview {
		point.overview = combine(snapshots)
		point.overview.TotalUSD, point.overview.Subtotal = point.StrictUSD, point.SubtotalUSD
		for i := range point.overview.Accounts {
			row := &point.overview.Accounts[i]
			row.Total = point.accounts[row.Account].StrictUSD
			if row.Total == nil {
				clearHistoryShares(row.Wallets)
			}
		}
		if point.StrictUSD == nil {
			clearHistoryShares(point.overview.Wallets)
			clearHistoryShares(point.overview.Classes)
		}
	}
	return point
}

func valuationAccountScope(account valuation.Account) AccountMetadata {
	scope := AccountMetadata{Provider: account.Provider, Scopes: make([]string, 0, len(account.Wallets))}
	for _, wallet := range account.Wallets {
		scope.Scopes = append(scope.Scopes, wallet.Wallet)
	}
	slices.Sort(scope.Scopes)
	return scope
}

func clearHistoryShares(groups []holdings.Group) {
	for i := range groups {
		groups[i].Share = nil
	}
}

func historyPointTotals(accounts map[string]historyAccountPoint) valuation.Totals {
	parts, available := []*decimal.Decimal{}, true
	result := valuation.Totals{Quality: "unknown"}
	for _, entry := range accounts {
		if entry.SubtotalUSD != nil {
			parts = append(parts, entry.SubtotalUSD)
		}
		available = available && entry.AvailableUSD != nil
		result.Estimated = result.Estimated || entry.Estimated
	}
	if len(parts) != 0 {
		result.SubtotalUSD, result.Quality = add(parts), "partial"
		if available {
			result.AvailableUSD, result.Quality = result.SubtotalUSD, "estimated"
		}
	}
	return result
}

func (p *independentPoint) noteObservation(at *time.Time) {
	if at != nil && (p.observedAt == nil || at.After(*p.observedAt)) {
		p.observedAt = at
	}
}

func (p *independentPoint) observeSource(summary *string, source valuation.Source, stalenessAt time.Time) {
	p.noteObservation(source.SourceAt)
	if source.State != valuation.Carried && source.State != valuation.Unverified {
		return
	}
	if source.SourceAt == nil || source.VerifiedClose || source.EquityFallback != "" {
		return
	}
	age := stalenessAt.Sub(*source.SourceAt)
	switch {
	case age > 24*time.Hour:
		*summary = "over_24h"
	case age >= time.Hour && *summary != "over_24h":
		*summary = "1h_to_24h"
	case *summary == "":
		*summary = "under_1h"
	}
}

func (p independentPoint) metadata() *valuationPoint {
	if p.TargetAt.IsZero() {
		return nil
	}
	return &p.valuationPoint
}

func (p independentPoint) coverage() historyCoverage {
	coverage := historyCoverage{Coverage: holdings.Coverage{Quality: "unavailable", Reasons: []string{}, Accounts: []string{}}, ObservedAt: p.observedAt}
	switch {
	case p.AvailableUSD != nil:
		coverage.Quality = "complete"
	case p.SubtotalUSD != nil:
		coverage.Quality = "partial"
		coverage.Reasons = append(coverage.Reasons, "部分资产未计入")
	default:
		coverage.Reasons = append(coverage.Reasons, "尚无可用权益")
	}
	return coverage
}

func (p independentPoint) target() *time.Time {
	if p.TargetAt.IsZero() {
		return nil
	}
	return &p.TargetAt
}

func compareIndependentPoints(open, close independentPoint) (*historyComparison, *decimal.Decimal, *decimal.Decimal) {
	result := &historyComparison{OpeningAt: open.target(), ClosingAt: close.target(),
		ComparableAccountIDs: []string{}, ExcludedAccounts: []excludedHistoryAccount{}}
	ids := slices.Concat(slices.Collect(maps.Keys(open.accounts)), slices.Collect(maps.Keys(close.accounts)))
	slices.Sort(ids)
	var start, end decimal.Decimal
	for _, id := range slices.Compact(ids) {
		a, hasOpen := open.accounts[id]
		b, hasClose := close.accounts[id]
		var reason string
		switch {
		case !hasOpen:
			reason = "outside_opening_scope"
		case !hasClose:
			reason = "outside_closing_scope"
		case !sameAccountScopes(a.scope, b.scope):
			reason = "wallet_scope_changed"
		case a.AvailableUSD == nil && b.AvailableUSD == nil:
			reason = "equity_unavailable_at_both"
		case a.AvailableUSD == nil:
			reason = "opening_equity_unavailable"
		case b.AvailableUSD == nil:
			reason = "closing_equity_unavailable"
		default:
			result.ComparableAccountIDs = append(result.ComparableAccountIDs, id)
			start, end = start.Add(*a.AvailableUSD), end.Add(*b.AvailableUSD)
			result.Estimated = result.Estimated || a.Estimated || b.Estimated
			continue
		}
		result.ExcludedAccounts = append(result.ExcludedAccounts, excludedHistoryAccount{id, reason, a.scope.Scopes, b.scope.Scopes})
	}
	if len(result.ComparableAccountIDs) == 0 {
		return result, nil, nil
	}
	pnl, rate := equityChange(comparableEquity{total: &start}, comparableEquity{total: &end})
	return result, pnl, rate
}

func (h independentHistory) point(date time.Time) independentPoint {
	return h.points[date.Format(dateLayout)]
}

func (h independentHistory) day(date time.Time) dailySummary {
	open, close := h.point(date.AddDate(0, 0, -1)), h.point(date)
	if close.metadata() == nil && !date.Before(h.today) {
		open = independentPoint{}
	}
	result := dailySummary{Date: date.Format(dateLayout), Independent: true, Coverage: close.coverage(),
		ObservedAt: close.observedAt, OpeningUSD: open.AvailableUSD, ClosingUSD: close.AvailableUSD,
		OpeningValuation: open.metadata(), ClosingValuation: close.metadata(),
		ComparableAccountIDs: []string{}, NewAccountIDs: []string{}}
	var missing string
	if close.metadata() == nil {
		missing = "北京时间当天尚未结束"
	} else {
		result.Comparison, result.PNL, result.ReturnRate = compareIndependentPoints(open, close)
		result.AssetChange = result.PNL
		result.ComparableAccountIDs = result.Comparison.ComparableAccountIDs
		result.Coverage.Accounts = result.ComparableAccountIDs
		for _, item := range result.Comparison.ExcludedAccounts {
			switch item.Reason {
			case "outside_opening_scope":
				result.NewAccountIDs = append(result.NewAccountIDs, item.AccountID)
				result.EquityScopeChanged = true
			case "outside_closing_scope", "wallet_scope_changed":
				result.EquityScopeChanged = true
			}
		}
		switch {
		case result.PNL == nil:
			missing = noEstablishedAccounts
		case result.ReturnRate == nil:
			missing = nonPositiveOpening
		}
	}
	if len(open.ManualAccountIDs) > 0 {
		result.OpeningEstimatedAt = open.target()
	}
	if len(close.ManualAccountIDs) > 0 {
		result.ClosingEstimatedAt = close.target()
	}
	if missing != "" {
		result.ReturnMissing = &missing
		addHistoryReason(&result.Coverage, missing)
	}
	return result
}

func (h independentHistory) days(from, to time.Time) []dailySummary {
	days := []dailySummary{}
	for date := from; !date.After(to); date = date.AddDate(0, 0, 1) {
		days = append(days, h.day(date))
	}
	return days
}

func (h independentHistory) performance(from, to time.Time) historyWindow {
	open, close := h.point(from.AddDate(0, 0, -1)), h.point(to)
	comparison, pnl, rate := compareIndependentPoints(open, close)
	result := historyWindow{From: from.Format(dateLayout), To: to.Format(dateLayout), Days: h.days(from, to),
		Independent: true, Comparison: comparison, Coverage: close.coverage(), PNL: pnl, Return: rate}
	result.Coverage.Accounts = comparison.ComparableAccountIDs
	if pnl == nil {
		addHistoryReason(&result.Coverage, "区间没有可比账号")
	} else if rate == nil {
		addHistoryReason(&result.Coverage, nonPositiveOpening)
	}
	return result
}

func (h independentHistory) calendar(from, to time.Time) historyCalendar {
	end := to
	if !to.Before(h.today) {
		end = h.today.AddDate(0, 0, -1)
		if h.point(h.today).metadata() != nil {
			end = h.today
		}
	}
	result := historyCalendar{Month: from.Format("2006-01"), Days: h.days(from, to), Independent: true,
		Coverage: independentPoint{}.coverage(), historyPeriodValues: &historyPeriodValues{}}
	if !end.Before(from) {
		open, close := h.point(from.AddDate(0, 0, -1)), h.point(end)
		result.Comparison, result.PNL, result.Return = compareIndependentPoints(open, close)
		result.Coverage = close.coverage()
		result.Coverage.Accounts = result.Comparison.ComparableAccountIDs
	}
	// 兼容字段仍代表逐日之和。参与账号或钱包变化时，继续留空。
	var previous scopePlan
	var sum decimal.Decimal
	stable := true
	for _, day := range result.Days {
		if day.PNL == nil {
			continue
		}
		scope := make(scopePlan, len(day.ComparableAccountIDs))
		for _, id := range day.ComparableAccountIDs {
			scope[id] = h.points[day.Date].accounts[id].scope
		}
		stable = stable && (previous == nil || sameScopes(previous, scope))
		previous = scope
		sum = sum.Add(*day.PNL)
		result.PNLDays++
	}
	result.ChangeDays = result.PNLDays
	if stable && result.PNLDays > 0 {
		result.RecordedPNL, result.Change = &sum, &sum
	}
	return result
}

func (h independentHistory) overview(date time.Time) dayOverview {
	point := h.point(date)
	coverage := point.coverage()
	for _, id := range slices.Sorted(maps.Keys(point.accounts)) {
		if point.accounts[id].AvailableUSD != nil {
			coverage.Accounts = append(coverage.Accounts, id)
		}
	}
	view := point.overview
	if view.Currency == "" {
		view = combine(nil)
		view.TotalUSD = nil
	}
	result := dayOverview{Overview: view, Independent: true, Valuation: point.metadata(),
		CloseDate: date.Format(dateLayout), ObservedAt: point.observedAt, Quality: coverage}
	if len(point.ManualAccountIDs) > 0 {
		result.EstimatedAt = point.target()
	}
	return result
}
