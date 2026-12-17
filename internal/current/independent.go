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

	"github.com/jackc/pgx/v5"
)

type independentSnapshots struct {
	quantities *quantity.Store
	equity     priceobservations.EquitySource
	rounds     map[time.Time]*priceRound
}

// EnableIndependentSnapshots must be called before starting the scheduler or
// serving refresh requests. The legacy read model continues to be populated.
func (s *Service) EnableIndependentSnapshots(equity priceobservations.EquitySource) {
	s.independent = &independentSnapshots{quantity.NewStore(s.pool), equity, make(map[time.Time]*priceRound)}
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
		State: quantity.State(state), Reason: reason,
	}
	if !result.ObservedAt.IsZero() {
		attempt.ObservedAt = &result.ObservedAt
	}
	var items []quantity.Holding
	if usableQuantity(state, reason, result) {
		attempt.State, attempt.Reason = quantity.Complete, ""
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

type priceRound struct {
	target time.Time
	mu     sync.Mutex
	jobs   map[string]*priceJob
	book   func(holdingrequest.Priority) marketBook
}

type marketBook struct {
	book *collection.PriceBook
	at   time.Time
	err  error
}

type priceJob struct {
	done   chan struct{}
	quotes map[priceobservations.Scope]collection.Quote
}

func (s *Service) priceRound(target time.Time) *priceRound {
	for key := range s.independent.rounds {
		if key.Before(target.Add(-collectionInterval)) {
			delete(s.independent.rounds, key)
		}
	}
	if round := s.independent.rounds[target]; round != nil {
		return round
	}
	round := &priceRound{target: target, jobs: make(map[string]*priceJob)}
	var loadOnce sync.Once
	var market marketBook
	round.book = func(priority holdingrequest.Priority) marketBook {
		loadOnce.Do(func() {
			ctx, cancel := context.WithTimeout(context.WithValue(s.ctx, batchTimeKey{}, target), s.execution.Timeouts.Price)
			defer cancel()
			var book *collection.PriceBook
			err := s.runPriceRequest(ctx, priority, func(ctx context.Context) error {
				if s.LoadPrices == nil {
					return errors.New("price source unavailable")
				}
				// The same public book serves bindings that arrive later in this slot.
				book = s.LoadPrices(ctx, true)
				if book == nil {
					return errors.New("price source unavailable")
				}
				return nil
			})
			market = marketBook{book, time.Now().UTC(), err}
		})
		return market
	}

	s.independent.rounds[target] = round
	return round
}

func (s *Service) runPriceRequest(ctx context.Context, priority holdingrequest.Priority, work func(context.Context) error) error {
	if s.requestGate == nil {
		return s.execution.WithRequest(ctx, priority, work)
	}
	requestCtx, wallet := s.execution.Requests(ctx, priority, nil)
	return wallet.CollectionError(holdingrequest.Run(requestCtx, work))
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
		if err := holdingrequest.Run(s.ctx, func(context.Context) error {
			return s.runPrice(round, job, key, item, priority)
		}); err != nil && s.ctx.Err() == nil {
			round.mu.Lock()
			delete(round.jobs, key)
			round.mu.Unlock()
			slog.ErrorContext(s.ctx, "record independent price failed", "reason", applog.FailureReason(err))
		}
	}()
	return job
}

func (s *Service) runPrice(round *priceRound, job *priceJob, instrument string, item holdings.Item, priority holdingrequest.Priority) error {
	ctx, cancel := context.WithTimeout(s.ctx, s.execution.Timeouts.Round)
	defer cancel()
	var claimed bool
	err := s.execution.WithDatabase(ctx, priority, func(ctx context.Context) error {
		tag, err := s.pool.Exec(ctx, `INSERT INTO bifrost.collection_price_tasks(target_at,instrument,started_at,state)
			VALUES($1,$2,$3,'running')
			ON CONFLICT(target_at,instrument) DO UPDATE SET started_at=EXCLUDED.started_at,finished_at=NULL,state='running',
				reason=NULL,okx_fallback_state=NULL,okx_fallback_reason=NULL
			WHERE collection_price_tasks.state IN ('running','interrupted')`, round.target, instrument, time.Now().UTC())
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
	results := s.resolvePrice(ctx, round, item, instrument, priority)
	persist, stop := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
	defer stop()
	err = s.execution.WithDatabase(persist, priority, func(ctx context.Context) error {
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			state, reason := priceTaskResult(results[0])
			var fallbackState, fallbackReason string
			if len(results) == 2 {
				fallbackState, fallbackReason = priceTaskResult(results[1])
			}
			tag, err := tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks
				SET finished_at=$3,state=$4,reason=$5,okx_fallback_state=$6,okx_fallback_reason=$7
				WHERE target_at=$1 AND instrument=$2 AND state='running'`, round.target, instrument, time.Now().UTC(),
				state, optional(reason), optional(fallbackState), optional(fallbackReason))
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
	if err != nil {
		job.quotes = nil
		_, markErr := s.pool.Exec(persist, `UPDATE bifrost.collection_price_tasks SET state='failed',
			reason='price_write_failed',finished_at=clock_timestamp()
			WHERE target_at=$1 AND instrument=$2 AND state='running'`, round.target, instrument)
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

func (s *Service) resolvePrice(ctx context.Context, round *priceRound, item holdings.Item, instrument string, priority holdingrequest.Priority) []priceobservations.Observation {
	asset := item.Asset
	if item.Class == "us_equity" {
		asset = strings.TrimPrefix(asset, "EQ_")
		if item.Symbol != nil {
			asset = *item.Symbol
		}
	}
	asOf := time.Now().UTC()
	var book *collection.PriceBook
	var err error
	var result []priceobservations.Observation
	resolve := func(ctx context.Context) error {
		result, err = priceobservations.ResolveLive(ctx, book, s.independent.equity, priceobservations.Request{
			Instrument: instrument, Asset: asset, Class: item.Class, Provider: "okx", TargetAt: round.target, AsOf: asOf,
		})
		return err
	}
	switch {
	case item.Class == "us_equity" && s.independent.equity != nil:
		priceCtx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
		defer stop()
		err = s.runPriceRequest(priceCtx, priority, resolve)
	case item.Asset == "USD" && item.Class != "us_equity":
		err = resolve(ctx)
	default:
		market := round.book(priority)
		book, asOf, err = market.book, market.at, market.err
		if err == nil {
			err = resolve(ctx)
		}
	}
	if err == nil {
		return result
	}
	reason := priceobservations.SourceFailed
	if errors.Is(err, context.DeadlineExceeded) {
		reason = priceobservations.TimedOut
	}
	return []priceobservations.Observation{{
		Key:      priceobservations.Key{Instrument: instrument, Scope: priceobservations.Shared},
		TargetAt: round.target, AttemptedAt: time.Now().UTC(), Origin: priceobservations.Live, Reason: reason,
	}}
}

func (s *Service) seedPrices(round *priceRound, expected scopePlan) {
	ctx, cancel := context.WithTimeout(s.ctx, s.execution.Timeouts.Round)
	defer cancel()
	for account, metadata := range expected {
		for _, wallet := range metadata.Scopes {
			if err := s.execution.WithDatabase(ctx, holdingrequest.Normal, func(ctx context.Context) error {
				return s.seedWalletPrices(ctx, round, quantity.Scope{AccountID: account, Provider: metadata.Provider, Wallet: wallet})
			}); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "read holdings for independent prices failed", "reason", applog.FailureReason(err))
			}
		}
	}
}

func (s *Service) seedWalletPrices(ctx context.Context, round *priceRound, scope quantity.Scope) error {
	state, err := s.independent.quantities.At(ctx, scope, round.target)
	if err != nil {
		return err
	}
	if state.Confirmed != nil {
		for _, v := range state.Confirmed.Versions {
			if v.Present {
				s.enqueuePrice(round, scope.Provider, holdings.Item{
					Asset: v.Asset, Class: v.Class, Symbol: v.Symbol, AssetKind: v.Kind,
					InstrumentID: v.InstrumentID, Market: v.Market, Quantity: v.Quantity,
				}, holdingrequest.Normal)
			}
		}
		return nil
	}
	// Upgraded workspaces can supply the last complete wallet before historical import.
	var batch string
	err = s.pool.QueryRow(ctx, `SELECT r.batch_id::text FROM bifrost.current_runs r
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
		if !ok || quote.PricedAt.After(result.ObservedAt) || futureBasis {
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
