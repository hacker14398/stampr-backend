# Load .env (if present) so DATABASE_URL etc. are available to make targets.
ifneq (,$(wildcard .env))
include .env
export
endif

MIGRATIONS_DIR := internal/db/migrations
# Migrations run as migration_role in staging/prod via MIGRATE_DATABASE_URL;
# locally they fall back to DATABASE_URL (the docker-compose superuser).
MIGRATE_DB := $(if $(MIGRATE_DATABASE_URL),$(MIGRATE_DATABASE_URL),$(DATABASE_URL))

.PHONY: run/api build test test/unit test/integration test/all lint deps spec-lint \
	migrate-up migrate-down migrate-version migrate-create migrate-force

run/api:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

# Default: fast unit tests with verbose output (no Postgres required).
test: test/unit

test/unit:
	@echo "=== unit tests ==="
	go test -v -count=1 ./...

# Integration tests (Postgres + migrations). Uses TEST_DATABASE_URL or DATABASE_URL from .env.
test/integration:
	@echo "=== integration tests (requires: docker compose up, make migrate-up) ==="
	@test -n "$(DATABASE_URL)" || (echo "error: DATABASE_URL not set — copy .env.example to .env"; exit 1)
	TEST_DATABASE_URL="$${TEST_DATABASE_URL:-$(DATABASE_URL)}" \
		go test -v -count=1 -tags=integration ./...

test/all: test/unit test/integration

lint:
	golangci-lint run ./...

# Lint the OpenAPI spec before it syncs to Postman (same check CI runs).
# Requires Node; uses npx so no global install is needed.
spec-lint:
	npx --yes @redocly/cli@^1 lint docs/api/openapi.yaml

deps:
	go mod tidy

# --- Database migrations -----------------------------------------------------
# Requires the golang-migrate CLI:  brew install golang-migrate

migrate-up:
	migrate -path $(MIGRATIONS_DIR) -database "$(MIGRATE_DB)" up

# Roll back the most recent migration.
migrate-down:
	migrate -path $(MIGRATIONS_DIR) -database "$(MIGRATE_DB)" down 1

migrate-version:
	migrate -path $(MIGRATIONS_DIR) -database "$(MIGRATE_DB)" version

# Create a new migration pair:  make migrate-create name=create_xyz
migrate-create:
	@test -n "$(name)" || (echo "usage: make migrate-create name=<desc>"; exit 1)
	migrate create -ext sql -dir $(MIGRATIONS_DIR) -seq $(name)

# Recover from a dirty state:  make migrate-force version=<n>
migrate-force:
	migrate -path $(MIGRATIONS_DIR) -database "$(MIGRATE_DB)" force $(version)
