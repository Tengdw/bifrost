ALTER TABLE bifrost.current_runs ADD COLUMN execution_finished_at timestamptz;

ALTER TABLE bifrost.collection_price_tasks
    ADD COLUMN diagnostic_retry_count integer,
    ADD COLUMN diagnostic_retry_reason text;

CREATE INDEX collection_failure_diagnostics_recent
    ON bifrost.price_observation_failures (target_at DESC, instrument, scope, origin)
    WHERE origin IN ('live', 'backfill');
