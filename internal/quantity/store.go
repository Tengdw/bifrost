// Package quantity stores independent wallet confirmations and holding quantity versions.
package quantity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"bifrost/internal/collection"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
)

type Scope struct {
	AccountID, Provider, Wallet string
}

// Identity uses the source's stable item key (including product and attribution)
// and preserves the remaining source identity dimensions without inferring units.
type Identity struct {
	Key          string `json:"key"`
	Asset        string `json:"asset"`
	Kind         string `json:"kind,omitempty"`
	InstrumentID string `json:"instrumentId,omitempty"`
	Market       string `json:"market,omitempty"`
	Unit         string `json:"unit,omitempty"`
}

type Holding struct {
	Identity
	Quantity decimal.Decimal
	Class    string
	Symbol   *string
}

// WalletFacts are independent source facts. Components must be sanitized by the
// source adapter. Position amounts describe observed positions, not wallet value.
type WalletFacts struct {
	Components     map[string]map[string]string `json:"components,omitempty"`
	Positions      []collection.Position        `json:"positions,omitempty"`
	PositionReason string                       `json:"positionReason,omitempty"`
	Mode           string                       `json:"mode,omitempty"`
}

type State string

const (
	Complete    State = "complete"
	Partial     State = "partial"
	Failed      State = "failed"
	Interrupted State = "interrupted"
)

type Attempt struct {
	ID                                string
	TargetAt                          time.Time
	StartedAt, ObservedAt, FinishedAt *time.Time
	State                             State
	Reason                            string
	FailureCodes                      []string
}

type Observation struct {
	Attempt
	Holdings []Holding
	Facts    WalletFacts
}

type Version struct {
	Holding
	ObservationID string
	// Present distinguishes an observed zero from a zero recorded on disappearance.
	Present bool
}

type Snapshot struct {
	Observation Attempt
	Versions    []Version
	Facts       WalletFacts
}

type WalletState struct {
	// Latest is the latest attempt, including failures. Confirmed is nil until
	// the first complete observation, even if Latest already exists.
	Latest    *Attempt
	Confirmed *Snapshot
}

var ErrOutOfOrder = errors.New("confirmation precedes the latest complete wallet observation")

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

type holdingDetails struct {
	Identity Identity `json:"identity"`
	Class    string   `json:"class,omitempty"`
	Symbol   *string  `json:"symbol,omitempty"`
}

type confirmationFacts struct {
	WalletFacts
	Details []holdingDetails `json:"holdings,omitempty"`
}

// Record appends one wallet attempt. A repeat of the same scope and ID is a
// no-op. A new complete observation must follow the existing confirmations.
func (s *Store) Record(ctx context.Context, scope Scope, obs Observation) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.RecordTx(ctx, tx, scope, obs)
	})
}

// RecordTx appends a live observation in the caller's transaction.
func (s *Store) RecordTx(ctx context.Context, tx pgx.Tx, scope Scope, obs Observation) error {
	if err := validateObservation(scope, obs); err != nil {
		return err
	}
	if err := record(ctx, tx, scope, obs, false); err != nil {
		return fmt.Errorf("record wallet quantity: %w", err)
	}
	return nil
}

// RecordHistorical adds a confirmation at its original time without changing
// the effective quantities of confirmations already recorded after it.
func RecordHistorical(ctx context.Context, tx pgx.Tx, scope Scope, obs Observation) error {
	if err := validateObservation(scope, obs); err != nil {
		return err
	}
	return record(ctx, tx, scope, obs, true)
}

func validateObservation(scope Scope, obs Observation) error {
	if scope.AccountID == "" || scope.Provider == "" || scope.Wallet == "" || obs.ID == "" || obs.TargetAt.IsZero() {
		return errors.New("quantity record requires a scope, observation ID and target time")
	}
	switch obs.State {
	case Complete:
		if obs.ObservedAt == nil || obs.ObservedAt.IsZero() {
			return errors.New("complete quantity observation requires an observed time")
		}
	case Partial, Failed, Interrupted:
	default:
		return fmt.Errorf("invalid quantity state %q", obs.State)
	}
	return nil
}

func record(ctx context.Context, tx pgx.Tx, scope Scope, obs Observation, historical bool) error {
	account, provider, wallet := scope.AccountID, scope.Provider, scope.Wallet
	// 同一钱包串行提取增量，其他钱包可独立提交。
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(
		hashtextextended(jsonb_build_array($1::uuid,$2::text,$3::text)::text, 250107211))`, account, provider, wallet); err != nil {
		return fmt.Errorf("lock wallet: %w", err)
	}
	var owner string
	if err := tx.QueryRow(ctx, "SELECT provider FROM bifrost.accounts WHERE id=$1 FOR SHARE", account).Scan(&owner); err != nil {
		return fmt.Errorf("verify quantity account: %w", err)
	}
	if owner != provider {
		return errors.New("quantity observation provider differs from account provider")
	}

	var previousID int64
	var targetAt, observedAt time.Time
	var facts *confirmationFacts
	if obs.State == Complete {
		facts = &confirmationFacts{WalletFacts: obs.Facts}
		for _, item := range obs.Holdings {
			if item.Class != "" || item.Symbol != nil {
				facts.Details = append(facts.Details, holdingDetails{item.Identity, item.Class, item.Symbol})
			}
		}
	}

	var seq int64
	err := tx.QueryRow(ctx, `INSERT INTO bifrost.quantity_observations
		(account_id,provider,wallet,observation_id,target_at,started_at,observed_at,finished_at,state,reason,facts,failure_codes)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,coalesce($12::text[],'{}'))
		ON CONFLICT(account_id,provider,wallet,observation_id) DO NOTHING RETURNING id`, account, provider, wallet,
		obs.ID, obs.TargetAt, obs.StartedAt, obs.ObservedAt, obs.FinishedAt, obs.State, obs.Reason, facts, obs.FailureCodes).Scan(&seq)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("insert wallet attempt: %w", err)
	}
	if obs.State != Complete {
		return nil
	}
	if historical {
		return spliceVersions(ctx, tx, scope, seq, obs.Holdings)
	}
	err = tx.QueryRow(ctx, `SELECT id,target_at,observed_at FROM bifrost.quantity_observations
		WHERE account_id=$1 AND provider=$2 AND wallet=$3 AND state='complete' AND id<>$4
		ORDER BY target_at DESC, observed_at DESC, id DESC LIMIT 1`, account, provider, wallet, seq).
		Scan(&previousID, &targetAt, &observedAt)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("find previous confirmation: %w", err)
	}
	if previousID != 0 && (obs.TargetAt.Truncate(time.Microsecond).Before(targetAt) ||
		obs.ObservedAt.Truncate(time.Microsecond).Before(observedAt)) {
		return ErrOutOfOrder
	}
	return saveVersions(ctx, tx, scope, seq, previousID, obs.Holdings)
}

func saveVersions(ctx context.Context, tx pgx.Tx, scope Scope, seq, previousID int64, holdings []Holding) error {
	previous := make(map[Identity]Version)
	if previousID != 0 {
		versions, err := readVersions(ctx, tx, scope, previousID)
		if err != nil {
			return fmt.Errorf("read previous quantities: %w", err)
		}
		for _, version := range versions {
			if version.Present {
				previous[version.Identity] = version
			}
		}
	}

	const insert = `INSERT INTO bifrost.quantity_versions
		(account_id,provider,wallet,holding_identity,observation_seq,quantity,present)
		VALUES($1,$2,$3,$4,$5,$6::text::numeric,$7) ON CONFLICT DO NOTHING`
	batch := &pgx.Batch{}
	seen := make(map[Identity]bool, len(holdings))
	for _, item := range holdings {
		if item.Key == "" || item.Asset == "" || seen[item.Identity] {
			return errors.New("quantity observation has an incomplete or duplicate holding identity")
		}
		seen[item.Identity] = true
		prior, found := previous[item.Identity]
		if !found || !prior.Quantity.Equal(item.Quantity) {
			batch.Queue(insert, scope.AccountID, scope.Provider, scope.Wallet, item.Identity, seq, item.Quantity.String(), true)
		}
		delete(previous, item.Identity)
	}
	for identity := range previous {
		batch.Queue(insert, scope.AccountID, scope.Provider, scope.Wallet, identity, seq, "0", false)
	}
	if batch.Len() == 0 {
		return nil
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("insert quantity versions: %w", err)
	}
	return nil
}
