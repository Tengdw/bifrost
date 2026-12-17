package current

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/collection"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/valuation"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type holdingSnapshot struct {
	State      string     `json:"state"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
	QuoteScope string     `json:"quoteScope,omitempty"`
	Reason     string     `json:"reason,omitempty"`
}

type holdingWalletSnapshot struct {
	AccountID string `json:"accountId"`
	Wallet    string `json:"wallet"`
	holdingSnapshot
}

type holdingPriceTask struct {
	shared, fallback holdingSnapshot
}

type holdingRecoveryKey struct {
	instrument, provider, class string
}

type holdingSnapshots struct {
	independent bool
	target      *time.Time
	wallets     []holdingWalletSnapshot
	quantity    map[[2]string]holdingSnapshot
	prices      map[string]holdingPriceTask
	valued      map[[2]string][]valuation.Holding
	recovered   map[holdingRecoveryKey]*priceobservations.Observation
}

func (s *Service) readHoldingSnapshots(ctx context.Context, b Batch, wallet string, includeValuation bool) (holdingSnapshots, error) {
	result := holdingSnapshots{independent: s.usesIndependentOverview(b), target: b.TargetAt, wallets: []holdingWalletSnapshot{}, quantity: make(map[[2]string]holdingSnapshot),
		prices: make(map[string]holdingPriceTask), valued: make(map[[2]string][]valuation.Holding)}
	for _, run := range b.Runs {
		state := holdingSnapshot{State: run.State, Reason: holdingrequest.RecordedFailureCode(run.Reason)}
		if !run.Result.ObservedAt.IsZero() {
			state.ObservedAt = &run.Result.ObservedAt
		}
		if run.State == "succeeded" && !usableQuantity(run.State, run.Reason, run.Result) {
			state.State = "partial"
		}
		result.quantity[[2]string{run.Account, run.Wallet}] = state
	}
	if b.TargetAt != nil {
		err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
			status := collectionObservations{BatchID: b.ID}
			if err := readQuantityStatuses(ctx, tx, &status); err != nil {
				return fmt.Errorf("read holding quantity observations: %w", err)
			}
			for _, q := range status.Quantities {
				state := holdingSnapshot{State: q.State, ObservedAt: q.ObservedAt}
				if q.State == "complete" {
					state.State = "succeeded"
				}
				if q.Reason != nil {
					state.Reason = holdingrequest.RecordedFailureCode(*q.Reason)
				}
				result.quantity[[2]string{q.Account, q.Wallet}] = state
			}
			var scopes []valuation.AccountScope
			for _, account := range b.Accounts {
				meta := b.accountMetadata(account)
				if len(meta.Scopes) != 0 {
					scopes = append(scopes, valuation.AccountScope{AccountID: account, Provider: meta.Provider, Wallets: meta.Scopes})
				}
			}
			if len(scopes) == 0 {
				return nil
			}
			if err := readHoldingPriceTasks(ctx, tx, &result); err != nil {
				return fmt.Errorf("read holding price tasks: %w", err)
			}
			if result.independent {
				if err := result.readRecoveredQuotes(ctx, tx, b, wallet); err != nil {
					return err
				}
			}
			if !includeValuation {
				return nil
			}
			asOf := s.now()
			if next := b.TargetAt.Add(collectionInterval); asOf.After(next) {
				asOf = next
			}
			if asOf.Before(*b.TargetAt) {
				asOf = *b.TargetAt
			}
			valued, err := valuation.ReadAt(ctx, tx, valuation.Request{TargetAt: *b.TargetAt, AsOf: asOf, Scopes: scopes})
			if err != nil {
				return err
			}
			for _, account := range valued.Accounts {
				for _, group := range account.Wallets {
					result.valued[[2]string{account.AccountID, group.Wallet}] = group.Holdings
				}
			}
			return nil
		})
		if err != nil {
			return result, err
		}
	}

	for _, account := range b.Accounts {
		meta := b.accountMetadata(account)
		for _, name := range meta.Scopes {
			if wallet != "" && wallet != name {
				continue
			}
			key := [2]string{account, name}
			state, ok := result.quantity[key]
			if !ok {
				state = holdingSnapshot{State: "not_collected"}
				result.quantity[key] = state
			}
			result.wallets = append(result.wallets, holdingWalletSnapshot{account, name, state})
		}
	}
	return result, nil
}

func readHoldingPriceTasks(ctx context.Context, tx pgx.Tx, result *holdingSnapshots) error {
	rows, err := tx.Query(ctx, `SELECT instrument,state,COALESCE(reason,''),COALESCE(okx_fallback_state,''),COALESCE(okx_fallback_reason,'')
		FROM bifrost.collection_price_tasks WHERE target_at=$1`, result.target)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var instrument string
		task := holdingPriceTask{}
		if err := rows.Scan(&instrument, &task.shared.State, &task.shared.Reason, &task.fallback.State, &task.fallback.Reason); err != nil {
			return err
		}
		task.shared.QuoteScope, task.fallback.QuoteScope = string(priceobservations.Shared), string(priceobservations.OKXFallback)
		task.shared.Reason, task.fallback.Reason = priceDiagnosticReason(task.shared.Reason), priceDiagnosticReason(task.fallback.Reason)
		result.prices[instrument] = task
	}
	return rows.Err()
}

// readRecoveredQuotes checks prices for the batch's own quantities, including positions since closed.
func (snap *holdingSnapshots) readRecoveredQuotes(ctx context.Context, tx pgx.Tx, batch Batch, wallet string) error {
	snap.recovered = make(map[holdingRecoveryKey]*priceobservations.Observation)
	prices := priceobservations.NewStore(tx)
	for _, run := range batch.Runs {
		if (wallet != "" && wallet != run.Wallet) || snap.quantity[[2]string{run.Account, run.Wallet}].State != "succeeded" {
			continue
		}
		provider := batch.accountMetadata(run.Account).Provider
		for _, item := range run.Result.Items {
			if item.QuantityUnknown || item.ValuationBlockedReason != "" || holdingPriceNotRequired(item, true) {
				continue
			}
			if _, ok := run.Result.Quotes[item.Key]; ok && item.Value() != nil {
				continue
			}
			key := holdingRecoveryKey{item.InstrumentKey(provider), provider, item.Class}
			if _, checked := snap.recovered[key]; checked {
				continue
			}
			quote, err := snap.recoveredQuote(ctx, prices, key)
			if err != nil {
				return fmt.Errorf("read recovered holding quote: %w", err)
			}
			snap.recovered[key] = quote
		}
	}
	return nil
}

// The successful live observation freezes the recovered amount for this round.
func (snap holdingSnapshots) recoveredQuote(ctx context.Context, prices priceobservations.Store, key holdingRecoveryKey) (*priceobservations.Observation, error) {
	task := snap.prices[key.instrument]
	candidates := []holdingSnapshot{task.shared}
	if key.provider == "okx" && key.class != "us_equity" {
		candidates = append(candidates, task.fallback)
	}
	for _, candidate := range candidates {
		if candidate.State != "succeeded" {
			continue
		}
		quote, err := prices.QuoteAtTarget(ctx, priceobservations.Key{
			Instrument: key.instrument, Scope: priceobservations.Scope(candidate.QuoteScope),
		}, *snap.target)
		if err != nil {
			return nil, err
		}
		if quote != nil && quote.Origin == priceobservations.Live {
			return quote, nil
		}
	}
	return nil, nil
}

func holdingPriceNotRequired(item holdings.Item, hasQuantity bool) bool {
	return (hasQuantity && item.Quantity.IsZero()) ||
		(item.Asset == "USD" && item.Class == "other" && (item.AssetKind == "" || item.AssetKind == "cash"))
}

func (snap holdingSnapshots) priceStatus(provider string, item holdings.Item, hasQuantity bool, h *valuation.Holding, recovered *priceobservations.Observation) holdingSnapshot {
	if holdingPriceNotRequired(item, hasQuantity) {
		return holdingSnapshot{State: "not_required"}
	}
	if snap.target == nil {
		if item.Price != nil && item.Value() != nil {
			return holdingSnapshot{State: "succeeded"}
		}
		return holdingSnapshot{State: "unknown"}
	}
	task := snap.prices[item.InstrumentKey(provider)]
	if provider == "okx" && item.Class != "us_equity" && task.fallback.State != "" {
		usedFallback := h != nil && h.PriceSource.TargetAt != nil && h.PriceSource.TargetAt.Equal(*snap.target) &&
			h.PriceSource.QuoteScope == task.fallback.QuoteScope
		if recovered != nil {
			usedFallback = recovered.Scope == priceobservations.OKXFallback
		}
		if task.shared.State != "succeeded" || usedFallback {
			return task.fallback
		}
	}
	if task.shared.State != "" {
		return task.shared
	}
	return holdingSnapshot{State: "not_collected", QuoteScope: string(priceobservations.Shared)}
}

func (snap holdingSnapshots) recordedValue(run Run, item holdings.Item) *decimal.Decimal {
	if snap.target == nil {
		return item.Value()
	}
	q := snap.quantity[[2]string{run.Account, run.Wallet}]
	if (q.State != "succeeded" && q.State != "partial") || q.ObservedAt == nil ||
		item.QuantityUnknown || item.ValuationBlockedReason != "" {
		return nil
	}
	if holdingPriceNotRequired(item, true) {
		return &item.Quantity
	}
	// 部分采集也能保留本批已核验的单行金额。
	if _, ok := run.Result.Quotes[item.Key]; ok {
		return item.Value()
	}
	return nil
}

func (snap holdingSnapshots) recoveryFor(run Run, provider string, item holdings.Item) *priceobservations.Observation {
	if snap.quantity[[2]string{run.Account, run.Wallet}].State != "succeeded" ||
		item.QuantityUnknown || item.ValuationBlockedReason != "" || holdingPriceNotRequired(item, true) {
		return nil
	}
	if snap.recordedValue(run, item) != nil {
		return nil
	}
	recovered := snap.recovered[holdingRecoveryKey{item.InstrumentKey(provider), provider, item.Class}]
	if recovered != nil && !priceAppliesToBalance(*recovered.Quote, item.Class, run.Result.ObservedAt) {
		return nil
	}
	return recovered
}

func (snap holdingSnapshots) apply(row map[string]any, run Run, provider string, item holdings.Item, observed bool, h *valuation.Holding) *decimal.Decimal {
	var recovered *priceobservations.Observation
	if observed && snap.independent {
		recovered = snap.recoveryFor(run, provider, item)
	}
	row["quantitySnapshot"] = snap.quantity[[2]string{run.Account, run.Wallet}]
	row["priceSnapshot"] = snap.priceStatus(provider, item, observed || h != nil && h.Quantity != nil, h, recovered)
	if h != nil {
		row["valuation"] = h
	}
	if !observed {
		return nil
	}
	if !snap.independent {
		return item.Value()
	}
	if recovered != nil {
		price := &recovered.Quote.Price
		row["price"] = holdingPriceEvidence(price, *recovered.Quote)
		item.Price = price
		return item.Value()
	}
	return snap.recordedValue(run, item)
}

func (snap holdingSnapshots) overview(batch Batch) holdings.LatestOverview {
	// Use the same recovered quotes as the rows without changing the recorded batch.
	batch.Runs = slices.Clone(batch.Runs)
	for i := range batch.Runs {
		run := &batch.Runs[i]
		provider := batch.accountMetadata(run.Account).Provider
		run.Result.Items = slices.Clone(run.Result.Items)
		recoveredReasons, missingReasons := make(map[string]bool), make(map[string]bool)
		for j := range run.Result.Items {
			item := &run.Result.Items[j]
			reason := collection.MissingPriceReason(item.Asset)
			if recovered := snap.recoveryFor(*run, provider, *item); recovered != nil {
				item.Price = &recovered.Quote.Price
				recoveredReasons[reason] = true
			} else if snap.recordedValue(*run, *item) == nil {
				missingReasons[reason] = true
			}
		}
		if len(recoveredReasons) > 0 && run.Reason != "" {
			reasons := slices.DeleteFunc(strings.Split(run.Reason, "；"), func(reason string) bool {
				return recoveredReasons[reason] && !missingReasons[reason]
			})
			run.Reason = joinReasons(reasons)
		}
	}
	return batch.Overview()
}

func (snap holdingSnapshots) carriedRows(run Run, provider, class string, actual map[string]bool) []map[string]any {
	rows := []map[string]any{}
	for _, h := range snap.valued[[2]string{run.Account, run.Wallet}] {
		if actual[h.Key] || (class != "" && class != h.Class) || h.Quantity == nil || !h.Present ||
			h.QuantitySource.ObservationID == "" || h.QuantitySource.ObservationID == run.BatchID {
			continue
		}
		item := holdings.Item{Key: h.Key, Asset: h.Asset, Class: h.Class, InstrumentID: h.InstrumentID,
			AssetKind: h.Kind, Market: h.Market, QuantityUnit: h.Unit, Quantity: *h.Quantity}
		row := map[string]any{"accountId": run.Account, "wallet": run.Wallet, "provider": provider, "itemKey": h.Key,
			"asset": h.Asset, "assetClass": h.Class, "underlyingSymbol": h.Symbol, "quantity": nil, "valueUsd": nil, "observedAt": nil,
			"components": map[string]string{}, "coverage": holdings.Coverage{Quality: "partial", Reasons: []string{}, Accounts: []string{run.Account}}}
		addAssetMetadata(row, item)
		snap.apply(row, run, provider, item, false, &h)
		rows = append(rows, row)
	}
	return rows
}

// holdingRowVersion binds the cursor to the ordered items and their returned evidence.
func holdingRowVersion(rows []map[string]any) (string, error) {
	hash := sha256.New()
	if err := json.NewEncoder(hash).Encode(rows); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func logHoldingSnapshotError(ctx context.Context, err error) {
	slog.WarnContext(ctx, "read holding snapshots failed", "reason", applog.FailureReason(err))
}
