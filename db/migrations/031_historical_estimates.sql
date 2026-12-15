-- 估算与实采分开，两个批次标明核对过的缺口边界。
CREATE TABLE bifrost.historical_estimates (
    estimated_at timestamptz NOT NULL,
    origin_batch uuid NOT NULL,
    resume_batch uuid NOT NULL,
    account_id uuid NOT NULL,
    wallet text NOT NULL,
    item_key text NOT NULL,
    asset text NOT NULL,
    quantity numeric NOT NULL,
    price_usd numeric NOT NULL CHECK (price_usd > 0),
    estimated_usd numeric NOT NULL CHECK (estimated_usd = quantity * price_usd),
    quantity_basis text NOT NULL,
    price_basis text NOT NULL,
    PRIMARY KEY (estimated_at, account_id, wallet, item_key),
    CHECK (origin_batch <> resume_batch)
);
