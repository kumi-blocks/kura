-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE scheduled_transactions (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    ledger_id    uuid        NOT NULL,
    status       text        NOT NULL,
    external_id  text,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE INDEX scheduled_transactions_ledger_idx ON scheduled_transactions (ledger_id, id);
CREATE INDEX scheduled_transactions_status_idx ON scheduled_transactions (status, id);
CREATE INDEX scheduled_transactions_external_idx ON scheduled_transactions (external_id, id) WHERE external_id IS NOT NULL;

ALTER TABLE scheduled_transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE scheduled_transactions FORCE ROW LEVEL SECURITY;
CREATE POLICY scheduled_transactions_tenant ON scheduled_transactions
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
