# mavlink-device-video-service — Phase 1
COMPOSE := docker compose -f deploy/docker-compose.dev.yml
GO ?= go

.PHONY: build test vet lint up down logs smoke tidy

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

up:
	$(COMPOSE) up -d --build

down:
	$(COMPOSE) down --remove-orphans

logs:
	$(COMPOSE) logs -f --tail=200

smoke:
	./scripts/smoke-test.sh
