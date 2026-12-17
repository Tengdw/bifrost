package priceobservations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ClosingErrors carries upstream failures without sharing their cooldowns across quote scopes.
type ClosingErrors struct {
	Shared, OKXFallback error
}

func (e *ClosingErrors) Error() string { return "historical price request failed" }

func (e *ClosingErrors) Unwrap() []error {
	var failures []error
	if e.Shared != nil {
		failures = append(failures, e.Shared)
	}
	if e.OKXFallback != nil {
		failures = append(failures, e.OKXFallback)
	}
	return failures
}

// DeferBackfill preserves the first failure and records the earliest time the
// same historical request can be retried. Live failure rows are independent.
func (s Store) DeferBackfill(ctx context.Context, o Observation, next time.Time) error {
	if !o.Key.valid() || o.Origin != Backfill || o.Quote != nil || !o.Reason.valid() ||
		o.TargetAt.IsZero() || o.AttemptedAt.Before(o.TargetAt) || !next.After(o.AttemptedAt) {
		return errors.New("invalid closing price backfill failure")
	}
	_, err := s.db.Exec(ctx, `INSERT INTO bifrost.price_observation_failures AS saved
		(instrument,scope,target_at,attempted_at,origin,reason,next_backfill_at)
		VALUES($1,$2,$3,$4,'backfill',$5,$6)
		ON CONFLICT(instrument,scope,target_at,origin) DO UPDATE SET
		    next_backfill_at=greatest(saved.next_backfill_at,excluded.next_backfill_at)`,
		o.Instrument, o.Scope, o.TargetAt, o.AttemptedAt, o.Reason, next)
	if err != nil {
		return fmt.Errorf("defer closing price backfill: %w", err)
	}
	return nil
}

func (s Store) BackfillRetryAt(ctx context.Context, key Key, target time.Time) (time.Time, error) {
	var next pgtype.Timestamptz
	err := s.db.QueryRow(ctx, `SELECT next_backfill_at FROM bifrost.price_observation_failures
		WHERE instrument=$1 AND scope=$2 AND target_at=$3 AND origin='backfill'`, key.Instrument, key.Scope, target).Scan(&next)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("read closing price retry deadline: %w", err)
	}
	return next.Time, nil
}
