ALTER TABLE bifrost.price_observations ADD COLUMN source_session TEXT
    CHECK (source_session IN ('regular', 'pre_market', 'post_market', 'overnight'));
