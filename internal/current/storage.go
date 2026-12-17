package current

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"bifrost/internal/collection"
	"bifrost/internal/holdings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

func decimalText(v *decimal.Decimal) any {
	if v == nil {
		return nil
	}
	return v.String()
}
func (s *Service) saveResult(ctx context.Context, t Task, state, reason string, r collection.Result) error {
	if state == "failed" || state == "interrupted" {
		r = collection.Result{}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if state != "failed" && state != "interrupted" {
			var enabled bool
			if err := tx.QueryRow(ctx, "SELECT disabled_at IS NULL AND enabled_from<=$2 FROM bifrost.accounts WHERE id=$1 FOR SHARE", t.Account, r.ObservedAt).Scan(&enabled); err != nil {
				return fmt.Errorf("verify observed account: %w", err)
			}
			if !enabled {
				return fmt.Errorf("observed account disabled")
			}
		}
		metadata := r
		metadata.Items = nil
		metadata.Positions = nil
		metadata.Quotes = nil
		payload, err := json.Marshal(metadata)
		if err != nil {
			return err
		}
		for _, i := range r.Items {
			if i.Wallet != "" && i.Wallet != t.Wallet {
				return fmt.Errorf("holding scope %q does not match collection scope %q", i.Wallet, t.Wallet)
			}
			var info []byte
			var bid, ask any
			if q, ok := r.Quotes[i.Key]; ok {
				metadata := q
				metadata.Price = decimal.Zero
				metadata.BidPrice = nil
				metadata.AskPrice = nil
				info, err = json.Marshal(metadata)
				if err != nil {
					return err
				}
				bid = decimalText(q.BidPrice)
				ask = decimalText(q.AskPrice)
			}
			if _, err = tx.Exec(ctx, `INSERT INTO bifrost.current_items(
				batch_id,account_id,wallet,item_key,asset,asset_class,underlying_symbol,quantity,
				usd_value,price_usd,price_bid,price_ask,quote_info,asset_kind,instrument_id,market,
				quantity_unit,quote_currency,price_local,usd_exchange_rate,fx_source,fx_priced_at
			) VALUES($1,$2,$3,$4,$5,$6,$7,$8::text::numeric,$9::text::numeric,$10::text::numeric,
				$11::text::numeric,$12::text::numeric,$13,$14,$15,$16,$17,$18,$19::text::numeric,
				$20::text::numeric,$21,$22)`, t.Batch, t.Account, t.Wallet, i.Key, i.Asset, i.Class, i.Symbol,
				i.Quantity.String(), decimalText(i.Value()), decimalText(i.Price), bid, ask, info, optional(i.AssetKind),
				optional(i.InstrumentID), optional(i.Market), optional(i.QuantityUnit), optional(i.QuoteCurrency),
				decimalText(i.LocalPrice), decimalText(i.USDExchangeRate), optional(i.FXSource), i.FXPricedAt); err != nil {
				return fmt.Errorf("save holding: %w", err)
			}
		}
		for _, p := range r.Positions {
			if _, err = tx.Exec(ctx, `INSERT INTO bifrost.current_positions(
				batch_id,account_id,wallet,symbol,side,quantity,margin_asset,entry_price,mark_price,
				unrealized,notional,position_id,margin_mode,quantity_unit
			) VALUES($1,$2,$3,$4,$5,$6::text::numeric,$7,$8::text::numeric,$9::text::numeric,
				$10::text::numeric,$11::text::numeric,$12,$13,$14)`, t.Batch, t.Account, t.Wallet,
				p.Symbol, p.Side, p.Quantity, p.MarginAsset, optional(p.EntryPrice), optional(p.MarkPrice),
				optional(p.Unrealized), optional(p.Notional), p.PositionID, p.MarginMode, optional(p.QuantityUnit)); err != nil {
				return fmt.Errorf("save position: %w", err)
			}
		}
		var observedAt any
		if !r.ObservedAt.IsZero() {
			observedAt = r.ObservedAt
		}
		tag, err := tx.Exec(ctx, `UPDATE bifrost.current_runs SET state=$4,reason=$5,observed_at=$6,payload=$7,execution_finished_at=clock_timestamp(),
			quantity_complete=$8,retry_count=$9,retry_reason=$10,retry_stage=$11,retry_page=$12,
			quantity_started_at=COALESCE(quantity_started_at,$13) WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 AND state='running'`,
			t.Batch, t.Account, t.Wallet, state, reason, observedAt, payload, usableQuantity(state, reason, r),
			t.RetryCount, t.RetryReason, t.RetryStage, t.RetryPage, t.executionStartedAt)
		if err == nil && tag.RowsAffected() == 0 {
			return errors.New("wallet run is no longer active")
		}
		return err
	})
}
func (s *Service) loadResult(ctx context.Context, batch string, r *Run) error {
	if err := s.loadItems(ctx, batch, r); err != nil {
		return err
	}
	positions, err := s.pool.Query(ctx, `SELECT symbol,side,quantity::text,margin_asset,
		COALESCE(entry_price::text,''),COALESCE(mark_price::text,''),COALESCE(unrealized::text,''),
		COALESCE(notional::text,''),position_id,margin_mode,COALESCE(quantity_unit,'')
		FROM bifrost.current_positions WHERE batch_id=$1 AND account_id=$2 AND wallet=$3
		ORDER BY symbol,side,margin_mode,position_id`, batch, r.Account, r.Wallet)
	if err != nil {
		return err
	}
	defer positions.Close()
	for positions.Next() {
		var p collection.Position
		if err = positions.Scan(&p.Symbol, &p.Side, &p.Quantity, &p.MarginAsset, &p.EntryPrice, &p.MarkPrice,
			&p.Unrealized, &p.Notional, &p.PositionID, &p.MarginMode, &p.QuantityUnit); err != nil {
			return err
		}
		r.Result.Positions = append(r.Result.Positions, p)
	}
	return positions.Err()
}

func (s *Service) loadItems(ctx context.Context, batch string, r *Run) error {
	rows, err := s.pool.Query(ctx, `SELECT item_key,asset,asset_class,underlying_symbol,quantity::text,
		price_usd::text,price_bid::text,price_ask::text,quote_info,COALESCE(asset_kind,''),
		COALESCE(instrument_id,''),COALESCE(market,''),COALESCE(quantity_unit,''),COALESCE(quote_currency,''),
		price_local::text,usd_exchange_rate::text,COALESCE(fx_source,''),fx_priced_at
		FROM bifrost.current_items WHERE batch_id=$1 AND account_id=$2 AND wallet=$3 ORDER BY item_key`, batch, r.Account, r.Wallet)
	if err != nil {
		return err
	}
	defer rows.Close()
	r.Result.Quotes = map[string]collection.Quote{}
	for rows.Next() {
		var i holdings.Item
		var qty string
		var price, bid, ask, local, rate *string
		var info []byte
		i.Wallet = r.Wallet
		if err := rows.Scan(&i.Key, &i.Asset, &i.Class, &i.Symbol, &qty, &price, &bid, &ask, &info,
			&i.AssetKind, &i.InstrumentID, &i.Market, &i.QuantityUnit, &i.QuoteCurrency,
			&local, &rate, &i.FXSource, &i.FXPricedAt); err != nil {
			return err
		}
		i.Quantity, err = decimal.NewFromString(qty)
		if err != nil {
			return err
		}
		if i.Price, err = parseDecimal(price); err != nil {
			return err
		}
		if i.LocalPrice, err = parseDecimal(local); err != nil {
			return err
		}
		if i.USDExchangeRate, err = parseDecimal(rate); err != nil {
			return err
		}
		if len(info) > 0 {
			var q collection.Quote
			if err = json.Unmarshal(info, &q); err != nil {
				return err
			}
			if i.Price != nil {
				q.Price = *i.Price
			}
			if q.BidPrice, err = parseDecimal(bid); err != nil {
				return err
			}
			if q.AskPrice, err = parseDecimal(ask); err != nil {
				return err
			}
			r.Result.Quotes[i.Key] = q
		}
		i.ValuationBlockedReason = r.Result.Components[i.Key]["valuationBlockedReason"]
		r.Result.Items = append(r.Result.Items, i)
	}
	return rows.Err()
}

func parseDecimal(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// staleRun 仅读取早于目标批次的成功观察，旧值与当前金额分开返回。
func (s *Service) staleRun(ctx context.Context, b Batch, run Run) (*Run, error) {
	old := Run{Account: run.Account, Wallet: run.Wallet}
	var raw []byte
	err := s.pool.QueryRow(ctx, "SELECT r.batch_id::text,r.state,COALESCE(r.reason,''),r.payload FROM bifrost.current_runs r JOIN bifrost.current_batches b ON b.id=r.batch_id WHERE r.account_id=$1 AND r.wallet=$2 AND r.state='succeeded' AND b.requested_at<$3 ORDER BY b.requested_at DESC LIMIT 1", run.Account, run.Wallet, b.At).Scan(&old.BatchID, &old.State, &old.Reason, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &old.Result); err != nil {
		return nil, err
	}
	if err = s.loadResult(ctx, old.BatchID, &old); err != nil {
		return nil, err
	}
	return &old, nil
}
