CREATE TABLE bifrost.price_observations (
    instrument TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (scope IN ('shared', 'okx_usdt_fallback')),
    target_at TIMESTAMPTZ NOT NULL,
    attempted_at TIMESTAMPTZ,
    origin TEXT NOT NULL CHECK (origin IN ('live', 'legacy', 'backfill')),
    source TEXT NOT NULL,
    path TEXT,
    market TEXT,
    quote_currency TEXT,
    reference_price NUMERIC NOT NULL CHECK (reference_price > 0),
    market_at TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ,
    fx_currency TEXT,
    fx_rate NUMERIC CHECK (fx_rate > 0),
    fx_source TEXT,
    fx_market TEXT,
    fx_market_at TIMESTAMPTZ,
    fx_received_at TIMESTAMPTZ,
    inverse BOOLEAN NOT NULL,
    trading_day TEXT,
    market_open BOOLEAN NOT NULL,
    verified_close BOOLEAN NOT NULL,
    PRIMARY KEY (instrument, scope, target_at)
);

CREATE TABLE bifrost.price_observation_failures (
    instrument TEXT NOT NULL,
    scope TEXT NOT NULL CHECK (scope IN ('shared', 'okx_usdt_fallback')),
    target_at TIMESTAMPTZ NOT NULL,
    attempted_at TIMESTAMPTZ,
    origin TEXT NOT NULL CHECK (origin IN ('live', 'legacy', 'backfill')),
    reason TEXT NOT NULL,
    PRIMARY KEY (instrument, scope, target_at, origin)
);
