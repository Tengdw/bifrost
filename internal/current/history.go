package current

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const dateLayout = "2006-01-02"
const noCashFlows = "尚无完整现金流覆盖，无法计算盈亏和收益率"
const differentDailyScopes = "日初和期末的采集范围不同"
const differentPeriodScopes = "区间内有效日的采集范围不同，无法汇总资产变化"

type historyCoverage struct {
	holdings.Coverage
	ObservedAt *time.Time `json:"asOf"`
}

type dayOverview struct {
	holdings.Overview
	CloseDate  string          `json:"date"`
	CloseBatch string          `json:"batchId,omitempty"`
	ObservedAt *time.Time      `json:"asOf"`
	Quality    historyCoverage `json:"coverage"`
	expected   scopePlan
}

type dailySummary struct {
	Date          string           `json:"date"`
	ObservedAt    *time.Time       `json:"observedAt"`
	OpeningUSD    *decimal.Decimal `json:"openingUsd"`
	ClosingUSD    *decimal.Decimal `json:"closingUsd"`
	AssetChange   *decimal.Decimal `json:"assetChangeUsd"`
	NetFlow       *decimal.Decimal `json:"netFlowUsd"`
	PNL           *decimal.Decimal `json:"pnlUsd"`
	ReturnRate    *decimal.Decimal `json:"returnRate"`
	Coverage      historyCoverage  `json:"coverage"`
	ReturnMissing string           `json:"returnMissingReason"`
	expected      scopePlan
}

type boundaryObservation struct {
	id       string
	accounts []string
	earliest time.Time
	latest   time.Time
	reasons  []string
	wallets  map[string]map[string]bool
	items    map[string][]holdings.Item
	expected scopePlan
}

type history struct {
	selected []string
	stamp    time.Time
	closes   map[string]*boundaryObservation
	today    *dayOverview
}

func (s *Service) loadHistory(ctx context.Context, from, to, now time.Time, selected []string) (history, error) {
	h := history{selected: selected, stamp: dayStart(now), closes: make(map[string]*boundaryObservation)}
	if (s.pool == nil && len(selected) == 0) || from.After(h.stamp) {
		return h, nil
	}
	if to.After(h.stamp) {
		to = h.stamp
	}
	if len(selected) == 0 {
		selected = nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT b.day_close_at,b.id::text,b.expected_scopes,b.accounts,r.account_id::text,r.wallet,r.observed_at,
		       COALESCE(r.reason,''),COALESCE(r.quantity_complete,false),i.asset,i.asset_class,
		       i.quantity::text,i.price_usd::text,COALESCE(r.payload->'Components'->i.item_key->>'valuationBlockedReason','')
		FROM bifrost.current_batches b
		LEFT JOIN bifrost.current_runs r ON r.batch_id=b.id AND ($3::text[] IS NULL OR r.account_id::text=ANY($3))
		LEFT JOIN bifrost.current_items i ON (i.batch_id,i.account_id,i.wallet)=(r.batch_id,r.account_id,r.wallet)
		WHERE b.day_close_at >= $1 AND b.day_close_at <= $2 AND ($3::text[] IS NULL OR b.accounts ?| $3)
		ORDER BY b.day_close_at,r.account_id,r.wallet,i.item_key
	`, from, to, selected)
	if err != nil {
		return history{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var boundary time.Time
		var observedAt *time.Time
		var id, reason, blockedReason string
		var accountPtr, walletPtr *string
		var expected, accounts []byte
		var asset, class, qty, usd *string
		var complete bool
		if err := rows.Scan(&boundary, &id, &expected, &accounts, &accountPtr, &walletPtr, &observedAt, &reason, &complete, &asset, &class, &qty, &usd, &blockedReason); err != nil {
			return history{}, err
		}
		key := boundary.In(beijing).Format(dateLayout)
		b := h.closes[key]
		if b == nil {
			b = &boundaryObservation{id: id, wallets: make(map[string]map[string]bool), items: make(map[string][]holdings.Item)}
			var participants []string
			if err := json.Unmarshal(accounts, &participants); err != nil {
				return history{}, err
			}
			b.accounts = participants
			if len(selected) > 0 {
				b.accounts = selected
			}
			var plan scopePlan
			if len(expected) > 0 {
				if err := json.Unmarshal(expected, &plan); err != nil {
					return history{}, err
				}
			} else {
				plan = legacyScopePlan(participants)
			}
			// 全部账号以边界的应采名单为准。显式选择的账号不在名单时保留缺口。
			b.expected = make(scopePlan, len(b.accounts))
			for _, account := range b.accounts {
				if slices.Contains(participants, account) {
					b.expected[account] = plan[account]
				}
			}
			h.closes[key] = b
		}
		if accountPtr == nil || walletPtr == nil {
			continue
		}
		account, wallet := *accountPtr, *walletPtr
		if !slices.Contains(b.expected[account].Scopes, wallet) {
			continue
		}
		validTime := reason != outsideObservationWindow && observedAt != nil &&
			!observedAt.Before(boundary) && observedAt.Before(boundary.Add(observationWindow))
		if b.wallets[account] == nil {
			b.wallets[account] = make(map[string]bool)
		}
		if _, seen := b.wallets[account][wallet]; !seen {
			b.wallets[account][wallet] = validTime && complete
			if reason != "" {
				b.reasons = append(b.reasons, account+" "+wallet+" "+reason)
			}
			if validTime {
				if b.earliest.IsZero() || observedAt.Before(b.earliest) {
					b.earliest = *observedAt
				}
				if observedAt.After(b.latest) {
					b.latest = *observedAt
				}
			}
		}
		// 旧批次只有数量完整的钱包进入日终小计。新批次可以保留范围内的部分估值。
		if qty != nil && validTime && (complete || len(expected) > 0) {
			quantity, err := decimal.NewFromString(*qty)
			if err != nil {
				return history{}, err
			}
			item := holdings.Item{Wallet: wallet, Asset: *asset, Class: *class, Quantity: quantity, ValuationBlockedReason: blockedReason}
			if usd != nil {
				price, err := decimal.NewFromString(*usd)
				if err != nil {
					return history{}, err
				}
				item.Price = &price
			}
			b.items[account] = append(b.items[account], item)
		}
	}
	return h, rows.Err()
}

func (s *Service) loadToday(ctx context.Context, h history, now time.Time, batchID string, excludeUnhealthy bool) (*dayOverview, error) {
	today := &dayOverview{
		CloseDate: h.stamp.Format(dateLayout),
		Quality: historyCoverage{Coverage: holdings.Coverage{
			Quality: "unavailable", Reasons: []string{"尚无今天的采集观测"}, Accounts: []string{},
		}},
	}
	if s.pool == nil && len(h.selected) == 0 {
		return today, nil
	}
	isolateAccounts := excludeUnhealthy && len(h.selected) == 0
	var batch Batch
	var err error
	if isolateAccounts && batchID == "" {
		batch, err = s.loadDashboardBatch(ctx)
	} else {
		batch, err = s.loadBatch(ctx, batchID, h.selected)
	}
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrRunning) {
		return today, nil
	}
	if err != nil {
		return nil, err
	}
	if batch.At.After(now) {
		return today, nil
	}
	if isolateAccounts {
		batch.Accounts, _ = batch.HealthyAccounts()
	}
	for _, run := range batch.Runs {
		if !slices.Contains(batch.Accounts, run.Account) {
			continue
		}
		at := run.Result.ObservedAt
		if !at.IsZero() && (at.Before(h.stamp) || at.After(now)) {
			return today, nil
		}
	}
	overview := batch.Overview()
	if overview.ObservedAt == nil {
		today.Quality.Reasons = append(today.Quality.Reasons, overview.Coverage.Reasons...)
		return today, nil
	}
	today.Overview = overview.Overview
	today.Quality = comparableCoverage(overview.Overview, overview.ObservedAt)
	today.expected = make(scopePlan, len(batch.Accounts))
	for _, account := range batch.Accounts {
		today.expected[account] = batch.Expected.accountMetadata(account)
	}
	return today, nil
}

func comparableCoverage(overview holdings.Overview, observedAt *time.Time) historyCoverage {
	coverage := historyCoverage{Coverage: overview.Coverage, ObservedAt: observedAt}
	coverage.Accounts = []string{}
	for _, account := range overview.Accounts {
		if account.Total != nil {
			coverage.Accounts = append(coverage.Accounts, account.Account)
		}
	}
	return coverage
}

func (h history) overview(date time.Time) dayOverview {
	boundary := date.AddDate(0, 0, 1)
	b := h.closes[boundary.Format(dateLayout)]
	var expected scopePlan
	accounts := h.selected
	if b != nil {
		expected = b.expected
		accounts = b.accounts
	}
	snapshots := make([]holdings.Snapshot, 0, len(accounts))
	for _, id := range accounts {
		s := holdings.Snapshot{Account: id, ExpectedScopes: []string{}}
		if b != nil {
			s = expected.snapshot(id, b.id, b.latest)
			s.Items = b.items[id]
			if b.latest.Sub(b.earliest) <= observationWindow {
				for _, wallet := range s.Scopes() {
					if b.wallets[id][wallet] {
						s.Wallets = append(s.Wallets, wallet)
					}
				}
			}
		}
		snapshots = append(snapshots, s)
	}
	overview := combine(snapshots)
	coverage := comparableCoverage(overview, nil)
	if b != nil {
		coverage.Reasons = append(coverage.Reasons, b.reasons...)
	}
	if b != nil && !b.latest.IsZero() {
		coverage.ObservedAt = &b.latest
	} else {
		coverage.Quality = "unavailable"
		switch {
		case !date.Before(h.stamp):
			coverage.Reasons = []string{"北京时间当天尚未结束"}
		default:
			coverage.Reasons = append([]string{"尚无该日的日终观测"}, coverage.Reasons...)
		}
		overview.TotalUSD = nil
	}
	return dayOverview{Overview: overview, CloseDate: date.Format(dateLayout), CloseBatch: overview.Batch, ObservedAt: coverage.ObservedAt, Quality: coverage, expected: expected}
}

func (h history) day(date time.Time) dailySummary {
	isToday := h.today != nil && date.Equal(h.stamp)
	var close dayOverview
	if isToday {
		close = *h.today
	} else {
		close = h.overview(date)
	}
	result := dailySummary{
		Date: close.CloseDate, ObservedAt: close.Quality.ObservedAt, ClosingUSD: close.TotalUSD, Coverage: close.Quality,
		ReturnMissing: noCashFlows,
	}
	if !isToday && !date.Before(h.stamp) {
		result.ReturnMissing = "北京时间当天尚未结束"
		return result
	}
	open := h.overview(date.AddDate(0, 0, -1))
	openingMissingReason := "日初权益不完整"
	if isToday && open.ObservedAt != nil && result.ObservedAt != nil && open.ObservedAt.After(*result.ObservedAt) {
		// 迟到的自动边界批次不能作为较早普通批次的期初。
		open.TotalUSD = nil
		open.Quality.Accounts = []string{}
		openingMissingReason = "日初观测晚于本批采集"
	}
	result.OpeningUSD = open.TotalUSD
	result.Coverage.Accounts = intersectAccounts(result.Coverage.Accounts, open.Quality.Accounts)
	if result.ClosingUSD == nil {
		result.ReturnMissing = "日终权益不完整"
		if isToday {
			result.ReturnMissing = "今天的采集权益不完整"
		}
	} else if result.OpeningUSD == nil {
		result.ReturnMissing = openingMissingReason
		result.Coverage.Quality = "partial"
		result.Coverage.Reasons = append(result.Coverage.Reasons, result.ReturnMissing)
	} else if !sameScopes(open.expected, close.expected) {
		result.ReturnMissing = differentDailyScopes
		result.Coverage.Quality = "partial"
		result.Coverage.Accounts = []string{}
		result.Coverage.Reasons = append(result.Coverage.Reasons, result.ReturnMissing)
	} else {
		diff := result.ClosingUSD.Sub(*result.OpeningUSD)
		result.AssetChange = &diff
		result.expected = close.expected
	}
	return result
}

func sameScopes(a, b scopePlan) bool {
	if len(a) != len(b) {
		return false
	}
	for account, left := range a {
		right, included := b[account]
		if !included || left.Provider != right.Provider || len(left.Scopes) != len(right.Scopes) {
			return false
		}
		for _, scope := range left.Scopes {
			if !slices.Contains(right.Scopes, scope) {
				return false
			}
		}
	}
	return true
}

func intersectAccounts(a, b []string) []string {
	out := []string{}
	for _, id := range a {
		if slices.Contains(b, id) {
			out = append(out, id)
		}
	}
	return out
}

func (h history) period(from, to time.Time) ([]dailySummary, *decimal.Decimal, int, historyCoverage) {
	days := []dailySummary{}
	var last *time.Time
	total := decimal.Zero
	usable := 0
	comparable := []string{}
	var expected scopePlan
	mixedScopes := false
	for date := from; !date.After(to); date = date.AddDate(0, 0, 1) {
		point := h.day(date)
		if len(days) == 0 {
			comparable = point.Coverage.Accounts
		} else {
			comparable = intersectAccounts(comparable, point.Coverage.Accounts)
		}
		days = append(days, point)
		if point.Coverage.ObservedAt != nil {
			last = point.Coverage.ObservedAt
		}
		if point.AssetChange != nil {
			if usable == 0 {
				expected = point.expected
			}
			mixedScopes = mixedScopes || !sameScopes(expected, point.expected)
			if !mixedScopes {
				total = total.Add(*point.AssetChange)
			}
			usable++
		}
	}
	reasons := []string{noCashFlows}
	if usable < len(days) {
		if h.today != nil {
			reasons = append(reasons, "部分日期没有可比的期初和期末权益")
		} else {
			reasons = append(reasons, "部分日期没有可比的日初和日终权益")
		}
	}
	if mixedScopes {
		comparable = []string{}
		reasons = append(reasons, differentPeriodScopes)
	}
	coverage := historyCoverage{Coverage: holdings.Coverage{Quality: "partial", Reasons: reasons, Accounts: comparable}, ObservedAt: last}
	if last == nil {
		coverage.Quality = "unavailable"
	}
	if usable == 0 || mixedScopes {
		return days, nil, usable, coverage
	}
	return days, &total, usable, coverage
}
