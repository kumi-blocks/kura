-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- reason: contract of 00011, which built this unique with tenant_id first; no query names the constraint, and the drop takes only a short lock on the parent and its partitions
-- squawk-ignore ban-drop-constraint
ALTER TABLE entries DROP CONSTRAINT entries_transaction_id_seq_created_at_key;

-- reason: contract of 00011, which built this unique with tenant_id first; no query names the constraint, and the drop takes only a short lock on the parent and its partitions
-- squawk-ignore ban-drop-constraint
ALTER TABLE operations DROP CONSTRAINT operations_account_id_asset_code_balance_key_balance_versio_key;
