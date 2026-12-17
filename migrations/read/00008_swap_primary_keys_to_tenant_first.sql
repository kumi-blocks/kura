-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE transactions DROP CONSTRAINT transactions_pkey, ADD CONSTRAINT transactions_pkey PRIMARY KEY USING INDEX transactions_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE holds DROP CONSTRAINT holds_pkey, ADD CONSTRAINT holds_pkey PRIMARY KEY USING INDEX holds_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE scheduled_transactions DROP CONSTRAINT scheduled_transactions_pkey, ADD CONSTRAINT scheduled_transactions_pkey PRIMARY KEY USING INDEX scheduled_transactions_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE ledgers DROP CONSTRAINT ledgers_pkey, ADD CONSTRAINT ledgers_pkey PRIMARY KEY USING INDEX ledgers_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE assets DROP CONSTRAINT assets_pkey, ADD CONSTRAINT assets_pkey PRIMARY KEY USING INDEX assets_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE accounts DROP CONSTRAINT accounts_pkey, ADD CONSTRAINT accounts_pkey PRIMARY KEY USING INDEX accounts_tenant_id_idx;

-- reason: contract of 00007; the key becomes the unique index already built, so the swap takes only a short lock, and ON CONFLICT (id, tenant_id) still infers it
-- squawk-ignore ban-drop-constraint
ALTER TABLE holders DROP CONSTRAINT holders_pkey, ADD CONSTRAINT holders_pkey PRIMARY KEY USING INDEX holders_tenant_id_idx;
