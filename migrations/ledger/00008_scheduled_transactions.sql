-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- the foreign key below points at the catalog schema of the same tenant
SELECT set_config('search_path', format('%I, %I', current_schema(), left(current_schema(), -length('_ledger')) || '_catalog'), true);

CREATE TABLE scheduled_transactions (
    id             uuid        NOT NULL,
    tenant_id      uuid        NOT NULL,
    ledger_id      uuid        NOT NULL,
    status         text        NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled', 'posted', 'failed', 'canceled')),
    execute_at     timestamptz NOT NULL,
    external_id    text,
    description    text        NOT NULL DEFAULT '',
    metadata       jsonb       NOT NULL DEFAULT '{}',
    group_id       uuid,
    posting        jsonb       NOT NULL,
    transaction_id uuid,
    failure_code   text,
    failure_detail text,
    version        bigint      NOT NULL DEFAULT 1 CHECK (version > 0),
    created_at     timestamptz NOT NULL DEFAULT now(),
    executed_at    timestamptz,
    canceled_at    timestamptz,
    PRIMARY KEY (id, tenant_id),
    CHECK ((status = 'posted') = (transaction_id IS NOT NULL)),
    CHECK ((status = 'failed') = (failure_code IS NOT NULL)),
    CHECK ((status IN ('posted', 'failed')) = (executed_at IS NOT NULL)),
    CHECK ((status = 'canceled') = (canceled_at IS NOT NULL)),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id)
);

CREATE UNIQUE INDEX scheduled_transactions_external_idx ON scheduled_transactions (tenant_id, external_id) WHERE external_id IS NOT NULL;
CREATE INDEX scheduled_transactions_due_idx ON scheduled_transactions (execute_at) WHERE status = 'scheduled';

ALTER TABLE scheduled_transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE scheduled_transactions FORCE ROW LEVEL SECURITY;
CREATE POLICY scheduled_transactions_tenant ON scheduled_transactions
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE transactions ADD COLUMN scheduled_transaction_id uuid;
