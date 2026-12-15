-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '30min';

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS accounts_tenant_external_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS accounts_tenant_external_idx ON accounts (tenant_id, external_id) WHERE external_id IS NOT NULL;

RESET statement_timeout;
RESET lock_timeout;
