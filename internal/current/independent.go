package current

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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
}

// EnableIndependentSnapshots must be called before starting the scheduler or
// serving refresh requests. The legacy read model continues to be populated.
func (s *Service) EnableIndependentSnapshots(equity priceobservations.EquitySource) {
	s.independent = &independentSnapshots{quantity.NewStore(s.pool), equity, make(map[time.Time]*priceSlot)}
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
	jobs        map[string]*priceJob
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

type priceJob struct {
	done   chan struct{}
	quotes map[priceobservations.Scope]collection.Quote
}

func (s *Service) priceRound(target, deadline time.Time) *priceRound {
	for key := range s.independent.rounds {
		if key.Before(target.Add(-collectionInterval)) {
			delete(s.independent.rounds, key)
		}
	}
	slot := s.independent.rounds[target]
	if slot == nil {
		slot = &priceSlot{target: target, jobs: make(map[string]*priceJob)}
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

type priceProgress struct {
	shared, fallback *holdingrequest.Progress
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

func (s *Service) enqueuePrice(round *priceRound, provider string, item holdings.Item, priority holdingrequest.Priority) *priceJob {
	if item.Quantity.IsZero() || item.ValuationBlockedReason != "" {
		return nil
	}
	key := item.InstrumentKey(provider)
	round.mu.Lock()
	defer round.mu.Unlock()
	if job := round.jobs[key]; job != nil {
		return job
	}
	job := &priceJob{done: make(chan struct{})}
	round.jobs[key] = job
	go func() {
		defer close(job.done)
		ctx, cancel := context.WithDeadline(s.ctx, round.deadline)
		defer cancel()
		if err := s.runPrice(ctx, round, job, key, item, priority); err != nil {
			round.mu.Lock()
			delete(round.jobs, key)
			round.mu.Unlock()
			if ctx.Err() == nil {
				slog.ErrorContext(ctx, "record independent price failed", "reason", applog.FailureReason(err))
			}
		}
	}()
	return job
}

func (s *Service) runPrice(ctx context.Context, round *priceRound, job *priceJob, instrument string, item holdings.Item, priority holdingrequest.Priority) error {
	claimID := uuid()
	var claimed bool
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		tag, err := s.pool.Exec(ctx, `INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state,claim_id)
			VALUES($1,$2,$3,'running',$4)
			ON CONFLICT(target_at,instrument) DO UPDATE SET started_at=EXCLUDED.started_at,finished_at=NULL,state='running',
				claim_id=EXCLUDED.claim_id,reason=NULL,okx_fallback_state=NULL,okx_fallback_reason=NULL,
				diagnostic_retry_count=NULL,diagnostic_retry_reason=NULL,
 okx_retry_count=NULL,okx_retry_reason=NULL
			WHERE collection_price_tasks.state='interrupted'`, round.target, instrument, time.Now().UTC(), claimID)
		claimed = tag.RowsAffected() != 0
		return err
	})
	if err != nil {
		return err
	}
	if !claimed {
		job.quotes = make(map[priceobservations.Scope]collection.Quote)
		store := priceobservations.NewStore(s.pool)
		for _, scope := range []priceobservations.Scope{priceobservations.Shared, priceobservations.OKXFallback} {
			obs, err := store.QuoteAtTarget(ctx, priceobservations.Key{Instrument: instrument, Scope: scope}, round.target)
			if err != nil {
				return err
			}
			if obs != nil && obs.Origin != priceobservations.Backfill && obs.TargetAt.Equal(round.target) {
				job.quotes[scope] = *obs.Quote
			}
		}
		return nil
	}
	sharedKey := priceProgressKey{claimID, priceobservations.Shared}
	fallbackKey := priceProgressKey{claimID, priceobservations.OKXFallback}
	defer s.requestProgress.Delete(sharedKey)
	defer s.requestProgress.Delete(fallbackKey)
	var results []priceobservations.Observation
	var progress priceProgress
	err = holdingrequest.Run(ctx, func(ctx context.Context) error {
		results, progress = s.resolvePrice(ctx, round, item, instrument, priority, func(progress holdingrequest.Progress) {
			s.requestProgress.Store(sharedKey, progress)
		}, func(scope priceobservations.Scope, load *marketLoad) {
			s.requestProgress.Store(priceProgressKey{claimID, scope}, load)
		})
		return nil
	})
	if err != nil && len(results) == 0 {
		results = []priceobservations.Observation{priceFailure(round, instrument, priceobservations.Shared, err)}
	}
	retryCount, retryReason := priceRetries(progress.shared)
	fallbackCount, fallbackRetryReason := priceRetries(progress.fallback)
	save := func(saveCtx context.Context) error {
		return s.execution.WithDatabase(saveCtx, priority, func(ctx context.Context) error {
			return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
				state, reason := priceTaskResult(results[0])
				var fallbackState, fallbackReason string
				if len(results) == 2 {
					fallbackState, fallbackReason = priceTaskResult(results[1])
				}
				tag, err := tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks
				SET finished_at=$3,state=$4,reason=$5,okx_fallback_state=$6,okx_fallback_reason=$7,
					diagnostic_retry_count=$9,diagnostic_retry_reason=$10,okx_retry_count=$11,okx_retry_reason=$12
				WHERE target_at=$1 AND instrument=$2 AND state='running' AND claim_id=$8`, round.target, instrument, time.Now().UTC(),
					state, optional(reason), optional(fallbackState), optional(fallbackReason), claimID, retryCount, retryReason, fallbackCount, fallbackRetryReason)
				if err != nil || tag.RowsAffected() == 0 {
					return err
				}
				store := priceobservations.NewStore(tx)
				for _, result := range results {
					if _, err := store.Write(ctx, result); err != nil {
						return err
					}
				}
				job.quotes = make(map[priceobservations.Scope]collection.Quote, len(results))
				for _, result := range results {
					if result.Quote != nil {
						job.quotes[result.Scope] = *result.Quote
					}
				}
				return nil
			})
		})
	}
	if ctx.Err() == nil {
		err = save(ctx)
	}
	// 允许在截止后补写失败诊断，但未及时提交的行情事实仍受整轮截止限制。
	if expired := ctx.Err(); expired != nil && (err != nil || job.quotes == nil) {
		for i, result := range results {
			if result.Quote != nil {
				results[i] = priceFailure(round, instrument, result.Scope, expired)
			}
		}
		persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		err = save(persist)
	}
	if err != nil {
		job.quotes = nil
		reason := "price_write_failed"
		if ctx.Err() != nil {
			reason = string(priceFailure(round, instrument, priceobservations.Shared, ctx.Err()).Reason)
		}
		persist, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		_, markErr := s.pool.Exec(persist, `UPDATE bifrost.collection_price_tasks SET state='failed',
			reason=$4,finished_at=clock_timestamp(),diagnostic_retry_count=$5,diagnostic_retry_reason=$6
			WHERE target_at=$1 AND instrument=$2 AND state='running' AND claim_id=$3`, round.target, instrument, claimID, reason, retryCount, retryReason)
		return errors.Join(err, markErr)
	}
	return nil
}

func priceTaskResult(obs priceobservations.Observation) (string, string) {
	if obs.Quote == nil {
		return "failed", string(obs.Reason)
	}
	return "succeeded", ""
}

func (s *Service) resolvePrice(ctx context.Context, round *priceRound, item holdings.Item, instrument string, priority holdingrequest.Priority, publish func(holdingrequest.Progress), observe func(priceobservations.Scope, *marketLoad)) ([]priceobservations.Observation, priceProgress) {
	asset := item.Asset
	if item.Class == "us_equity" {
		asset = item.DisplaySymbol()
	}
	request := priceobservations.Request{
		Instrument: instrument, Asset: asset, Class: item.Class, Provider: "okx",
		TargetAt: round.target, AsOf: time.Now().UTC(),
	}
	priceCtx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
	defer stop()
	var result []priceobservations.Observation
	var progress priceProgress
	var err error
	switch {
	case item.Class == "us_equity" && s.independent.equity != nil:
		progress.shared, err = s.runPriceRequest(priceCtx, priority, publish, func(ctx context.Context) (err error) {
			result, err = priceobservations.ResolveLive(ctx, nil, s.independent.equity, request)
			return err
		})
	case item.Asset == "USD" && item.Class != "us_equity":
		result, err = priceobservations.ResolveLive(priceCtx, nil, nil, request)
	default:
		return s.resolvePublicPrice(priceCtx, round, request, priority, observe)
	}
	if err == nil {
		return result, progress
	}
	return []priceobservations.Observation{priceFailure(round, instrument, priceobservations.Shared, err)}, progress
}

func (s *Service) resolvePublicPrice(ctx context.Context, round *priceRound, request priceobservations.Request,
	priority holdingrequest.Priority, observe func(priceobservations.Scope, *marketLoad)) ([]priceobservations.Observation, priceProgress) {
	market := s.sharedMarket(ctx, round, priority, func(load *marketLoad) { observe(priceobservations.Shared, load) })
	progress := priceProgress{shared: market.progress}
	if market.err != nil {
		return []priceobservations.Observation{priceFailure(round, request.Instrument, priceobservations.Shared, market.err)}, progress
	}
	request.AsOf = market.at
	results, err := priceobservations.ResolveLive(ctx, market.book, nil, request)
	if err != nil {
		return []priceobservations.Observation{priceFailure(round, request.Instrument, priceobservations.Shared, err)}, progress
	}
	if len(results) != 2 || s.LoadOKXPrices == nil {
		return results, progress
	}
	// 仅共享路径缺价的标的等待 OKX。源超时只影响该回退口径。
	fallback := s.okxFallbackMarket(ctx, round, priority, market.book,
		func(load *marketLoad) { observe(priceobservations.OKXFallback, load) })
	progress.fallback = fallback.progress
	if fallback.err != nil {
		results[1] = priceFailure(round, request.Instrument, priceobservations.OKXFallback, fallback.err)
		return results, progress
	}
	request.AsOf = fallback.at
	if observations, err := priceobservations.ResolveLive(ctx, fallback.book, nil, request); err == nil {
		return observations, progress
	} else {
		results[1] = priceFailure(round, request.Instrument, priceobservations.OKXFallback, err)
	}
	return results, progress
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

func (s *Service) loadLegacyMarketBeforeWallet(ctx context.Context, round *priceRound, provider string) {
	ctx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
	defer stop()
	untracked := func(*marketLoad) {}
	market := s.sharedMarket(ctx, round, holdingrequest.Normal, untracked)
	if market.err == nil && provider == "okx" && s.LoadOKXPrices != nil {
		s.okxFallbackMarket(ctx, round, holdingrequest.Normal, market.book, untracked)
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
	jobs := make([]*priceJob, len(result.Items))
	for i, item := range result.Items {
		if result.Components[item.Key]["valuationBlockedReason"] == "" {
			jobs[i] = s.enqueuePrice(round, provider, item, holdingrequest.Recent)
		}
	}
	for i, job := range jobs {
		if job == nil {
			continue
		}
		select {
		case <-ctx.Done():
			result.MissingPrice(result.Items[i].Asset)
			continue
		case <-job.done:
		}
		item := &result.Items[i]
		quote, ok := job.quotes[priceobservations.Shared]
		if !ok && provider == "okx" {
			quote, ok = job.quotes[priceobservations.OKXFallback]
		}
		if item.Asset == "USD" && item.Class != "us_equity" {
			quote, ok = (*collection.PriceBook)(nil).Resolve("USD", item.Class, result.ObservedAt)
		}
		// 合成报价时点取两腿较早者，旧批次仍须分别核对盘口与汇率。
		basis := quote.Basis
		futureBasis := basis != nil && (basis.PricedAt.After(result.ObservedAt) ||
			(basis.FX != nil && basis.FX.PricedAt.After(result.ObservedAt)))
		expiredEquity := item.Class == "us_equity" && !quote.ApplicableEquityPrice(result.ObservedAt)
		if !ok || quote.PricedAt.After(result.ObservedAt) || futureBasis || expiredEquity {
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
