SHELL := /bin/bash
export PATH := $(CURDIR)/.tools/go/bin:$(CURDIR)/.tools/bin:$(CURDIR)/.tools/rest-server:$(PATH)
export GOTOOLCHAIN := local
export GOFLAGS := -mod=readonly
.DEFAULT_GOAL := build

.PHONY: setup lint test-fast test test-storage test-postgres build verify demo hooks

setup:
	bash scripts/tools.sh
	go mod download
	go mod verify
	npm --prefix web ci --ignore-scripts --no-audit --no-fund

lint:
	@files="$$(gofmt -l cmd internal web/embed.go)" && { test -z "$$files" || { echo "Run gofmt on $$files" >&2; exit 1; }; }
	go vet ./...
	npm --prefix web run check

test-fast:
	go test -short -count=1 ./...
	npm --prefix web test

test:
	go test -race -count=1 ./...
	npm --prefix web test
	$(MAKE) test-storage
	$(MAKE) test-postgres

test-storage:
	go test -race -count=1 -tags restserver ./internal/engine -run '^TestAppendOnlyStorage$$' -v

test-postgres:
	bash scripts/test-postgres.sh

build:
	npm --prefix web run build
	mkdir -p .build
	go build -trimpath -o .build/backup-hub ./cmd/backup-hub

verify:
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) build
	node --test scripts/smoke.test.mjs

demo: build
	.build/backup-hub demo

hooks:
	bash scripts/hooks.sh
