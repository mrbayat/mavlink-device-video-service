# mavlink-device-video-service — Phase 6a
COMPOSE := docker compose -f deploy/docker-compose.dev.yml
COMPOSE_OPEN := docker compose -f deploy/docker-compose.open.yml
GO ?= go

.PHONY: build test vet lint up up-open down logs smoke smoke-open tidy certs \
	dev-bench-identities dev-policy-grant dev-policy-revoke

build:
	$(GO) build -o bin/video-control ./cmd/video-control

test:
	$(GO) test ./... -count=1

vet:
	$(GO) vet ./...

lint:
	@command -v golangci-lint >/dev/null 2>&1 && golangci-lint run ./... || echo "golangci-lint not installed; skipped"

tidy:
	$(GO) mod tidy

certs:
	./scripts/gen-dev-certs.sh

# DEV ONLY — Phase 6b bench identities + policy snapshots (output under deploy/bench/).
dev-bench-identities:
	./scripts/gen-dev-certs.sh bench

# DEV ONLY — publish grant/revoke snapshots to the secured compose Kafka.
dev-policy-grant:
	./scripts/dev-policy-publish.sh grant

dev-policy-revoke:
	./scripts/dev-policy-publish.sh revoke

up: certs
	$(COMPOSE) up -d --build

up-open:
	$(COMPOSE_OPEN) up -d --build

down:
	-$(COMPOSE) down --remove-orphans
	-$(COMPOSE_OPEN) down --remove-orphans

logs:
	$(COMPOSE) logs -f --tail=200

smoke:
	./scripts/smoke-test.sh

smoke-open:
	./scripts/smoke-open.sh
