-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE ledgers (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE TABLE assets (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    code         text        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE INDEX assets_code_idx ON assets (code);

CREATE TABLE accounts (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    ledger_id    uuid        NOT NULL,
    holder_id    uuid,
    external_id  text,
    alias        text        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE INDEX accounts_ledger_idx ON accounts (ledger_id, id);
CREATE INDEX accounts_alias_idx ON accounts (alias, id);
CREATE INDEX accounts_external_idx ON accounts (external_id, id) WHERE external_id IS NOT NULL;
CREATE INDEX accounts_holder_idx ON accounts (holder_id, id) WHERE holder_id IS NOT NULL;

CREATE TABLE route_versions (
    ledger_id    uuid        NOT NULL,
    code         text        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    tenant_id    uuid        NOT NULL,
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (ledger_id, code, version, tenant_id)
);

CREATE TABLE fee_package_versions (
    ledger_id    uuid        NOT NULL,
    route_code   text        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    tenant_id    uuid        NOT NULL,
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (ledger_id, route_code, version, tenant_id)
);

CREATE TABLE holders (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    type         text        NOT NULL,
    status       text        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

ALTER TABLE ledgers ENABLE ROW LEVEL SECURITY;
ALTER TABLE ledgers FORCE ROW LEVEL SECURITY;
CREATE POLICY ledgers_tenant ON ledgers
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE assets ENABLE ROW LEVEL SECURITY;
ALTER TABLE assets FORCE ROW LEVEL SECURITY;
CREATE POLICY assets_tenant ON assets
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE accounts FORCE ROW LEVEL SECURITY;
CREATE POLICY accounts_tenant ON accounts
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE route_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE route_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY route_versions_tenant ON route_versions
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE fee_package_versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE fee_package_versions FORCE ROW LEVEL SECURITY;
CREATE POLICY fee_package_versions_tenant ON fee_package_versions
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE holders ENABLE ROW LEVEL SECURITY;
ALTER TABLE holders FORCE ROW LEVEL SECURITY;
CREATE POLICY holders_tenant ON holders
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
