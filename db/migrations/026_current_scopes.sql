-- wallet 标识保留，含义扩展为账号内独立采集和核对的资产范围。
-- NULL 表示迁移前采用固定四钱包口径的批次。
ALTER TABLE bifrost.current_batches ADD COLUMN expected_scopes jsonb;

ALTER TABLE bifrost.current_items
 ADD COLUMN asset_kind text,
 ADD COLUMN instrument_id text,
 ADD COLUMN market text,
 ADD COLUMN quantity_unit text,
 ADD COLUMN quote_currency text,
 ADD COLUMN price_local numeric,
 ADD COLUMN usd_exchange_rate numeric,
 ADD COLUMN fx_source text,
 ADD COLUMN fx_priced_at timestamptz;

ALTER TABLE bifrost.current_positions
 DROP CONSTRAINT current_positions_pkey,
 ADD COLUMN position_id text NOT NULL DEFAULT '',
 ADD COLUMN margin_mode text NOT NULL DEFAULT '',
 ADD COLUMN quantity_unit text,
 ALTER COLUMN entry_price DROP NOT NULL,
 ALTER COLUMN mark_price DROP NOT NULL,
 ALTER COLUMN unrealized DROP NOT NULL,
 ALTER COLUMN notional DROP NOT NULL,
 ADD PRIMARY KEY (batch_id,account_id,wallet,symbol,side,margin_mode,position_id);
