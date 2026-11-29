ALTER TABLE bifrost.precision_configs
    ADD COLUMN ignored_assets text[] NOT NULL DEFAULT '{}';

UPDATE bifrost.precision_configs
SET ignored_assets = ARRAY['ANC', 'ETHW', 'MONKY']
WHERE exchange = 'binance';
