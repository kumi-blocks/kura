-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE inbox (
    tenant_id    uuid        NOT NULL,
    consumer     text        NOT NULL,
    event_id     uuid        NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, consumer, event_id)
);

CREATE TABLE transactions (
    id           uuid        NOT NULL,
    tenant_id    uuid        NOT NULL,
    version      bigint      NOT NULL CHECK (version > 0),
    body         jsonb       NOT NULL,
    created_at   timestamptz NOT NULL,
    projected_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id)
);

CREATE TABLE statement_entries (
    account_id     uuid        NOT NULL,
    asset_code     text        NOT NULL,
    balance_key    text        NOT NULL,
    version        bigint      NOT NULL CHECK (version > 0),
    tenant_id      uuid        NOT NULL,
    entry_id       uuid        NOT NULL,
    transaction_id uuid        NOT NULL,
    kind           text        NOT NULL,
    direction      text        NOT NULL,
    amount         bigint      NOT NULL CHECK (amount > 0),
    balance_before bigint      NOT NULL,
    balance_after  bigint      NOT NULL,
    description    text        NOT NULL DEFAULT '',
    created_at     timestamptz NOT NULL,
    PRIMARY KEY (account_id, asset_code, balance_key, version, tenant_id)
);

CREATE INDEX statement_entries_created_idx ON statement_entries (account_id, asset_code, balance_key, created_at);

CREATE TABLE balance_changes (
    account_id    uuid        NOT NULL,
    asset_code    text        NOT NULL,
    balance_key   text        NOT NULL,
    version       bigint      NOT NULL CHECK (version > 0),
    source_id     uuid        NOT NULL,
    tenant_id     uuid        NOT NULL,
    posted_after  bigint,
    on_hold_delta bigint      NOT NULL DEFAULT 0,
    changed_at    timestamptz NOT NULL,
    PRIMARY KEY (account_id, asset_code, balance_key, version, source_id, tenant_id)
);

CREATE TABLE balances (
    account_id        uuid        NOT NULL,
    asset_code        text        NOT NULL,
    balance_key       text        NOT NULL,
    tenant_id         uuid        NOT NULL,
    posted            bigint      NOT NULL DEFAULT 0,
    posted_version    bigint      NOT NULL DEFAULT 0,
    on_hold           bigint      NOT NULL DEFAULT 0,
    version           bigint      NOT NULL DEFAULT 0,
    overdraft_limit   bigint,
    overdraft_version bigint      NOT NULL DEFAULT 0,
    updated_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, asset_code, balance_key, tenant_id)
);

ALTER TABLE inbox ENABLE ROW LEVEL SECURITY;
ALTER TABLE inbox FORCE ROW LEVEL SECURITY;
CREATE POLICY inbox_tenant ON inbox
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE transactions ENABLE ROW LEVEL SECURITY;
ALTER TABLE transactions FORCE ROW LEVEL SECURITY;
CREATE POLICY transactions_tenant ON transactions
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE statement_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE statement_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY statement_entries_tenant ON statement_entries
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE balance_changes ENABLE ROW LEVEL SECURITY;
ALTER TABLE balance_changes FORCE ROW LEVEL SECURITY;
CREATE POLICY balance_changes_tenant ON balance_changes
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);

ALTER TABLE balances ENABLE ROW LEVEL SECURITY;
ALTER TABLE balances FORCE ROW LEVEL SECURITY;
CREATE POLICY balances_tenant ON balances
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
