VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

SQUAWK_VERSION := 2.75.0
SQUAWK_ASSET := squawk-$(shell uname -s | tr '[:upper:]' '[:lower:]')-$(shell uname -m | sed -e 's/x86_64/x64/' -e 's/aarch64/arm64/')
SQUAWK_SHA256_squawk-darwin-arm64 := 7bf59e81ba20e523cf31bfad4cb2664fec300456bf9014b35cba6d49e5d5c5aa
SQUAWK_SHA256_squawk-darwin-x64 := d688d4940b29f08a138ffe5a133e781593d790c2b5f8f301865ddbcc4c90fc2f
SQUAWK_SHA256_squawk-linux-arm64 := 75deab7c0b2982f6806fdde1ba03d7505d06d5c906e34793d985177351d48b77
SQUAWK_SHA256_squawk-linux-x64 := def514307e277cb4cd3a9de2c5c7b8eb1b600d02466afe45266b55737a2d6cc0
SQUAWK := bin/squawk-$(SQUAWK_VERSION)
SQUAWK_CHECK := $(SQUAWK) -c migrations/.squawk.toml --reporter gcc
CHECK_IGNORE_REASONS := awk 'FNR == 1 { prev = "" } /^[[:space:]]*-- squawk-ignore/ && prev !~ /^[[:space:]]*-- reason: [^[:space:]]/ { printf "%s:%d: squawk-ignore needs a \"-- reason: ...\" line right above it\n", FILENAME, FNR; bad = 1 } { prev = $$0 } END { exit bad }'
MIGRATIONS := $(wildcard migrations/holders/*.sql migrations/catalog/*.sql migrations/ledger/*.sql migrations/read/*.sql)

.PHONY: build build-dev openapi test test-integration test-invariants test-load lint run dev-license migrate migrate-status migrate-lint api-surfaces

build:
	go build -ldflags "-X main.version=$(VERSION)" -o bin/core-kura ./cmd/core-kura

# build-dev trusts the license keys of LICENSE_DEV_TRUSTED_KEYS_FILE (kumi_dev tag, ADR 12); the image never does.
build-dev:
	go build -tags kumi_dev -ldflags "-X main.version=$(VERSION)" -o bin/core-kura ./cmd/core-kura

openapi:
	go test ./internal/platform/bootstrap -run TestCommitted -count=1 -update

test:
	go test -race -count=1 -cover ./...

test-integration: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-integration:
	go test -tags integration -race -count=1 -timeout 5m ./tests/integration/...

test-invariants: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-invariants:
	go test -tags integration -race -count=1 -timeout 10m -v ./tests/invariants/...

# LOAD_NETWORK picks one of the round trips of TestLoad: 0s or 1ms. LOAD_FLAGS goes to go test, for the profiles.
LOAD_NETWORK ?= .
LOAD_FLAGS ?=
test-load: export DOCKER_HOST ?= $(shell docker context inspect --format '{{.Endpoints.docker.Host}}')
test-load:
	go test -tags integration,load -count=1 -timeout 30m -run '^TestLoad$$/$(LOAD_NETWORK)' -v $(LOAD_FLAGS) ./tests/load/

lint: migrate-lint api-lint
	test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet -tags integration,load ./...
	golangci-lint run --build-tags integration,load ./...

LICENSE_TOOL_DIR ?= ../tools/kumi-license
LICENSE_TOOL = GOWORK=off GOFLAGS=-mod=mod GOPRIVATE='github.com/kumi-blocks/*' go -C $(LICENSE_TOOL_DIR) run .

# dev-license signs the hash of config/tenants.json with a throwaway key that never reaches the disk. Run it again when
# the file changes (ADR 39).
dev-license:
	@test -n "$(KUMI_LICENSE_DIR)" || (echo "set KUMI_LICENSE_DIR to a directory for the license of this repository alone" && exit 1)
	@test -d "$(LICENSE_TOOL_DIR)" || (echo "no kumi-license in $(LICENSE_TOOL_DIR), set LICENSE_TOOL_DIR to tools/kumi-license" && exit 1)
	@mkdir -p "$(KUMI_LICENSE_DIR)"
	@set -e; dir="$(abspath $(KUMI_LICENSE_DIR))"; key="$$(openssl ecparam -name prime256v1 -genkey -noout)"; \
	entry="$$(echo "$$key" | $(LICENSE_TOOL) public-key -key-stdin)"; \
	echo "{\"keys\": [$$entry]}" > "$$dir/trusted_keys.json"; \
	echo "$$key" | $(LICENSE_TOOL) issue -key-stdin -customer dev -deployment-id dev -products kura \
		-tenants-file "$(CURDIR)/config/tenants.json" -expires-at 2099-12-31T00:00:00Z -out "$$dir/license.jwt"; \
	$(LICENSE_TOOL) verify -file "$$dir/license.jwt" -tenants-file "$(CURDIR)/config/tenants.json" -trusted-keys "$$dir/trusted_keys.json"

run migrate migrate-status: export KUMI_ENV ?= local
run: build-dev
	./bin/core-kura migrate up
	./bin/core-kura

migrate:
	go run -tags kumi_dev ./cmd/core-kura migrate up

migrate-status:
	go run ./cmd/core-kura migrate status

migrate-lint: $(SQUAWK)
	$(SQUAWK_CHECK) $(MIGRATIONS)
	@$(CHECK_IGNORE_REASONS) $(MIGRATIONS)
	@echo "self-check: squawk must reject DROP COLUMN without squawk-ignore"
	@! $(SQUAWK_CHECK) migrations/testdata/drop_column_without_reason.sql
	@echo "self-check: a contract with reason and squawk-ignore passes"
	@$(SQUAWK_CHECK) migrations/testdata/drop_column_contract.sql
	@echo "self-check: squawk-ignore without reason is rejected"
	@! $(CHECK_IGNORE_REASONS) migrations/testdata/ignore_without_reason.sql
	@echo "migrate-lint ok"

$(SQUAWK):
	@test -n "$(SQUAWK_SHA256_$(SQUAWK_ASSET))" || (echo "no squawk release pinned for $(SQUAWK_ASSET)" && exit 1)
	mkdir -p bin
	curl -fsSL -o $@.tmp https://github.com/sbdchd/squawk/releases/download/v$(SQUAWK_VERSION)/$(SQUAWK_ASSET)
	echo "$(SQUAWK_SHA256_$(SQUAWK_ASSET))  $@.tmp" | shasum -a 256 -c -
	chmod +x $@.tmp
	mv $@.tmp $@

APITOOLS_VERSION := 0.1.1
APITOOLS_REPO ?= https://github.com/kumi-blocks/tools.git
APITOOLS_CACHE := $(HOME)/.cache/kumi/tools/apitools-$(APITOOLS_VERSION)
APITOOLS_DIR ?= $(or $(wildcard ../../tools/kumi-apitools),$(APITOOLS_CACHE)/kumi-apitools)
API_BLOCK := kura

include $(APITOOLS_DIR)/mk/api.mk

# Envoy routes GET to the query-api and the rest to the ledger-api, so x-kumi-surface must follow the method.
api-lint: api-surfaces
api-surfaces:
	go test -count=1 -run TestContractSurfacesFollowTheMethod ./internal/platform/bootstrap/

$(APITOOLS_DIR)/mk/api.mk:
	git clone --quiet --depth 1 --branch kumi-apitools/v$(APITOOLS_VERSION) $(APITOOLS_REPO) $(APITOOLS_CACHE)

# vuln fails when the code reaches a published vulnerability, and not when go.mod only names it. Where vuln.go.dev is
# blocked, VULN_DB is the address of a copy (file://...).
GOVULNCHECK_VERSION := v1.11.0
VULN_DB ?= https://vuln.go.dev
.PHONY: vuln
vuln:
	GOWORK=off go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) -db $(VULN_DB) -tags integration ./...

# secrets looks for a secret in the commits that are not in develop yet: after the push it is public.
GITLEAKS_VERSION := v8.30.1
.PHONY: secrets
secrets:
	GOWORK=off go run github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION) git --no-banner --redact --log-opts origin/develop..HEAD .

# contract-gate refuses a change that breaks the contract of the remote develop, unless the commit that breaks it ends
# with "Api-Breaking: <reason>".
CONTRACT_GATE_VERSION := v0.0.0-20261224152335-6306220431c9
.PHONY: contract-gate
contract-gate:
	git fetch --quiet origin develop
	GOWORK=off go run github.com/kumi-blocks/tools/contract-gate@$(CONTRACT_GATE_VERSION) api/openapi/kura.v1.yaml

# pre-push is the gate of develop: what the CI runs, plus the suites that need Docker, which the CI does not run.
.PHONY: pre-push lint-version
pre-push: lint-version contract-gate build lint vuln secrets test test-integration test-invariants

# Another version of the linter passes here and fails in the CI. Keep this one equal to go-ci.yml of the tools repository.
GOLANGCI_LINT_VERSION := 2.15.0
lint-version:
	@v="$$(golangci-lint version --short)"; test "$$v" = "$(GOLANGCI_LINT_VERSION)" || { echo "golangci-lint is $$v and the CI uses $(GOLANGCI_LINT_VERSION): go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$(GOLANGCI_LINT_VERSION)"; exit 1; }
