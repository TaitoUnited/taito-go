# Developer and CI entry points; .github/workflows/test.yaml runs the same targets.

GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK_VERSION := v1.1.4
# Lowest total statement coverage that make coverage accepts.
COVERAGE_MINIMUM := 50

.PHONY: help build fmt lint test coverage vuln test-smoke test-providers test-bats test-parity test-integration catalogue-check docs verify

help: ## Show targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-15s %s\n", $$1, $$2}'

build: ## Build bin/taito-go
	go build -o bin/taito-go ./cmd/taito

fmt: ## Format Go code, including spacing between statement groups
	$(GOLANGCI_LINT) run --enable-only wsl_v5 --fix ./...
	$(GOLANGCI_LINT) fmt ./...

lint: ## Run golangci-lint (includes gofmt, vet and staticcheck)
	$(GOLANGCI_LINT) run ./...

test: ## Run Go tests with the race detector and coverage
	go test -race -cover ./...

coverage: ## Run Go tests and fail when total coverage drops below COVERAGE_MINIMUM
	go test -race -coverprofile=coverage.out ./...
	@go tool cover -func=coverage.out | awk -v minimum=$(COVERAGE_MINIMUM) \
		'/^total:/ { sub("%", "", $$3); printf "Total coverage %s%% (minimum %s%%)\n", $$3, minimum; exit ($$3 + 0 < minimum) }'

vuln: ## Check dependencies and the standard library for known vulnerabilities
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

test-smoke: ## Run the smoke suite and the taito-go preview tests
	./test/all smoke
	./test/go-preview

test-providers: ## Run the full verify script including the Bats provider suite (needs bats)
	./test/verify --providers

test-bats: ## Run only the Bats provider suite (needs bats)
	./test/verify --providers-only

test-parity: ## Compare mocked Bash and Go tool calls
	./test/parity

test-integration: ## Run taito against real tools and local backends in Docker (needs docker)
	go test -tags integration -count=1 ./test/integration/...

tools-image: ## Build the taito-tools image for this computer (needs docker); VARIANTS="base gcp aws azure all"
	docker/tools/build $(VARIANTS)

catalogue-check: ## Check the generated legacy command catalogue
	./test/catalogue --check

docs: ## Regenerate the reference pages and JSON Schemas of the docs site
	go generate ./internal/docgen
	go run ./cmd/taito docs reference --out docs/src/content/docs/reference
	go run ./cmd/taito docs schema --out docs/public/schema/taito.schema.json
	go run ./cmd/taito docs schema --plugin --out docs/public/schema/taito-plugin.schema.json

verify: lint test test-smoke test-parity catalogue-check ## Run Go, smoke and local Bats checks
	@if command -v bats >/dev/null 2>&1; then \
		$(MAKE) test-bats; \
	else \
		printf '%s\n' 'Skipping Bats tests (install with brew install bats-core).'; \
	fi
