package current

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"time"

	"bifrost/internal/applog"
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
	target    *time.Time
	wallets   []holdingWalletSnapshot
	quantity  map[[2]string]holdingSnapshot
	prices    map[string]holdingPriceTask
	valued    map[[2]string][]valuation.Holding
	recovered map[holdingRecoveryKey]*priceobservations.Observation
}

func (s *Service) readHoldingSnapshots(ctx context.Context, b Batch, wallet string) (holdingSnapshots, error) {
	result := holdingSnapshots{target: b.TargetAt, wallets: []holdingWalletSnapshot{}, quantity: make(map[[2]string]holdingSnapshot),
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
			return result.readRecoveredQuotes(ctx, tx, b, wallet, asOf)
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
func (snap *holdingSnapshots) readRecoveredQuotes(ctx context.Context, tx pgx.Tx, batch Batch, wallet string, asOf time.Time) error {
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
			task := snap.prices[key.instrument]
			_, checked := snap.recovered[key]
			if checked || (task.shared.State != "succeeded" && (provider != "okx" || task.fallback.State != "succeeded")) {
				continue
			}
			quote, err := prices.QuoteAt(ctx, key.instrument, provider, item.Class, *snap.target, asOf)
			if err != nil {
				return fmt.Errorf("read recovered holding quote: %w", err)
			}
			if quote != nil && (quote.Origin != priceobservations.Live || !quote.TargetAt.Equal(*snap.target)) {
				quote = nil
			}
			snap.recovered[key] = quote
		}
	}
	return nil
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

func (snap holdingSnapshots) apply(row map[string]any, run Run, provider string, item holdings.Item, observed bool, h *valuation.Holding) *decimal.Decimal {
	q := snap.quantity[[2]string{run.Account, run.Wallet}]
	recovered := snap.recovered[holdingRecoveryKey{item.InstrumentKey(provider), provider, item.Class}]
	if !observed {
		recovered = nil
	}
	price := snap.priceStatus(provider, item, observed || h != nil && h.Quantity != nil, h, recovered)
	row["quantitySnapshot"], row["priceSnapshot"] = q, price
	if h != nil {
		row["valuation"] = h
	}
	if snap.target == nil {
		return item.Value()
	}
	if !observed || q.State != "succeeded" || item.QuantityUnknown || item.ValuationBlockedReason != "" {
		return nil
	}
	if price.State == "not_required" {
		return &item.Quantity
	}
	// 原批次已有核验报价时，严格金额由该批的数量和单价确定。
	if _, ok := run.Result.Quotes[item.Key]; ok {
		if value := item.Value(); value != nil {
			return value
		}
	}
	if price.State == "succeeded" && recovered != nil && string(recovered.Scope) == price.QuoteScope {
		value := item.Quantity.Mul(recovered.Quote.Price)
		return &value
	}
	return nil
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

// holdingRowVersion binds the cursor to ordered holdings and their carried quantity observations.
func holdingRowVersion(rows []map[string]any) string {
	hash := sha256.New()
	for _, row := range rows {
		var carriedID string
		if row["quantity"] == nil {
			if holding, ok := row["valuation"].(*valuation.Holding); ok {
				carriedID = holding.QuantitySource.ObservationID
			}
		}
		fmt.Fprintf(hash, "%q %q %q %q\n", row["accountId"], row["wallet"], row["itemKey"], carriedID)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func logHoldingSnapshotError(ctx context.Context, err error) {
	slog.WarnContext(ctx, "read holding snapshots failed", "reason", applog.FailureReason(err))
}
