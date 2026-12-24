# This file

Only commands, code conventions and traps that the code does not show. What the product does, and why, goes in
`docs/domain-rules.md` or in an ADR, never here. Read `docs/domain-rules.md` before changing behavior. A new line here
must name something an agent would get wrong without it.

# Commands

- Every push to `develop` that changes more than Markdown needs `make pre-push` green, after `git pull --rebase`. If `develop` moved during the run, rebase, and repeat it only when the new commits touch code that your change uses or changes. It runs what the CI runs plus the Docker suites. The CI does not run those, so a push without it can break `develop` with no red check. Never add a `push` or `pull_request` trigger to `integration.yml`: Actions minutes are limited.
- `make contract-gate` (in `pre-push`) refuses a commit that breaks the contract without a reason. Say it in the last lines of that commit's message, as `Api-Breaking: <reason>`, and never only to get past the check: first ask whether the break was meant.
- `make vuln` (govulncheck) and `make secrets` (gitleaks on the commits out of `develop`) are part of `pre-push`. In a container that blocks vuln.go.dev, build the database from the module `golang.org/x/vulndb` (`cmd/indexdb` over `data/osv`) and set `VULN_DB=file://<dir>`. A false positive of gitleaks gets `gitleaks:allow` on its line.
- Build: `make build` (`bin/core-kura`). `make build-dev` adds `-tags kumi_dev`, the only build that trusts dev license keys.
- Unit tests: `make test`. One test: `go test ./internal/ledger/... -run TestName -count=1`.
- Integration: `make test-integration` and `make test-invariants` (Testcontainers, need Docker; `-tags integration`).
- Load: `make test-load` (tags `integration,load`; about 17 minutes, local only, never on GitHub Actions). It turns `fsync` on, which Testcontainers turns off: a number measured without it is wrong.
- Lint: `make lint` runs gofmt, `go vet`, golangci-lint, `migrate-lint` (Squawk) and `api-lint` (vacuum plus `api-surfaces`).
- Contract: `make openapi` rewrites `api/openapi/kura.v1.yaml` and the access matrix `api/openapi/kura.v1.access.csv` from the code. Commit the diff.
- Run locally: `make dev-license` once, then `make run`, both with `KUMI_LICENSE_DIR` set (and `KUMI_DEV_HOST` for the run). It migrates `kura_<user>` and starts API and workers.

# Conventions

- The contract is code-first (huma). Operations live in `internal/*/httpapi/operations.go`, bodies in `internal/apitypes`, `KURA-*` codes in `internal/errcodes`. Never hand edit `api/openapi/kura.v1.yaml`. `TestCommittedSpecIsWhatTheCodeServes` fails when it drifts.
- Every GET is `x-kumi-surface: query` and every other method is `write`. Envoy routes by method on this rule.
- A new scope goes in `internal/platform/httpkit/scopes.go`. A route without exactly one declared scope fails `TestScopeBlockDeclaresExactlyTheScopesTheRoutesRequire`. Give it its `callers` and `tenant` (ADR 42). `kumi-auth` decides who calls: never compare the tenant, the client or the amr of a token in a handler (`TestOnlyKumiAuthTellsCallersApart`). A change that widens the matrix needs a reason in the commit.
- A read that returns holder data is `x-kumi-audit: sensitive`.
- Wire every write through `internal/idempotency`, and never let the kept answer have holder data. The header is required on writes that move money.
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
- A Kafka consumer uses `consumer.PatientDeduper` with `inbox.IsPassing`, as `NewProjectorConsumer` does, so that a database that is down never sends an event to the dead letter topic.
- A job that moves money asks `bootstrap.PostingAdmission` right before each posting.
