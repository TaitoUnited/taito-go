# Developer and CI entry points; .github/workflows/ci.yaml runs the same targets.

GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK_VERSION := v1.10.0
# Lowest total statement coverage that make coverage accepts.
COVERAGE_MINIMUM := 50

.PHONY: help build fmt lint test coverage vuln test-smoke test-bats test-integration test-e2e-gcp tools-image catalogue-check docs verify

help: ## Show targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-15s %s\n", $$1, $$2}'

# The Linux build that the tools container runs for the Taito CLI 1.x
# commands. Docker runs the architecture of this computer.
RUNTIME_ARCH ?= $(shell go env GOHOSTARCH)

build: ## Build bin/taito-go, and bin/taito-go-linux for the tools container
	go build -o bin/taito-go ./cmd/taito
	GOOS=linux GOARCH=$(RUNTIME_ARCH) CGO_ENABLED=0 go build -o bin/taito-go-linux ./cmd/taito

# golines wraps a long condition one operator per pass, so fmt repeats the
# formatters until they change nothing. It runs them before wsl_v5, whose
# blank-line rules depend on where golines wraps, and once more after it.
FORMAT_UNTIL_SETTLED = for pass in 1 2 3 4 5 6 7 8 9 10; do \
		$(GOLANGCI_LINT) fmt --diff ./... > /dev/null && exit 0; \
		$(GOLANGCI_LINT) fmt ./... || exit 1; \
	done; \
	echo "golangci-lint fmt did not settle after 10 passes" >&2; exit 1

fmt: ## Format Go code: gofmt, golines at 100 columns, and spacing between statement groups
	@$(FORMAT_UNTIL_SETTLED)
	$(GOLANGCI_LINT) run --enable-only wsl_v5 --fix ./...
	@$(FORMAT_UNTIL_SETTLED)

lint: ## Run golangci-lint (includes gofmt, golines, vet and staticcheck)
	$(GOLANGCI_LINT) run ./...

test: ## Run Go tests with the race detector and coverage
	go test -race -cover ./...

coverage: ## Run Go tests and fail when total coverage drops below COVERAGE_MINIMUM
	go test -race -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | awk -v minimum=$(COVERAGE_MINIMUM) \
		'/^total:/ { found = 1; sub("%", "", $$3); printf "Total coverage %s%% (minimum %s%%)\n", $$3, minimum; failed = ($$3 + 0 < minimum) } \
		END { if (!found) print "No total coverage in coverage.out" > "/dev/stderr"; exit (!found || failed) }'

vuln: ## Check dependencies and the standard library for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

test-smoke: ## Run the smoke suite and the taito-go preview tests
	./test/all smoke
	./test/go-preview

test-bats: ## Run the Bats provider suite against a fresh build (needs bats)
	./test/verify

test-integration: ## Run taito against real tools and local backends in Docker (needs docker)
	go test -tags integration -count=1 ./test/integration/...

test-e2e-gcp: ## Run taito against the Google Cloud sandbox of examples/gcp-cloud-run (needs its credentials)
	go test -tags e2e -count=1 -timeout 45m -v ./test/e2e/...

tools-image: ## Build the taito-tools image for this computer (needs docker); VARIANTS="base gcp aws azure all"
	docker/tools/build $(VARIANTS)

catalogue-check: ## Check the generated legacy command catalogue
	./test/catalogue --check

docs: ## Regenerate the reference pages and JSON Schemas of the docs site
	go generate ./internal/docgen
	go run ./cmd/taito docs reference --out docs/src/content/docs/reference
	go run ./cmd/taito docs schema --out docs/public/schema/taito.schema.json
	go run ./cmd/taito docs schema --plugin --out docs/public/schema/taito-plugin.schema.json

verify: lint test test-smoke catalogue-check ## Run Go, smoke and local Bats checks
	@if command -v bats >/dev/null 2>&1; then \
		$(MAKE) test-bats; \
	else \
		printf '%s\n' 'Skipping Bats tests (install with brew install bats-core).'; \
	fi
