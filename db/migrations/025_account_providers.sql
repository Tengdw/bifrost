ALTER TABLE bifrost.accounts RENAME COLUMN exchange TO provider;
ALTER TABLE bifrost.accounts RENAME COLUMN exchange_uid TO external_account_id;

ALTER TABLE bifrost.accounts
 DROP CONSTRAINT accounts_exchange_uid_key,
 ADD UNIQUE (provider, external_account_id);
