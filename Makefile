SHELL := /bin/bash

GO ?= go
BIN := .build/devagent

.PHONY: build test vet fmt-check lint lint-extra check-clock check-secrets check-agents-md negative-tests replay coverage check clean

build:
	$(GO) build -o $(BIN) ./cmd/devagent

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt-check:
	@out=$$(gofmt -l cmd internal eval); \
	if [ -n "$$out" ]; then echo "gofmt needed for:"; echo "$$out"; exit 1; fi
	@echo "gofmt OK"

check-clock:
	bash scripts/check_clock.sh

check-secrets:
	bash scripts/check_secrets.sh

check-agents-md:
	bash scripts/check_agents_md.sh

negative-tests:
	bash scripts/negative_tests.sh

lint: fmt-check vet check-clock
	@for s in scripts/*.sh; do bash -n "$$s" || exit 1; done

# Optional: staticcheck/errcheck via golangci-lint when installed (.golangci.yml).
lint-extra:
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipped (config: .golangci.yml)"; fi

replay: build
	$(GO) test ./eval -run TestReplay -count=1 -v

coverage:
	$(GO) test ./internal/... -coverprofile=coverage.out
	@total=$$(go tool cover -func=coverage.out | awk '/^total:/ {gsub("%","",$$3); print $$3}'); \
	echo "total coverage: $$total%"; \
	awk -v t="$$total" 'BEGIN { if (t+0 < 85.0) { print "coverage below 85%"; exit 1 } }'

check: lint test coverage replay check-secrets check-agents-md negative-tests

clean:
	rm -rf .build/devagent .build/negative coverage.out
