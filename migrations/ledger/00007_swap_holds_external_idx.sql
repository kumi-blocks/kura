-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- reason: contract of 00006; drops only an index, and the rename in the same transaction keeps the name the running binaries map to 409
-- squawk-ignore require-concurrent-index-deletion
DROP INDEX holds_external_idx;

-- reason: gives the per-tenant index the name the running binaries map to 409; no client sees index names
-- squawk-ignore renaming-object
ALTER INDEX holds_tenant_external_idx RENAME TO holds_external_idx;
