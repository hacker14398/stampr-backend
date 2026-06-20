# Load .env (if present) so DATABASE_URL etc. are available to make targets.
ifneq (,$(wildcard .env))
include .env
export
endif

MIGRATIONS_DIR := internal/db/migrations
# Migrations run as migration_role in staging/prod via MIGRATE_DATABASE_URL;
# locally they fall back to DATABASE_URL (the docker-compose superuser).
MIGRATE_DB := $(if $(MIGRATE_DATABASE_URL),$(MIGRATE_DATABASE_URL),$(DATABASE_URL))

.PHONY: run/api build test lint deps \
	migrate-up migrate-down migrate-version migrate-create migrate-force

run/api:
	go run ./cmd/api

build:
	go build -o bin/api ./cmd/api

test:
	go test ./...

lint:
	golangci-lint run ./...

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
