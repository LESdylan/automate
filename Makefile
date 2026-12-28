SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c

ROOT := $(shell dirname "$$(git rev-parse --path-format=absolute --git-common-dir)")
TOOLS ?= $(ROOT)/.tools

export TOOLS
export PATH := $(TOOLS)/bin:$(TOOLS)/go/bin:$(PATH)
export GOPATH := $(TOOLS)/gopath
export GOCACHE := $(TOOLS)/gocache
export GOLANGCI_LINT_CACHE := $(TOOLS)/lintcache
export GOFLAGS := -modcacherw
export GOTOOLCHAIN := local

GOFILES = $(shell git ls-files -co --exclude-standard '*.go')

.PHONY: init fmt lint test gate

init:
	scripts/bootstrap-tools.sh

fmt:
	gofmt -w $(GOFILES)

lint:
	@unformatted="$$(gofmt -l $(GOFILES))"; test -z "$$unformatted" || { echo "gofmt needed:"; echo "$$unformatted"; exit 1; }
	go vet ./...
	golangci-lint run
	scripts/check-no-comments.sh

test:
	go test -race -count=1 ./...

gate: lint test
