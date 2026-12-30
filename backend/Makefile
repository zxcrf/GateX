.PHONY: build generate test test-unit test-integration test-e2e
.PHONY: test-integration-scoped test-affected # GATEX-HOOK

VERSION ?= $(shell ./scripts/resolve-version.sh)
LDFLAGS ?= -s -w -X main.Version=$(VERSION)

# GATEX-HOOK: ref that `test-affected` diffs against to pick packages.
BASE_REF ?= origin/main

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -trimpath -o bin/server ./cmd/server

generate:
	go generate ./ent
	go generate ./cmd/server

test:
	go test ./...
	golangci-lint run ./...

test-unit:
	go test -tags=unit ./...

test-integration:
	go test -tags=integration ./...

# GATEX-HOOK: only the packages that actually have `integration`-tagged tests, so untagged tests are not re-run here.
test-integration-scoped:
	@pkgs=$$(node ../scripts/gatex/list-integration-pkgs.mjs) || exit 1; \
	if [ -n "$$pkgs" ]; then go test -tags=integration $$pkgs; else echo "test-integration-scoped: no integration-tagged packages"; fi

# GATEX-HOOK: packages affected by BASE_REF...HEAD plus workspace changes, then unit + scoped integration + lint on them.
test-affected:
	@pkgs=$$(node ../scripts/gatex/affected-go-pkgs.mjs --base "$(BASE_REF)") || exit 1; \
	if [ -z "$$pkgs" ]; then echo "test-affected: no backend changes since $(BASE_REF), skipping"; exit 0; fi; \
	echo "test-affected: $$pkgs"; \
	go test -tags=unit $$pkgs || exit 1; \
	int=$$(node ../scripts/gatex/list-integration-pkgs.mjs --filter-pkgs "$$pkgs") || exit 1; \
	if [ -n "$$int" ]; then go test -tags=integration $$int || exit 1; fi; \
	if command -v golangci-lint >/dev/null 2>&1; then \
		golangci-lint run --new-from-merge-base="$(BASE_REF)" $$pkgs; \
	else \
		echo "test-affected: golangci-lint not installed, running go vet"; \
		go vet $$pkgs; \
	fi

test-e2e:
	./scripts/e2e-test.sh

test-e2e-local:
	go test -tags=e2e -v -timeout=300s ./internal/integration/...
