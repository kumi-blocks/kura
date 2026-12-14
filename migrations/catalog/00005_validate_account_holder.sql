-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE accounts VALIDATE CONSTRAINT accounts_holder_fk;
