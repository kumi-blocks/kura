-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE holds VALIDATE CONSTRAINT holds_cancel_reason_check;
