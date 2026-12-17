-- 一行表示旧工作区批次已原子转换。原始批次和人工估算继续保留。
CREATE TABLE bifrost.historical_snapshot_batches (
    batch_id uuid PRIMARY KEY,
    target_at timestamptz NOT NULL,
    day_close_at timestamptz,
    accounts jsonb NOT NULL,
    expected_scopes jsonb NOT NULL
);
