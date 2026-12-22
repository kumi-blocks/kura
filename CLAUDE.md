# Commands

- Build: `make build` (`bin/core-kura`). `make build-dev` adds `-tags kumi_dev`, the only build that trusts dev license keys.
- Unit tests: `make test`. One test: `go test ./internal/ledger/... -run TestName -count=1`.
- Integration: `make test-integration` and `make test-invariants` (Testcontainers, need Docker; `-tags integration`).
- Lint: `make lint` runs gofmt, `go vet`, golangci-lint, `migrate-lint` (Squawk) and `api-lint` (vacuum plus `api-surfaces`).
- Contract: `make openapi` rewrites `api/openapi/kura.v1.yaml` and the access matrix `api/openapi/kura.v1.access.csv` from the code. Commit the diff.
- Run locally: `make dev-license` once, then `make run`, both with `KUMI_LICENSE_DIR` set (and `KUMI_DEV_HOST` for the run). It migrates `kura_<user>` and starts API and workers.

# Conventions

- The contract is code-first (huma). Operations live in `internal/*/httpapi/operations.go`, bodies in `internal/apitypes`, `KURA-*` codes in `internal/errcodes`. Never hand edit `api/openapi/kura.v1.yaml`. `TestCommittedSpecIsWhatTheCodeServes` fails when it drifts.
- Every GET is `x-kumi-surface: query` and every other method is `write`. Envoy routes by method on this rule.
- A new scope goes in `internal/platform/httpkit/scopes.go`. A route without exactly one declared scope fails `TestScopeBlockDeclaresExactlyTheScopesTheRoutesRequire`. Give it its `callers` and `tenant` (ADR 42). `kumi-auth` decides who calls: never compare the tenant, the client or the amr of a token in a handler (`TestOnlyKumiAuthTellsCallersApart`). A change that widens the matrix needs a reason in the commit.
- Money scopes (`kura:transactions:write`, `kura:transactions:reverse`, `kura:holds:write`) need a DPoP token and MFA for people (ADR 16).
- A read that returns holder data is `x-kumi-audit: sensitive`.
- Transactions are immutable. A reversal is a new transaction with `reversal_of`.
- Money-moving writes (transactions, reversals, holds, scheduled transactions) require `Idempotency-Key`. Other writes accept it as optional and honor it the same way: wire them through `internal/idempotency`, and never let the kept answer have holder data.
- Commit subjects start with `kura: `.

# Migrations

- goose SQL in `migrations/{holders,catalog,ledger,read}`, embedded in the binary. Read `migrations/README.md` before adding one.
- Expand and contract only. No `Down`. A `squawk-ignore` needs a `-- reason:` line right above it.
- Every table with `tenant_id` has `FORCE ROW LEVEL SECURITY` and the `NULLIF(current_setting('kumi.tenant_id', true), '')::uuid` policy.
- A new index on `transactions`, `entries` or `operations` is a Go migration with `migrate.PartitionedIndex` in `go_migrations.go` (ADR 11).

# Gotchas

- `go.mod` requires the libs by published version, with no `replace`. Bump them with tools `scripts/release/libs-bump.sh <version>`; try an unreleased libs change from a `go.work` outside the repos. CI uses `GOWORK=off`.
- `make lint` includes `mk/api.mk` from `../../tools/kumi-apitools` or clones it into `~/.cache/kumi`. The first run needs network.
- `DATABASE_URL` must not be superuser, `BYPASSRLS` or the table owner. The `holds`, `scheduler` and `closing` workers need `KURA_JOBS_DATABASE_URL`, a different role.
- Kura never creates Kafka topics. They come from the environment provisioning.
- The process does not start without a license for `kura`. Use `make build-dev` locally.
- With `TENANCY_FEED=file` the license carries the hash of the exact bytes of the tenants file (ADR 39). Write `config/tenants.json` only with `registry.EncodeFile`, and run `make dev-license` again after a change.
- The projector waits for a read database that is down and never sends an event to the dead letter topic for it: `consumer.PatientDeduper` with `inbox.IsPassing` in `NewProjectorConsumer`. Any other error is tried 5 times.
- A job that moves money asks `bootstrap.PostingAdmission` (the `Gate` of the requests) right before each posting: a refusal fails the scheduled transaction, a registry that cannot tell leaves it `scheduled` (ADR 21). Hold expiry, daily close, relay and projector run in every tenant status.

# Boundaries

- Kura is the ledger product. It does not sign people in (Kagi), create tenants (Kanri), deliver webhooks (Nagare) or keep the audit trail (Kiroku).
- Tenants come only from the Kanri registry through `kumi-tenancy` (`TENANCY_FEED`).
