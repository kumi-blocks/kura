-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE holds (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    account_id   uuid        NOT NULL,
    status       text        NOT NULL,
    external_id  text,
    body         jsonb       NOT NULL,
    created_at   timestamptz NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE INDEX holds_account_idx ON holds (account_id, id);
CREATE INDEX holds_external_idx ON holds (external_id, id) WHERE external_id IS NOT NULL;

ALTER TABLE holds ENABLE ROW LEVEL SECURITY;
ALTER TABLE holds FORCE ROW LEVEL SECURITY;
CREATE POLICY holds_tenant ON holds
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

-- reason: read model written only by the projector; the build holds the projector back while it runs, queries keep reading, and lock_timeout bounds the wait
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX transactions_ledger_idx ON transactions (((body->>'ledger_id')::uuid), id);

-- reason: same as transactions_ledger_idx
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX transactions_external_idx ON transactions ((body->>'external_id'), id) WHERE body->>'external_id' IS NOT NULL;
