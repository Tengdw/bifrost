package historymigration

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/priceobservations"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
)

type Finding struct {
	BatchRef
	Code         string `json:"code"`
	AccountID    string `json:"accountId,omitempty"`
	Wallet       string `json:"wallet,omitempty"`
	State        string `json:"quantityState,omitempty"`
	ItemKey      string `json:"itemKey,omitempty"`
	Instrument   string `json:"instrument,omitempty"`
	PriceScope   string `json:"priceScope,omitempty"`
	SavedOrigin  string `json:"savedOrigin,omitempty"`
	OriginalUSD  string `json:"originalUsd,omitempty"`
	ConvertedUSD string `json:"convertedUsd,omitempty"`
}

type Summary struct {
	Batches          int `json:"batches"`
	Pending          int `json:"pending"`
	Attempts         int `json:"attempts"`
	Confirmations    int `json:"confirmations"`
	QuotedItems      int `json:"quotedItems"`
	UnknownQuotes    int `json:"unknownQuotes"`
	UnobservedScopes int `json:"unobservedScopes"`
	ManualEstimates  int `json:"manualEstimates"`
	Differences      int `json:"differences"`
}

// Verify compares each source run with the exact migrated attempt and compares
// prices at their target, with a consistent read-only database snapshot.
func (s *Store) Verify(ctx context.Context, through time.Time, emit func(Finding) error) (Summary, error) {
	if through.IsZero() {
		return Summary{}, errors.New("verification requires a cutoff")
	}
	return s.verify(ctx, &through, emit)
}

// VerifyAll covers every legacy batch, regardless of the source clock.
func (s *Store) VerifyAll(ctx context.Context) (Summary, error) {
	return s.VerifyAllWithFindings(ctx, nil)
}

// VerifyAllWithFindings emits individual findings while verifying the complete history.
func (s *Store) VerifyAllWithFindings(ctx context.Context, emit func(Finding) error) (Summary, error) {
	return s.verify(ctx, nil, emit)
}

func (s *Store) verify(ctx context.Context, through *time.Time, emit func(Finding) error) (Summary, error) {
	var report Summary
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM bifrost.historical_estimates WHERE ($1::timestamptz IS NULL OR estimated_at <= $1)`,
			through).Scan(&report.ManualEstimates); err != nil {
			return err
		}
		var cursor *BatchRef
		for {
			ref, err := nextBatch(ctx, tx, through, cursor, false)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			cursor = &ref
			report.Batches++
			if err := verifyBatch(ctx, tx, ref, &report, emit); err != nil {
				return &BatchError{BatchRef: ref, Operation: "verify", Err: err}
			}
		}
	})
	return report, err
}

func verifyBatch(ctx context.Context, tx pgx.Tx, ref BatchRef, report *Summary, emit func(Finding) error) error {
	reportFinding := func(f Finding) error {
		f.BatchRef = ref
		if emit != nil {
			return emit(f)
		}
		return nil
	}
	var saved bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM bifrost.historical_snapshot_batches WHERE batch_id=$1)`,
		ref.ID).Scan(&saved); err != nil {
		return err
	}
	if !saved {
		report.Pending++
		return reportFinding(Finding{Code: "batch_pending"})
	}
	b, err := loadBatch(ctx, tx, ref)
	if err != nil {
		return err
	}
	var matches bool
	if err := tx.QueryRow(ctx, `SELECT target_at=$2 AND day_close_at IS NOT DISTINCT FROM $3::timestamptz
		AND accounts=$4::jsonb AND expected_scopes=$5::jsonb FROM bifrost.historical_snapshot_batches WHERE batch_id=$1`,
		ref.ID, ref.TargetAt, b.DayClose, b.Accounts, b.Plan).Scan(&matches); err != nil {
		return err
	}
	if !matches {
		report.Differences++
		if err := reportFinding(Finding{Code: "batch_scope_mismatch"}); err != nil {
			return err
		}
	}
	seen := make(map[[2]string]bool)
	for _, r := range b.Runs {
		seen[[2]string{r.Scope.AccountID, r.Scope.Wallet}] = true
		if err := verifyRun(ctx, tx, ref, r, report, reportFinding); err != nil {
			return err
		}
	}
	for _, account := range b.Accounts {
		for _, wallet := range b.Plan[account].Scopes {
			if !seen[[2]string{account, wallet}] {
				report.UnobservedScopes++
				if err := reportFinding(Finding{Code: "scope_unobserved", AccountID: account, Wallet: wallet}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func verifyRun(ctx context.Context, tx pgx.Tx, ref BatchRef, r *legacyRun, report *Summary, emit func(Finding) error) error {
	o, err := r.observation(ref)
	if err != nil {
		return err
	}
	report.Attempts++
	f := Finding{AccountID: r.Scope.AccountID, Wallet: r.Scope.Wallet, State: string(o.State)}
	difference := func(code string) error {
		report.Differences++
		f.Code = code
		return emit(f)
	}
	attempt, snapshot, err := quantity.ReadRecorded(ctx, tx, r.Scope, ref.ID)
	if err != nil {
		return err
	}
	if attempt == nil || attempt.State != o.State || attempt.Reason != o.Reason ||
		!attempt.TargetAt.Equal(o.TargetAt) || !sameTime(attempt.ObservedAt, o.ObservedAt) ||
		attempt.StartedAt != nil || attempt.FinishedAt != nil {
		if err := difference("attempt_mismatch"); err != nil {
			return err
		}
	}
	if o.State == quantity.Complete {
		report.Confirmations++
		if !matchingSnapshot(snapshot, o) {
			if err := difference("quantity_or_facts_mismatch"); err != nil {
				return err
			}
		}
	}
	prices := priceobservations.NewStore(tx)
	for _, i := range r.Items {
		f.ItemKey, f.Instrument, f.PriceScope, f.SavedOrigin = i.Key, "", "", ""
		f.OriginalUSD, f.ConvertedUSD = "", ""
		expected := legacyQuote(ref, r, i, o.ObservedAt)
		if expected == nil {
			if key, ok := legacyQuoteKey(r, i); ok && legacyQuoteNeedsFX(key.Scope, i.Quote.Path) {
				got, err := prices.QuoteAtTarget(ctx, key, ref.TargetAt)
				if err != nil {
					return err
				}
				if got != nil && got.Origin == priceobservations.Legacy && (got.Quote.Basis == nil || got.Quote.Basis.FX == nil) {
					f.Instrument, f.PriceScope, f.SavedOrigin = key.Instrument, string(key.Scope), string(got.Origin)
					if err := difference("quote_market_time_unverified"); err != nil {
						return err
					}
				}
			}
			if failure := legacyQuoteFailure(ref, r, i); failure != nil {
				f.Instrument, f.PriceScope = failure.Instrument, string(failure.Scope)
				var matched bool
				err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM bifrost.price_observation_failures
					WHERE instrument=$1 AND scope=$2 AND target_at=$3 AND origin=$4 AND reason=$5)`,
					failure.Instrument, failure.Scope, failure.TargetAt, failure.Origin, failure.Reason).Scan(&matched)
				if err != nil {
					return err
				}
				if !matched {
					if err := difference("quote_failure_missing"); err != nil {
						return err
					}
				}
			}
			if !i.Quantity.IsZero() {
				report.UnknownQuotes++
				if i.Value != nil {
					f.OriginalUSD = i.Value.String()
				}
				f.Code = "quote_basis_unknown"
				if err := emit(f); err != nil {
					return err
				}
			}
			continue
		}
		report.QuotedItems++
		f.Instrument, f.PriceScope = expected.Instrument, string(expected.Scope)
		got, err := prices.QuoteAtTarget(ctx, expected.Key, ref.TargetAt)
		if err != nil {
			return err
		}
		if got == nil {
			if err := difference("quote_missing"); err != nil {
				return err
			}
			continue
		}
		f.SavedOrigin = string(got.Origin)
		if !matchingQuote(expected.Quote, got.Quote) {
			if err := difference("quote_conflict"); err != nil {
				return err
			}
		}
		if i.Value != nil {
			converted := got.Quote.Price.Mul(i.Quantity)
			if !i.Value.Equal(converted) {
				f.OriginalUSD, f.ConvertedUSD = i.Value.String(), converted.String()
				if err := difference("observed_amount_mismatch"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func sameTime(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func matchingSnapshot(snapshot *quantity.Snapshot, o quantity.Observation) bool {
	if snapshot == nil || snapshot.Facts.Mode != o.Facts.Mode || snapshot.Facts.PositionReason != o.Facts.PositionReason ||
		!maps.EqualFunc(snapshot.Facts.Components, o.Facts.Components, maps.Equal) ||
		!slices.Equal(snapshot.Facts.Positions, o.Facts.Positions) {
		return false
	}
	want := make(map[quantity.Identity]quantity.Holding, len(o.Holdings))
	for _, h := range o.Holdings {
		want[h.Identity] = h
	}
	for _, v := range snapshot.Versions {
		if !v.Present {
			if !v.Quantity.IsZero() {
				return false
			}
			continue
		}
		h, ok := want[v.Identity]
		if !ok || !h.Quantity.Equal(v.Quantity) || h.Class != v.Class || !reflect.DeepEqual(h.Symbol, v.Symbol) {
			return false
		}
		delete(want, v.Identity)
	}
	return len(want) == 0
}

// 仅在核对旧报价时容许亚秒误差，不改变取价截止或原始时间。
func matchingQuoteTime(a, b time.Time) bool {
	return a.IsZero() == b.IsZero() && a.Sub(b).Abs() < time.Second
}

func matchingQuote(a, b *collection.Quote) bool {
	if !a.Price.Equal(b.Price) || a.Source != b.Source || a.Path != b.Path || !matchingQuoteTime(a.PricedAt, b.PricedAt) ||
		!a.ReceivedAt.Equal(b.ReceivedAt) || a.TradingDay != b.TradingDay ||
		a.MarketOpen != b.MarketOpen || a.VerifiedClose != b.VerifiedClose {
		return false
	}
	if a.Basis == nil || b.Basis == nil {
		return a.Basis == nil && b.Basis == nil
	}
	x, y := a.Basis, b.Basis
	if x.Market != y.Market || x.Currency != y.Currency || x.Inverse != y.Inverse ||
		!x.Price.Equal(y.Price) || !matchingQuoteTime(x.PricedAt, y.PricedAt) || !x.ReceivedAt.Equal(y.ReceivedAt) {
		return false
	}
	if x.FX == nil || y.FX == nil {
		return x.FX == nil && y.FX == nil
	}
	return x.FX.Currency == y.FX.Currency && x.FX.Source == y.FX.Source && x.FX.Market == y.FX.Market &&
		x.FX.Rate.Equal(y.FX.Rate) && matchingQuoteTime(x.FX.PricedAt, y.FX.PricedAt) && x.FX.ReceivedAt.Equal(y.FX.ReceivedAt)
}
