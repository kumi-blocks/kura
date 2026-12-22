# Domain rules of Kura

What the service does and must keep doing. The ADRs of `kumi-blocks/architecture` say why. Update this file in the
same commit that changes the behavior.

- Money scopes (`kura:transactions:write`, `kura:transactions:reverse`, `kura:holds:write`) need a DPoP token and MFA for people (ADR 16).
- Transactions are immutable. A reversal is a new transaction with `reversal_of`.
- Money-moving writes (transactions, reversals, holds, scheduled transactions) require `Idempotency-Key`. Other writes accept it as optional and honor it the same way: wire them through `internal/idempotency`, and never let the kept answer have holder data.
- The projector waits for a read database that is down and never sends an event to the dead letter topic for it: `consumer.PatientDeduper` with `inbox.IsPassing` in `NewProjectorConsumer`. Any other error is tried 5 times.
- A job that moves money asks `bootstrap.PostingAdmission` (the `Gate` of the requests) right before each posting: a refusal fails the scheduled transaction, a registry that cannot tell leaves it `scheduled` (ADR 21). Hold expiry, daily close, relay and projector run in every tenant status.
- Kura is the ledger product. It does not sign people in (Kagi), create tenants (Kanri), deliver webhooks (Nagare) or keep the audit trail (Kiroku).
- Tenants come only from the Kanri registry through `kumi-tenancy` (`TENANCY_FEED`).
