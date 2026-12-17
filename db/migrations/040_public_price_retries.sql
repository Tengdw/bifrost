ALTER TABLE bifrost.collection_price_tasks
    ADD COLUMN okx_retry_count integer CHECK (okx_retry_count >= 0),
    ADD COLUMN okx_retry_reason text;
