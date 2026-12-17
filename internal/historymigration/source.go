// Package historymigration converts and verifies the original workspace observations.
package historymigration

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"bifrost/internal/collection"
	"bifrost/internal/current"
	"bifrost/internal/holdings"
	"bifrost/internal/quantity"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

type BatchRef struct {
	ID       string    `json:"batchId"`
	TargetAt time.Time `json:"targetAt"`
}

type legacyBatch struct {
	BatchRef
	DayClose *time.Time
	Accounts []string
	Plan     map[string]current.AccountMetadata
	Runs     []*legacyRun
}

type legacyRun struct {
	Scope    quantity.Scope
	Observed *time.Time
	State    string
	Reason   string
	Complete bool
	Metadata collection.Result
	Items    []legacyItem
}

type legacyItem struct {
	quantity.Holding
	Quote                        *collection.Quote
	Price, Value, LocalPrice, FX *decimal.Decimal
	Currency, FXSource           string
	FXAt                         *time.Time
}

func loadBatch(ctx context.Context, tx pgx.Tx, ref BatchRef) (legacyBatch, error) {
	b := legacyBatch{BatchRef: ref}
	var expected []byte
	if err := tx.QueryRow(ctx, `SELECT day_close_at,accounts,expected_scopes
		FROM bifrost.current_batches WHERE id=$1`, ref.ID).Scan(&b.DayClose, &b.Accounts, &expected); err != nil {
		return b, err
	}
	b.Plan = make(map[string]current.AccountMetadata)
	if len(expected) == 0 {
		for _, account := range b.Accounts {
			b.Plan[account] = current.AccountMetadata{Provider: "binance", Scopes: holdings.WalletNames}
		}
	} else if err := json.Unmarshal(expected, &b.Plan); err != nil {
		return b, fmt.Errorf("decode historical scope plan: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT r.account_id::text,r.wallet,r.observed_at,r.state,
		coalesce(r.reason,''),r.quantity_complete,coalesce(r.payload,'{}'::jsonb),coalesce(a.provider,'')
		FROM bifrost.current_runs r LEFT JOIN bifrost.accounts a ON a.id=r.account_id
		WHERE r.batch_id=$1 ORDER BY r.account_id,r.wallet`, ref.ID)
	if err != nil {
		return b, err
	}
	runs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*legacyRun, error) {
		var run legacyRun
		var owner string
		err := row.Scan(&run.Scope.AccountID, &run.Scope.Wallet, &run.Observed, &run.State,
			&run.Reason, &run.Complete, &run.Metadata, &owner)
		if err != nil {
			return nil, err
		}
		run.Scope.Provider = b.Plan[run.Scope.AccountID].Provider
		if run.Scope.Provider == "" {
			run.Scope.Provider = owner
		}
		if owner == "" || run.Scope.Provider != owner {
			return nil, fmt.Errorf("account provider mismatch for %s/%s", run.Scope.AccountID, run.Scope.Wallet)
		}
		return &run, nil
	})
	if err != nil {
		return b, err
	}
	b.Runs = runs
	index := make(map[[2]string]*legacyRun, len(runs))
	for _, run := range runs {
		index[[2]string{run.Scope.AccountID, run.Scope.Wallet}] = run
	}
	if err := loadItems(ctx, tx, ref.ID, index); err != nil {
		return b, err
	}
	return b, loadPositions(ctx, tx, ref.ID, index)
}

func loadItems(ctx context.Context, tx pgx.Tx, batchID string, runs map[[2]string]*legacyRun) error {
	rows, err := tx.Query(ctx, `SELECT account_id::text,wallet,item_key,asset,asset_class,underlying_symbol,
		quantity::text,coalesce(asset_kind,''),coalesce(instrument_id,''),coalesce(market,''),coalesce(quantity_unit,''),
		price_usd::text,usd_value::text,quote_info,coalesce(quote_currency,''),price_local::text,
		usd_exchange_rate::text,coalesce(fx_source,''),fx_priced_at
		FROM bifrost.current_items WHERE batch_id=$1 ORDER BY account_id,wallet,item_key`, batchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key [2]string
		var i legacyItem
		if err := rows.Scan(&key[0], &key[1], &i.Key, &i.Asset, &i.Class, &i.Symbol, &i.Quantity,
			&i.Kind, &i.InstrumentID, &i.Market, &i.Unit, &i.Price, &i.Value, &i.Quote,
			&i.Currency, &i.LocalPrice, &i.FX, &i.FXSource, &i.FXAt); err != nil {
			return err
		}
		run := runs[key]
		if run == nil {
			return fmt.Errorf("holding without original wallet run for %s/%s", key[0], key[1])
		}
		run.Items = append(run.Items, i)
	}
	return rows.Err()
}

func loadPositions(ctx context.Context, tx pgx.Tx, batchID string, runs map[[2]string]*legacyRun) error {
	rows, err := tx.Query(ctx, `SELECT account_id::text,wallet,symbol,side,quantity::text,margin_asset,
		coalesce(entry_price::text,''),coalesce(mark_price::text,''),coalesce(unrealized::text,''),
		coalesce(notional::text,''),position_id,margin_mode,coalesce(quantity_unit,'')
		FROM bifrost.current_positions WHERE batch_id=$1 ORDER BY account_id,wallet,symbol,side,margin_mode,position_id`, batchID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key [2]string
		var p collection.Position
		if err := rows.Scan(&key[0], &key[1], &p.Symbol, &p.Side, &p.Quantity, &p.MarginAsset, &p.EntryPrice,
			&p.MarkPrice, &p.Unrealized, &p.Notional, &p.PositionID, &p.MarginMode, &p.QuantityUnit); err != nil {
			return err
		}
		run := runs[key]
		if run == nil {
			return fmt.Errorf("position without original wallet run for %s/%s", key[0], key[1])
		}
		run.Metadata.Positions = append(run.Metadata.Positions, p)
	}
	return rows.Err()
}

func (r legacyRun) observation(ref BatchRef) (quantity.Observation, error) {
	// 与独立实采共用刻钟目标，同一刻钟内按实际观察时间排列确认。
	// 原批次请求时间仍用于批次核对和报价定位。
	o := quantity.Observation{Attempt: quantity.Attempt{
		ID: ref.ID, TargetAt: ref.TargetAt.Truncate(15 * time.Minute), ObservedAt: r.Observed, Reason: r.Reason,
	}}
	if o.ObservedAt == nil && !r.Metadata.ObservedAt.IsZero() {
		o.ObservedAt = &r.Metadata.ObservedAt
	}
	switch r.State {
	case "failed":
		o.State = quantity.Failed
	case "interrupted":
		o.State = quantity.Interrupted
	case "succeeded", "partial":
		o.State = quantity.Partial
		// quantity_complete 添加前仅在结果元数据保留成功或纯缺价证据。
		legacyComplete := r.Metadata.Complete || r.State == "succeeded"
		if r.Metadata.QuantityComplete != nil {
			legacyComplete = *r.Metadata.QuantityComplete
		} else if len(r.Metadata.Reasons) != 0 {
			legacyComplete = !slices.ContainsFunc(r.Metadata.Reasons, func(reason string) bool {
				return !strings.Contains(reason, "缺少合格 USD 报价")
			})
		}
		if o.ObservedAt != nil && (r.Complete || legacyComplete) && r.Reason != "观察超出批次 2 分钟窗口" {
			o.State = quantity.Complete
			o.Facts = quantity.WalletFacts{Components: r.Metadata.Components, Positions: r.Metadata.Positions,
				Mode: r.Metadata.Mode, PositionReason: r.Metadata.PositionReason}
			for _, i := range r.Items {
				o.Holdings = append(o.Holdings, i.Holding)
			}
		}
	default:
		return o, fmt.Errorf("unsupported historical wallet state for %s/%s", r.Scope.AccountID, r.Scope.Wallet)
	}
	return o, nil
}
