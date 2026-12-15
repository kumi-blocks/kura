-- +goose Up
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '60s';

ALTER TABLE holds ADD COLUMN cancel_reason text;
ALTER TABLE holds ADD CONSTRAINT holds_cancel_reason_check
    CHECK (cancel_reason IS NULL OR (status = 'canceled' AND cancel_reason IN ('requested', 'expired'))) NOT VALID;
