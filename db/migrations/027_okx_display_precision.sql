INSERT INTO bifrost.precision_configs(exchange, cash_digits, holding_quote_preference)
VALUES ('okx', '{"USD":2,"USDT":2,"USDC":2}', ARRAY['USDT','USDC','USD','BTC','ETH']);

-- OKX 行情规则首次由只读调度器发布。空目录期间仍可读取现金展示精度。
INSERT INTO bifrost.precision_markets(exchange, market, rules)
SELECT 'okx', market, '{}'::jsonb
FROM unnest(ARRAY['spot','margin','swap','futures','option']) AS catalog(market);
