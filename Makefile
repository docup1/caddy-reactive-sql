SHELL := /bin/sh
.SHELLFLAGS := -eu -c
.ONESHELL:

COMPOSE ?= docker compose
XCADDY ?= xcaddy
CADDY_VERSION ?= 2.10.2
SKILLS_REF ?= skills-ref
VERSION ?= sha-$(shell git rev-parse HEAD)
MODULE_VERSION ?= $(shell go list -m -f '{{.Version}}' github.com/docup1/caddy-reactive-sql@$(patsubst sha-%,%,$(VERSION)))
POSTGRES_PORT ?= 54329
CADDY_PORT ?= 8080
DATABASE_URL ?= postgres://postgres:reactive-sql-test@127.0.0.1:$(POSTGRES_PORT)/reactive_sql_test?sslmode=disable
SQLITE_DSN ?= :memory:

export CADDY_VERSION POSTGRES_PORT CADDY_PORT DATABASE_URL SQLITE_DSN

.PHONY: help dev down logs test build validate skill-test skill-package

help:
	@echo "make dev      Build and run the Caddy + PostgreSQL development stack"
	@echo "make test     Run plugin, PostgreSQL Caddy, and Agent Skill tests; stop containers afterward"
	@echo "make skill-test Validate and package the portable Agent Skill"
	@echo "make skill-package Build a version-pinned Agent Skill ZIP (VERSION defaults to this commit)"
	@echo "make build    Build a host-native Caddy binary with the plugin into bin/caddy"
	@echo "make validate Build locally, then adapt and validate both example Caddyfiles"
	@echo "make logs     Follow Compose service logs"
	@echo "make down     Stop Compose services and preserve the PostgreSQL volume"

dev:
	$(COMPOSE) up --build --wait
	@echo "Caddy is available at http://127.0.0.1:$(CADDY_PORT)"

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs --follow --tail=100

test:
	$(MAKE) skill-test
	@set -eu; \
		trap '$(COMPOSE) down' EXIT; \
		$(COMPOSE) up --build --wait; \
		TEST_DATABASE_URL="postgres://postgres:reactive-sql-test@127.0.0.1:$(POSTGRES_PORT)/reactive_sql_test?sslmode=disable" go test -race -count=1 -p 1 ./...; \
		go vet -p 1 ./...; \
		CADDY_BASE_URL="http://127.0.0.1:$(CADDY_PORT)" ./tests/smoke/caddy_postgres.sh; \
		$(COMPOSE) down; \
		trap - EXIT

build:
	command -v "$(XCADDY)" >/dev/null 2>&1 || { echo "xcaddy is required (go install github.com/caddyserver/xcaddy/cmd/xcaddy@v0.4.7)" >&2; exit 1; }
	mkdir -p bin
	$(XCADDY) build "v$(CADDY_VERSION)" --output ./bin/caddy --with github.com/docup1/caddy-reactive-sql/caddy --replace github.com/docup1/caddy-reactive-sql=.

validate: build
	./bin/caddy adapt --config examples/Caddyfile --adapter caddyfile --pretty >/dev/null
	./bin/caddy validate --config examples/Caddyfile --adapter caddyfile
	./bin/caddy adapt --config examples/Caddyfile.sqlite --adapter caddyfile --pretty >/dev/null
	./bin/caddy validate --config examples/Caddyfile.sqlite --adapter caddyfile

skill-test:
	$(SKILLS_REF) validate skills/reactive-sql-gateway
	CADDY_VERSION="$(CADDY_VERSION)" bash tests/skill_release_test.sh "sha-$$(git rev-parse HEAD)" "v0.0.0-20260101000000-0123456789ab"
	$(SKILLS_REF) validate dist/skill-package/reactive-sql-gateway

skill-package:
	VERSION="$(VERSION)" MODULE_VERSION="$(MODULE_VERSION)" CADDY_VERSION="$(CADDY_VERSION)" bash tests/package_skill.sh
