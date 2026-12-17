package current

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5"
)

const recentClosingCheck = 5 * time.Minute
const historicalClosingCheck = time.Hour

type ClosingPriceSource interface {
	ClosingPrices(context.Context, priceobservations.Request) ([]priceobservations.Observation, error)
}

// A shared quote satisfies both coverage requirements. An OKX fallback
// satisfies only holdings from OKX, even when the instrument is the same.
type closingPriceGap struct {
	request priceobservations.Request
	shared  bool
	okx     bool
}

func (gap closingPriceGap) count() int {
	if gap.shared && gap.okx {
		return 2
	}
	return 1
}

type closingBackfill struct {
	source ClosingPriceSource
	run    sync.Mutex
	cursor time.Time

	mu     sync.Mutex
	status BackfillStatus
}

// BackfillStatus describes the last or running scan. Pending counts discovered
// requests that still need an eligible price, including deferred requests.
type BackfillStatus struct {
	State               string                  `json:"state"`
	StartedAt           *time.Time              `json:"startedAt"`
	FinishedAt          *time.Time              `json:"finishedAt"`
	NextRetryAt         *time.Time              `json:"nextRetryAt"`
	LastSuccessAt       *time.Time              `json:"lastSuccessAt"`
	TargetAt            *time.Time              `json:"targetAt"`
	RetryCount          int                     `json:"retryCount"`
	ConsecutiveFailures int                     `json:"consecutiveFailures"`
	Pending             int                     `json:"pending"`
	Filled              int                     `json:"filled"`
	Reason              string                  `json:"reason"`
	Progress            holdingrequest.Progress `json:"request"`
}

func (b *closingBackfill) noteRetry(at time.Time) {
	b.update(func(status *BackfillStatus) {
		if status.NextRetryAt == nil || at.Before(*status.NextRetryAt) {
			status.NextRetryAt = &at
		}
	})
}

func (b *closingBackfill) update(change func(*BackfillStatus)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	change(&b.status)
}

// ClosingPriceBackfillStatus is the local read seam for collection diagnostics.
func (s *Service) ClosingPriceBackfillStatus() BackfillStatus {
	if s.backfill == nil {
		return BackfillStatus{State: "disabled"}
	}
	s.backfill.mu.Lock()
	defer s.backfill.mu.Unlock()
	return s.backfill.status
}

// EnableClosingPriceBackfill installs the historical adapter before starting the scheduler.
func (s *Service) EnableClosingPriceBackfill(source ClosingPriceSource) {
	if source != nil {
		s.backfill = &closingBackfill{source: source, status: BackfillStatus{State: "idle"}}
	}
}

// CheckClosingPrices checks the latest completed Beijing day, then older days
// when includeHistory is set. The scheduler calls it only while holding its lease.
func (s *Service) CheckClosingPrices(ctx context.Context, now time.Time, includeHistory bool) error {
	b := s.backfill
	if b == nil || !b.run.TryLock() {
		return nil
	}
	defer b.run.Unlock()
	started := time.Now().UTC()
	b.update(func(status *BackfillStatus) {
		*status = BackfillStatus{State: "running", StartedAt: &started, LastSuccessAt: status.LastSuccessAt, ConsecutiveFailures: status.ConsecutiveFailures}
	})
	round, cancel := context.WithTimeout(ctx, s.execution.Timeouts.Backfill)
	defer cancel()
	err := holdingrequest.Run(round, func(ctx context.Context) error {
		return s.scanClosingPrices(ctx, dayStart(now).AddDate(0, 0, -1), includeHistory)
	})
	finished := time.Now().UTC()
	b.update(func(status *BackfillStatus) {
		status.FinishedAt, status.State = &finished, "complete"
		switch {
		case ctx.Err() != nil:
			status.State, status.Reason = "interrupted", holdingrequest.Classified(ctx.Err()).Code
		case err != nil:
			status.State, status.Reason = "failed", holdingrequest.Classified(err).Code
		case status.Pending != 0:
			status.State, status.Reason = "pending", "closing_prices_unavailable"
		}
		if status.State == "complete" {
			status.ConsecutiveFailures = 0
			status.NextRetryAt = nil
		} else {
			status.ConsecutiveFailures++
		}
	})
	return err
}

func (s *Service) scanClosingPrices(ctx context.Context, latest time.Time, includeHistory bool) error {
	if err := s.backfillDay(ctx, latest, holdingrequest.Recent); err != nil || !includeHistory {
		return err
	}
	var first *time.Time
	err := s.execution.WithDatabase(ctx, holdingrequest.Historical, func(ctx context.Context) error {
		return s.pool.QueryRow(ctx, `SELECT min(greatest(target_at,observed_at))
			FROM bifrost.quantity_observations WHERE state='complete'`).Scan(&first)
	})
	if err != nil || first == nil {
		return err
	}
	oldest := dayStart(*first)
	b := s.backfill
	date := b.cursor
	if date.IsZero() || date.Before(oldest) || !date.Before(latest) {
		date = latest.AddDate(0, 0, -1)
	}
	for !date.Before(oldest) {
		b.cursor = date
		if err := s.backfillDay(ctx, date, holdingrequest.Historical); err != nil {
			return err
		}
		date = date.AddDate(0, 0, -1)
	}
	b.cursor = time.Time{}
	return nil
}

func closingTarget(date time.Time) time.Time {
	return date.Add(23*time.Hour + 45*time.Minute)
}

func (s *Service) backfillDay(ctx context.Context, date time.Time, priority holdingrequest.Priority) error {
	target := closingTarget(date)
	var candidates []closingPriceGap
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		var err error
		candidates, err = s.closingPriceGaps(ctx, date, target)
		return err
	})
	if err != nil {
		return fmt.Errorf("find closing price gaps: %w", err)
	}
	b := s.backfill
	b.update(func(status *BackfillStatus) {
		status.TargetAt = &target
		for _, gap := range candidates {
			status.Pending += gap.count()
		}
	})
	for _, candidate := range candidates {
		if err := s.backfillPrice(ctx, candidate, priority); err != nil {
			return err
		}
	}
	return nil
}

// Use the same quantity selection and account scope as date detail, including
// cross-wallet attribution and the priority of a reconciled manual estimate.
func (s *Service) closingPriceGaps(ctx context.Context, date, target time.Time) ([]closingPriceGap, error) {
	result, err := s.ValuationAt(ctx, valuation.Request{TargetAt: target, AsOf: target})
	if err != nil {
		return nil, err
	}
	manual, err := s.loadManualHistory(ctx, date, date, date.AddDate(0, 0, 1), nil)
	if err != nil {
		return nil, err
	}
	gaps := make(map[string]closingPriceGap)
	policy, ok := s.backfill.source.(interface{ ExtendedTradesAt(time.Time) bool })
	extendedEquity := ok && policy.ExtendedTradesAt(target)
	for _, account := range result.Accounts {
		if sample, ok := manual[date.Format(dateLayout)][account.AccountID]; ok &&
			sameAccountScopes(valuationAccountScope(account), sample.scope) {
			continue
		}
		for _, wallet := range account.Wallets {
			for _, holding := range wallet.Holdings {
				price := holding.PriceSource
				// A prior legacy close can remain available across activation, but it
				// cannot confirm the closing price under the new session policy.
				priorLegacyClose := extendedEquity && holding.Class == "us_equity" &&
					price.VerifiedClose && price.SourceSession == "" && price.TargetAt != nil && price.TargetAt.Before(target)
				if holding.Quantity == nil || holding.Quantity.IsZero() ||
					(price.State != valuation.Carried && price.State != valuation.Unknown && !priorLegacyClose) {
					continue
				}
				asset := holding.Asset
				if holding.Class == "us_equity" {
					asset = (holdings.Item{Asset: asset, Class: holding.Class, Symbol: holding.Symbol}).DisplaySymbol()
				}
				gap := gaps[holding.InstrumentKey]
				gap.shared = gap.shared || account.Provider != "okx" || holding.Class == "us_equity"
				gap.okx = gap.okx || account.Provider == "okx" && holding.Class != "us_equity"
				provider := account.Provider
				if gap.okx {
					provider = "okx"
				}
				gap.request = priceobservations.Request{Instrument: holding.InstrumentKey,
					Asset: asset, Class: holding.Class, Provider: provider, TargetAt: target}
				gaps[holding.InstrumentKey] = gap
			}
		}
	}
	keys := make([]string, 0, len(gaps))
	for key := range gaps {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]closingPriceGap, 0, len(keys))
	for _, key := range keys {
		out = append(out, gaps[key])
	}
	return out, nil
}

func (s *Service) backfillPrice(ctx context.Context, gap closingPriceGap, priority holdingrequest.Priority) error {
	request := gap.request
	var retryAt, fallbackRetryAt time.Time
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		store := priceobservations.NewStore(s.pool)
		key := priceobservations.Key{Instrument: request.Instrument, Scope: priceobservations.Shared}
		var err error
		retryAt, err = store.BackfillRetryAt(ctx, key, request.TargetAt)
		if err != nil || !gap.okx {
			return err
		}
		key.Scope = priceobservations.OKXFallback
		fallbackRetryAt, err = store.BackfillRetryAt(ctx, key, request.TargetAt)
		return err
	})
	if err != nil {
		return err
	}
	b := s.backfill
	now := time.Now()
	if fallbackRetryAt.After(now) {
		// An OKX holding can still be valued by a shared observation.
		request.Provider = "binance"
		b.noteRetry(fallbackRetryAt)
	}
	if retryAt.After(now) {
		b.noteRetry(retryAt)
		if request.Provider != "okx" || request.Asset == "USDT" {
			return nil
		}
		request.OKXFallbackOnly = true
	}
	priceCtx, cancel := context.WithTimeout(ctx, s.execution.Timeouts.Price)
	var results []priceobservations.Observation
	requestCtx, wallet := s.execution.Requests(priceCtx, priority, func(progress holdingrequest.Progress) {
		b.update(func(status *BackfillStatus) { status.Progress = progress })
	})
	callErr := holdingrequest.Run(requestCtx, func(ctx context.Context) (err error) {
		results, err = b.source.ClosingPrices(ctx, request)
		return err
	})
	priceErr := wallet.CollectionError(callErr)
	var scoped *priceobservations.ClosingErrors
	if errors.As(callErr, &scoped) {
		priceErr = scoped
	}
	if expired := priceCtx.Err(); expired != nil {
		if len(results) == 0 && priceErr == nil {
			priceErr = expired
		}
		for i := range results {
			if results[i].Quote != nil {
				results[i].Quote, results[i].Reason = nil, priceobservations.TimedOut
			}
		}
	}
	cancel()
	b.update(func(status *BackfillStatus) {
		status.Progress = wallet.Finish(priceErr)
		status.RetryCount += status.Progress.RetryCount
	})
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.saveClosingPrice(ctx, gap, request, priority, results, priceErr)
}

func (s *Service) saveClosingPrice(ctx context.Context, gap closingPriceGap, request priceobservations.Request,
	priority holdingrequest.Priority, results []priceobservations.Observation, priceErr error) error {
	now := time.Now().UTC()
	if len(results) == 0 {
		scope := priceobservations.Shared
		if request.OKXFallbackOnly {
			if priceErr == nil {
				return nil // No cached FX for this day. Keep the existing shared retry deadline.
			}
			scope = priceobservations.OKXFallback
		}
		results = []priceobservations.Observation{{Key: priceobservations.Key{Instrument: request.Instrument, Scope: scope},
			TargetAt: request.TargetAt, Origin: priceobservations.Backfill, Reason: priceobservations.MissingQuote}}
	}
	var scoped *priceobservations.ClosingErrors
	errors.As(priceErr, &scoped)
	var nextRetry time.Time
	var sharedFilled, okxFilled bool
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			store := priceobservations.NewStore(tx)
			for _, result := range results {
				allowedScope := (result.Scope == priceobservations.Shared && !request.OKXFallbackOnly) ||
					(result.Scope == priceobservations.OKXFallback && request.Provider == "okx")
				if result.Instrument != request.Instrument || !result.TargetAt.Equal(request.TargetAt) ||
					result.Origin != priceobservations.Backfill || !allowedScope {
					return errors.New("historical price result does not match request")
				}
				result.AttemptedAt = now
				if result.Quote != nil {
					if _, err := store.Write(ctx, result); err != nil {
						return err
					}
					sharedFilled = sharedFilled || result.Scope == priceobservations.Shared
					okxFilled = okxFilled || result.Scope == priceobservations.OKXFallback
				} else {
					scopeErr := priceErr
					if scoped != nil {
						scopeErr = scoped.Shared
						if result.Scope == priceobservations.OKXFallback {
							scopeErr = scoped.OKXFallback
						}
					}
					next := now.Add(recentClosingCheck)
					if scopeErr != nil {
						failure := holdingrequest.Classified(scopeErr)
						if failure.RetryAt.After(next) {
							next = failure.RetryAt
						}
						switch {
						case request.Class == "us_equity":
							result.Reason = priceobservations.EquityFailureReason(scopeErr)
						case failure.Code == holdingrequest.Timeout || failure.Code == holdingrequest.WindowExpired:
							result.Reason = priceobservations.TimedOut
						default:
							result.Reason = priceobservations.SourceFailed
						}
					}
					if err := store.DeferBackfill(ctx, result, next); err != nil {
						return err
					}
					if nextRetry.IsZero() || next.Before(nextRetry) {
						nextRetry = next
					}
				}
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	filled := 0
	if gap.shared && sharedFilled {
		filled++
	}
	if gap.okx && (sharedFilled || okxFilled) {
		filled++
	}
	if filled > 0 {
		s.backfill.update(func(status *BackfillStatus) {
			status.Filled += filled
			status.Pending -= filled
			status.LastSuccessAt = &now
		})
	}
	if filled < gap.count() && !nextRetry.IsZero() {
		s.backfill.noteRetry(nextRetry)
	}
	return nil
}
