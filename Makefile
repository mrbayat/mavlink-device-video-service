# mavlink-device-video-service — Phase 6a
COMPOSE := docker compose -f deploy/docker-compose.dev.yml
COMPOSE_OPEN := docker compose -f deploy/docker-compose.open.yml
GO ?= go

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0-dev)

.PHONY: build test vet lint up up-open down logs smoke smoke-open tidy certs \
	dev-bench-identities dev-policy-grant dev-policy-revoke staging-check dist-staging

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

staging-check:
	./scripts/staging-check.sh

# Server deploy archive (compose, config, scripts, nginx snippets, STAGING.md).
dist-staging:
	mkdir -p dist/video-staging-$(VERSION)
	cp deploy/docker-compose.staging.yml dist/video-staging-$(VERSION)/
	cp .env.staging.example dist/video-staging-$(VERSION)/
	cp deploy/STAGING.md dist/video-staging-$(VERSION)/
	mkdir -p dist/video-staging-$(VERSION)/config \
		dist/video-staging-$(VERSION)/scripts \
		dist/video-staging-$(VERSION)/nginx-gateway
	cp config/mediamtx.staging.yml config/video-control.staging.yaml \
		dist/video-staging-$(VERSION)/config/
	cp scripts/staging-check.sh dist/video-staging-$(VERSION)/scripts/
	chmod 0755 dist/video-staging-$(VERSION)/scripts/staging-check.sh
	cp deploy/nginx-gateway/upstreams.conf deploy/nginx-gateway/servers.conf \
		dist/video-staging-$(VERSION)/nginx-gateway/
	COPYFILE_DISABLE=1 tar -C dist --owner=0 --group=0 -czf dist/video-staging-$(VERSION).tar.gz \
		video-staging-$(VERSION)
	@echo "wrote dist/video-staging-$(VERSION).tar.gz"
