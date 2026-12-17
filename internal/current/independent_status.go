package current

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"bifrost/internal/applog"

	"github.com/jackc/pgx/v5"
)

type observationStatus struct {
	State      string     `json:"state"`
	Reason     *string    `json:"reason"`
	StartedAt  *time.Time `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
	DurationMS *int64     `json:"durationMs"`
}

func (s *observationStatus) setDuration() {
	if s.StartedAt != nil && s.FinishedAt != nil {
		duration := max(s.FinishedAt.Sub(*s.StartedAt).Milliseconds(), 0)
		s.DurationMS = &duration
	}
}

type walletObservationStatus struct {
	Account    string     `json:"accountId"`
	Wallet     string     `json:"wallet"`
	ObservedAt *time.Time `json:"observedAt"`
	observationStatus
}

type priceObservationStatus struct {
	Instrument        string  `json:"instrument"`
	OKXFallbackState  *string `json:"okxFallbackState"`
	OKXFallbackReason *string `json:"okxFallbackReason"`
	observationStatus
}

type collectionObservations struct {
	BatchID        string                    `json:"batchId"`
	TargetAt       *time.Time                `json:"targetAt"`
	ExpectedScopes scopePlan                 `json:"expectedScopes"`
	Quantities     []walletObservationStatus `json:"quantities"`
	Prices         []priceObservationStatus  `json:"prices"`
}

func (s *Service) serveObservations(w http.ResponseWriter, r *http.Request, id string) {
	if !validID(id) {
		fail(w, 400, "invalid_batch")
		return
	}
	result, err := s.collectionObservations(r.Context(), id)
	switch err {
	case pgx.ErrNoRows:
		fail(w, 404, "no_batch")
	case nil:
		reply(w, 200, result)
	default:
		slog.WarnContext(r.Context(), "read batch observations failed", "batch_id", id, "reason", applog.FailureReason(err))
		fail(w, 503, "read_failed")
	}
}

func (s *Service) collectionObservations(ctx context.Context, id string) (collectionObservations, error) {
	result := collectionObservations{BatchID: id, ExpectedScopes: make(scopePlan),
		Quantities: []walletObservationStatus{}, Prices: []priceObservationStatus{}}
	var expected, accounts []byte
	if err := s.pool.QueryRow(ctx, `SELECT target_at,expected_scopes,accounts FROM bifrost.current_batches WHERE id=$1`, id).
		Scan(&result.TargetAt, &expected, &accounts); err != nil {
		return result, err
	}
	if len(expected) > 0 {
		if err := json.Unmarshal(expected, &result.ExpectedScopes); err != nil {
			return result, err
		}
	}
	if result.TargetAt == nil {
		if len(result.ExpectedScopes) == 0 {
			var ids []string
			if err := json.Unmarshal(accounts, &ids); err != nil {
				return result, err
			}
			result.ExpectedScopes = legacyScopePlan(ids)
		}
		return result, nil
	}

	err := readQuantityStatuses(ctx, s.pool, &result)
	if err != nil {
		return result, err
	}
	rows, err := s.pool.Query(ctx, `SELECT instrument,state,reason,started_at,finished_at,okx_fallback_state,okx_fallback_reason
		FROM bifrost.collection_price_tasks WHERE target_at=$1 ORDER BY instrument`, result.TargetAt)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var p priceObservationStatus
		if err := rows.Scan(&p.Instrument, &p.State, &p.Reason, &p.StartedAt, &p.FinishedAt,
			&p.OKXFallbackState, &p.OKXFallbackReason); err != nil {
			return result, err
		}
		p.setDuration()
		result.Prices = append(result.Prices, p)
	}
	return result, rows.Err()
}

func readQuantityStatuses(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, result *collectionObservations) error {
	rows, err := db.Query(ctx, `SELECT r.account_id::text,r.wallet,COALESCE(q.state,
		CASE WHEN r.state IN ('running','interrupted') THEN r.state ELSE 'failed' END),
		COALESCE(NULLIF(q.reason,''),CASE WHEN q.id IS NULL THEN r.reason END),
		COALESCE(q.started_at,r.quantity_started_at),q.observed_at,q.finished_at
		FROM bifrost.current_runs r
		JOIN bifrost.current_batches b ON b.id=r.batch_id
		LEFT JOIN bifrost.quantity_observations q ON q.account_id=r.account_id AND q.wallet=r.wallet
			AND q.provider=b.expected_scopes->(r.account_id::text)->>'provider' AND q.observation_id=r.batch_id
		WHERE r.batch_id=$1 ORDER BY r.account_id,r.wallet`, result.BatchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var q walletObservationStatus
		if err := rows.Scan(&q.Account, &q.Wallet, &q.State, &q.Reason, &q.StartedAt, &q.ObservedAt, &q.FinishedAt); err != nil {
			return err
		}
		q.setDuration()
		result.Quantities = append(result.Quantities, q)
	}
	return rows.Err()
}
