-- +goose NO TRANSACTION
-- +goose Up
SET lock_timeout = '5s';
SET statement_timeout = '30min';

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS transactions_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS transactions_tenant_id_idx ON transactions (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS holds_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS holds_tenant_id_idx ON holds (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS scheduled_transactions_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS scheduled_transactions_tenant_id_idx ON scheduled_transactions (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS ledgers_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ledgers_tenant_id_idx ON ledgers (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS assets_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS assets_tenant_id_idx ON assets (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS accounts_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS accounts_tenant_id_idx ON accounts (tenant_id, id);

-- reason: goose runs this file outside a transaction (NO TRANSACTION); it clears an invalid index a failed build left behind
-- squawk-ignore ban-concurrent-index-creation-in-transaction
DROP INDEX CONCURRENTLY IF EXISTS holders_tenant_id_idx;

-- reason: goose runs this file outside a transaction (NO TRANSACTION), so the build does not block writes
-- squawk-ignore ban-concurrent-index-creation-in-transaction
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS holders_tenant_id_idx ON holders (tenant_id, id);

RESET statement_timeout;
RESET lock_timeout;
