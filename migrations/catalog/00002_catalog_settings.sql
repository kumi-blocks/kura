-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE assets ADD COLUMN metadata jsonb NOT NULL DEFAULT '{}';

ALTER TABLE balance_keys ADD COLUMN version bigint NOT NULL DEFAULT 1;
ALTER TABLE balance_keys ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();
