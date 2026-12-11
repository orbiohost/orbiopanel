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

dev-up: dev-env ## Start Postgres, Redis, Mailpit (bound to 127.0.0.1) and MariaDB (socket only)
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

dev: bin/caddy ## Run agent, API, worker, web, Caddy and the dev proxy on http://localhost:8080
	bash deploy/dev/run.sh

## Caddy for development and tests (production installs Caddy's own package).
## The checksum is the release's caddy_<version>_checksums.txt entry.
CADDY_VERSION := 2.11.9
CADDY_SHA512 := 0e85544340290a16ce4bfb76fe7d65e9de1bf3a6e67f5ccfff30b30d27ea4c73e078077b7bf3e58ae60b6b12e44327705287059c775bca5782e8ee85ea7edd75

.PHONY: caddy
caddy: bin/caddy ## Download the pinned Caddy binary to bin/caddy (checksum verified)
bin/caddy:
	@mkdir -p bin
	@tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	  curl -fsSL -o "$$tmp/caddy.tgz" "https://github.com/caddyserver/caddy/releases/download/v$(CADDY_VERSION)/caddy_$(CADDY_VERSION)_linux_amd64.tar.gz"; \
	  echo "$(CADDY_SHA512)  $$tmp/caddy.tgz" | sha512sum -c --quiet; \
	  tar -xzf "$$tmp/caddy.tgz" -C "$$tmp" caddy; \
	  install -m 0755 "$$tmp/caddy" bin/caddy
	@bin/caddy version

## --- site runtime image ------------------------------------------------
OLS_IMAGE ?= orbiopanel/ols:dev
NODE_IMAGE ?= orbiopanel/node:dev
PYTHON_IMAGE ?= orbiopanel/python:dev
RUBY_IMAGE ?= orbiopanel/ruby:dev
LITESPEED_KEY_FPR := 3E892522DB44E1B063D366C5011AA62DEDA1F085

.PHONY: images
images: ## Build the site image (OLS_IMAGE=orbiopanel/ols:dev) and the app images (NODE_IMAGE, PYTHON_IMAGE, RUBY_IMAGE: orbiopanel/<runtime>:dev)
	@gpg --show-keys --with-colons deploy/images/ols/litespeed-archive-keyring.gpg 2>/dev/null \
	  | grep -q '^fpr:::::::::$(LITESPEED_KEY_FPR):' \
	  || { echo "LiteSpeed key fingerprint mismatch in deploy/images/ols"; exit 1; }
	docker build -t "$(OLS_IMAGE)" deploy/images/ols
	docker build -t "$(NODE_IMAGE)" deploy/images/node
	docker build -t "$(PYTHON_IMAGE)" deploy/images/python
	docker build -t "$(RUBY_IMAGE)" deploy/images/ruby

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
.PHONY: lint test test-go test-agent-root test-agent-quota test-edge-config test-go-integration test-web e2e fuzz security check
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

test-agent-root: ## Agent tests that need root (real users, ownership, symlink checks; containers with ORBIO_TEST_OLS_IMAGE, databases with ORBIO_TEST_MARIADB_SOCKET)
	@# Root gets its own build cache, so it never leaves root-owned files in yours.
	sudo env "PATH=$$PATH" GOCACHE=/tmp/orbiopanel-root-gocache GOMODCACHE="$$(go env GOMODCACHE)" \
	  ORBIO_TEST_OLS_IMAGE="$(ORBIO_TEST_OLS_IMAGE)" ORBIO_TEST_MARIADB_SOCKET="$(ORBIO_TEST_MARIADB_SOCKET)" \
	  ORBIO_TEST_WORDPRESS="$(ORBIO_TEST_WORDPRESS)" \
	  go test -count=1 -timeout 30m -run '$(or $(RUN),Linux)' ./apps/agent/internal/commands/

test-agent-quota: ## Disk limits on a real file system: a temporary ext4 image with quotas, mounted only for the test (needs root)
	@dir=$$(mktemp -d) && trap "sudo umount -l $$dir/mnt 2>/dev/null; rm -rf $$dir" EXIT && \
	  mkdir $$dir/mnt && chmod 711 $$dir && truncate -s 400M $$dir/disk.img && \
	  mkfs.ext4 -q -O quota -E quotatype=usrquota $$dir/disk.img && \
	  sudo mount -o loop,usrquota $$dir/disk.img $$dir/mnt && sudo chmod 711 $$dir/mnt && \
	  sudo env "PATH=$$PATH" GOCACHE=/tmp/orbiopanel-root-gocache GOMODCACHE="$$(go env GOMODCACHE)" \
	  ORBIO_TEST_QUOTA_ROOT="$$dir/mnt" go test -count=1 -v -run '^TestLinuxDiskLimit' ./apps/agent/internal/commands/

test-edge-config: bin/caddy ## Render a sample edge config and check it with the real Caddy
	@dir=$$(mktemp -d) && trap "rm -rf $$dir" EXIT && \
	  ORBIO_TEST_EDGE_DUMP=$$dir go test -count=1 -run "^TestEdgeConfigDump\$$" ./apps/agent/internal/commands && \
	  bin/caddy validate --config $$dir/caddy.json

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
	         FuzzRuntimeInputs:./apps/agent/internal/commands FuzzArchiveName:./apps/agent/internal/commands \
	         FuzzDbNames:./apps/agent/internal/commands FuzzParseCaddyTraffic:./apps/agent/internal/commands \
	         FuzzCronSchedule:./apps/agent/internal/commands FuzzCronSchedule:./apps/api/internal/validate \
	         FuzzAppInputs:./apps/api/internal/validate FuzzAgentGitInputs:./apps/agent/internal/commands FuzzParseUpload:./apps/api/internal/certs \
	         FuzzParseZoneFile:./apps/api/internal/validate FuzzMailNames:./apps/agent/internal/commands; do \
	  go test -run '^$$' -fuzz "^$${t%%:*}$$" -fuzztime 30s "$${t#*:}"; \
	done

security: ## Dependency and static security scans
	govulncheck ./apps/api/... ./apps/agent/... ./packages/proto/...
	pnpm audit --prod --audit-level high
	semgrep scan --config .semgrep.yml --metrics=off --error
	python3 deploy/scripts/semgrep-selftest.py
	trivy fs --scanners vuln,secret,misconfig --exit-code 1 --severity HIGH,CRITICAL .

check: lint test security gen-check ## Everything CI runs, except e2e
