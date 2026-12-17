package current

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

const dateLayout = "2006-01-02"
const differentDailyScopes = "日初和期末的采集范围不同"
const differentPeriodScopes = "区间内的账号或钱包范围发生变化，无法汇总盈亏和收益率"
const noEstablishedAccounts = "所选账号尚无可比的日初和期末权益"
const nonPositiveOpening = "期初可比权益必须大于零才能计算收益率"

type historyCoverage struct {
	holdings.Coverage
	ObservedAt *time.Time `json:"asOf"`
}

type dayOverview struct {
	Independent bool            `json:"independentSnapshots,omitempty"`
	Valuation   *valuationPoint `json:"valuation,omitempty"`
	manualItems map[string][]holdings.Item
	EstimatedAt *time.Time `json:"estimatedAt,omitempty"`
	holdings.Overview
	CloseDate      string          `json:"date"`
	CloseBatch     string          `json:"batchId,omitempty"`
	ObservedAt     *time.Time      `json:"asOf"`
	Quality        historyCoverage `json:"coverage"`
	expected       scopePlan
	selected       []string
	equityAccounts []string
	batch          *Batch
}

type dailySummary struct {
	Independent          bool               `json:"independentSnapshots,omitempty"`
	OpeningValuation     *valuationPoint    `json:"openingValuation,omitempty"`
	ClosingValuation     *valuationPoint    `json:"closingValuation,omitempty"`
	Comparison           *historyComparison `json:"comparison,omitempty"`
	OpeningEstimatedAt   *time.Time         `json:"openingEstimatedAt,omitempty"`
	ClosingEstimatedAt   *time.Time         `json:"closingEstimatedAt,omitempty"`
	Date                 string             `json:"date"`
	ObservedAt           *time.Time         `json:"observedAt"`
	OpeningUSD           *decimal.Decimal   `json:"openingUsd"`
	ClosingUSD           *decimal.Decimal   `json:"closingUsd"`
	AssetChange          *decimal.Decimal   `json:"assetChangeUsd"`
	NetFlow              *decimal.Decimal   `json:"netFlowUsd"`
	PNL                  *decimal.Decimal   `json:"pnlUsd"`
	ReturnRate           *decimal.Decimal   `json:"returnRate"`
	Coverage             historyCoverage    `json:"coverage"`
	ReturnMissing        *string            `json:"returnMissingReason"`
	EquityScopeChanged   bool               `json:"equityScopeChanged"`
	ComparableAccountIDs []string           `json:"comparableAccountIds"`
	NewAccountIDs        []string           `json:"newAccountIds"`
	opening, closing     comparableEquity
}

type dailyObservation struct {
	estimatedAt      *time.Time
	id               string
	accounts         []string
	recordedAccounts []string
	earliest         time.Time
	latest           time.Time
	reasons          []string
	wallets          map[string]map[string]bool
	items            map[string][]holdings.Item
	expected         scopePlan
}

type history struct {
	selected    []string
	stamp       time.Time
	closes      map[string]*dailyObservation
	today       *dayOverview
	comparisons map[string]dailyComparison
}

const historyDaysSQL = `WITH days AS (
			SELECT $1::timestamptz + n * interval '24 hours' AS start_at
			FROM generate_series(0, $4::int) n
		)`

// 每天先确定历史账号范围，再按观察时间倒序选一个同日完整批次。
const historyPicksSQL = `FROM days d
		CROSS JOIN LATERAL (
			WITH candidates AS MATERIALIZED (
				SELECT x.id,x.accounts,x.expected_scopes,x.requested_at,obs.last_at
				FROM bifrost.current_batches x
				CROSS JOIN LATERAL (
					SELECT max(run.observed_at) AS last_at FROM bifrost.current_runs run
					WHERE run.batch_id=x.id AND ($3::text[] IS NULL OR run.account_id::text=ANY($3))
					  AND run.observed_at >= d.start_at AND run.observed_at < d.start_at + interval '24 hours'
					  AND run.observed_at >= x.requested_at AND run.observed_at < x.requested_at + $6::interval
				) obs
				WHERE x.requested_at >= d.start_at - $6::interval AND x.requested_at < d.start_at + interval '24 hours'
				  AND (x.requested_at >= d.start_at OR obs.last_at IS NOT NULL)
			), scope AS (
				SELECT COALESCE($3::text[],array_agg(DISTINCT a ORDER BY a)) AS accounts,
				       array_agg(DISTINCT a ORDER BY a) FILTER (WHERE $3::text[] IS NULL OR a=ANY($3)) AS recorded_accounts
				FROM candidates x, jsonb_array_elements_text(x.accounts) a
			)
			SELECT COALESCE(pick.id,partial.id) AS id,pick.id AS complete_id,scope.accounts,scope.recorded_accounts FROM scope
			LEFT JOIN LATERAL (
				SELECT x.id FROM (
					SELECT * FROM candidates c WHERE c.last_at IS NOT NULL AND c.accounts ?& scope.accounts
					ORDER BY c.last_at DESC,c.requested_at DESC,c.id DESC OFFSET 0
				) x
				WHERE NOT EXISTS (
					SELECT 1 FROM unnest(scope.accounts) a
					CROSS JOIN LATERAL jsonb_array_elements_text(
						COALESCE(x.expected_scopes -> a -> 'scopes', $2::jsonb)
					) w
					WHERE NOT EXISTS (
						SELECT 1 FROM bifrost.current_runs run
						WHERE run.batch_id=x.id AND run.account_id=a::uuid AND run.wallet=w
						  AND run.quantity_complete AND run.reason IS DISTINCT FROM $5
						  AND run.observed_at >= x.requested_at AND run.observed_at < x.requested_at + $6::interval
						  AND run.observed_at >= d.start_at AND run.observed_at < d.start_at + interval '24 hours'
					) OR EXISTS (
						SELECT 1 FROM bifrost.current_items item
						WHERE item.batch_id=x.id AND item.account_id=a::uuid AND item.wallet=w
						  AND item.quantity<>0 AND item.price_usd IS NULL
					)
				)
				ORDER BY x.last_at DESC,x.requested_at DESC,x.id DESC LIMIT 1
			) pick ON true
			LEFT JOIN LATERAL (
				SELECT x.id FROM candidates x WHERE pick.id IS NULL AND x.accounts ?| scope.accounts
				ORDER BY x.last_at DESC NULLS LAST,x.requested_at DESC,x.id DESC LIMIT 1
			) partial ON true
		) chosen`

func (s *Service) loadHistory(ctx context.Context, from, to, now time.Time, selected []string) (history, error) {
	h := history{selected: selected, stamp: dayStart(now), closes: make(map[string]*dailyObservation)}
	if s.pool == nil || from.After(h.stamp) {
		return h, nil
	}
	if !to.Before(h.stamp) {
		to = h.stamp.AddDate(0, 0, -1)
	}
	if len(selected) == 0 {
		selected = nil
	}
	// 整天都没有完整批次时，保留末批的诊断；只读取选中批次的持仓明细。
	rows, err := s.pool.Query(ctx, historyDaysSQL+`
		SELECT d.start_at,b.requested_at,b.id::text,b.expected_scopes,b.accounts,chosen.accounts,chosen.recorded_accounts,r.account_id::text,r.wallet,r.observed_at,
		       COALESCE(r.reason,''),COALESCE(r.quantity_complete,false),i.asset,i.asset_class,
		       est.at,COALESCE(e.quantity,i.quantity)::text,COALESCE(e.price_usd,i.price_usd)::text,COALESCE(r.payload->'Components'->i.item_key->>'valuationBlockedReason','')
		`+historyPicksSQL+`
		JOIN bifrost.current_batches b ON b.id=chosen.id
		-- 只采用同日最后一个整刻的完整回补。实采范围和观察时间仍由原批次决定。
		LEFT JOIN LATERAL (
			SELECT sample.estimated_at AS at
			FROM bifrost.historical_estimates sample
			JOIN bifrost.current_batches resumed ON resumed.id=sample.resume_batch
			WHERE sample.origin_batch=chosen.complete_id
			  AND sample.estimated_at=d.start_at + interval '23 hours 45 minutes'
			  AND sample.estimated_at > b.requested_at + $6::interval
			  AND sample.estimated_at < resumed.requested_at
			  AND NOT EXISTS (
				SELECT 1 FROM bifrost.current_items original
				WHERE original.batch_id=b.id AND NOT EXISTS (
					SELECT 1 FROM bifrost.historical_estimates v
					WHERE v.estimated_at=sample.estimated_at AND v.origin_batch=b.id
					  AND v.resume_batch=sample.resume_batch AND v.account_id=original.account_id
					  AND v.wallet=original.wallet AND v.item_key=original.item_key AND v.asset=original.asset
				)
			  )
			LIMIT 1
		) est ON true
		LEFT JOIN bifrost.current_runs r ON r.batch_id=b.id AND r.account_id::text=ANY(chosen.accounts)
		LEFT JOIN bifrost.current_items i ON (i.batch_id,i.account_id,i.wallet)=(r.batch_id,r.account_id,r.wallet)
		LEFT JOIN bifrost.historical_estimates e ON e.estimated_at=est.at AND e.origin_batch=b.id
		  AND e.account_id=i.account_id AND e.wallet=i.wallet AND e.item_key=i.item_key AND e.asset=i.asset
		ORDER BY d.start_at,r.account_id,r.wallet,i.item_key
	`, from, jsonList(holdings.WalletNames), selected, int(to.Sub(from)/(24*time.Hour)), outsideObservationWindow, observationWindow)
	if err != nil {
		return history{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var date, requested time.Time
		var observedAt, estimatedAt *time.Time
		var id, reason, blockedReason string
		var accountPtr, walletPtr *string
		var expected, accounts []byte
		var dayAccounts, recordedAccounts []string
		var asset, class, qty, usd *string
		var complete bool
		if err := rows.Scan(&date, &requested, &id, &expected, &accounts, &dayAccounts, &recordedAccounts, &accountPtr, &walletPtr, &observedAt, &reason, &complete, &asset, &class, &estimatedAt, &qty, &usd, &blockedReason); err != nil {
			return history{}, err
		}
		key := date.In(beijing).Format(dateLayout)
		b := h.closes[key]
		if b == nil {
			b = &dailyObservation{id: id, estimatedAt: estimatedAt, wallets: make(map[string]map[string]bool), items: make(map[string][]holdings.Item)}
			var participants []string
			if err := json.Unmarshal(accounts, &participants); err != nil {
				return history{}, err
			}
			b.accounts = dayAccounts
			b.recordedAccounts = recordedAccounts
			var plan scopePlan
			if len(expected) > 0 {
				if err := json.Unmarshal(expected, &plan); err != nil {
					return history{}, err
				}
			} else {
				plan = legacyScopePlan(participants)
			}
			// 同日的单账号刷新不能缩小组合范围。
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
			!observedAt.Before(requested) && observedAt.Before(requested.Add(observationWindow)) &&
			!observedAt.Before(date) && observedAt.Before(date.Add(24*time.Hour))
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
	today.selected = h.selected
	if s.pool == nil {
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
		if len(h.selected) == 0 && s.AllAccounts != nil {
			today.selected, err = s.AllAccounts(ctx)
			if err != nil {
				return nil, err
			}
		}
		return today, nil
	}
	if err != nil {
		return nil, err
	}
	if batch.At.After(now) {
		return today, nil
	}
	today.selected = batch.Accounts
	if isolateAccounts {
		batch.Accounts, _ = batch.HealthyAccounts()
	}
	today.batch = &batch
	today.Overview, today.Quality, today.expected = currentDayEquity(batch, h.stamp, now, today.Quality)
	today.equityAccounts = slices.Sorted(maps.Keys(today.expected))
	return today, nil
}

func currentDayEquity(batch Batch, stamp, now time.Time, unavailable historyCoverage) (holdings.Overview, historyCoverage, scopePlan) {
	expected := make(scopePlan, len(batch.Accounts))
	for _, account := range batch.Accounts {
		if metadata, ok := batch.Expected[account]; ok {
			expected[account] = metadata
		}
	}
	for _, run := range batch.Runs {
		if !slices.Contains(batch.Accounts, run.Account) {
			continue
		}
		at := run.Result.ObservedAt
		if !at.IsZero() && (at.Before(stamp) || at.After(now)) {
			return holdings.Overview{}, unavailable, expected
		}
	}
	overview := batch.Overview()
	if overview.ObservedAt == nil {
		unavailable.Reasons = append(unavailable.Reasons, overview.Coverage.Reasons...)
		return holdings.Overview{}, unavailable, expected
	}
	return overview.Overview, comparableCoverage(overview.Overview, overview.ObservedAt), expected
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
	b := h.closes[date.Format(dateLayout)]
	var expected scopePlan
	var equityAccounts []string
	var estimatedAt *time.Time
	accounts := h.selected
	if b != nil {
		expected = b.expected
		accounts = b.accounts
		equityAccounts = b.recordedAccounts
		estimatedAt = b.estimatedAt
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
	var manualItems map[string][]holdings.Item
	if estimatedAt != nil {
		manualItems = b.items
	}
	return dayOverview{EstimatedAt: estimatedAt, manualItems: manualItems, Overview: overview, CloseDate: date.Format(dateLayout), CloseBatch: overview.Batch, ObservedAt: coverage.ObservedAt, Quality: coverage, expected: expected, selected: accounts, equityAccounts: equityAccounts}
}

func (h history) closingOverview(date time.Time) dayOverview {
	if h.today != nil && date.Equal(h.stamp) {
		return *h.today
	}
	return h.overview(date)
}

func (h history) day(date time.Time) dailySummary {
	isToday := h.today != nil && date.Equal(h.stamp)
	close := h.closingOverview(date)
	result := dailySummary{
		ClosingEstimatedAt: close.EstimatedAt, Date: close.CloseDate, ObservedAt: close.Quality.ObservedAt, ClosingUSD: close.TotalUSD, Coverage: close.Quality,
		ComparableAccountIDs: []string{}, NewAccountIDs: []string{},
	}
	comparison, reduced := h.comparisons[result.Date]
	if reduced {
		result.NewAccountIDs = comparison.excluded
	}
	if !isToday && !date.Before(h.stamp) {
		reason := "北京时间当天尚未结束"
		result.ReturnMissing = &reason
		return result
	}
	open := h.overview(date.AddDate(0, 0, -1))
	openingAfterClose := isToday && open.Quality.ObservedAt != nil && result.ObservedAt != nil && open.Quality.ObservedAt.After(*result.ObservedAt)
	if openingAfterClose {
		// 期初只能使用早于本次观测的已完成快照。
		open.TotalUSD = nil
		open.Quality.Accounts = []string{}
	}
	result.OpeningUSD = open.TotalUSD
	result.OpeningEstimatedAt = open.EstimatedAt
	result.EquityScopeChanged = open.Quality.ObservedAt != nil && close.Quality.ObservedAt != nil &&
		(!slices.Equal(open.equityAccounts, close.equityAccounts) || !sameScopes(open.expected, close.expected))
	if !reduced {
		comparison.opening, comparison.closing = fullComparableEquity(open), fullComparableEquity(close)
	}
	if reduced {
		start, end := comparison.opening.observedAt, comparison.closing.observedAt
		openingAfterClose = start != nil && end != nil && start.After(*end)
	}
	result.opening, result.closing = comparison.opening, comparison.closing
	result.Coverage.Accounts = []string{}
	var missing string
	switch {
	case reduced && comparison.empty:
		missing = noEstablishedAccounts
	case comparison.closing.total == nil:
		missing = "日终权益不完整"
		if isToday {
			missing = "今天的采集权益不完整"
		}
	case comparison.opening.total == nil || openingAfterClose:
		missing = "日初权益不完整"
		if openingAfterClose {
			missing = "日初观测晚于本批采集"
		}
	case !sameScopes(comparison.opening.expected, comparison.closing.expected):
		missing = differentDailyScopes
	default:
		result.PNL, result.ReturnRate = equityChange(comparison.opening, comparison.closing)
		result.AssetChange = result.PNL
		result.ComparableAccountIDs = comparison.closing.accounts
		result.Coverage.Accounts = result.ComparableAccountIDs
		if result.ReturnRate == nil {
			missing = nonPositiveOpening
		}
	}
	if missing != "" {
		result.ReturnMissing = &missing
	}
	if result.AssetChange == nil {
		if result.Coverage.Quality == "complete" {
			result.Coverage.Quality = "partial"
		}
		if comparison.closing.total != nil || (reduced && comparison.empty) {
			result.Coverage.Reasons = append(result.Coverage.Reasons, missing)
		}
	}
	return result
}

func sameScopes(a, b scopePlan) bool {
	if len(a) != len(b) {
		return false
	}
	for account, left := range a {
		right, included := b[account]
		if !included || !sameAccountScopes(left, right) {
			return false
		}
	}
	return true
}

func sameAccountScopes(left, right AccountMetadata) bool {
	return left.Provider == right.Provider && len(left.Scopes) == len(right.Scopes) &&
		!slices.ContainsFunc(left.Scopes, func(scope string) bool { return !slices.Contains(right.Scopes, scope) })
}
