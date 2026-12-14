-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- reason: contract of 00003_account_display_name; no running binary, nor the rollback one, reads accounts.name
-- squawk-ignore ban-drop-column
ALTER TABLE accounts DROP COLUMN name;
