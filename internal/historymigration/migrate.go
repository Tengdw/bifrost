package historymigration

import (
	"context"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrWorkspaceLocked indicates that another process holds the workspace lock.
var ErrWorkspaceLocked = errors.New("workspace lock held, retry after it is released")

type BatchError struct {
	BatchRef
	Operation string
	Err       error
}

func (e *BatchError) Error() string {
	return fmt.Sprintf("%s historical batch %s: %v", e.Operation, e.ID, e.Err)
}
func (e *BatchError) Unwrap() error { return e.Err }

type Store struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Migrate commits one closed batch at a time. A positive limit bounds the
// number of commits. afterCommit is called only for newly converted batches.
func (s *Store) Migrate(ctx context.Context, through time.Time, limit int, afterCommit func(BatchRef) error) (int, error) {
	if through.IsZero() {
		return 0, errors.New("migration requires a cutoff")
	}
	return s.migrate(ctx, &through, limit, afterCommit)
}

// MigrateAll converts closed legacy batches without a requested_at cutoff.
func (s *Store) MigrateAll(ctx context.Context, limit int, afterCommit func(BatchRef) error) (int, error) {
	return s.migrate(ctx, nil, limit, afterCommit)
}

func (s *Store) migrate(ctx context.Context, through *time.Time, limit int, afterCommit func(BatchRef) error) (int, error) {
	if limit < 0 {
		return 0, errors.New("migration requires a nonnegative limit")
	}
	var cursor *BatchRef
	for count := 0; limit == 0 || count < limit; count++ {
		var ref BatchRef
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// 串行选择批次，钱包自身仍用数量存储的锁与正常写入协调。
			var acquired bool
			if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(1578283632)`).Scan(&acquired); err != nil {
				return err
			}
			if !acquired {
				return ErrWorkspaceLocked
			}
			next, err := nextBatch(ctx, tx, through, cursor, true)
			if err != nil {
				return err
			}
			ref = next
			b, err := loadBatch(ctx, tx, ref)
			if err != nil {
				return err
			}
			return migrateBatch(ctx, tx, b)
		})
		if errors.Is(err, pgx.ErrNoRows) && ref.ID == "" {
			return count, nil
		}
		if err != nil {
			return count, &BatchError{BatchRef: ref, Operation: "convert", Err: err}
		}
		cursor = &ref
		if afterCommit != nil {
			if err := afterCommit(ref); err != nil {
				return count + 1, err
			}
		}
	}
	return limit, nil
}

func nextBatch(ctx context.Context, tx pgx.Tx, through *time.Time, cursor *BatchRef, pendingOnly bool) (BatchRef, error) {
	var after, id any
	if cursor != nil {
		after, id = cursor.TargetAt, cursor.ID
	}
	var ref BatchRef
	err := tx.QueryRow(ctx, `SELECT b.id::text,b.requested_at
		FROM bifrost.current_batches b WHERE b.target_at IS NULL AND ($1::timestamptz IS NULL OR b.requested_at <= $1)
		AND ($2::timestamptz IS NULL OR (b.requested_at,b.id)>($2,$3::uuid))
		AND (NOT $4 OR (
			NOT EXISTS(SELECT 1 FROM bifrost.historical_snapshot_batches h WHERE h.batch_id=b.id)
			AND NOT EXISTS(SELECT 1 FROM bifrost.current_runs r WHERE r.batch_id=b.id AND r.state='running')
		))
		ORDER BY b.requested_at,b.id LIMIT 1`, through, after, id, pendingOnly).Scan(&ref.ID, &ref.TargetAt)
	return ref, err
}

func migrateBatch(ctx context.Context, tx pgx.Tx, b legacyBatch) error {
	prices := priceobservations.NewStore(tx)
	for _, r := range b.Runs {
		o, err := r.observation(b.BatchRef)
		if err != nil {
			return err
		}
		if err := quantity.RecordHistorical(ctx, tx, r.Scope, o); err != nil {
			return fmt.Errorf("convert wallet %s/%s: %w", r.Scope.AccountID, r.Scope.Wallet, err)
		}
		for _, i := range r.Items {
			price := legacyQuote(b.BatchRef, r, i, o.ObservedAt)
			if price == nil {
				price = legacyQuoteFailure(b.BatchRef, r, i)
			}
			if price != nil {
				if _, err := prices.Write(ctx, *price); err != nil {
					return fmt.Errorf("convert historical price: %w", err)
				}
			}
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO bifrost.historical_snapshot_batches
		(batch_id,target_at,day_close_at,accounts,expected_scopes) VALUES($1,$2,$3,$4,$5)`,
		b.ID, b.TargetAt, b.DayClose, b.Accounts, b.Plan)
	return err
}
