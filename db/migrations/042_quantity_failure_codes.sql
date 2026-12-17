ALTER TABLE bifrost.quantity_observations
    ADD COLUMN failure_codes TEXT[] NOT NULL DEFAULT '{}';
