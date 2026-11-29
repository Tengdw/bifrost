UPDATE bifrost.precision_configs
SET ignored_assets = array_append(ignored_assets, 'SNS')
WHERE exchange = 'binance' AND NOT ('SNS' = ANY(ignored_assets));
