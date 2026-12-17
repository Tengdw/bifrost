ALTER TABLE bifrost.collection_price_tasks
    DROP CONSTRAINT collection_price_tasks_okx_fallback_state_check,
    ADD CHECK (okx_fallback_state IN ('running', 'succeeded', 'failed', 'interrupted')),
    ADD COLUMN okx_claim_id uuid,
    ADD COLUMN okx_started_at timestamptz,
    ADD COLUMN okx_finished_at timestamptz;
