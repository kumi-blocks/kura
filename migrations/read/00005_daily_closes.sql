-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE daily_closes (
    ledger_id    uuid        NOT NULL,
    day          date        NOT NULL,
    tenant_id    uuid        NOT NULL,
    parts        bigint      CHECK (parts >= 0),
    body         jsonb,
    complete     boolean     NOT NULL DEFAULT false,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (ledger_id, day, tenant_id),
    CHECK ((parts IS NULL) = (body IS NULL)),
    CHECK (NOT complete OR body IS NOT NULL)
);

CREATE TABLE daily_close_parts (
    ledger_id    uuid        NOT NULL,
    day          date        NOT NULL,
    part         bigint      NOT NULL CHECK (part > 0),
    tenant_id    uuid        NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (ledger_id, day, part, tenant_id)
);

CREATE TABLE daily_close_balances (
    ledger_id   uuid  NOT NULL,
    day         date  NOT NULL,
    account_id  uuid  NOT NULL,
    asset_code  text  NOT NULL,
    balance_key text  NOT NULL,
    tenant_id   uuid  NOT NULL,
    body        jsonb NOT NULL,
    PRIMARY KEY (ledger_id, day, account_id, asset_code, balance_key, tenant_id)
);

ALTER TABLE daily_closes ENABLE ROW LEVEL SECURITY;
ALTER TABLE daily_closes FORCE ROW LEVEL SECURITY;
CREATE POLICY daily_closes_tenant ON daily_closes
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE daily_close_parts ENABLE ROW LEVEL SECURITY;
ALTER TABLE daily_close_parts FORCE ROW LEVEL SECURITY;
CREATE POLICY daily_close_parts_tenant ON daily_close_parts
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE daily_close_balances ENABLE ROW LEVEL SECURITY;
ALTER TABLE daily_close_balances FORCE ROW LEVEL SECURITY;
CREATE POLICY daily_close_balances_tenant ON daily_close_balances
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
