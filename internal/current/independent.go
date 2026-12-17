package current

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5"
)

type independentSnapshots struct {
	quantities *quantity.Store
	equity     priceobservations.EquitySource
	rounds     map[time.Time]*priceSlot
	claims     map[string]struct{} // protected by Service.mu
}

// EnableIndependentSnapshots must be called before starting the scheduler or
// serving refresh requests. The legacy read model continues to be populated.
func (s *Service) EnableIndependentSnapshots(equity priceobservations.EquitySource) {
	s.independent = &independentSnapshots{
		quantities: quantity.NewStore(s.pool), equity: equity,
		rounds: make(map[time.Time]*priceSlot), claims: make(map[string]struct{}),
	}
}

type quantityOnlyKey struct{}

// QuantityOnly tells a provider to collect wallet facts without fetching prices.
func QuantityOnly(ctx context.Context) bool {
	return ctx.Value(quantityOnlyKey{}) == true
}

func (s *Service) recordQuantity(ctx context.Context, t Task, started time.Time, state, reason string, result collection.Result) error {
	finished := time.Now().UTC()
	attempt := quantity.Attempt{
		ID: t.Batch, TargetAt: *t.TargetAt, StartedAt: &started, FinishedAt: &finished,
		State: quantity.State(state), Reason: reason, FailureCodes: result.QuantityFailureCodes,
	}
	if !result.ObservedAt.IsZero() {
		attempt.ObservedAt = &result.ObservedAt
	}
	var items []quantity.Holding
	if usableQuantity(state, reason, result) {
		attempt.State, attempt.Reason, attempt.FailureCodes = quantity.Complete, "", nil
		items = make([]quantity.Holding, 0, len(result.Items))
		for _, item := range result.Items {
			if item.Wallet != "" && item.Wallet != t.Wallet {
				return errors.New("holding wallet does not match the observed wallet")
			}
			items = append(items, quantity.Holding{
				Identity: quantity.Identity{Key: item.Key, Asset: item.Asset, Kind: item.AssetKind,
					InstrumentID: item.InstrumentID, Market: item.Market, Unit: item.QuantityUnit},
				Quantity: item.Quantity, Class: item.Class, Symbol: item.Symbol,
			})
		}
	} else if state == "succeeded" {
		attempt.State = quantity.Partial
	}
	observation := quantity.Observation{Attempt: attempt, Holdings: items, Facts: quantity.WalletFacts{
		Components: result.Components, Positions: result.Positions, PositionReason: result.PositionReason, Mode: result.Mode,
	}}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var runState string
		if err := tx.QueryRow(ctx, `SELECT state FROM bifrost.current_runs
			WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 FOR UPDATE`, t.Batch, t.Account, t.Wallet).Scan(&runState); err != nil {
			return err
		}
		if runState != "running" {
			return errors.New("wallet run is no longer active")
		}
		scope := quantity.Scope{AccountID: t.Account, Provider: t.provider, Wallet: t.Wallet}
		if err := s.independent.quantities.RecordTx(ctx, tx, scope, observation); err != nil {
			return err
		}
		if attempt.State == quantity.Complete {
			var enabled bool
			if err := tx.QueryRow(ctx, "SELECT disabled_at IS NULL AND enabled_from<=$2 FROM bifrost.accounts WHERE id=$1 FOR SHARE",
				t.Account, attempt.ObservedAt).Scan(&enabled); err != nil {
				return err
			}
			if !enabled {
				return errors.New("observed account disabled")
			}
		}
		return nil
	})
}

// 一个刻钟复用成功的行情及标的任务。该时段内后续手动刷新仍有自己的整轮截止时间。
type priceRound struct {
	*priceSlot
	deadline time.Time
}

type priceSlot struct {
	target      time.Time
	mu          sync.Mutex
	jobs        map[priceJobKey]*priceJob
	market      *marketLoad
	okxFallback *marketLoad
}

type marketLoad struct {
	done     chan struct{}
	result   marketBook
	mu       sync.Mutex
	progress *holdingrequest.Progress
}

type marketBook struct {
	book     *collection.PriceBook
	at       time.Time
	err      error
	progress *holdingrequest.Progress
}

type priceJobKey struct {
	instrument string
	scope      priceobservations.Scope
}

type priceJob struct {
	done  chan struct{}
	quote *collection.Quote
}

type priceJobs struct {
	shared, fallback *priceJob
}

func (s *Service) priceRound(target, deadline time.Time) *priceRound {
	for key := range s.independent.rounds {
		if key.Before(target.Add(-collectionInterval)) {
			delete(s.independent.rounds, key)
		}
	}
	slot := s.independent.rounds[target]
	if slot == nil {
		slot = &priceSlot{target: target, jobs: make(map[priceJobKey]*priceJob)}
		s.independent.rounds[target] = slot
	}
	return &priceRound{slot, deadline}
}

func (s *Service) loadMarket(ctx context.Context, round *priceRound, cache **marketLoad, priority holdingrequest.Priority,
	read func(context.Context) (*collection.PriceBook, error), observe func(*marketLoad)) marketBook {
	if err := ctx.Err(); err != nil {
		return marketBook{err: err}
	}
	round.mu.Lock()
	load := *cache
	if load != nil {
		round.mu.Unlock()
		observe(load)
		select {
		case <-load.done:
			if err := ctx.Err(); err != nil {
				return marketBook{err: err}
			}
			return load.result
		case <-ctx.Done():
			return marketBook{err: ctx.Err()}
		}
	}
	load = &marketLoad{done: make(chan struct{})}
	*cache = load
	round.mu.Unlock()
	defer close(load.done)
	observe(load)

	ctx = context.WithValue(ctx, batchTimeKey{}, round.target)
	var book *collection.PriceBook
	progress, err := s.runPriceRequest(ctx, priority, func(progress holdingrequest.Progress) {
		load.mu.Lock()
		load.progress = &progress
		load.mu.Unlock()
	}, func(ctx context.Context) (err error) {
		book, err = read(ctx)
		return err
	})
	load.mu.Lock()
	load.progress = progress
	load.mu.Unlock()
	if err != nil {
		slog.WarnContext(ctx, "load shared market data failed", "reason", holdingrequest.Classified(err).Code)
	}
	load.result = marketBook{book: book, at: time.Now().UTC(), err: err, progress: progress}
	return load.result
}

func (s *Service) runPriceRequest(ctx context.Context, priority holdingrequest.Priority, publish func(holdingrequest.Progress), work func(context.Context) error) (*holdingrequest.Progress, error) {
	if s.requestGate == nil {
		return nil, s.execution.WithRequest(ctx, priority, work)
	}
	requestCtx, wallet := s.execution.Requests(ctx, priority, publish)
	err := wallet.CollectionError(holdingrequest.Run(requestCtx, work))
	progress := wallet.Finish(err)
	return &progress, err
}

type priceProgressKey struct {
	claimID string
	scope   priceobservations.Scope
}

func priceRetries(progress *holdingrequest.Progress) (*int, *string) {
	if progress == nil {
		return nil, nil
	}
	return &progress.RetryCount, progress.RetryReason
}

func (s *Service) livePriceProgress(key priceProgressKey) (*holdingrequest.Progress, bool) {
	saved, ok := s.requestProgress.Load(key)
	if !ok {
		return nil, false
	}
	switch value := saved.(type) {
	case holdingrequest.Progress:
		return &value, true
	case *marketLoad:
		value.mu.Lock()
		defer value.mu.Unlock()
		return value.progress, true
	}
	return nil, false
}

func (s *Service) enqueuePrice(round *priceRound, provider string, item holdings.Item, priority holdingrequest.Priority) priceJobs {
	if item.Quantity.IsZero() || item.ValuationBlockedReason != "" {
		return priceJobs{}
	}
	instrument := item.InstrumentKey(provider)
	round.mu.Lock()
	defer round.mu.Unlock()
	shared := s.enqueuePriceScope(round, priceJobKey{instrument, priceobservations.Shared}, item, priority, nil)
	if provider != "okx" || item.Class == "us_equity" || item.Asset == "USD" {
		return priceJobs{shared: shared}
	}
	fallback := s.enqueuePriceScope(round, priceJobKey{instrument, priceobservations.OKXFallback}, item, priority, shared)
	return priceJobs{shared: shared, fallback: fallback}
}

// The caller holds the slot lock. An OKX holding discovered later can attach
// its fallback to an already completed shared job.
func (s *Service) enqueuePriceScope(round *priceRound, key priceJobKey, item holdings.Item, priority holdingrequest.Priority, shared *priceJob) *priceJob {
	if job := round.jobs[key]; job != nil {
		return job
	}
	job := &priceJob{done: make(chan struct{})}
	round.jobs[key] = job
	go func() {
		defer close(job.done)
		ctx, cancel := context.WithDeadline(s.ctx, round.deadline)
		defer cancel()
		if shared != nil {
			select {
			case <-shared.done:
				if shared.quote != nil {
					return
				}
			case <-ctx.Done():
				return
			}
		}
		if err := s.runPrice(ctx, round, job, key, item, priority); err != nil {
			round.mu.Lock()
			delete(round.jobs, key)
			round.mu.Unlock()
			slog.ErrorContext(ctx, "record independent price failed", "scope", key.scope, "target_at", round.target, "instrument", instrumentDiagnostic(key.instrument), "reason", applog.FailureReason(err))
		}
	}()
	return job
}

const claimSharedPrice = `INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state,claim_id)
	VALUES($1,$2,$3,'running',$4)
	ON CONFLICT(target_at,instrument) DO UPDATE SET started_at=EXCLUDED.started_at,finished_at=NULL,state='running',
		claim_id=EXCLUDED.claim_id,reason=NULL,diagnostic_retry_count=NULL,diagnostic_retry_reason=NULL
	WHERE collection_price_tasks.state='interrupted'`

const claimFallbackPrice = `UPDATE bifrost.collection_price_tasks
	SET okx_started_at=$3,okx_finished_at=NULL,okx_fallback_state='running',okx_claim_id=$4,
		okx_fallback_reason=NULL,okx_retry_count=NULL,okx_retry_reason=NULL
	WHERE target_at=$1 AND instrument=$2 AND state='failed'
		AND reason IN ('no_eligible_market_quote','no_eligible_usd_conversion')
		AND (okx_fallback_state IS NULL OR okx_fallback_state='interrupted')`

const finishSharedPrice = `UPDATE bifrost.collection_price_tasks
	SET finished_at=clock_timestamp(),state=$4,reason=$5,diagnostic_retry_count=$6,diagnostic_retry_reason=$7
	WHERE target_at=$1 AND instrument=$2 AND state='running' AND claim_id=$3`

const finishFallbackPrice = `UPDATE bifrost.collection_price_tasks
	SET okx_finished_at=clock_timestamp(),okx_fallback_state=$4,okx_fallback_reason=$5,okx_retry_count=$6,okx_retry_reason=$7
	WHERE target_at=$1 AND instrument=$2 AND okx_fallback_state='running' AND okx_claim_id=$3`

func (s *Service) runPrice(ctx context.Context, round *priceRound, job *priceJob, key priceJobKey, item holdings.Item, priority holdingrequest.Priority) error {
	claimSQL, finishSQL := claimSharedPrice, finishSharedPrice
	if key.scope == priceobservations.OKXFallback {
		claimSQL, finishSQL = claimFallbackPrice, finishFallbackPrice
	}
	claimID := uuid()
	// 先登记执行者，重连核对期间不能插入一个未登记的领取。
	s.mu.Lock()
	s.independent.claims[claimID] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.independent.claims, claimID)
		s.mu.Unlock()
	}()
	var claimed bool
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		tag, err := s.pool.Exec(ctx, claimSQL, round.target, key.instrument, time.Now().UTC(), claimID)
		claimed = tag.RowsAffected() != 0
		return err
	})
	if err != nil {
		return err
	}
	if !claimed {
		return s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
			obs, err := priceobservations.NewStore(s.pool).QuoteAtTarget(ctx,
				priceobservations.Key{Instrument: key.instrument, Scope: key.scope}, round.target)
			if err == nil && obs != nil && obs.Origin != priceobservations.Backfill {
				job.quote = obs.Quote
			}
			return err
		})
	}
	progressKey := priceProgressKey{claimID, key.scope}
	defer s.requestProgress.Delete(progressKey)
	var result priceobservations.Observation
	var progress *holdingrequest.Progress
	err = holdingrequest.Run(ctx, func(ctx context.Context) error {
		result, progress = s.resolvePrice(ctx, round, key, item, priority, progressKey)
		return nil
	})
	if err != nil {
		result = priceFailure(round, key.instrument, key.scope, err)
	}
	retryCount, retryReason := priceRetries(progress)
	save := func(saveCtx context.Context) error {
		var saved bool
		err := s.execution.WithDatabase(saveCtx, priority, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
				state, reason := "succeeded", ""
				if result.Quote == nil {
					state, reason = "failed", string(result.Reason)
				}
				tag, err := tx.Exec(ctx, finishSQL, round.target, key.instrument, claimID,
					state, optional(reason), retryCount, retryReason)
				if err != nil || tag.RowsAffected() == 0 {
					return err
				}
				_, err = priceobservations.NewStore(tx).Write(ctx, result)
				saved = err == nil
				return err
			})
		})
		if err == nil && saved {
			job.quote = result.Quote
		}
		return err
	}
	if ctx.Err() == nil {
		err = save(ctx)
	}
	// 允许补写截止诊断，但已到期的任务不得补写报价事实。
	if expired := ctx.Err(); expired != nil && (err != nil || job.quote == nil) {
		if result.Quote != nil {
			result = priceFailure(round, key.instrument, key.scope, expired)
		}
		persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		err = save(persist)
	}
	if err == nil {
		return nil
	}
	persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	markErr := s.execution.WithDatabase(persist, priority, func(ctx context.Context) error {
		_, err := s.pool.Exec(ctx, finishSQL, round.target, key.instrument, claimID,
			"failed", "price_write_failed", retryCount, retryReason)
		return err
	})
	if markErr != nil {
		slog.ErrorContext(ctx, "record independent price failure state failed", "scope", key.scope, "target_at", round.target, "instrument", instrumentDiagnostic(key.instrument), "reason", applog.FailureReason(markErr))
	}
	return err
}

func (s *Service) resolvePrice(ctx context.Context, round *priceRound, key priceJobKey, item holdings.Item,
	priority holdingrequest.Priority, progressKey priceProgressKey) (priceobservations.Observation, *holdingrequest.Progress) {
	asset := item.Asset
	if item.Class == "us_equity" {
		asset = item.DisplaySymbol()
	}
	request := priceobservations.Request{
		Instrument: key.instrument, Asset: asset, Class: item.Class, Provider: "binance",
		TargetAt: round.target, AsOf: time.Now().UTC(),
	}
	priceCtx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
	defer stop()
	var result []priceobservations.Observation
	var progress *holdingrequest.Progress
	var err error
	switch {
	case item.Class == "us_equity" && s.independent.equity != nil:
		progress, err = s.runPriceRequest(priceCtx, priority, func(progress holdingrequest.Progress) {
			s.requestProgress.Store(progressKey, progress)
		}, func(ctx context.Context) (err error) {
			result, err = priceobservations.ResolveLive(ctx, nil, s.independent.equity, request)
			return err
		})
	case item.Asset == "USD" && item.Class != "us_equity":
		result, err = priceobservations.ResolveLive(priceCtx, nil, nil, request)
	default:
		observe := func(load *marketLoad) { s.requestProgress.Store(progressKey, load) }
		market := s.sharedMarket(priceCtx, round, priority, func(load *marketLoad) {
			if key.scope == priceobservations.Shared {
				observe(load)
			}
		})
		if market.err == nil && key.scope == priceobservations.OKXFallback {
			request.Provider = "okx"
			if s.LoadOKXPrices != nil {
				market = s.okxFallbackMarket(priceCtx, round, priority, market.book, observe)
			}
		}
		progress, err = market.progress, market.err
		if err == nil {
			request.AsOf = market.at
			result, err = priceobservations.ResolveLive(priceCtx, market.book, nil, request)
		}
	}
	if err == nil {
		for _, obs := range result {
			if obs.Scope == key.scope {
				if obs.Quote == nil {
					obs.AttemptedAt = time.Now().UTC()
				}
				return obs, progress
			}
		}
		err = errors.New("price observation does not match the requested scope")
	}
	return priceFailure(round, key.instrument, key.scope, err), progress
}

func (s *Service) sharedMarket(ctx context.Context, round *priceRound, priority holdingrequest.Priority, observe func(*marketLoad)) marketBook {
	return s.loadMarket(ctx, round, &round.market, priority, func(ctx context.Context) (*collection.PriceBook, error) {
		if s.LoadPrices != nil {
			book, err := s.LoadPrices(ctx, s.LoadOKXPrices == nil)
			if err != nil || book != nil {
				return book, err
			}
		}
		return nil, errors.New("price source unavailable")
	}, observe)
}

func (s *Service) okxFallbackMarket(ctx context.Context, round *priceRound, priority holdingrequest.Priority,
	book *collection.PriceBook, observe func(*marketLoad)) marketBook {
	return s.loadMarket(ctx, round, &round.okxFallback, priority, func(ctx context.Context) (*collection.PriceBook, error) {
		quotes, err := s.LoadOKXPrices(ctx)
		if err != nil {
			return nil, err
		}
		return book.WithOKXUSDT(quotes), nil
	}, observe)
}

func (s *Service) loadLegacyMarketBeforeWallet(ctx context.Context, round *priceRound, t Task) {
	ctx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
	defer stop()
	untracked := func(*marketLoad) {}
	market := s.sharedMarket(ctx, round, holdingrequest.Normal, untracked)
	if market.err != nil || t.provider != "okx" || s.LoadOKXPrices == nil {
		return
	}
	scope := valuation.AccountScope{AccountID: t.Account, Provider: t.provider, Wallets: []string{t.Wallet}}
	var candidates map[string][]holdings.Item
	if err := s.execution.WithDatabase(ctx, holdingrequest.Normal, func(ctx context.Context) error {
		var err error
		candidates, err = valuation.NewStore(s.pool).PriceCandidates(ctx, scope, round.target, time.Now().UTC())
		return err
	}); err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "read holdings for legacy price prefetch failed", "reason", applog.FailureReason(err))
		}
		return
	}
	for _, item := range candidates[t.Wallet] {
		if item.Class == "us_equity" || item.Asset == "USD" {
			continue
		}
		if _, ok := market.book.Resolve(item.Asset, item.Class, market.at); !ok {
			s.okxFallbackMarket(ctx, round, holdingrequest.Normal, market.book, untracked)
			return
		}
	}
}

func priceFailure(round *priceRound, instrument string, scope priceobservations.Scope, err error) priceobservations.Observation {
	reason := priceobservations.SourceFailed
	if code := holdingrequest.Classified(err).Code; code == holdingrequest.Timeout || code == holdingrequest.WindowExpired {
		reason = priceobservations.TimedOut
	}
	return priceobservations.Observation{
		Key:      priceobservations.Key{Instrument: instrument, Scope: scope},
		TargetAt: round.target, AttemptedAt: time.Now().UTC(), Origin: priceobservations.Live, Reason: reason,
	}
}

func (s *Service) seedPrices(round *priceRound, expected scopePlan) {
	ctx, cancel := context.WithDeadline(s.ctx, round.deadline)
	defer cancel()
	for account, metadata := range expected {
		scope := valuation.AccountScope{AccountID: account, Provider: metadata.Provider, Wallets: metadata.Scopes}
		if err := s.execution.WithDatabase(ctx, holdingrequest.Normal, func(ctx context.Context) error {
			items, err := valuation.NewStore(s.pool).PriceCandidates(ctx, scope, round.target, time.Now().UTC())
			if err != nil {
				return err
			}
			for _, wallet := range scope.Wallets {
				holdings, confirmed := items[wallet]
				if !confirmed {
					if err := s.seedLegacyWalletPrices(ctx, round, quantity.Scope{
						AccountID: account, Provider: scope.Provider, Wallet: wallet,
					}); err != nil {
						return err
					}
				}
				for _, item := range holdings {
					s.enqueuePrice(round, scope.Provider, item, holdingrequest.Normal)
				}
			}
			return nil
		}); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "read holdings for independent prices failed", "reason", applog.FailureReason(err))
		}
	}
}

func (s *Service) seedLegacyWalletPrices(ctx context.Context, round *priceRound, scope quantity.Scope) error {
	// Upgraded workspaces can supply the last complete wallet before historical import.
	var batch string
	err := s.pool.QueryRow(ctx, `SELECT r.batch_id::text FROM bifrost.current_runs r
		JOIN bifrost.current_batches b ON b.id=r.batch_id
		WHERE r.account_id=$1 AND r.wallet=$2 AND r.quantity_complete AND r.observed_at<=$3
		AND COALESCE(b.expected_scopes->($1::uuid::text)->>'provider','binance')=$4
		ORDER BY r.observed_at DESC,r.batch_id DESC LIMIT 1`, scope.AccountID, scope.Wallet, round.target, scope.Provider).Scan(&batch)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("find previous legacy wallet: %w", err)
	}
	run := Run{Account: scope.AccountID, Wallet: scope.Wallet}
	if err := s.loadResult(ctx, batch, &run); err != nil {
		return err
	}
	for _, item := range run.Result.Items {
		s.enqueuePrice(round, scope.Provider, item, holdingrequest.Normal)
	}
	return nil
}

func (s *Service) priceLegacyResult(ctx context.Context, round *priceRound, provider string, result *collection.Result) {
	jobs := make([]priceJobs, len(result.Items))
	for i, item := range result.Items {
		if result.Components[item.Key]["valuationBlockedReason"] == "" {
			jobs[i] = s.enqueuePrice(round, provider, item, holdingrequest.Recent)
		}
	}
	for i, job := range jobs {
		if job.shared == nil {
			continue
		}
		item := &result.Items[i]
		quote, ok := awaitPrice(ctx, job.shared)
		if !ok && job.fallback != nil {
			quote, ok = awaitPrice(ctx, job.fallback)
		}
		if item.Asset == "USD" && item.Class != "us_equity" {
			quote, ok = (*collection.PriceBook)(nil).Resolve("USD", item.Class, result.ObservedAt)
		}
		if !ok || !priceAppliesToBalance(quote, item.Class, result.ObservedAt) {
			result.MissingPrice(item.Asset)
			continue
		}
		item.Price = &quote.Price
		if provider == "okx" {
			item.QuoteCurrency = "USD"
		}
		if result.Quotes == nil {
			result.Quotes = make(map[string]collection.Quote)
		}
		result.Quotes[item.Key] = quote
	}
	prepareValues(result)
}

// priceAppliesToBalance is shared by collection and recovery of strict batch amounts.
func priceAppliesToBalance(quote collection.Quote, class string, observedAt time.Time) bool {
	if !priceFitsBalanceObservation(quote, observedAt) {
		return false
	}
	if class != "us_equity" {
		return true
	}
	cutoff := observedAt
	if !quote.SelectedAt.IsZero() {
		cutoff = quote.SelectedAt
	}
	return quote.ApplicableEquityPrice(cutoff)
}

// priceFitsBalanceObservation checks both legs even when the USD quote's
// market time is the earlier of the two.
func priceFitsBalanceObservation(quote collection.Quote, observedAt time.Time) bool {
	basis := quote.Basis
	futureBasis := basis != nil && (basis.PricedAt.After(observedAt) ||
		(basis.FX != nil && basis.FX.PricedAt.After(observedAt)))
	unverifiedBasis := (strings.Contains(quote.Path, " × ") || strings.Contains(quote.Path, " ÷ ")) &&
		(basis == nil || basis.FX == nil || basis.FX.PricedAt.IsZero())
	return !observedAt.IsZero() && !quote.PricedAt.After(observedAt) && !futureBasis && !unverifiedBasis
}

func awaitPrice(ctx context.Context, job *priceJob) (collection.Quote, bool) {
	select {
	case <-ctx.Done():
	case <-job.done:
		if job.quote != nil {
			return *job.quote, true
		}
	}
	return collection.Quote{}, false
}

func (s *Service) scheduledWalletRecorded(ctx context.Context, target time.Time, task Task) (bool, error) {
	var recorded bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM bifrost.scheduled_wallet_attempts a
		JOIN bifrost.current_runs r ON r.batch_id=a.batch_id AND r.account_id=a.account_id AND r.wallet=a.wallet
		JOIN bifrost.current_batches b ON b.id=a.batch_id AND b.target_at=a.target_at
		LEFT JOIN bifrost.quantity_observations q ON q.account_id=a.account_id AND q.provider=a.provider
			AND q.wallet=a.wallet AND q.observation_id=a.batch_id
		WHERE a.target_at=$1 AND a.account_id=$2 AND a.provider=$3 AND a.wallet=$4
			AND (r.state<>'interrupted' OR q.state<>'interrupted')
	) OR EXISTS(
		SELECT 1 FROM bifrost.quantity_observations q
		WHERE q.target_at=$1 AND q.account_id=$2 AND q.provider=$3 AND q.wallet=$4 AND q.state='complete'
	) OR EXISTS(
		SELECT 1 FROM bifrost.current_runs r JOIN bifrost.current_batches b ON b.id=r.batch_id
		WHERE b.target_at IS NULL AND b.requested_at >= $1 AND b.requested_at < $1 + interval '15 minutes'
			AND r.account_id=$2 AND r.wallet=$4 AND r.quantity_complete
			AND COALESCE(b.expected_scopes->($2::uuid::text)->>'provider','binance')=$3
	)`, target, task.Account, task.provider, task.Wallet).Scan(&recorded)
	return recorded, err
}
