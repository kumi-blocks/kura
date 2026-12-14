-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE ledgers (
    id         uuid        NOT NULL,
    tenant_id  uuid        NOT NULL,
    name       text        NOT NULL,
    metadata   jsonb       NOT NULL DEFAULT '{}',
    version    bigint      NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, name)
);

CREATE TABLE assets (
    id         uuid        NOT NULL,
    tenant_id  uuid        NOT NULL,
    code       text        NOT NULL CHECK (code ~ '^[A-Z][A-Z0-9]{1,15}$'),
    name       text        NOT NULL,
    -- reason: CHECK keeps scale between 0 and 18
    -- squawk-ignore prefer-bigint-over-smallint
    scale      smallint    NOT NULL CHECK (scale BETWEEN 0 AND 18),
    version    bigint      NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, code)
);

CREATE TABLE accounts (
    id          uuid        NOT NULL,
    tenant_id   uuid        NOT NULL,
    ledger_id   uuid        NOT NULL,
    external_id text,
    alias       text        NOT NULL,
    name        text        NOT NULL DEFAULT '',
    normal_side text        NOT NULL DEFAULT 'credit' CHECK (normal_side IN ('debit', 'credit')),
    status      text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'blocked', 'closed')),
    allow_overdraft boolean NOT NULL DEFAULT false,
    metadata    jsonb       NOT NULL DEFAULT '{}',
    version     bigint      NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, ledger_id, alias),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id)
);

CREATE UNIQUE INDEX accounts_external_idx ON accounts (external_id) WHERE external_id IS NOT NULL;

CREATE TABLE balance_keys (
    id              uuid        NOT NULL,
    tenant_id       uuid        NOT NULL,
    account_id      uuid        NOT NULL,
    asset_code      text        NOT NULL,
    key             text        NOT NULL DEFAULT 'default' CHECK (key ~ '^[a-z0-9_.-]{1,64}$'),
    overdraft_limit bigint      CHECK (overdraft_limit >= 0),
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (account_id, asset_code, key, tenant_id),
    FOREIGN KEY (account_id, tenant_id) REFERENCES accounts (id, tenant_id),
    FOREIGN KEY (tenant_id, asset_code) REFERENCES assets (tenant_id, code)
);

CREATE TABLE accounting_routes (
    id         uuid        NOT NULL,
    tenant_id  uuid        NOT NULL,
    ledger_id  uuid        NOT NULL,
    code       text        NOT NULL,
    -- reason: route versions are created by hand, one per change
    -- squawk-ignore prefer-bigint-over-int
    version    integer     NOT NULL DEFAULT 1,
    status     text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    legs       jsonb       NOT NULL CHECK (jsonb_typeof(legs) = 'array'),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, ledger_id, code, version),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id)
);

-- +goose StatementBegin
DO $$
DECLARE
    target text;
BEGIN
    FOR target IN
        SELECT c.relname
        FROM pg_class c
        WHERE c.relnamespace = current_schema()::regnamespace
          AND c.relkind IN ('r', 'p')
          AND c.relname ~ '^(ledgers|assets|accounts|balance_keys|accounting_routes)$'
    LOOP
        EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', target);
        EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', target);
        EXECUTE format(
            'CREATE POLICY %I ON %I USING (tenant_id = current_setting(''kumi.tenant_id'', true)::uuid) WITH CHECK (tenant_id = current_setting(''kumi.tenant_id'', true)::uuid)',
            target || '_tenant', target
        );
    END LOOP;
END
$$;
-- +goose StatementEnd
