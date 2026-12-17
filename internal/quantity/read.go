package quantity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// At selects by inclusive target time and returns the latest attempt and the
// most recent complete observation for the same wallet in one read snapshot.
func (s *Store) At(ctx context.Context, scope Scope, target time.Time) (WalletState, error) {
	var result WalletState
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		result, err = readWallet(ctx, tx, scope, target, time.Time{})
		return err
	})
	if err != nil {
		return WalletState{}, fmt.Errorf("read wallet quantity: %w", err)
	}
	return result, nil
}

// ReadAt reads inside a caller-owned snapshot, with separate schedule and actual-time cutoffs.
func ReadAt(ctx context.Context, tx pgx.Tx, scope Scope, target, asOf time.Time) (WalletState, error) {
	return readWallet(ctx, tx, scope, target, asOf)
}

func readWallet(ctx context.Context, tx pgx.Tx, scope Scope, target, asOf time.Time) (WalletState, error) {
	const attempts = `SELECT id,observation_id::text,target_at,started_at,observed_at,finished_at,state,reason,facts,failure_codes
		FROM bifrost.quantity_observations WHERE account_id=$1 AND provider=$2 AND wallet=$3 AND target_at<=$4
		    AND ($5::timestamptz IS NULL OR
		      CASE WHEN state='complete' THEN observed_at
		           ELSE coalesce(finished_at, observed_at, started_at, target_at) END <= $5)`
	var cutoff *time.Time
	if !asOf.IsZero() {
		cutoff = &asOf
	}
	selectAttempt := func(suffix string) (int64, Attempt, *confirmationFacts, error) {
		var seq int64
		var attempt Attempt
		var facts *confirmationFacts
		err := tx.QueryRow(ctx, attempts+suffix, scope.AccountID, scope.Provider, scope.Wallet, target, cutoff).
			Scan(&seq, &attempt.ID, &attempt.TargetAt, &attempt.StartedAt, &attempt.ObservedAt,
				&attempt.FinishedAt, &attempt.State, &attempt.Reason, &facts, &attempt.FailureCodes)
		return seq, attempt, facts, err
	}

	seq, latest, facts, err := selectAttempt(`
		ORDER BY target_at DESC, coalesce(observed_at, finished_at, started_at, target_at) DESC, id DESC LIMIT 1`)
	if errors.Is(err, pgx.ErrNoRows) {
		return WalletState{}, nil
	}
	if err != nil {
		return WalletState{}, fmt.Errorf("read latest attempt: %w", err)
	}
	result := WalletState{Latest: &latest}
	confirmed := latest
	if latest.State != Complete {
		seq, confirmed, facts, err = selectAttempt(` AND state='complete'
			ORDER BY target_at DESC, observed_at DESC, id DESC LIMIT 1`)
		if errors.Is(err, pgx.ErrNoRows) {
			return result, nil
		}
		if err != nil {
			return WalletState{}, fmt.Errorf("read latest confirmation: %w", err)
		}
	}
	result.Confirmed, err = snapshotFor(ctx, tx, scope, seq, confirmed, facts)
	return result, err
}

// ReadRecorded reads exactly one wallet attempt, including its effective
// versions if complete. It lets migration verify ties at the same target time.
func ReadRecorded(ctx context.Context, tx pgx.Tx, scope Scope, id string) (*Attempt, *Snapshot, error) {
	var seq int64
	var attempt Attempt
	var facts *confirmationFacts
	err := tx.QueryRow(ctx, `SELECT id,observation_id::text,target_at,started_at,observed_at,finished_at,state,reason,facts,failure_codes
		FROM bifrost.quantity_observations WHERE account_id=$1 AND provider=$2 AND wallet=$3 AND observation_id=$4`,
		scope.AccountID, scope.Provider, scope.Wallet, id).Scan(&seq, &attempt.ID, &attempt.TargetAt,
		&attempt.StartedAt, &attempt.ObservedAt, &attempt.FinishedAt, &attempt.State, &attempt.Reason, &facts, &attempt.FailureCodes)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil || attempt.State != Complete {
		return &attempt, nil, err
	}
	snapshot, err := snapshotFor(ctx, tx, scope, seq, attempt, facts)
	return &attempt, snapshot, err
}

func snapshotFor(ctx context.Context, tx pgx.Tx, scope Scope, seq int64, attempt Attempt, facts *confirmationFacts) (*Snapshot, error) {
	versions, err := readVersions(ctx, tx, scope, seq)
	if err != nil {
		return nil, fmt.Errorf("read effective versions: %w", err)
	}
	if facts == nil {
		return nil, errors.New("complete quantity observation has no facts")
	}
	details := make(map[Identity]holdingDetails, len(facts.Details))
	for _, detail := range facts.Details {
		details[detail.Identity] = detail
	}
	for i := range versions {
		detail := details[versions[i].Identity]
		versions[i].Class = detail.Class
		versions[i].Symbol = detail.Symbol
	}
	return &Snapshot{Observation: attempt, Versions: versions, Facts: facts.WalletFacts}, nil
}

func readVersions(ctx context.Context, tx pgx.Tx, scope Scope, seq int64) ([]Version, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON(v.holding_identity)
		v.holding_identity, v.quantity::text, v.present, o.observation_id::text
		FROM bifrost.quantity_versions v JOIN bifrost.quantity_observations o ON o.id=v.observation_seq
		JOIN bifrost.quantity_observations anchor ON anchor.id=$4
		WHERE v.account_id=$1 AND v.provider=$2 AND v.wallet=$3
		  AND (o.target_at,o.observed_at,o.id)<=(anchor.target_at,anchor.observed_at,anchor.id)
		ORDER BY v.holding_identity,o.target_at DESC,o.observed_at DESC,o.id DESC`, scope.AccountID, scope.Provider, scope.Wallet, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []Version{}
	for rows.Next() {
		var version Version
		var value string
		if err := rows.Scan(&version.Identity, &value, &version.Present, &version.ObservationID); err != nil {
			return nil, err
		}
		version.Quantity, err = decimal.NewFromString(value)
		if err != nil {
			return nil, err
		}
		versions = append(versions, version)
	}
	return versions, rows.Err()
}
