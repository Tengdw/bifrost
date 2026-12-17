-- 保留 23:45 原实采，即使其中的市场时间超出历史估值截止时间。
ALTER TABLE bifrost.price_observations DROP CONSTRAINT price_observations_pkey;
CREATE UNIQUE INDEX price_observation_basis_key
    ON bifrost.price_observations (instrument, scope, target_at, (origin = 'backfill'));

ALTER TABLE bifrost.price_observation_failures
    ADD COLUMN next_backfill_at timestamptz;
