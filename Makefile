# Orbiopanel developer tasks. Run on Linux (Ubuntu 24.04 or WSL2) with Go,
# Node + pnpm, Docker and buf installed. `make help` lists the targets.
SHELL := /usr/bin/env bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help

COMPOSE := docker compose -f deploy/compose.dev.yaml --env-file deploy/dev/.env
DEV_ENV := . deploy/dev/env.sh

.PHONY: help
help: ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-16s %s\n", $$1, $$2}'

## --- local environment -------------------------------------------------
.PHONY: install dev-env dev-up dev-down dev-reset migrate admin dev
install: ## Install JS dependencies from the lockfile
	pnpm install --frozen-lockfile

dev-env: ## Create deploy/dev/.env and master.key with random secrets (once)
	bash deploy/dev/make-env.sh

dev-up: dev-env ## Start Postgres, Redis and Mailpit (bound to 127.0.0.1)
	$(COMPOSE) up -d --wait

dev-down: ## Stop the dev services (data is kept)
	$(COMPOSE) down

dev-reset: ## Stop the dev services and DELETE their data volumes
	$(COMPOSE) down -v

migrate: ## Apply database migrations
	$(DEV_ENV) && go run ./apps/api/cmd/orbiopanel-api migrate up

admin: ## Create an admin user: make admin EMAIL=you@example.com NAME="Your Name"
	@test -n "$(EMAIL)" || { echo "usage: make admin EMAIL=you@example.com NAME='Your Name'"; exit 1; }
	$(DEV_ENV) && go run ./apps/api/cmd/orbiopanel-api admin create --email "$(EMAIL)" --name "$(or $(NAME),Administrator)"

dev: ## Run agent, API, worker, web and the dev proxy on http://localhost:8080
	bash deploy/dev/run.sh

## --- site runtime image ------------------------------------------------
OLS_IMAGE ?= orbiopanel/ols:dev
LITESPEED_KEY_FPR := 3E892522DB44E1B063D366C5011AA62DEDA1F085

.PHONY: images
images: ## Build the OpenLiteSpeed + PHP site image (OLS_IMAGE=orbiopanel/ols:dev)
	@gpg --show-keys --with-colons deploy/images/ols/litespeed-archive-keyring.gpg 2>/dev/null \
	  | grep -q '^fpr:::::::::$(LITESPEED_KEY_FPR):' \
	  || { echo "LiteSpeed key fingerprint mismatch in deploy/images/ols"; exit 1; }
	docker build -t "$(OLS_IMAGE)" deploy/images/ols

## --- code generation ---------------------------------------------------
.PHONY: gen gen-check
gen: ## Regenerate sqlc, protobuf, OpenAPI and TS types
	cd apps/api && sqlc generate
	cd packages/proto && buf generate
	go run ./apps/api/cmd/orbiopanel-api openapi > apps/api/openapi.json
	pnpm --filter @orbiopanel/types gen

gen-check: gen ## Fail if generated files are out of date
	git diff --exit-code -- apps/api/internal/db/sqlc packages/proto/gen apps/api/openapi.json packages/types/src

## --- checks ------------------------------------------------------------
.PHONY: lint test test-go test-agent-root test-go-integration test-web e2e fuzz security check
lint: ## Lint Go, proto and TypeScript
	golangci-lint run ./apps/api/... ./apps/agent/... ./packages/proto/...
	cd packages/proto && buf lint
	pnpm format:check
	pnpm -r lint
	pnpm -r typecheck
	python3 deploy/scripts/check-bidi.py
	python3 deploy/scripts/check-contrast.py > /dev/null

test-go: ## Go unit tests (with the race detector)
	go test -race ./apps/api/... ./apps/agent/... ./packages/proto/...

test-agent-root: ## Agent tests that need root (real users, ownership, symlink checks; containers with ORBIO_TEST_OLS_IMAGE)
	@# Root gets its own build cache, so it never leaves root-owned files in yours.
	sudo env "PATH=$$PATH" GOCACHE=/tmp/orbiopanel-root-gocache GOMODCACHE="$$(go env GOMODCACHE)" \
	  ORBIO_TEST_OLS_IMAGE="$(ORBIO_TEST_OLS_IMAGE)" \
	  go test -count=1 -run Linux ./apps/agent/internal/commands/

test-go-integration: ## Go integration tests against the dev Postgres and Redis
	$(DEV_ENV) && ORBIO_INTEGRATION=1 go test -race -count=1 -tags integration ./apps/api/...

test-web: ## Vitest unit tests
	pnpm --filter @orbiopanel/web test

test: test-go test-web ## All unit tests

e2e: ## Playwright end-to-end tests (needs `make dev` running)
	$(DEV_ENV) && pnpm --filter @orbiopanel/web test:e2e

fuzz: ## Run each Go fuzz target for 30s
	for t in FuzzClean:./apps/agent/internal/pathsafe FuzzParsers:./apps/agent/internal/commands FuzzValidateMeta:./apps/agent/internal/server FuzzSiteInputs:./apps/api/internal/validate \
	         FuzzEmail:./apps/api/internal/validate FuzzDomain:./apps/api/internal/validate FuzzRedact:./apps/api/internal/audit \
	         FuzzCSRF:./apps/api/internal/auth FuzzBackupCode:./apps/api/internal/auth FuzzOpen:./apps/api/internal/crypto \
	         FuzzAccountName:./apps/agent/internal/commands FuzzParsePasswd:./apps/agent/internal/commands \
	         FuzzRuntimeInputs:./apps/agent/internal/commands; do \
	  go test -run '^$$' -fuzz "^$${t%%:*}$$" -fuzztime 30s "$${t#*:}"; \
	done

security: ## Dependency and static security scans
	govulncheck ./apps/api/... ./apps/agent/... ./packages/proto/...
	pnpm audit --prod --audit-level high
	semgrep scan --config .semgrep.yml --metrics=off --error
	python3 deploy/scripts/semgrep-selftest.py
	trivy fs --scanners vuln,secret,misconfig --exit-code 1 --severity HIGH,CRITICAL .

check: lint test security gen-check ## Everything CI runs, except e2e
