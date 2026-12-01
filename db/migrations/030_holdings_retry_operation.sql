ALTER TABLE bifrost.current_runs
 ADD COLUMN retry_stage text,
 ADD COLUMN retry_page integer CHECK (retry_page >= 1);
