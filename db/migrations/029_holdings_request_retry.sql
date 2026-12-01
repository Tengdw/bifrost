ALTER TABLE bifrost.current_runs
 ADD COLUMN retry_count integer NOT NULL DEFAULT 0 CHECK (retry_count BETWEEN 0 AND 2),
 ADD COLUMN retry_reason text;

CREATE INDEX current_runs_running ON bifrost.current_runs(batch_id) WHERE state='running';

CREATE TABLE bifrost.holdings_exchange_bans (
 scope text PRIMARY KEY,
 blocked_until timestamptz NOT NULL
);
