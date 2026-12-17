package current

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"bifrost/internal/applog"
	"bifrost/internal/holdingrequest"
	"bifrost/internal/holdings"
	"bifrost/internal/priceobservations"
	"bifrost/internal/valuation"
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

type holdingSnapshots struct {
	target   *time.Time
	wallets  []holdingWalletSnapshot
	quantity map[[2]string]holdingSnapshot
	prices   map[string]holdingPriceTask
	valued   map[[2]string][]valuation.Holding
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
		status := collectionObservations{BatchID: b.ID}
		if err := s.readQuantityStatuses(ctx, &status); err != nil {
			return result, fmt.Errorf("read holding quantity observations: %w", err)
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
	}
	var scopes []valuation.AccountScope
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
			}
			result.wallets = append(result.wallets, holdingWalletSnapshot{account, name, state})
		}
		if _, included := b.Expected[account]; included && len(meta.Scopes) != 0 {
			scopes = append(scopes, valuation.AccountScope{AccountID: account, Provider: meta.Provider, Wallets: meta.Scopes})
		}
	}
	if b.TargetAt == nil || len(scopes) == 0 {
		return result, nil
	}
	if err := s.readHoldingPriceTasks(ctx, &result); err != nil {
		return result, fmt.Errorf("read holding price tasks: %w", err)
	}
	asOf := s.now()
	if next := b.TargetAt.Add(collectionInterval); asOf.After(next) {
		asOf = next
	}
	if asOf.Before(*b.TargetAt) {
		asOf = *b.TargetAt
	}
	valued, err := s.ValuationAt(ctx, valuation.Request{TargetAt: *b.TargetAt, AsOf: asOf, Scopes: scopes})
	if err != nil {
		return result, err
	}
	for _, account := range valued.Accounts {
		for _, group := range account.Wallets {
			result.valued[[2]string{account.AccountID, group.Wallet}] = group.Holdings
		}
	}
	return result, nil
}

func (s *Service) readHoldingPriceTasks(ctx context.Context, result *holdingSnapshots) error {
	rows, err := s.pool.Query(ctx, `SELECT instrument,state,COALESCE(reason,''),COALESCE(okx_fallback_state,''),COALESCE(okx_fallback_reason,'')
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
		task.shared.Reason, task.fallback.Reason = holdingPriceReason(task.shared.Reason), holdingPriceReason(task.fallback.Reason)
		result.prices[instrument] = task
	}
	return rows.Err()
}

func holdingPriceReason(reason string) string {
	switch priceobservations.Reason(reason) {
	case priceobservations.LegacyMissingUSD, priceobservations.MissingQuote, priceobservations.MissingFX,
		priceobservations.MissingEquity, priceobservations.SourceFailed, priceobservations.TimedOut:
		return reason
	}
	if reason == "price_write_failed" {
		return reason
	}
	return ""
}

func (snap holdingSnapshots) priceStatus(provider string, item holdings.Item, hasQuantity bool, h *valuation.Holding) holdingSnapshot {
	if (hasQuantity && item.Quantity.IsZero()) || (item.Asset == "USD" && item.Class == "other" && (item.AssetKind == "" || item.AssetKind == "cash")) {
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
		if task.shared.State != "succeeded" || usedFallback {
			return task.fallback
		}
	}
	if task.shared.State != "" {
		return task.shared
	}
	return holdingSnapshot{State: "not_collected", QuoteScope: string(priceobservations.Shared)}
}

func (snap holdingSnapshots) apply(row map[string]any, run Run, provider string, item holdings.Item, observed bool, h *valuation.Holding) {
	q := snap.quantity[[2]string{run.Account, run.Wallet}]
	price := snap.priceStatus(provider, item, observed || h != nil && h.Quantity != nil, h)
	row["quantitySnapshot"], row["priceSnapshot"] = q, price
	if h != nil {
		row["valuation"] = h
	}
	if snap.target == nil {
		return
	}
	// 同批原始报价仍可展开核对。明细金额仅采用本轮合格的独立实采。
	row["valueUsd"] = nil
	if !observed || q.State != "succeeded" {
		return
	}
	if price.State == "not_required" {
		row["valueUsd"] = item.Quantity
	} else if price.State == "succeeded" && h != nil && h.UnitUSD != nil && h.PriceSource.Origin == string(priceobservations.Live) &&
		h.PriceSource.TargetAt != nil && h.PriceSource.TargetAt.Equal(*snap.target) && h.PriceSource.QuoteScope == price.QuoteScope {
		row["valueUsd"] = item.Quantity.Mul(*h.UnitUSD)
	} else if price.State == "succeeded" && item.Class == "us_equity" {
		// 美股仅使用共享报价。盘中价后来失效时，保留本批余额观察时已核对并冻结的金额。
		if _, ok := run.Result.Quotes[item.Key]; ok {
			row["valueUsd"] = item.Value()
		}
	}
}

func (snap holdingSnapshots) carriedRows(run Run, provider, class string, actual map[string]bool) []map[string]any {
	rows := []map[string]any{}
	for _, h := range snap.valued[[2]string{run.Account, run.Wallet}] {
		if actual[h.Key] || (class != "" && class != h.Class) || h.Quantity == nil || !h.Present ||
			h.QuantitySource.ObservationID == run.BatchID || h.QuantitySource.TargetAt == nil || !h.QuantitySource.TargetAt.Before(*snap.target) {
			continue
		}
		item := holdings.Item{Key: h.Key, Asset: h.Asset, Class: h.Class, InstrumentID: h.InstrumentID,
			AssetKind: h.Kind, Market: h.Market, QuantityUnit: h.Unit, Quantity: *h.Quantity}
		row := map[string]any{"accountId": run.Account, "wallet": run.Wallet, "provider": provider, "itemKey": h.Key,
			"asset": h.Asset, "assetClass": h.Class, "underlyingSymbol": h.Symbol, "quantity": nil, "observedAt": nil,
			"components": map[string]string{}, "coverage": holdings.Coverage{Quality: "partial", Reasons: []string{}, Accounts: []string{run.Account}}}
		addAssetMetadata(row, item)
		snap.apply(row, run, provider, item, false, &h)
		rows = append(rows, row)
	}
	return rows
}

func logHoldingSnapshotError(ctx context.Context, err error) {
	slog.WarnContext(ctx, "read holding snapshots failed", "reason", applog.FailureReason(err))
}
