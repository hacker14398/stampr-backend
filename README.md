# Stampr Backend

Go backend for the **Visa Application Portal** — destination discovery, online visa applications, payments, document handling, and status tracking, with an admin panel for internal operations.

This repo is at an early stage: a minimal, bootable API (config + Postgres/Redis wiring + health probes) plus database-migration tooling. Features are built slice by slice and tracked in **Linear** (project *stmapr-backend*).

- **Engineering reference:** [`docs/TECHNICAL-DESIGN.md`](docs/TECHNICAL-DESIGN.md) — architecture, API surface, conventions, current status.
- **Requirements spec:** [`docs/spec/00-index.md`](docs/spec/00-index.md) — the full 12-section product/technical spec.

---

## Prerequisites

| Tool | Version | Notes |
|------|---------|-------|
| Go | 1.25+ | matches `go.mod` |
| Docker + Compose | recent | runs local Postgres + Redis |
| golang-migrate CLI | latest | DB migrations — `brew install golang-migrate` |
| make | any | task runner |

---

## Quick start

From the repo root:

```bash
# 1. Start Postgres + Redis (background)
docker compose up -d

# 2. Create your local env file (defaults already match docker-compose)
cp .env.example .env

# 3. Apply database migrations
make migrate-up

# 4. Run the API
make run/api
```

Then verify it's healthy:

```bash
curl localhost:8080/healthz   # {"status":"ok"}
curl localhost:8080/readyz    # {"status":"ready","checks":{"postgres":"ok","redis":"ok"}}
```

`/healthz` is liveness (always OK while the process runs). `/readyz` is readiness — it returns `503` until both Postgres and Redis are reachable.

---

## Configuration

Config is read from environment variables. In development, a `.env` file in the working directory is loaded automatically (it never overrides variables already set in the environment, so real env/secrets win in staging and prod).

**Required:** `DATABASE_URL`, `REDIS_URL`. **Optional:** `ENV` (default `development`), `PORT` (default `8080`), plus connection-pool tuning knobs — all documented with their defaults in [`.env.example`](.env.example).

---

## Local services (docker-compose)

| Service | Image | Address | Credentials |
|---------|-------|---------|-------------|
| Postgres | `postgres:16` | `localhost:5432` | db `stampr`, user `user`, password `password` |
| Redis | `redis:7` | `localhost:6379` | — |

```bash
docker compose ps          # status
docker compose logs -f db  # follow logs (or: redis)
docker compose down        # stop (keeps data)
docker compose down -v     # stop and delete data volumes
```

---

## Database migrations

Migrations use [golang-migrate](https://github.com/golang-migrate/migrate); SQL files live in `internal/db/migrations/` (`NNNNNN_name.up.sql` / `.down.sql`).

```bash
make migrate-up                     # apply all pending migrations
make migrate-down                   # roll back the most recent migration
make migrate-version                # show current schema version
make migrate-create name=create_x   # scaffold a new up/down pair
make migrate-force version=N        # recover from a dirty state
```

The Makefile auto-loads `.env`. Migrations target `MIGRATE_DATABASE_URL` if set (intended for a dedicated `migration_role` in staging/prod — see [`deploy/sql/roles.sql`](deploy/sql/roles.sql)), otherwise they fall back to `DATABASE_URL`.

> Currently there is one bootstrap migration (`000001`: extensions + a shared `updated_at` trigger). Domain tables are added with their features.

---

## Make targets

| Target | What it does |
|--------|--------------|
| `make run/api` | run the API server |
| `make build` | build the API binary into `bin/` |
| `make test` | `go test ./...` |
| `make lint` | `golangci-lint run ./...` |
| `make deps` | `go mod tidy` |
| `make migrate-*` | database migrations (see above) |

---

## Project layout

```
cmd/api/                 API entrypoint (config → db → redis → server)
internal/
  config/                env loader (+ .env support)
  db/                    Postgres pool (pgx)
  cache/                 Redis client (go-redis)
  server/                chi router, /healthz, /readyz
  db/migrations/         SQL migrations (golang-migrate)
deploy/sql/roles.sql     DB roles for staging/prod
docs/
  TECHNICAL-DESIGN.md    living engineering reference (start here)
  spec/                  full requirements specification
docker-compose.yml       local Postgres + Redis
```

---

## Workflow

- Branches: **`main`** (release) ← **`dev`** (integration) ← feature branches.
- Name feature branches per Linear issue: `feature/ST-<n>-<desc>`, `bugfix/ST-<n>-<desc>`, `chore/ST-<n>-<desc>`.
- Open PRs into `dev`. See `docs/TECHNICAL-DESIGN.md` §12 for the full workflow.
