-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE daily_closes (
    tenant_id          uuid        NOT NULL,
    ledger_id          uuid        NOT NULL,
    day                date        NOT NULL,
    timezone           text        NOT NULL,
    starts_at          timestamptz NOT NULL,
    ends_at            timestamptz NOT NULL,
    status             text        NOT NULL CHECK (status IN ('balanced', 'unbalanced')),
    transactions_count bigint      NOT NULL CHECK (transactions_count >= 0),
    operations_count   bigint      NOT NULL CHECK (operations_count >= 0),
    balances_count     bigint      NOT NULL CHECK (balances_count >= 0),
    closed_at          timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, ledger_id, day),
    CHECK (starts_at < ends_at)
);

CREATE TABLE daily_close_assets (
    tenant_id     uuid   NOT NULL,
    ledger_id     uuid   NOT NULL,
    day           date   NOT NULL,
    asset_code    text   NOT NULL,
    debits        bigint NOT NULL,
    credits       bigint NOT NULL,
    noted_debits  bigint NOT NULL,
    noted_credits bigint NOT NULL,
    entries_count bigint NOT NULL CHECK (entries_count >= 0),
    PRIMARY KEY (tenant_id, ledger_id, day, asset_code),
    FOREIGN KEY (tenant_id, ledger_id, day) REFERENCES daily_closes (tenant_id, ledger_id, day)
);

CREATE TABLE daily_close_balances (
    tenant_id        uuid   NOT NULL,
    ledger_id        uuid   NOT NULL,
    day              date   NOT NULL,
    account_id       uuid   NOT NULL,
    asset_code       text   NOT NULL,
    balance_key      text   NOT NULL,
    opening_posted   bigint NOT NULL,
    opening_on_hold  bigint NOT NULL,
    closing_posted   bigint NOT NULL,
    closing_on_hold  bigint NOT NULL,
    debits           bigint NOT NULL,
    credits          bigint NOT NULL,
    first_version    bigint NOT NULL,
    last_version     bigint NOT NULL,
    operations_count bigint NOT NULL CHECK (operations_count > 0),
    PRIMARY KEY (tenant_id, ledger_id, day, account_id, asset_code, balance_key),
    FOREIGN KEY (tenant_id, ledger_id, day) REFERENCES daily_closes (tenant_id, ledger_id, day)
);

CREATE INDEX daily_close_balances_latest_idx ON daily_close_balances (tenant_id, ledger_id, account_id, asset_code, balance_key, day);

CREATE TABLE daily_close_discrepancies (
    tenant_id   uuid   NOT NULL,
    ledger_id   uuid   NOT NULL,
    day         date   NOT NULL,
    seq         bigint NOT NULL CHECK (seq >= 0),
    "check"     text   NOT NULL,
    asset_code  text,
    account_id  uuid,
    balance_key text,
    expected    text   NOT NULL,
    actual      text   NOT NULL,
    detail      text   NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_id, ledger_id, day, seq),
    FOREIGN KEY (tenant_id, ledger_id, day) REFERENCES daily_closes (tenant_id, ledger_id, day)
);

-- +goose StatementBegin
DO $$
DECLARE
    target text;
BEGIN
    FOREACH target IN ARRAY ARRAY['daily_closes', 'daily_close_assets', 'daily_close_balances', 'daily_close_discrepancies'] LOOP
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
