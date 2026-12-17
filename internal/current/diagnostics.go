package current

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/priceobservations"
)

type taskDiagnosis struct {
	State               string     `json:"state"`
	Reason              string     `json:"reason"`
	LastExecutedAt      *time.Time `json:"lastExecutedAt"`
	LastSuccessAt       *time.Time `json:"lastSuccessAt"`
	DurationMS          *int64     `json:"durationMs"`
	ConsecutiveFailures int        `json:"consecutiveFailures"`
	RetryCount          *int       `json:"retryCount"`
	NextRetryAt         *time.Time `json:"nextRetryAt"`
	RequestPhase        *string    `json:"requestPhase"`
}

func durationBetween(start, finish *time.Time) *int64 {
	if start == nil || finish == nil {
		return nil
	}
	ms := max(finish.Sub(*start).Milliseconds(), 0)
	return &ms
}

type walletDiagnosis struct {
	taskDiagnosis
	BatchID   string `json:"batchId"`
	AccountID string `json:"accountId"`
	Wallet    string `json:"wallet"`
}
type priceDiagnosis struct {
	taskDiagnosis
	Instrument string     `json:"instrument"`
	Scope      string     `json:"scope"`
	TargetAt   *time.Time `json:"targetAt"`
}

type backfillDiagnosis struct {
	BackfillStatus
	DurationMS *int64 `json:"durationMs"`
}

type closingFailure struct {
	Instrument string     `json:"instrument"`
	Scope      string     `json:"scope"`
	Origin     string     `json:"origin"`
	TargetAt   time.Time  `json:"targetAt"`
	AttemptAt  *time.Time `json:"attemptedAt"`
	Reason     string     `json:"reason"`
	Recovered  *time.Time `json:"recoveredAt"`
}

type collectionDiagnosis struct {
	Wallets         []walletDiagnosis              `json:"wallets"`
	Prices          []priceDiagnosis               `json:"prices"`
	Requests        []holdingrequest.RequestStatus `json:"requests"`
	ClosingBackfill backfillDiagnosis              `json:"closingBackfill"`
	ClosingFailures []closingFailure               `json:"closingFailures"`
}

var diagnosticRoute = regexp.MustCompile(`^/[A-Za-z0-9_/-]{1,120}$`)
var diagnosticWallet = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
var diagnosticInstrument = regexp.MustCompile(`^(instrument|asset|crypto|cash|legacy):[A-Za-z0-9_:*.+%/-]{1,150}$`)

func instrumentDiagnostic(key string) string {
	if diagnosticInstrument.MatchString(key) {
		return key
	}
	hash := sha256.Sum256([]byte(key))
	return fmt.Sprintf("unknown_instrument:%x", hash[:8])
}

func (s *Service) serveDiagnostics(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" {
		fail(w, http.StatusBadRequest, "invalid_query")
		return
	}
	ctx := r.Context()
	wallets, err := s.walletDiagnostics(ctx)
	if err != nil {
		diagnosticReadError(w, r, err)
		return
	}
	prices, err := s.priceDiagnostics(ctx)
	if err != nil {
		diagnosticReadError(w, r, err)
		return
	}
	failures, err := s.closingFailures(ctx)
	if err != nil {
		diagnosticReadError(w, r, err)
		return
	}
	requests := []holdingrequest.RequestStatus{}
	for _, row := range s.execution.RequestStatuses() {
		// Executor identities come from fixed adapter routes and workspace UUIDs.
		switch row.Exchange {
		case holdingrequest.BinanceScope, "longbridge",
			"okx:openapi.okx.com", "okx:www.okx.com", "okx:eea.okx.com", "okx:us.okx.com":
		default:
			continue
		}
		if diagnosticRoute.MatchString(row.Route) && (row.AccountID == "" || validID(row.AccountID)) {
			requests = append(requests, row)
		}
	}
	status := s.ClosingPriceBackfillStatus()
	if status.LastSuccessAt == nil && status.State != "disabled" {
		err := s.pool.QueryRow(ctx, `SELECT max(attempted_at) FROM bifrost.price_observations WHERE origin='backfill'`).
			Scan(&status.LastSuccessAt)
		if err != nil {
			diagnosticReadError(w, r, err)
			return
		}
	}
	if status.Reason != "closing_prices_unavailable" {
		status.Reason = holdingrequest.DiagnosticCode(status.Reason)
	}
	if status.Progress.RetryReason != nil {
		code := holdingrequest.DiagnosticCode(*status.Progress.RetryReason)
		status.Progress.RetryReason = &code
	}
	reply(w, http.StatusOK, collectionDiagnosis{
		Wallets: wallets, Prices: prices, Requests: requests, ClosingFailures: failures,
		ClosingBackfill: backfillDiagnosis{BackfillStatus: status, DurationMS: durationBetween(status.StartedAt, status.FinishedAt)},
	})
}

func diagnosticReadError(w http.ResponseWriter, r *http.Request, err error) {
	slog.WarnContext(r.Context(), "read collection diagnostics failed", "reason", applog.FailureReason(err))
	fail(w, http.StatusServiceUnavailable, "read_failed")
}

type walletStartedKey struct{ taskProgressKey }

func (s *Service) walletDiagnostics(ctx context.Context) ([]walletDiagnosis, error) {
	rows, err := s.pool.Query(ctx, `
		WITH attempts AS (
			SELECT r.batch_id,r.account_id,r.wallet,r.retry_count,r.retry_reason,b.requested_at,
				CASE q.state WHEN 'complete' THEN 'succeeded' ELSE COALESCE(q.state,r.state) END AS state,
				COALESCE(q.reason,r.reason) AS reason,
				COALESCE(q.started_at,r.quantity_started_at) AS started_at,
				COALESCE(q.finished_at,r.execution_finished_at) AS finished_at,
				COALESCE(q.observed_at,r.observed_at) AS observed_at
			FROM bifrost.current_runs r JOIN bifrost.current_batches b ON b.id=r.batch_id
			LEFT JOIN bifrost.quantity_observations q ON q.account_id=r.account_id AND q.wallet=r.wallet
				AND q.provider=b.expected_scopes->(r.account_id::text)->>'provider' AND q.observation_id=r.batch_id
		), observations AS (
			SELECT *, row_number() OVER by_wallet AS recency,
				count(*) FILTER (WHERE state='succeeded') OVER by_wallet AS newer_successes,
				max(COALESCE(finished_at,observed_at)) FILTER (WHERE state='succeeded')
					OVER (PARTITION BY account_id,wallet) AS last_success
			FROM attempts
			WINDOW by_wallet AS (PARTITION BY account_id,wallet ORDER BY requested_at DESC,batch_id DESC
				ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
		), counters AS (
			SELECT *, count(*) FILTER (WHERE newer_successes=0 AND state IN ('failed','partial','interrupted'))
				OVER (PARTITION BY account_id,wallet) AS failures
			FROM observations
		)
		SELECT batch_id::text,account_id::text,wallet,state,COALESCE(reason,''),retry_count,COALESCE(retry_reason,''),
			started_at,finished_at,last_success,failures
		FROM counters WHERE recency=1 ORDER BY account_id,wallet`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []walletDiagnosis{}
	for rows.Next() {
		var row walletDiagnosis
		var finished *time.Time
		var reason, requestReason string
		if err := rows.Scan(&row.BatchID, &row.AccountID, &row.Wallet, &row.State, &reason, &row.RetryCount, &requestReason,
			&row.LastExecutedAt, &finished, &row.LastSuccessAt, &row.ConsecutiveFailures); err != nil {
			return nil, err
		}
		if !diagnosticWallet.MatchString(row.Wallet) {
			continue
		}
		row.DurationMS = durationBetween(row.LastExecutedAt, finished)
		if row.State == "running" {
			task := Task{Batch: row.BatchID, Account: row.AccountID, Wallet: row.Wallet}
			s.applyLiveProgress(&task)
			if row.LastExecutedAt == nil {
				if saved, ok := s.requestProgress.Load(walletStartedKey{task.progressKey()}); ok {
					at := saved.(time.Time)
					row.LastExecutedAt = &at
				}
			}
			row.RequestPhase, row.NextRetryAt, row.RetryCount = task.RequestPhase, task.NextRetryAt, &task.RetryCount
			if task.RetryReason != nil {
				requestReason = *task.RetryReason
			}
		}
		row.Reason = walletDiagnosticReason(row.State, reason, requestReason)
		result = append(result, row)
	}
	return result, rows.Err()
}

func walletDiagnosticReason(state, reason, requestReason string) string {
	switch reason {
	case "结果保存失败":
		return "wallet_write_failed"
	case outsideObservationWindow:
		return holdingrequest.WindowExpired
	}
	if requestReason != "" {
		return holdingrequest.DiagnosticCode(requestReason)
	}
	switch state {
	case "partial":
		return "wallet_incomplete"
	case "interrupted":
		return "wallet_interrupted"
	case "failed":
		return "wallet_failed"
	default:
		return ""
	}
}

func (s *Service) priceDiagnostics(ctx context.Context) ([]priceDiagnosis, error) {
	rows, err := s.pool.Query(ctx, `
		WITH attempts AS (
			SELECT p.instrument,p.target_at,q.started_at,q.finished_at,q.scope,q.state,q.reason,
				q.retry_count,q.retry_reason,q.claim_id
			FROM bifrost.collection_price_tasks p
			CROSS JOIN LATERAL (VALUES
				('shared',p.state,p.reason,p.diagnostic_retry_count,p.diagnostic_retry_reason,p.started_at,p.finished_at,p.claim_id),
				('okx_usdt_fallback',p.okx_fallback_state,p.okx_fallback_reason,p.okx_retry_count,p.okx_retry_reason,
					COALESCE(p.okx_started_at,p.started_at),
					CASE WHEN p.okx_started_at IS NULL THEN p.finished_at ELSE p.okx_finished_at END,p.okx_claim_id)
			) q(scope,state,reason,retry_count,retry_reason,started_at,finished_at,claim_id)
			WHERE q.state IS NOT NULL
		), observations AS (
			SELECT *,
				row_number() OVER by_instrument AS recency,
				count(*) FILTER (WHERE state='succeeded') OVER by_instrument AS newer_successes,
				max(finished_at) FILTER (WHERE state='succeeded') OVER (PARTITION BY instrument,scope) AS last_success
			FROM attempts WINDOW by_instrument AS (PARTITION BY instrument,scope ORDER BY target_at DESC
				ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)
		), counters AS (
			SELECT *, count(*) FILTER (WHERE newer_successes=0 AND state IN ('failed','interrupted'))
				OVER (PARTITION BY instrument,scope) AS failures
			FROM observations
		)
		SELECT instrument,scope,target_at,state,COALESCE(reason,''),started_at,finished_at,last_success,failures,
			retry_count,COALESCE(retry_reason,''),COALESCE(claim_id::text,'')
		FROM counters WHERE recency=1 OR (recency=2 AND scope='okx_usdt_fallback') ORDER BY instrument,scope,recency`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []priceDiagnosis{}
	seen := make(map[[2]string]bool)
	for rows.Next() {
		var row priceDiagnosis
		var finished *time.Time
		var requestReason, claimID string
		if err := rows.Scan(&row.Instrument, &row.Scope, &row.TargetAt, &row.State, &row.Reason,
			&row.LastExecutedAt, &finished, &row.LastSuccessAt, &row.ConsecutiveFailures,
			&row.RetryCount, &requestReason, &claimID); err != nil {
			return nil, err
		}
		key := [2]string{row.Instrument, row.Scope}
		if seen[key] {
			continue
		}
		if row.State == "running" {
			progress, _ := s.livePriceProgress(priceProgressKey{claimID, priceobservations.Scope(row.Scope)})
			if progress != nil {
				row.RequestPhase, row.NextRetryAt, row.RetryCount = progress.RequestPhase, progress.NextRetryAt, &progress.RetryCount
				if progress.RetryReason != nil {
					requestReason = *progress.RetryReason
				}
			}
		}
		seen[key] = true
		row.Instrument = instrumentDiagnostic(row.Instrument)
		row.Reason = priceDiagnosticReason(row.Reason)
		if requestReason != "" && row.Reason == "" {
			row.Reason = holdingrequest.DiagnosticCode(requestReason)
		}
		row.DurationMS = durationBetween(row.LastExecutedAt, finished)
		result = append(result, row)
	}
	return result, rows.Err()
}

func priceDiagnosticReason(reason string) string {
	switch priceobservations.Reason(reason) {
	case "", priceobservations.LegacyMissingUSD, priceobservations.MissingQuote, priceobservations.MissingFX,
		priceobservations.MissingEquity, priceobservations.SourceFailed, priceobservations.TimedOut,
		priceobservations.PermissionDenied, priceobservations.EquitySessionUnverified, priceobservations.EquitySessionNoTrades,
		"price_write_failed", "service_restarted", "scheduler_reconnected":
		return reason
	default:
		return string(priceobservations.SourceFailed)
	}
}

func (s *Service) closingFailures(ctx context.Context) ([]closingFailure, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.instrument,f.scope,f.origin,f.target_at,f.attempted_at,f.reason,
			(SELECT min(p.attempted_at) FROM bifrost.price_observations p
				WHERE p.instrument=f.instrument AND p.target_at=f.target_at AND p.origin='backfill'
				AND (p.scope=f.scope OR (f.scope='okx_usdt_fallback' AND p.scope='shared')))
		FROM bifrost.price_observation_failures f
		WHERE f.origin IN ('live','backfill') AND (f.target_at AT TIME ZONE 'Asia/Shanghai')::time = '23:45'
		ORDER BY f.target_at DESC,f.instrument,f.scope,f.origin LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []closingFailure{}
	for rows.Next() {
		var row closingFailure
		if err := rows.Scan(&row.Instrument, &row.Scope, &row.Origin, &row.TargetAt, &row.AttemptAt, &row.Reason, &row.Recovered); err != nil {
			return nil, err
		}
		row.Instrument = instrumentDiagnostic(row.Instrument)
		row.Reason = priceDiagnosticReason(row.Reason)
		result = append(result, row)
	}
	return result, rows.Err()
}
