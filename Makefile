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

.PHONY: init fmt lint test gate build dev docker-build docker-buildx docker-up docker-down dev-up dev-down smoke e2e audit infra-fmt infra-validate infra-policy k8s-up k8s-down k8s-smoke k8s-lint lambda-zip test-dynamodb emulation-smoke automation-smoke ai-up ai-down ai-test-up ai-test-down ai-smoke cost-estimate extended-smoke extended-up extended-down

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

e2e:
	scripts/e2e-compose.sh

audit:
	govulncheck ./...

infra-fmt:
	terraform fmt -recursive infra/terraform

infra-validate:
	scripts/infra-validate.sh

infra-policy:
	mkdir -p .plans
	scripts/infra-plan-offline.sh development .plans/development.json
	scripts/infra-plan-offline.sh production .plans/production.json
	scripts/policy-check.sh .plans/development.json .plans/production.json
	scripts/policy-check.sh tests/policy/plans/good/applied.json
	@fail=0; while read -r fixture message; do if [ -z "$$fixture" ]; then continue; fi; IFS=',' read -r -a parts <<< "$$fixture"; args=(); for part in "$${parts[@]}"; do args+=("tests/policy/plans/bad/$$part"); done; if scripts/policy-check.sh "$${args[@]}" > .plans/fixture.out 2>&1; then printf 'not rejected: %s\n' "$$fixture"; fail=1; elif ! grep -Fq "$$message" .plans/fixture.out; then printf 'missing message [%s] for %s\n' "$$message" "$$fixture"; fail=1; fi; done < tests/policy/plans/bad/expected.txt; [ "$$fail" -eq 0 ]

k8s-up:
	scripts/k8s-up.sh

k8s-down:
	scripts/k8s-down.sh

k8s-smoke:
	scripts/k8s-smoke.sh

k8s-lint:
	helm lint --strict infra/kubernetes/helm/jobradar42
	helm template jobradar42 infra/kubernetes/helm/jobradar42 --set mode=cronjob >/dev/null
	helm template jobradar42 infra/kubernetes/helm/jobradar42 --set mode=server >/dev/null
	helm template jobradar42 infra/kubernetes/helm/jobradar42 --set mode=server --set mock.enabled=true >/dev/null
	helm template jobradar42 infra/kubernetes/helm/jobradar42 --set mode=cronjob --set n8n.enabled=true >/dev/null
	helm template jobradar42 infra/kubernetes/helm/jobradar42 --set mode=server --set mock.enabled=true --set n8n.enabled=true >/dev/null
	@for values in infra/kubernetes/helm/jobradar42/ci/*.yaml; do \
		echo "accept $$values"; \
		helm lint --strict --quiet infra/kubernetes/helm/jobradar42 -f "$$values"; \
		helm template jobradar42 infra/kubernetes/helm/jobradar42 -f "$$values" >/dev/null; \
	done
	@reject() { \
		local want="$$1" base="$$2" out; shift 2; \
		if out="$$(helm template jobradar42 infra/kubernetes/helm/jobradar42 -f "infra/kubernetes/helm/jobradar42/ci/$$base.yaml" "$$@" 2>&1 >/dev/null)"; then \
			echo "rendered but must fail: $$base $$*" >&2; return 1; \
		fi; \
		grep -qF -- "$$want" <<<"$$out" || { printf 'wrong failure for %s: %s\n' "$$base $$*" "$$out" >&2; return 1; }; \
		echo "reject $$base $$*"; \
	}; \
	reject 'config.metrics.enabled needs mode server' metrics --set mode=cronjob; \
	reject 'postgres.secretName and postgres.secretKey' postgres-pod --set postgres.secretName=; \
	reject 'postgres.egress.podLabels or postgres.egress.cidr' postgres-cidr --set postgres.egress.cidr=; \
	reject 'config.ai.base_url and config.ai.model' ai --set config.ai.model=; \
	reject 'config.ai.base_url must use a private IP address' ai --set config.ai.base_url=http://ollama.ollama.svc:11434; \
	reject 'governor limit for inference_operations' ai --set 'config.governor.limits[1].resource=other'; \
	reject 'ai.egress.podLabels' ai --set ai.egress.podLabels=null; \
	reject 'config.source_discovery.enabled needs an admin' source-discovery --set-json 'config.telegram.admin_user_ids=[]'; \
	reject 'must also be in config.telegram.allowed_user_ids' source-discovery --set 'config.telegram.allowed_user_ids[0]=1002'; \
	reject "additional properties 'mode' not allowed" metrics --set config.telegram.mode=webhook

lambda-zip:
	mkdir -p build
	printf '*\n' > build/.gitignore
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o build/bootstrap ./cmd/lambda
	scripts/zip-bootstrap.sh build/bootstrap build/bootstrap.zip

test-dynamodb:
	scripts/test-dynamodb.sh
	scripts/test-dynamodb-runtime.sh

emulation-smoke:
	scripts/smoke-emulation.sh

automation-smoke:
	scripts/smoke-automation.sh

extended-smoke:
	scripts/smoke-extended.sh

extended-up:
	docker compose --profile extended up -d --build --wait

extended-down:
	docker compose --profile extended down

ai-up:
	docker compose --profile ai up -d --build --wait

ai-down:
	docker compose --profile ai down

ai-test-up:
	docker compose --profile ai-test up -d --build --wait

ai-test-down:
	docker compose --profile ai-test down

ai-smoke:
	scripts/smoke-ai.sh

ESTIMATE_ARGS ?= -allow-over

cost-estimate:
	go run ./cmd/jobradar -config configs/jobradar.aws.json estimate $(ESTIMATE_ARGS)
