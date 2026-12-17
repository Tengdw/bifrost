package current

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errPersistRefresh = errors.New("persist refresh request failed")

var ErrRunning = errors.New("batch is still running")
var ErrInvalidSelection = errors.New("invalid account selection")
var ErrInvalidScope = errors.New("requested scopes are unavailable")

type CollectFunc func(context.Context, string, string, *collection.PriceBook) (collection.Result, error)
type Service struct {
	pool             *pgxpool.Pool
	collect          CollectFunc
	LoadPrices       func(ctx context.Context, includesOKX bool) (*collection.PriceBook, error)
	LoadOKXPrices    func(context.Context) (map[string]collection.Quote, error)
	ctx              context.Context
	mu               sync.Mutex
	running          map[string]string
	Validate         func(context.Context, string) error
	AllAccounts      func(context.Context) ([]string, error)
	LookupAccount    func(context.Context, string) (AccountMetadata, error)
	OnWalletRecorded func(accountID, wallet string)
	execution        *holdingrequest.Executor
	requestGate      *holdingrequest.Gate
	requestProgress  sync.Map
	valuationAnchors valuationAnchors
	independent      *independentSnapshots
	backfill         *closingBackfill
	now              func() time.Time

	// IndependentSnapshots selects the history read path for the workspace.
	IndependentSnapshots bool

	// PrefetchLegacyPrices loads public quotes before wallet reads for rollback mode.
	PrefetchLegacyPrices bool
}

// AccountMetadata describes the scopes expected from a bound account.
type AccountMetadata struct {
	Provider string   `json:"provider"`
	Scopes   []string `json:"scopes"`
	// nil 使用旧批次的兼容规则，空列表表示该账号没有仓位采集范围。
	PositionScopes []string `json:"positionScopes"`
}

type scopePlan map[string]AccountMetadata

var legacyAccountMetadata = AccountMetadata{Provider: "binance", Scopes: holdings.WalletNames}

func legacyScopePlan(accounts []string) scopePlan {
	plan := make(scopePlan, len(accounts))
	for _, id := range accounts {
		plan[id] = legacyAccountMetadata
	}
	return plan
}

type Task struct {
	Batch              string     `json:"batchId"`
	Account            string     `json:"accountId"`
	Wallet             string     `json:"wallet"`
	State              string     `json:"state"`
	Last               *time.Time `json:"lastSuccessAt"`
	Reason             *string    `json:"reason"`
	PositionReason     string     `json:"positionReason,omitempty"`
	TargetAt           *time.Time `json:"targetAt,omitempty"`
	provider           string
	executionStartedAt *time.Time
	holdingrequest.Progress
}

func NewService(ctx context.Context, pool *pgxpool.Pool, collect CollectFunc) *Service {
	svc := &Service{pool: pool, collect: collect, ctx: ctx, running: map[string]string{}, now: time.Now}
	svc.SetRequestGate(nil)
	return svc
}

// SetRequestGate installs the workspace gate before the scheduler starts.
func (s *Service) SetRequestGate(gate *holdingrequest.Gate) {
	s.requestGate = gate
	connections := 4
	if s.pool != nil {
		connections = int(s.pool.Config().MaxConns)
	}
	s.SetExecutor(holdingrequest.NewExecutor(holdingrequest.DefaultTimeouts(), gate, 4, connections))
}

// SetExecutor is called before accepting refresh or starting the scheduler.
func (s *Service) SetExecutor(execution *holdingrequest.Executor) {
	s.execution = execution
}
func uuid() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func (s *Service) Refresh(ctx context.Context, accounts, wallets []string) ([]Task, error) {
	return s.refresh(ctx, accounts, wallets, time.Time{}, manualRefresh)
}

const (
	observationWindow        = 2 * time.Minute
	outsideObservationWindow = "观察超出批次 2 分钟窗口"
	manualRefresh            = "manual"
	scheduledRefresh         = "scheduler"
	bindingRefresh           = "account_binding"
)

func (s *Service) refresh(ctx context.Context, accounts, wallets []string, boundary time.Time, source string) ([]Task, error) {
	if source != scheduledRefresh {
		for _, id := range accounts {
			if s.Validate == nil {
				return nil, fmt.Errorf("account validator required")
			}
			if err := s.Validate(ctx, id); err != nil {
				return nil, err
			}
		}
	}
	expected, err := s.accountScopes(ctx, accounts)
	if err != nil {
		return nil, err
	}
	return s.startRefresh(ctx, accounts, wallets, expected, boundary, source, time.Time{})
}

func (s *Service) accountScopes(ctx context.Context, accounts []string) (scopePlan, error) {
	expected := make(scopePlan, len(accounts))
	for _, id := range accounts {
		if _, exists := expected[id]; exists || !validID(id) {
			return nil, ErrInvalidSelection
		}
		metadata := legacyAccountMetadata
		if s.LookupAccount != nil {
			var err error
			metadata, err = s.LookupAccount(ctx, id)
			if err != nil {
				return nil, fmt.Errorf("look up collection scopes: %w", err)
			}
		}
		if !metadata.valid() {
			return nil, fmt.Errorf("invalid collection scope metadata for account %s", id)
		}
		expected[id] = metadata
	}
	return expected, nil
}

func (m AccountMetadata) valid() bool {
	if m.Provider == "" || len(m.Scopes) == 0 || !validScopes(m.Scopes) || !validScopes(m.PositionScopes) {
		return false
	}
	for _, scope := range m.PositionScopes {
		if !slices.Contains(m.Scopes, scope) {
			return false
		}
	}
	return true
}

func (m AccountMetadata) positionScopes() []string {
	if m.PositionScopes != nil {
		return m.PositionScopes
	}
	var scope string
	switch m.Provider {
	case "binance":
		scope = "usdm"
	case "okx":
		scope = "trading"
	default:
		return m.Scopes
	}
	if slices.Contains(m.Scopes, scope) {
		return []string{scope}
	}
	return nil
}

func validScopes(scopes []string) bool {
	seen := make(map[string]bool, len(scopes))
	for _, scope := range scopes {
		if scope == "" || strings.TrimSpace(scope) != scope || seen[scope] {
			return false
		}
		seen[scope] = true
	}
	return true
}

func (s *Service) startRefresh(ctx context.Context, accounts, scopes []string, expected scopePlan, boundary time.Time, source string, target time.Time) ([]Task, error) {
	if !validScopes(scopes) || (scopes != nil && len(scopes) == 0) {
		return nil, ErrInvalidScope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	started := time.Now().UTC()
	if !boundary.IsZero() && started.Sub(boundary) >= observationWindow {
		return nil, nil
	}
	id := uuid()
	var targetAt *time.Time
	if s.independent != nil {
		if target.IsZero() {
			target = s.now().Truncate(collectionInterval)
		}
		target = target.UTC()
		targetAt = &target
	}
	tasks := []Task{}
	fresh := []Task{}
	participants := []string{}
	batchScopes := make(scopePlan)
	for _, a := range accounts {
		metadata := expected[a]
		for _, w := range metadata.Scopes {
			if scopes != nil && !slices.Contains(scopes, w) {
				continue
			}
			if _, included := batchScopes[a]; !included {
				batchScopes[a] = metadata
				participants = append(participants, a)
			}
			t := Task{Batch: id, Account: a, Wallet: w, State: "started", TargetAt: targetAt, provider: metadata.Provider}
			if targetAt != nil && source == scheduledRefresh {
				recorded, err := s.scheduledWalletRecorded(ctx, target, t)
				if err != nil {
					return nil, err
				}
				if recorded {
					continue
				}
			}
			if old := s.running[a+"/"+w]; old != "" {
				t.Batch = old
				t.State = "already_running"
				if targetAt != nil {
					if err := s.pool.QueryRow(ctx, "SELECT target_at FROM bifrost.current_batches WHERE id=$1", old).Scan(&t.TargetAt); err != nil {
						return nil, err
					}
				}
				s.applyLiveProgress(&t)
			} else {
				t.Progress = queuedProgress()
				fresh = append(fresh, t)
			}
			tasks = append(tasks, t)
		}
	}
	if len(tasks) == 0 && len(accounts) > 0 && (targetAt == nil || source != scheduledRefresh) {
		return nil, ErrInvalidScope
	}
	var round *priceRound
	if targetAt != nil && len(expected) > 0 {
		round = s.priceRound(target, s.roundDeadline(started, boundary))
	}
	if len(fresh) == 0 && (round == nil || source != scheduledRefresh || len(tasks) == 0) {
		if round != nil && source == scheduledRefresh {
			go s.seedPrices(round, expected)
		}
		return tasks, nil
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if len(fresh) > 0 {
			var closeAt *time.Time
			if !boundary.IsZero() {
				closeAt = &boundary
			}
			if _, err := tx.Exec(ctx, `INSERT INTO bifrost.current_batches(id,requested_at,accounts,day_close_at,expected_scopes,target_at)
				VALUES($1,$2,$3,$4,$5,$6)`, id, started, jsonList(participants), closeAt, batchScopes, targetAt); err != nil {
				return err
			}
			for _, t := range fresh {
				if _, err := tx.Exec(ctx, "INSERT INTO bifrost.current_runs(batch_id,account_id,wallet,state) VALUES($1,$2,$3,'running')", id, t.Account, t.Wallet); err != nil {
					return err
				}
			}
		}
		if round != nil && source == scheduledRefresh {
			for _, t := range tasks {
				if t.TargetAt == nil || !t.TargetAt.Equal(target) {
					continue
				}
				if _, err := tx.Exec(ctx, `INSERT INTO bifrost.scheduled_wallet_attempts(target_at,account_id,provider,wallet,batch_id)
					VALUES($1,$2,$3,$4,$5) ON CONFLICT(target_at,account_id,provider,wallet) DO UPDATE SET batch_id=EXCLUDED.batch_id`,
					target, t.Account, t.provider, t.Wallet, t.Batch); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "create collection batch failed", "batch_id", id, "source", source, "reason", applog.FailureReason(err))
		return nil, errPersistRefresh
	}
	for _, t := range fresh {
		s.running[t.Account+"/"+t.Wallet] = id
	}
	includesOKX := slices.ContainsFunc(fresh, func(t Task) bool { return batchScopes[t.Account].Provider == "okx" })
	if round != nil {
		go s.seedPrices(round, batchScopes)
	}
	if len(fresh) > 0 {
		go s.runBatch(fresh, started, boundary, source, includesOKX, round)
	}
	return tasks, nil
}
func (s *Service) roundDeadline(started, boundary time.Time) time.Time {
	if !boundary.IsZero() {
		return boundary.Add(s.execution.Timeouts.Round)
	}
	return started.Add(s.execution.Timeouts.Round)
}

func (s *Service) runBatch(tasks []Task, started, boundary time.Time, source string, includesOKX bool, round *priceRound) {
	deadline := started.Add(observationWindow)
	if !boundary.IsZero() {
		deadline = boundary.Add(observationWindow)
	}
	batchCtx := holdingrequest.WithBatch(context.WithValue(s.ctx, batchTimeKey{}, started), started)
	ctx, cancel := context.WithDeadline(batchCtx, s.roundDeadline(started, boundary))
	defer cancel()
	var prices *collection.PriceBook
	if round == nil && s.LoadPrices != nil {
		priceCtx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Price)
		defer stop()
		if s.requestGate != nil {
			priceCtx, _ = s.execution.Requests(priceCtx, holdingrequest.Normal, nil)
		}
		if err := holdingrequest.Run(priceCtx, func(ctx context.Context) error {
			var err error
			prices, err = s.LoadPrices(ctx, includesOKX)
			return err
		}); err != nil {
			prices = nil
			slog.WarnContext(ctx, "load batch quotes failed", "batch_id", tasks[0].Batch, "reason", holdingrequest.Classified(err).Code)
		}
	}
	var workers sync.WaitGroup
	states := make([]string, len(tasks))
	for i, t := range tasks {
		workers.Go(func() {
			if round != nil && s.PrefetchLegacyPrices && s.LoadPrices != nil {
				s.loadLegacyMarketBeforeWallet(ctx, round, t)
			}
			states[i] = s.run(ctx, t, started, deadline, prices, round)
		})
	}
	workers.Wait()
	counts := make(map[string]int)
	for _, state := range states {
		counts[state]++
	}
	slog.InfoContext(ctx, "collection batch finished", "batch_id", tasks[0].Batch,
		"source", source, "day_close", !boundary.IsZero(), "duration_ms", time.Since(started).Milliseconds(),
		"succeeded", counts["succeeded"], "partial", counts["partial"], "failed", counts["failed"])
}

func (s *Service) run(ctx context.Context, t Task, started, deadline time.Time, prices *collection.PriceBook, round *priceRound) string {
	defer func() {
		s.mu.Lock()
		if key := t.Account + "/" + t.Wallet; s.running[key] == t.Batch {
			delete(s.running, key)
		}
		s.mu.Unlock()
	}()
	key := t.progressKey()
	defer s.requestProgress.Delete(key)
	var r collection.Result
	walletStarted := time.Now().UTC()
	t.executionStartedAt = &walletStarted
	startKey := walletStartedKey{key}
	s.requestProgress.Store(startKey, walletStarted)
	defer s.requestProgress.Delete(startKey)
	walletCtx, stop := context.WithTimeout(ctx, s.execution.Timeouts.Wallet)
	defer stop()
	if round != nil {
		if _, err := s.pool.Exec(walletCtx, `UPDATE bifrost.current_runs SET quantity_started_at=$4
			WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 AND state='running'`, t.Batch, t.Account, t.Wallet, walletStarted); err != nil {
			slog.WarnContext(walletCtx, "record quantity start failed", "batch_id", t.Batch, "reason", applog.FailureReason(err))
		}
	}
	collect := func(ctx context.Context) (err error) {
		if round != nil {
			ctx = context.WithValue(ctx, quantityOnlyKey{}, true)
		}
		r, err = s.collect(holdingrequest.WithAccount(ctx, t.Account), t.Account, t.Wallet, prices)
		if err == nil && round == nil {
			prepareValues(&r)
		}
		return err
	}
	var err error
	if s.requestGate != nil {
		recordedRetries := 0
		walletCtx, wallet := s.execution.Requests(walletCtx, holdingrequest.Normal, func(progress holdingrequest.Progress) {
			s.requestProgress.Store(key, progress)
			if progress.RetryCount <= recordedRetries {
				return
			}
			// 只在开始额外请求时记录，重启后仍能说明中断前已尝试多少次。
			recordedRetries = progress.RetryCount
			recordCtx, cancel := context.WithTimeout(walletCtx, 500*time.Millisecond)
			defer cancel()
			_, err := s.pool.Exec(recordCtx, `UPDATE bifrost.current_runs SET retry_count=$4, retry_reason=$5, retry_stage=$6, retry_page=$7
				WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 AND state='running'`,
				t.Batch, t.Account, t.Wallet, progress.RetryCount, progress.RetryReason, progress.RetryStage, progress.RetryPage)
			if err != nil {
				slog.WarnContext(ctx, "record wallet retry failed", "batch_id", t.Batch, "wallet", t.Wallet, "reason", applog.FailureReason(err))
			}
		})
		err = holdingrequest.Run(walletCtx, collect)
		err = wallet.CollectionError(err)
		t.Progress = wallet.Finish(err)
	} else {
		t.Progress = holdingrequest.Progress{}
		phase := holdingrequest.Requesting
		s.requestProgress.Store(key, holdingrequest.Progress{RequestPhase: &phase})
		err = s.execution.WithRequest(walletCtx, holdingrequest.Normal, collect)
	}
	state := "succeeded"
	reason := ""

	if err != nil {
		state = "failed"
		reason = "采集失败，请检查只读权限和网络"
		var requestFailure *holdingrequest.Failure
		if errors.As(err, &requestFailure) || (errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) {
			failure := holdingrequest.Classified(err)
			reason = failure.Error()
			r = collection.Result{QuantityFailureCodes: []string{failure.Code}}
		} else {
			r = collection.Result{}
		}
	} else {
		if !r.Complete {
			state = "partial"
			reason = joinReasons(r.Reasons)
		}
		if ctx.Err() != nil || r.ObservedAt.Before(started) || !r.ObservedAt.Before(deadline) {
			state = "partial"
			reason = outsideObservationWindow
			r.AddQuantityFailureCode(holdingrequest.WindowExpired)
			r.Complete = false
		}

	}
	// 已采集数据的排队与写入也受钱包和整轮截止时间约束。
	// 服务取消后仅给失败状态记录短暂的独立时间。
	persist, cancelPersist := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
	defer cancelPersist()
	saveCtx := persist
	if state != "failed" {
		var cancelSave context.CancelFunc
		saveCtx, cancelSave = context.WithTimeout(walletCtx, 5*time.Second)
		defer cancelSave()
	}
	if round != nil {
		if err := s.execution.WithDatabase(saveCtx, holdingrequest.Normal, func(ctx context.Context) error {
			return s.recordQuantity(ctx, t, walletStarted, state, reason, r)
		}); err != nil {
			slog.ErrorContext(persist, "persist independent wallet quantity failed", "batch_id", t.Batch, "wallet", t.Wallet, "reason", applog.FailureReason(err))
			state, reason, r = "failed", "结果保存失败", collection.Result{}
			saveCtx = persist
			if markErr := s.execution.WithDatabase(persist, holdingrequest.Normal, func(ctx context.Context) error {
				return s.recordQuantity(ctx, t, walletStarted, state, reason, r)
			}); markErr != nil {
				slog.ErrorContext(persist, "record independent quantity failure failed", "batch_id", t.Batch, "wallet", t.Wallet, "reason", applog.FailureReason(markErr))
			}
		} else if state != "failed" && reason != outsideObservationWindow {
			s.priceLegacyResult(ctx, round, t.provider, &r)
			if state == "succeeded" && !r.Complete {
				state, reason = "partial", joinReasons(r.Reasons)
			}
			var cancelLegacy context.CancelFunc
			saveCtx, cancelLegacy = context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
			defer cancelLegacy()
		}
	}
	if err := s.execution.WithDatabase(saveCtx, holdingrequest.Normal, func(ctx context.Context) error {
		return s.saveResult(ctx, t, state, reason, r)
	}); err != nil {
		slog.ErrorContext(persist, "persist current wallet result failed", "batch_id", t.Batch, "account_id", t.Account, "wallet", t.Wallet, "reason", applog.FailureReason(err))
		_, markErr := s.pool.Exec(persist, `UPDATE bifrost.current_runs SET state='failed',reason='结果保存失败',execution_finished_at=clock_timestamp(),
			retry_count=$4,retry_reason=$5,retry_stage=$6,retry_page=$7,quantity_started_at=COALESCE(quantity_started_at,$8)
			WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 AND state='running'`,
			t.Batch, t.Account, t.Wallet, t.RetryCount, t.RetryReason, t.RetryStage, t.RetryPage, t.executionStartedAt)
		if markErr != nil {
			slog.ErrorContext(persist, "record wallet failure state failed", "batch_id", t.Batch, "account_id", t.Account, "wallet", t.Wallet, "reason", applog.FailureReason(markErr))
		}
		return "failed"
	}
	if s.OnWalletRecorded != nil {
		if err := holdingrequest.Run(persist, func(context.Context) error {
			s.OnWalletRecorded(t.Account, t.Wallet)
			return nil
		}); holdingrequest.Classified(err).Code == holdingrequest.Panicked {
			slog.WarnContext(persist, "wallet completion callback failed", "batch_id", t.Batch, "wallet", t.Wallet, "reason", holdingrequest.Panicked)
		}
	}
	return state
}

func prepareValues(r *collection.Result) {
	complete := r.Complete
	for i := range r.Items {
		item := &r.Items[i]
		item.Price = item.USDPrice()
		if quote, ok := r.Quotes[item.Key]; ok && item.Price != nil {
			quote.Price = *item.Price
			r.Quotes[item.Key] = quote
		}
		if complete && item.Value() == nil {
			r.MissingPrice(item.Asset)
		}
	}
}

func usableQuantity(state, reason string, r collection.Result) bool {
	return (state == "succeeded" || state == "partial") &&
		reason != outsideObservationWindow && !r.ObservedAt.IsZero() && observed(r)
}
func joinReasons(reasons []string) string {
	out := ""
	for _, r := range reasons {
		if out != "" {
			out += "；"
		}
		out += r
	}
	return out
}
func (s *Service) Status(ctx context.Context, batch string) ([]Task, error) {
	return s.readSyncTasks(ctx, batch)
}

func (s *Service) ActiveStatus(ctx context.Context) ([]Task, error) {
	return s.readSyncTasks(ctx, "")
}

func (s *Service) readSyncTasks(ctx context.Context, batch string) ([]Task, error) {
	rows, err := s.pool.Query(ctx, `SELECT batch_id::text,account_id::text,wallet,state,
		(SELECT max(ok.observed_at) FROM bifrost.current_runs ok WHERE ok.account_id=current_runs.account_id AND ok.wallet=current_runs.wallet AND ok.state='succeeded'),
		reason,COALESCE(payload->>'positionReason',''),retry_count,retry_reason,retry_stage,retry_page,
		(SELECT target_at FROM bifrost.current_batches WHERE id=current_runs.batch_id)
		FROM bifrost.current_runs
		WHERE batch_id=$1::uuid OR ($1::uuid IS NULL AND state='running')
		ORDER BY batch_id,account_id,wallet`, optional(batch))
	if err != nil {
		return nil, fmt.Errorf("read sync status failed")
	}
	defer rows.Close()
	result := []Task{}
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.Batch, &t.Account, &t.Wallet, &t.State, &t.Last, &t.Reason, &t.PositionReason,
			&t.RetryCount, &t.RetryReason, &t.RetryStage, &t.RetryPage, &t.TargetAt); err != nil {
			return nil, err
		}
		if t.State == "running" {
			s.applyLiveProgress(&t)
		}
		result = append(result, t)
	}
	return result, rows.Err()
}

type taskProgressKey struct{ batch, account, wallet string }

func (t Task) progressKey() taskProgressKey {
	return taskProgressKey{t.Batch, t.Account, t.Wallet}
}

func queuedProgress() holdingrequest.Progress {
	phase := holdingrequest.Queued
	return holdingrequest.Progress{RequestPhase: &phase}
}

func (s *Service) applyLiveProgress(t *Task) {
	if progress, ok := s.requestProgress.Load(t.progressKey()); ok {
		t.Progress = progress.(holdingrequest.Progress)
		return
	}
	t.Progress = queuedProgress()
}

type Batch struct {
	TargetAt *time.Time
	ID       string
	At       time.Time
	Accounts []string
	Runs     []Run
	Expected scopePlan

	// 当前能力只用来展示未入批账号的缺口，批次的预期范围仍取自持久化记录。
	absentCapabilities scopePlan
}
type Run struct {
	Account, Wallet, State, Reason string
	Result                         collection.Result
	Stale                          *Run
	BatchID                        string
}

func (s *Service) Load(ctx context.Context, batch string, selected []string) (Batch, error) {
	b, err := s.loadBatch(ctx, batch, selected)
	if err != nil {
		return b, err
	}
	for i := range b.Runs {
		run := &b.Runs[i]
		if run.State == "failed" || run.State == "interrupted" {
			old, err := s.staleRun(ctx, b, *run)
			if err != nil {
				return b, err
			}
			run.Stale = old
		}
	}
	return b, nil
}

func (s *Service) loadBatch(ctx context.Context, batch string, selected []string) (Batch, error) {
	var b Batch
	seen := map[string]bool{}
	for _, id := range selected {
		if seen[id] || !validID(id) {
			return b, ErrInvalidSelection
		}
		seen[id] = true
	}
	if len(selected) == 0 && s.AllAccounts != nil {
		var err error
		selected, err = s.AllAccounts(ctx)
		if err != nil {
			return b, err
		}
		if len(selected) == 0 {
			return b, pgx.ErrNoRows
		}
	}
	var raw, expected []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text,requested_at,accounts,expected_scopes,target_at FROM bifrost.current_batches
		WHERE ($1::uuid IS NULL OR id=$1)
		  AND ($2::jsonb='[]'::jsonb OR accounts ?| ARRAY(SELECT jsonb_array_elements_text($2::jsonb)))
		ORDER BY requested_at DESC, id DESC LIMIT 1`, optional(batch), jsonList(selected)).Scan(&b.ID, &b.At, &raw, &expected, &b.TargetAt)
	if err != nil {
		return b, err
	}
	if err = json.Unmarshal(raw, &b.Accounts); err != nil {
		return b, err
	}
	if len(expected) > 0 {
		if err = json.Unmarshal(expected, &b.Expected); err != nil {
			return b, err
		}
	} else {
		b.Expected = legacyScopePlan(b.Accounts)
	}
	var running bool
	if err = s.pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM bifrost.current_runs WHERE batch_id=$1 AND state='running')", b.ID).Scan(&running); err != nil {
		return b, err
	}
	if running {
		return b, ErrRunning
	}
	if len(selected) > 0 {
		b.Accounts = selected
	}
	rows, err := s.pool.Query(ctx, "SELECT account_id::text,wallet,state,COALESCE(reason,''),payload FROM bifrost.current_runs WHERE batch_id=$1 ORDER BY account_id,wallet", b.ID)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Run
		var p []byte
		if err = rows.Scan(&r.Account, &r.Wallet, &r.State, &r.Reason, &p); err != nil {
			return b, err
		}
		if !slices.Contains(b.Accounts, r.Account) {
			continue
		}
		if len(p) > 0 {
			if err = json.Unmarshal(p, &r.Result); err != nil {
				return b, err
			}
		}
		b.Runs = append(b.Runs, r)
	}
	if err := rows.Err(); err != nil {
		return b, err
	}
	rows.Close()
	for i := range b.Runs {
		b.Runs[i].BatchID = b.ID
		if err := s.loadResult(ctx, b.ID, &b.Runs[i]); err != nil {
			return b, err
		}
	}
	if s.LookupAccount != nil {
		b.absentCapabilities = make(scopePlan)
		for _, account := range b.Accounts {
			if _, included := b.Expected[account]; included {
				continue
			}
			metadata, err := s.LookupAccount(ctx, account)
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return b, fmt.Errorf("look up collection scopes for absent account: %w", err)
			}
			if metadata.valid() {
				b.absentCapabilities[account] = metadata
			}
		}
	}
	return b, nil
}
func optional(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func jsonList(v []string) []byte {
	if v == nil {
		return []byte("[]")
	}
	b, _ := json.Marshal(v)
	return b
}
func (b Batch) Overview() holdings.LatestOverview {
	snapshots := []holdings.Snapshot{}
	var earliest, latest, latestUsable time.Time
	for _, r := range b.Runs {
		if !slices.Contains(b.Accounts, r.Account) || r.Result.ObservedAt.IsZero() {
			continue
		}
		if earliest.IsZero() || r.Result.ObservedAt.Before(earliest) {
			earliest = r.Result.ObservedAt
		}
		if r.Result.ObservedAt.After(latest) {
			latest = r.Result.ObservedAt
		}
		if usableQuantity(r.State, r.Reason, r.Result) && r.Result.ObservedAt.After(latestUsable) {
			latestUsable = r.Result.ObservedAt
		}
	}
	withinWindow := latest.Sub(earliest) <= observationWindow
	for _, a := range b.Accounts {
		snapshots = append(snapshots, b.overviewSnapshot(a, withinWindow))
	}
	o := combine(snapshots)
	if len(snapshots) == 0 {
		o.Batch, o.At = b.ID, b.At
		o.TotalUSD = nil
		o.Coverage.AsOf = b.At
		o.Coverage.Quality = "unavailable"
	}
	for _, r := range b.Runs {
		if r.Reason != "" && slices.Contains(b.Accounts, r.Account) {
			o.Coverage.Reasons = append(o.Coverage.Reasons, r.Account+" "+r.Wallet+" "+r.Reason)
		}
	}
	result := holdings.LatestOverview{Overview: o, Symbols: holdings.Symbols(snapshots, o.TotalUSD, o.Subtotal, b.At)}
	if !latestUsable.IsZero() {
		result.ObservedAt = &latestUsable
	}
	return result
}

func (b Batch) overviewSnapshot(account string, withinWindow bool) holdings.Snapshot {
	snap := b.accountMetadata(account).snapshot(account, b.ID, b.At)
	_, participating := b.Expected[account]
	snap.OutsideBatch = b.Expected != nil && !participating
	for _, r := range b.Runs {
		if r.Account != account {
			continue
		}
		if r.State != "failed" && r.State != "interrupted" {
			snap.Items = append(snap.Items, r.Result.Items...)
		}
		if withinWindow && usableQuantity(r.State, r.Reason, r.Result) {
			snap.Wallets = append(snap.Wallets, r.Wallet)
		} else if withinWindow && snap.Provider == "okx" && r.Wallet == "earn" && r.State == "partial" &&
			r.Reason != outsideObservationWindow && !r.Result.ObservedAt.IsZero() {
			snap.PartialScopeReasons = map[string]string{"earn": account + " earn 已采集，部分资产待核对"}
		}
	}
	return snap
}

func (b Batch) accountMetadata(account string) AccountMetadata {
	if metadata, ok := b.absentCapabilities[account]; ok {
		return metadata
	}
	return b.Expected.accountMetadata(account)
}

func (expected scopePlan) accountMetadata(account string) AccountMetadata {
	if expected == nil {
		return legacyAccountMetadata
	}
	return expected[account]
}

func (expected scopePlan) snapshot(account, batch string, at time.Time) holdings.Snapshot {
	return expected.accountMetadata(account).snapshot(account, batch, at)
}

func (m AccountMetadata) snapshot(account, batch string, at time.Time) holdings.Snapshot {
	return holdings.Snapshot{
		ID: batch, Account: account, At: at, Provider: m.Provider,
		ExpectedScopes: append([]string{}, m.Scopes...),
	}
}

type batchTimeKey struct{}

func BatchTime(ctx context.Context) time.Time {
	if t, ok := ctx.Value(batchTimeKey{}).(time.Time); ok {
		return t
	}
	return time.Now().UTC()
}

func observed(r collection.Result) bool {
	if r.QuantityComplete != nil {
		return *r.QuantityComplete
	}
	// Legacy batches recorded price-only coverage as a reason string.
	if r.Complete {
		return true
	}
	if len(r.Reasons) == 0 {
		return false
	}
	for _, reason := range r.Reasons {
		if !strings.Contains(reason, "缺少合格 USD 报价") {
			return false
		}
	}
	return true
}

// Recover 将上个进程尚未完成的刷新标为中断；仅在单实例启动时调用。
func (s *Service) Recover(ctx context.Context) error {
	return s.recoverAttempts(ctx, []string{}, []string{}, true)
}

// After reconnect, manual and previously admitted work can still be executing.
func (s *Service) recoverOrphanedAttempts(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := make([]string, 0, len(s.running))
	for wallet, batch := range s.running {
		active = append(active, batch+":"+wallet)
	}
	claims := []string{}
	if s.independent != nil {
		for id := range s.independent.claims {
			claims = append(claims, id)
		}
	}
	return s.recoverAttempts(ctx, active, claims, false)
}

func (s *Service) recoverAttempts(ctx context.Context, active, claims []string, restart bool) error {
	reason := "调度连接恢复，原钱包任务未完成"
	priceReason := "scheduler_reconnected"
	if restart {
		reason = "服务重启，原批次未完成"
		priceReason = "service_restarted"
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `WITH interrupted AS (
			UPDATE bifrost.current_runs SET state='interrupted',reason=$2
			WHERE state='running' AND NOT ((batch_id::text || ':' || account_id::text || '/' || wallet)=ANY($1::text[]))
			RETURNING batch_id,account_id,wallet,quantity_started_at,reason
		)
		INSERT INTO bifrost.quantity_observations (observation_id,account_id,provider,wallet,target_at,started_at,finished_at,state,reason)
		SELECT r.batch_id,r.account_id,a.provider,r.wallet,b.target_at,r.quantity_started_at,clock_timestamp(),'interrupted',r.reason
		FROM interrupted r JOIN bifrost.current_batches b ON b.id=r.batch_id JOIN bifrost.accounts a ON a.id=r.account_id
		WHERE b.target_at IS NOT NULL AND a.provider=b.expected_scopes->(r.account_id::text)->>'provider'
		ON CONFLICT(account_id,provider,wallet,observation_id) DO NOTHING`, active, reason); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks SET state='interrupted',reason=$2,
			finished_at=clock_timestamp() WHERE state='running' AND COALESCE(claim_id::text,'') <> ALL($1::text[])`, claims, priceReason)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE bifrost.collection_price_tasks SET okx_fallback_state='interrupted',
			okx_fallback_reason=$2,okx_finished_at=clock_timestamp()
			WHERE okx_fallback_state='running' AND COALESCE(okx_claim_id::text,'') <> ALL($1::text[])`, claims, priceReason)
		return err
	})
	if err != nil {
		slog.ErrorContext(ctx, "recover interrupted sync failed", "reason", applog.FailureReason(err))
		return fmt.Errorf("recover interrupted sync failed")
	}
	return nil
}
