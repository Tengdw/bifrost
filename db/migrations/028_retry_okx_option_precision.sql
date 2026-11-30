-- 已失败但尚无快照的期权目录用修正后的标的查询立即重试。
UPDATE bifrost.precision_markets
SET retry_at = NULL
WHERE exchange = 'okx' AND market = 'option' AND rules = '{}'::jsonb AND refreshed_at IS NULL;
