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

VERSION ?= dev
IMAGE_TAG ?= $(VERSION)
IMAGE ?= jobradar42:$(IMAGE_TAG)
export JOBRADAR_IMAGE_TAG := $(IMAGE_TAG)

.PHONY: init fmt lint test gate build dev docker-build docker-buildx docker-up docker-down dev-up dev-down smoke audit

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

build:
	go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/jobradar ./cmd/jobradar

dev:
	JOBRADAR_STORAGE_DRIVER=memory go run ./cmd/jobradar serve

docker-build:
	docker build --build-arg VERSION=$(VERSION) -t $(IMAGE) .

docker-buildx:
	docker buildx build --platform linux/amd64,linux/arm64 --build-arg VERSION=$(VERSION) --output type=cacheonly -t $(IMAGE) .

docker-up:
	docker compose --profile core up -d --build --wait

docker-down:
	docker compose --profile core down

dev-up:
	docker compose --profile development up -d --build --wait

dev-down:
	docker compose --profile development down

smoke:
	scripts/smoke-compose.sh

audit:
	govulncheck ./...
