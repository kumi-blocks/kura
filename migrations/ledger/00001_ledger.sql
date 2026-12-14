-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- the foreign keys below point at the catalog schema of the same tenant
SELECT set_config('search_path', format('%I, %I', current_schema(), left(current_schema(), -length('_ledger')) || '_catalog'), true);

CREATE TABLE balances (
    account_id  uuid        NOT NULL,
    asset_code  text        NOT NULL,
    balance_key text        NOT NULL,
    tenant_id   uuid        NOT NULL,
    posted      bigint      NOT NULL DEFAULT 0,
    on_hold     bigint      NOT NULL DEFAULT 0 CHECK (on_hold >= 0),
    version     bigint      NOT NULL DEFAULT 0 CHECK (version >= 0),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, asset_code, balance_key, tenant_id),
    FOREIGN KEY (account_id, asset_code, balance_key, tenant_id)
        REFERENCES balance_keys (account_id, asset_code, key, tenant_id)
) WITH (fillfactor = 80);

CREATE TABLE transactions (
    id          uuid        NOT NULL,
    created_at  timestamptz NOT NULL,
    tenant_id   uuid        NOT NULL,
    ledger_id   uuid        NOT NULL,
    type        text        NOT NULL CHECK (type IN ('posting', 'hold', 'hold_commit', 'hold_cancel', 'reversal', 'noted')),
    external_id text,
    description text        NOT NULL DEFAULT '',
    route_code  text,
    hold_id     uuid,
    reversal_of uuid,
    group_id    uuid,
    metadata    jsonb       NOT NULL DEFAULT '{}',
    version     bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (id, created_at, tenant_id),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id)
) PARTITION BY RANGE (created_at);

CREATE INDEX transactions_reversal_idx ON transactions (reversal_of) WHERE reversal_of IS NOT NULL;
CREATE INDEX transactions_hold_idx ON transactions (hold_id) WHERE hold_id IS NOT NULL;

CREATE TABLE transaction_external_ids (
    tenant_id      uuid NOT NULL,
    external_id    text NOT NULL,
    transaction_id uuid NOT NULL,
    PRIMARY KEY (tenant_id, external_id)
);

CREATE TABLE entries (
    id             uuid        NOT NULL,
    created_at     timestamptz NOT NULL,
    tenant_id      uuid        NOT NULL,
    transaction_id uuid        NOT NULL,
    -- reason: position of the leg inside one transaction
    -- squawk-ignore prefer-bigint-over-smallint
    seq            smallint    NOT NULL CHECK (seq >= 0),
    account_id     uuid        NOT NULL,
    asset_code     text        NOT NULL,
    balance_key    text        NOT NULL,
    direction      text        NOT NULL CHECK (direction IN ('debit', 'credit')),
    amount         bigint      NOT NULL CHECK (amount > 0),
    kind           text        NOT NULL DEFAULT 'principal' CHECK (kind IN ('principal', 'fee')),
    PRIMARY KEY (id, created_at, tenant_id),
    UNIQUE (transaction_id, seq, created_at),
    FOREIGN KEY (transaction_id, created_at, tenant_id) REFERENCES transactions (id, created_at, tenant_id),
    FOREIGN KEY (account_id, tenant_id) REFERENCES accounts (id, tenant_id)
) PARTITION BY RANGE (created_at);

CREATE TABLE operations (
    id               uuid        NOT NULL,
    created_at       timestamptz NOT NULL,
    tenant_id        uuid        NOT NULL,
    transaction_id   uuid        NOT NULL,
    entry_id         uuid,
    account_id       uuid        NOT NULL,
    asset_code       text        NOT NULL,
    balance_key      text        NOT NULL,
    posted_before    bigint      NOT NULL,
    posted_after     bigint      NOT NULL,
    on_hold_before   bigint      NOT NULL CHECK (on_hold_before >= 0),
    on_hold_after    bigint      NOT NULL CHECK (on_hold_after >= 0),
    balance_version  bigint      NOT NULL CHECK (balance_version > 0),
    PRIMARY KEY (id, created_at, tenant_id),
    UNIQUE (account_id, asset_code, balance_key, balance_version, created_at),
    FOREIGN KEY (transaction_id, created_at, tenant_id) REFERENCES transactions (id, created_at, tenant_id),
    FOREIGN KEY (entry_id, created_at, tenant_id) REFERENCES entries (id, created_at, tenant_id),
    FOREIGN KEY (account_id, tenant_id) REFERENCES accounts (id, tenant_id)
) PARTITION BY RANGE (created_at);

CREATE INDEX operations_transaction_idx ON operations (transaction_id);

CREATE TABLE holds (
    id               uuid        NOT NULL,
    tenant_id        uuid        NOT NULL,
    ledger_id        uuid        NOT NULL,
    account_id       uuid        NOT NULL,
    asset_code       text        NOT NULL,
    balance_key      text        NOT NULL,
    amount           bigint      NOT NULL CHECK (amount > 0),
    committed_amount bigint      NOT NULL DEFAULT 0 CHECK (committed_amount >= 0),
    status           text        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'committed', 'canceled')),
    external_id      text,
    description      text        NOT NULL DEFAULT '',
    metadata         jsonb       NOT NULL DEFAULT '{}',
    transaction_id   uuid,
    version          bigint      NOT NULL DEFAULT 1,
    balance_version  bigint      NOT NULL,
    expires_at       timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    settled_at       timestamptz,
    PRIMARY KEY (id, tenant_id),
    CHECK (committed_amount <= amount),
    CHECK ((status = 'pending') = (settled_at IS NULL)),
    FOREIGN KEY (ledger_id, tenant_id) REFERENCES ledgers (id, tenant_id),
    FOREIGN KEY (account_id, asset_code, balance_key, tenant_id)
        REFERENCES balances (account_id, asset_code, balance_key, tenant_id)
);

CREATE UNIQUE INDEX holds_external_idx ON holds (external_id) WHERE external_id IS NOT NULL;
CREATE INDEX holds_expiry_idx ON holds (expires_at) WHERE status = 'pending' AND expires_at IS NOT NULL;
CREATE INDEX holds_pending_account_idx ON holds (account_id, asset_code, balance_key) WHERE status = 'pending';

CREATE TABLE idempotency_keys (
    tenant_id       uuid        NOT NULL,
    operation       text        NOT NULL,
    key             text        NOT NULL CHECK (char_length(key) BETWEEN 1 AND 255),
    request_hash    bytea       NOT NULL CHECK (octet_length(request_hash) = 32),
    -- reason: HTTP status code
    -- squawk-ignore prefer-bigint-over-int
    response_status integer,
    response_body   bytea,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, operation, key)
);

CREATE INDEX idempotency_keys_expiry_idx ON idempotency_keys (expires_at);

-- +goose StatementBegin
DO $$
DECLARE
    parent text;
    month  timestamp;
BEGIN
    FOREACH parent IN ARRAY ARRAY['transactions', 'entries', 'operations'] LOOP
        EXECUTE format('CREATE TABLE %I PARTITION OF %I DEFAULT', parent || '_default', parent);
        FOR month IN SELECT generate_series(timestamp '2026-12-01', timestamp '2027-12-01', interval '1 month') LOOP
            EXECUTE format(
                'CREATE TABLE %I PARTITION OF %I FOR VALUES FROM (%L) TO (%L)',
                parent || to_char(month, '_"y"YYYY"m"MM'),
                parent,
                month AT TIME ZONE 'UTC',
                (month + interval '1 month') AT TIME ZONE 'UTC'
            );
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd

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
          AND c.relname ~ '^(balances|transactions|transaction_external_ids|entries|operations|holds|idempotency_keys)(_default|_y[0-9]{4}m[0-9]{2})?$'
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
