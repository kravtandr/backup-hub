SHELL := /bin/bash
# macOS Make 3.81 resolves direct commands against its own PATH.
GO := .tools/go/bin/go
export PATH := $(CURDIR)/.tools/go/bin:$(CURDIR)/.tools/bin:$(CURDIR)/.tools/rest-server:$(PATH)
export GOTOOLCHAIN := local
export GOFLAGS := -mod=readonly
.DEFAULT_GOAL := build

.PHONY: setup lint test-fast test test-storage test-postgres test-compose test-k3s build verify demo hooks

setup:
	bash scripts/tools.sh
	$(GO) mod download
	$(GO) mod verify
	npm --prefix web ci --ignore-scripts --no-audit --no-fund

lint:
	@files="$$(gofmt -l cmd internal web/embed.go)" && { test -z "$$files" || { echo "Run gofmt on $$files" >&2; exit 1; }; }
	$(GO) vet ./...
	npm --prefix web run check

test-fast:
	$(GO) test -short -count=1 ./...
	npm --prefix web test
	node --test scripts/test/*.test.mjs

test:
	$(GO) test -race -count=1 ./...
	npm --prefix web test
	node --test scripts/test/*.test.mjs
	$(MAKE) test-storage
	$(MAKE) test-postgres

test-storage:
	$(GO) test -race -count=1 -tags restserver ./internal/engine -run '^TestAppendOnlyStorage$$' -v

test-postgres:
	bash scripts/test-postgres.sh

test-compose: build
	BH_TEST_DRIVER=compose node --test scripts/containers.test.mjs

test-k3s: build
	BH_TEST_DRIVER=k3s node --test scripts/containers.test.mjs

build:
	npm --prefix web run build
	mkdir -p .build
	$(GO) build -trimpath -o .build/backup-hub ./cmd/backup-hub

verify:
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) build
	node --test scripts/smoke.test.mjs
	BH_TEST_DRIVER=compose node --test scripts/containers.test.mjs

demo: build
	.build/backup-hub demo

hooks:
	bash scripts/hooks.sh
