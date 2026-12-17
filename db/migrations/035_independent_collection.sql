ALTER TABLE bifrost.current_batches ADD COLUMN IF NOT EXISTS target_at timestamptz;

ALTER TABLE bifrost.current_runs ADD COLUMN IF NOT EXISTS quantity_started_at timestamptz;

CREATE TABLE IF NOT EXISTS bifrost.scheduled_wallet_attempts (
    target_at timestamptz NOT NULL,
    account_id uuid NOT NULL,
    provider text NOT NULL,
    wallet text NOT NULL,
    batch_id uuid NOT NULL,
    PRIMARY KEY (target_at, account_id, provider, wallet)
);

CREATE TABLE IF NOT EXISTS bifrost.collection_price_tasks (
    target_at timestamptz NOT NULL,
    instrument text NOT NULL,
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    state text NOT NULL CHECK (state IN ('running', 'succeeded', 'failed', 'interrupted')),
    reason text,
    okx_fallback_state text CHECK (okx_fallback_state IN ('succeeded', 'failed')),
    okx_fallback_reason text,
    PRIMARY KEY (target_at, instrument)
);
