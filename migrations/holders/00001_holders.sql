-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

CREATE TABLE holders (
    id         uuid        NOT NULL,
    tenant_id  uuid        NOT NULL,
    document   text        NOT NULL CHECK (document ~ '^([0-9]{11}|[0-9A-Z]{12}[0-9]{2})$'),
    type       text        NOT NULL CHECK (type IN ('individual', 'company')),
    name       text        NOT NULL,
    status     text        NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'inactive')),
    metadata   jsonb       NOT NULL DEFAULT '{}',
    version    bigint      NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_id),
    UNIQUE (tenant_id, document),
    CHECK ((type = 'individual') = (length(document) = 11))
);

ALTER TABLE holders ENABLE ROW LEVEL SECURITY;
ALTER TABLE holders FORCE ROW LEVEL SECURITY;
CREATE POLICY holders_tenant ON holders
    USING (tenant_id = current_setting('kumi.tenant_id', true)::uuid)
    WITH CHECK (tenant_id = current_setting('kumi.tenant_id', true)::uuid);
