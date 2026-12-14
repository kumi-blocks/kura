-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

-- the foreign key below points at the holders schema of the same tenant
SELECT set_config('search_path', format('%I, %I', current_schema(), left(current_schema(), -length('_catalog')) || '_holders'), true);

ALTER TABLE accounts ADD COLUMN holder_id uuid;

ALTER TABLE accounts ADD CONSTRAINT accounts_holder_fk
    FOREIGN KEY (holder_id, tenant_id) REFERENCES holders (id, tenant_id) NOT VALID;

-- reason: accounts is a catalog table without hot writes; the build blocks account writes only while it runs, and lock_timeout bounds the wait
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX accounts_holder_idx ON accounts (holder_id, id) WHERE holder_id IS NOT NULL;
