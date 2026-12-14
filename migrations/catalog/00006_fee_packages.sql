-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE fee_packages (
    id          uuid        NOT NULL,
    tenant_id   uuid        NOT NULL,
    ledger_id   uuid        NOT NULL,
    route_code  text        NOT NULL,
    version     bigint      NOT NULL DEFAULT 1,
    status      text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    description text        NOT NULL DEFAULT '',
    fees        jsonb       NOT NULL CHECK (jsonb_typeof(fees) = 'array'),
    exemptions  jsonb       NOT NULL CHECK (jsonb_typeof(exemptions) = 'object'),
    metadata    jsonb       NOT NULL DEFAULT '{}',
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, ledger_id, route_code, version),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id)
);

CREATE TABLE fee_usage (
    tenant_id  uuid   NOT NULL,
    ledger_id  uuid   NOT NULL,
    route_code text   NOT NULL,
    account_id uuid   NOT NULL,
    month      date   NOT NULL,
    used       bigint NOT NULL DEFAULT 0 CHECK (used >= 0),
    PRIMARY KEY (tenant_id, ledger_id, route_code, account_id, month)
);

ALTER TABLE fee_packages ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_packages FORCE ROW LEVEL SECURITY;
CREATE POLICY fee_packages_tenant ON fee_packages
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE fee_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_usage FORCE ROW LEVEL SECURITY;
CREATE POLICY fee_usage_tenant ON fee_usage
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
