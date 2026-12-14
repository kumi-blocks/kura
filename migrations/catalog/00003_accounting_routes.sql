-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE accounting_routes ADD COLUMN description text NOT NULL DEFAULT '';
ALTER TABLE accounting_routes ADD COLUMN metadata jsonb NOT NULL DEFAULT '{}';
