-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE ledgers ADD COLUMN timezone text NOT NULL DEFAULT 'UTC';
