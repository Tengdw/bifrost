ALTER TABLE bifrost.price_observations ADD COLUMN equity_fallback TEXT
    CHECK (equity_fallback IN ('market_closed', 'session_no_trades'));
