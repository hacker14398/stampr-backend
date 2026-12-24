# Stampr Backend — Technical Design & Engineering Reference

**Status**: Living document · **Owner**: Backend engineering · **Last updated**: 2026-12-21

This is the **main working document** for building the Stampr backend (the Visa Application Portal). It describes how the system is designed, the full API surface, the conventions every change follows, and the current state of the code. It is updated on **every** change that affects design, schema, API, state machines, jobs, integrations, or security posture.

It sits alongside, and does not replace, the detailed requirements specification in [`docs/spec/`](./spec/00-index.md). The spec is the *why and what* (locked requirements from five rounds of gathering); this document is the *how we build and where it stands*. Where the two disagree, that is a bug to reconcile — see [§14 Current status & divergences](#14-current-status--divergences-to-reconcile).

---

## How to use and maintain this document

- **Before writing code** for a feature, read the relevant section here, then the matching deep section in `docs/spec/`.
- **Every PR that changes behaviour updates this document in the same PR.** A PR that changes an endpoint, a table, a state transition, a job, or a security control without updating the corresponding section here (and the spec) is sent back in review.
- Keep the **[Change log](#16-change-log)** at the bottom current — one line per meaningful change.
- Deep details that are long and stable (full DDL, full alarm list, full email template JSON) live in `docs/spec/` and are *referenced* from here, not duplicated, to avoid drift. Everything an engineer needs day-to-day is in this file.

### Document map

| § | Section | Mirrors spec |
|---|---------|--------------|
| 1 | [System overview](#1-system-overview) | 01 |
| 2 | [Architecture](#2-architecture) | 06, 08, 11 |
| 3 | [Domain model](#3-domain-model) | 02 |
| 4 | [Data model](#4-data-model) | 03 |
| 5 | [State machines](#5-state-machines) | 04 |
| 6 | [API surface](#6-api-surface) | 05 |
| 7 | [Async jobs & workers](#7-async-jobs--workers) | 06 |
| 8 | [Integrations](#8-integrations) | 07 |
| 9 | [Security & compliance](#9-security--compliance) | 09 |
| 10 | [Observability & operations](#10-observability--operations) | 10 |
| 11 | [Infrastructure & deployment](#11-infrastructure--deployment) | 08 |
| 12 | [CI/CD & release](#12-cicd--release) | 11 |
| 13 | [Engineering conventions & how to add a feature](#13-engineering-conventions--how-to-add-a-feature) | — |
| 14 | [Current status & divergences to reconcile](#14-current-status--divergences-to-reconcile) | — |
| 15 | [Open items & v2](#15-open-items--v2) | 12 |
| 16 | [Change log](#16-change-log) | — |

---

## 1. System overview

The Visa Application Portal is a B2C + B2B web platform where users discover visa destinations, complete applications online, pay fees, upload and reuse documents, and track status to a decision. Most applications are processed **manually** by an in-house operations team, with the architecture designed to plug in direct e-visa API integrations per country later.

Two surfaces, one backend:

1. **User Portal** (`/api/v1/*`) — individuals and businesses applying for visas.
2. **Admin Panel** (`/api/v1/admin/*`) — internal staff (Admin / Manager / Worker) reviewing documents, transitioning applications, managing bookings, content, refunds, and reporting.

Launch posture: **India-first**, INR-only pricing, MSG91 OTP SMS, Razorpay payments, `ap-south-1` (Mumbai) for data residency under the DPDP Act 2023. The data model is currency-aware to keep international expansion open.

### Stack at a glance

| Layer | Choice | Notes |
|-------|--------|-------|
| Language | Go (`go.mod` pins **1.25**; spec text says 1.22+) | single-binary, two entrypoints |
| HTTP | `go-chi/chi/v5` | idiomatic `net/http` |
| Database | PostgreSQL 16 (RDS) | ACID for payments, JSONB where flexible |
| DB access | `pgx/v5` (+ `sqlc` planned) | type-safe SQL, no ORM |
| Cache / sessions / queue | Redis 7 (ElastiCache) | one backing store, three concerns |
| Async queue | Asynq (`hibiken/asynq`) | Redis-backed jobs + cron |
| File storage | AWS S3 (3 buckets) | raw / clean (SSE-KMS) / static |
| OCR | AWS Textract `AnalyzeID` | passport MRZ |
| Antivirus | ClamAV (`clamd`) | sidecar / co-located daemon |
| SMS | MSG91 | India DLT compliant |
| Email | AWS SES | transactional |
| Payments | Razorpay | UPI-native, India-first |
| Errors | Sentry | with PII scrubbing |
| CDN / DNS / TLS | CloudFront / Route 53 / ACM | frontend + static assets only |
| Compute (launch) | single EC2 + systemd | cost-minimal |
| Compute (target) | ECS Fargate | zero-downtime, autoscale |
| Observability | CloudWatch + Sentry + OpenTelemetry | |

Module path: `github.com/hacker14398/stampr-backend`.

### v1 scope boundaries (quick reference)

In scope: email+phone signup with OTP, Individual + Business accounts, multi-applicant profiles with document reuse, destination catalogue, booking → pay (single Razorpay transaction), application tracking, in-app + email + SMS notifications, document upload with virus scan + passport OCR, passport-expiry alerts, static content, DPDP consent/export/erasure, admin panel with TOTP, 3-role RBAC, worker queue with country routing, 20-state internal machine, pricing matrix CRUD, admin-initiated refunds, reporting, audit log.

Out of scope (v1): direct e-visa APIs, partner logins, WebSocket push, self-serve refunds, SLA alerting, PDF form download, fraud fingerprinting, multi-currency, multi-region, PITR, secrets auto-rotation, end-user 2FA, admin VPN/IP allowlist, mobile apps, multi-user Business accounts. Full list and rationale in [§15](#15-open-items--v2) / [spec 12](./spec/12-open-items-and-roadmap.md).

Always out of scope: physical document collection, biometric appointments, visa stamping, approval guarantees, travel services.

---

## 2. Architecture

### 2.1 Shape: modular monolith, two binaries

One Go module, two entrypoints that share all `internal/` packages:

- **`cmd/api`** — the HTTP server (chi router, graceful shutdown, `/health`). Serves both user and admin APIs; admin is distinguished by host (`admin.example.com`) and route prefix (`/api/v1/admin/*`), not a separate binary.
- **`cmd/worker`** — the Asynq worker: processes queued jobs and runs scheduled (cron) jobs. Same DB and Redis, different concern.

This is ADR-003 (modular monolith over microservices). Extraction of `auth`/`notification`/`payment` into services is an explicit v2 question with trigger criteria, not a v1 concern.

### 2.2 Layering

Strict one-directional dependencies:

```
http handlers ──► services (domain logic) ──► repo interfaces ──► repo/postgres
      │                  │                          ▲
      │                  ├──► state (FSM validator)  │
      │                  ├──► audit                   │
      │                  └──► adapters (sms/email/storage/ocr/payment/...) (interfaces)
      └──► middleware (auth, rbac, ratelimit, idempotency, security headers, request-id)
```

Rules:
- Handlers do HTTP only: decode, validate shape, call a service, encode the response/error envelope. No business logic, no SQL.
- Services own business rules and transactions. They depend on **repo interfaces** (`internal/repo`), never on the concrete Postgres types.
- All external systems are reached through **adapter interfaces** (ADR-005); concrete providers are wired at startup. Calling code never imports a concrete provider.
- State transitions go through the single FSM validator in `internal/state` ([§5](#5-state-machines)). No transition logic in handlers.
- Audit writes go through `audit.Append(...)` only ([§9.7](#97-audit-log-immutability)).

### 2.3 Target package layout (spec 11.1)

```
cmd/{api,worker}/main.go
internal/
  auth/ account/ applicant/ booking/ application/        # domain services
  payment/razorpay/  document/  consent/  notification/
  sms/msg91/  email/ses/  storage/s3/  ocr/textract/  antivirus/clamav/
  state/          # FSM definitions + validator (single source of truth)
  audit/          # append-only audit writer
  jobs/           # async job handlers (by domain)
  worker/         # asynq server + scheduler
  http/{middleware,handlers,admin}/
  db/{queries,migrations}/    # sqlc-generated queries + golang-migrate files
  config/  crypto/  ratelimit/  observability/
docs/{spec,runbooks,diagrams,adr}/
deploy/{docker,terraform,scripts}/
tests/{integration,e2e}/
```

### 2.4 Current layout (as built)

One binary today (`cmd/api`). The worker returns with the first async job (D5). Every external integration ships **fake-first** behind an interface. `internal/wiring` picks the fake or the real adapter from config.

```
cmd/api/main.go                 # config → logger → db → redis → wiring → server.Run; graceful shutdown
internal/
  config/                       # env loader (+ .env), fail-fast
  observability/                # JSON slog logger + request-logging middleware
  db/{db.go,migrations/}        # pgxpool + golang-migrate files (000001–000020)
  cache/                        # go-redis client
  server/server.go              # chi router; composes every route group under /api/v1
  wiring/                       # builds repos/services/handlers; adapter selection (fake vs real)
  domain/                       # entities + enums (account, applicant, catalogue, booking, application, payment, documents)
  repo/ + repo/postgres/        # storage interfaces + hand-written pgx implementations
  state/                        # booking + application FSMs (CanTransition) + internal→user-facing map
  auth/{signup,otp,login,session,token,password,passwordreset,passwordchange}/
                                # session: cookie sessions + the shared auth context; token: mobile bearer tokens (D30)
  profile/                      # PATCH /me + verify-before-switch email change
  applicant/  applicantdoc/     # applicants CRUD; identity-document upload/scan
  catalogue/                    # destinations, visa types, pricing, quote engine
  booking/                      # draft booking lifecycle; application reads (detail, status history, preview)
  payment/{fake,razorpay}/      # gateway seam; Razorpay signature/HMAC verify (live order creation pending)
  document/                     # application-document upload/scan
  storage/fake  scan/fake       # S3 / ClamAV seams (fake only so far)
  sms/{fake,msg91}  email/{fake,smtp}  # notification adapters; notify/template holds the message catalog
  weblink/                      # web-app links put in emails (WEB_BASE_URL)
  fieldcrypt/                   # AES-256-GCM field encryption + blind index (KMS stand-in, D3)
  ratelimit/                    # Redis counters (login throttling)
  consent/                      # consent catalog (versioned text snapshots)
  http/{apierr,response,validate,handlers/*}
```

Work is tracked in Linear (project *stmapr-backend*). The layout grows toward [§2.3](#23-target-package-layout-spec-111) as features land.

### 2.5 Request lifecycle (HTTP)

Middleware order is fixed (spec 5.13) — see [§6.4](#64-middleware-order). A state-changing request: request-id → log → recover → CORS → security headers → rate limit → idempotency → authn → authz/role → body validation → handler → (post-handler) audit capture.

### 2.6 Configuration

Loaded once at startup, **fail fast** if any required value is missing (the process refuses to start). Target load priority (spec 8.7): env vars override Secrets Manager override baked-in defaults. Today the loader is env-only (`internal/config`); Secrets Manager integration is pending ([§14](#14-current-status--divergences-to-reconcile)). As a local-dev convenience, `config.Load` also reads a `.env` file from the working directory if present (`internal/config/dotenv.go`) — it only fills variables that aren't already set, so real env vars and prod secrets always win. All timestamps are `timestamptz` UTC; money is integer **paise**; phone is **E.164**; IDs are **UUID (v7 preferred)**.

---

## 3. Domain model

Nine primary entities plus content/audit/ops supporting entities. Naming: singular noun for entities, `snake_case` for fields/tables. Full detail in [spec 02](./spec/02-domain-model.md).

```
Account (Individual | Business)
 ├─ owns ─► Applicant (1..N) ─► ApplicantDocument (0..N)
 ├─ creates ─► Booking (0..N) ── for one ─► Destination + VisaType
 │              ├─ contains ─► Application (1..N) ── for one ─► Applicant
 │              │                ├─ ApplicationDocument (0..N)
 │              │                ├─ ApplicationStateHistory (1..N)
 │              │                └─ ApplicationNote (0..N, internal)
 │              └─ has one ─► Payment ─► Refund (0..N)
 ├─ grants ─► Consent (versioned, granular)
 └─ receives ─► Notification (0..N)

StaffUser (Admin | Manager | Worker) ─► reviews Applications, acts on AuditLog
Destination ─► VisaType ─► PricingMatrix
Content: FAQ, BlogArticle, Testimonial, StaticPage   ·   Partner (reserved, v2)
```

### 3.1 Entity cheat-sheet

| Entity | Purpose | Key fields / rules |
|--------|---------|--------------------|
| **Account** | login-holder | `individual`/`business`; unique lowercased email + E.164 phone; bcrypt cost 12; Individual auto-creates applicant #1, Business does not; status `active`/`suspended`/`pending_erasure`/`erased` |
| **Applicant** | person a visa is for | passport number/MRZ **field-encrypted**; one current passport (new upload overwrites + old S3 object hard-deleted); unique `(account_id, passport_number)` |
| **ApplicantDocument** | reusable doc (passport, photo, etc.) | per-type staleness threshold; `scan_status`, `ocr_status`; only one active passport |
| **Booking** | payment + management container | exactly one country + one visa type; holds 1..N applications; group discount locked at quote time; editable only while `draft` |
| **Application** | atomic unit of work | one applicant × country × visa type; fees locked per-application (paise); 20-state internal + 5-state user-facing; worker must match country specialisation |
| **ApplicationDocument** | trip-specific doc | itinerary, hotel, flight, invitation, cover letter, sponsor, additional |
| **ApplicationStateHistory** | per-app transition log | from/to, actor (account/staff/system), `reason` (required for some), metadata |
| **ApplicationNote** | internal staff note | not shown to applicant; pinnable |
| **Destination / VisaType / PricingMatrix** | catalogue + pricing | pricing keyed by `(visa_type × speed × validity × entry × age_band)`; null dimension = "applies to all" |
| **StaffUser** | internal user (separate auth domain) | role + `country_specializations[]`; TOTP mandatory; stricter password policy |
| **Payment / Refund** | Razorpay money flow | one payment per booking; refund is per-application **service fee only** (no partial, no embassy fee) |
| **Consent** | DPDP granular consent | stores exact text snapshot + IP + UA + version at grant time |
| **Notification** | persisted notification | fan-out across `in_app`/`email`/`sms`; tracks attempted/delivered |
| **AuditLog** | append-only record | INSERT/SELECT only for app role; 1-year retention |

### 3.2 Invariants that must hold everywhere

1. **Money** is integer paise, never float; `currency` column exists but is `INR` in v1.
2. **One active application per `(applicant, country, visa_type)`** — enforced by a Postgres partial unique index. "Active" = not in `{visa_issued/delivered, rejected/closed, cancelled, refunded}`.
3. **Worker country specialisation** is enforced at both API layer and DB trigger; empty specialisation list = all countries.
4. **Service fee refundable** on `cancelled`/`rejected`; **embassy fee never refundable**.
5. **Soft delete** via `deleted_at` for most entities; hard delete only for infected documents and DPDP erasure.
6. **Idempotency** optional on all writes, **required** on payment order creation.
7. `user_facing_status` is written by the same code path that writes `internal_status` (never computed at read time — avoids drift).

---

## 4. Data model

Full DDL, indexes, constraints, triggers, roles, and grants in [spec 03](./spec/03-data-model.md). This section is the working summary.

### 4.1 Tables

**Core**: `accounts`, `account_users` (dormant multi-user Business), `applicants`, `applicant_documents`, `destinations`, `visa_types`, `pricing_matrix`, `bookings`, `applications`, `application_documents`, `application_state_history`, `application_notes`, `staff_users`, `payments`, `refunds`, `consents`, `notifications`, `audit_log`, `partners` (reserved, dormant).

**Content**: `faqs`, `blog_articles`, `testimonials`, `static_pages`.

**Auxiliary**: `otp_codes`, `password_reset_tokens`, `webhook_events`, `login_attempts`. (An `idempotency_records` table — TTL 24h — backs general idempotency per spec 9.9, and `email_suppressions` backs SES bounce handling per spec 7.4.)

### 4.2 Conventions

- PKs are UUID (v7 preferred for index locality). `destinations` PK is the ISO-3166-1 alpha-3 `country_code`.
- All timestamps `timestamptz` (UTC). All money columns `*_paise BIGINT`.
- JSONB for flexible blobs (`address`, `ocr_data`, audit `before`/`after`, notification `payload`).
- Soft delete: `deleted_at timestamptz NULL` where applicable; `is_active boolean` for catalogue/document deactivation.
- Enums are modelled as Postgres enum types (spec 3.3) and mirrored by Go `domain` constants (`internal/domain/enums.go`).

### 4.3 Field-level encryption

These columns are encrypted by the **application** before INSERT and decrypted on SELECT (so a stolen DB dump is unreadable without KMS):

`applicants.passport_number_enc`, `applicants.passport_mrz_data_enc`, `applicants.aadhaar_number_enc` (optional slot), `applicants.pan_number_enc` (optional slot), `staff_users.totp_secret_enc`, and `notifications.payload` when it contains decrypted PII. `otp_codes.code_hash` is **bcrypt-hashed**, not encrypted.

Target scheme: AWS Encryption SDK envelope encryption, KMS-managed CMK, per-field data keys, version-byte-prefixed base64 blob. Names/email/phone/DOB/address are **not** field-encrypted (RDS-level encryption suffices). See divergence D3 in [§14](#14-current-status--divergences-to-reconcile). Today `internal/fieldcrypt` does local AES-256-GCM keyed by `FIELD_ENCRYPTION_KEY`, plus an HMAC blind index keyed by `BLIND_INDEX_KEY` for passport uniqueness. That's fine for dev, but it must move to KMS before prod.

### 4.4 Roles, triggers, migrations

- **DB roles**: `app_role` (no UPDATE/DELETE on `audit_log`), `audit_retention_role` (DELETE on `audit_log`, used only by the retention job), `migration_role` (DDL, used only by CI). The application never runs as `migration_role`.
- **Triggers**: `updated_at` maintenance; worker-assignment country validation; (optional v2) DB-level state-transition validation.
- **Migrations**: `golang-migrate`, files `internal/db/migrations/NNNNN_*.up.sql` / `.down.sql`. One logical change per migration. Up migrations must be safe on a live DB (add nullable → backfill → constrain). Down migrations written but **not auto-run in prod** — forward-fix is the rollback strategy. See [§12.4](#124-database-migrations).

> **Status**: migration tooling (golang-migrate) is wired via Makefile targets (`migrate-up`/`-down`/`-create`/`-version`/`-force`). Migrations `000001`–`000019`: bootstrap, accounts, consents, `otp_codes`, password-reset and email-verification tokens, `applicants`, catalogue (+ seed), `bookings` + `applications`, `payments` + `webhook_events`, `application_documents`, `applicant_documents`, `application_state_history`, `payment_attempts` (`000016`), webhook retry columns (`000017`), per-account idempotency keys (`000018`), the corrected active-application index (`000019`), `accounts.full_name` (`000020`). `deploy/sql/roles.sql` provisions `app_role`/`migration_role`. The Makefile auto-includes `.env`; migrations use `MIGRATE_DATABASE_URL` (→ `migration_role`) if set, else `DATABASE_URL`. Repos are hand-written pgx for now; sqlc adoption is a planned fast-follow.

---

## 5. State machines

Four coordinated machines: Application (complex), Booking, Payment, Refund. Logic lives in **one** place — `internal/state/` — and every state-changing service calls the validator first. Full transition tables in [spec 04](./spec/04-state-machines.md).

### 5.1 Application — internal (20 states)

`draft → documents_pending → payment_pending → payment_completed → internal_review → {query_raised_internal ↔ internal_review, additional_info_requested → internal_review} → ready_for_submission → submitted_to_embassy → embassy_processing → decision_received → {approved → visa_issued → delivered → closed | rejected → refund_initiated → refund_completed}`.

Cross-cutting: any non-terminal → `on_hold` (admin) → back to previous; any post-payment non-terminal → `cancelled` (admin/manager). **Terminal**: `closed`, `refund_completed`, `cancelled`.

**Transitions requiring a non-empty `reason`** (validator rejects if missing): → `query_raised_internal`, → `additional_info_requested`, → `rejected`, → `on_hold`, `on_hold` → *, → `cancelled` (post-payment), → `refund_initiated`.

### 5.2 Application — user-facing (5 states)

Static lookup at the API layer, written alongside the internal status:

| Internal | User-facing | Flag |
|----------|-------------|------|
| draft / documents_pending / payment_pending | `draft` | |
| payment_completed | `submitted` | |
| internal_review / query_raised_internal / ready_for_submission / submitted_to_embassy / embassy_processing / decision_received | `processing` | |
| additional_info_requested | `processing` | `action_required = true` |
| on_hold | `processing` | `on_hold = true` (reason hidden) |
| approved / rejected / visa_issued | `decision` | `outcome` |
| delivered / closed / cancelled | `closed` | |
| refund_initiated / refund_completed | `closed` | `refund_in_progress` / `refunded` |

### 5.3 Booking / Payment / Refund

- **Booking** (6): `draft → awaiting_payment → paid → processing → closed`; `cancelled` from `draft`/`awaiting_payment` (user) or post-payment (admin, via cancel-all-applications).
- **Payment** (6): `created → attempted → captured → {refunded | partially_refunded → refunded}`; `created/attempted → failed` (terminal for that row; retry creates a new payment row with a fresh idempotency key). As built (`state.Payment`, D14): a payments row is one Razorpay order; a failed *attempt* moves it to `attempted` and keeps it payable, `failed` means voided or expired, and `failed → captured` / `created → captured` exist so captured money is always recorded. Per-attempt status lives in `payment_attempts`.
- **Refund** (3): `pending → processed | failed`. Driven by Razorpay webhooks; `failed` alerts ops; admin can mark `processed` after manual reconciliation with a mandatory override note.

### 5.4 Cross-machine coordination (spec 4.6)

- Booking `awaiting_payment → paid` moves **all** child applications `payment_pending → payment_completed` in the **same DB transaction**.
- Rejection makes an application refund-eligible but does **not** auto-initiate; admin/manager initiates explicitly.
- When all refundable applications in a paid booking reach `refund_completed`, the parent payment → `refunded`; if only some → `partially_refunded`.
- Hourly job closes bookings whose child applications are all terminal.
- `additional_info_requested` → on clean re-upload, system returns the application to `internal_review` and keeps the same worker assigned.

### 5.5 Implementation contract

```go
// internal/state/application.go
type Transition struct {
    From, To       ApplicationStatus
    AllowedActors  []ActorType
    RequiresReason bool
}
func CanTransition(from, to ApplicationStatus, actor ActorType, reason string) error
```

The transition table is the single source of truth; changing the matrix means changing it here, and tests catch divergence. A DB trigger as a belt-and-braces guard is **v2** (OUT-24).

---

## 6. API surface

Two roots: **`/api/v1/*`** (user, `user_session` cookie) and **`/api/v1/admin/*`** (admin, `admin_session` cookie, separate subdomain + Redis namespace + mandatory TOTP). Full request/response bodies in [spec 05](./spec/05-api-reference.md). This is the complete endpoint catalogue.

### 6.0 API documentation (spec-first)

**`docs/api/openapi.yaml` (OpenAPI 3.1) is the source of truth for the HTTP API.** It is maintained spec-first and kept in sync **one-way** with Postman: edit the YAML → push to the Postman spec → (re)generate the collection. We never edit in Postman and sync back. Endpoints are added to the YAML in the same PR that builds them.

- **Postman**: team `case_connect`, workspace **stampr** (`b564f655-ba83-46da-9e4e-0633a9dea015`); spec *Stampr Backend API* (`53a5e2ed-ce8a-4d51-a8a4-0398d20568ba`), with a generated collection of the same name.
- **Re-sync after editing the YAML**: update the Postman spec file from `openapi.yaml`, then regenerate the collection. (Today this is done via the Postman API/MCP; a `make` target can wrap it later.)
- **Current coverage**: `/healthz`, `/readyz`, and the shared `Error` envelope schema. The catalogue below (the eventual full surface) is documented in the YAML as each endpoint lands.

### 6.1 Conventions

- JSON in/out (except `multipart/form-data` uploads). Timestamps ISO-8601 with TZ; money integer paise.
- `Idempotency-Key` accepted on all `POST`/`PUT`/`PATCH`; **required** on payment order creation.
- **Error envelope** (every 4xx/5xx):

```json
{ "error": { "code": "validation_failed", "message": "…",
  "details": [{"field":"phone","issue":"must be E.164"}], "request_id": "req_…" } }
```

- Canonical error codes → HTTP: `validation_failed` 400, `unauthenticated` 401, `forbidden` 403, `not_found` 404, `conflict` 409, `idempotency_key_replay` 409, `rate_limited` 429 (+`Retry-After`), `dependency_failure` 502, `internal_error` 500 (always reported to Sentry).
- `request_id` generated per request, echoed in `X-Request-Id`, present in all logs.
- **Pagination**: cursor-based `?cursor=<opaque>&limit=20`; response has `next_cursor` (null on last page) + `has_more`; `limit` capped at 100.
- **Versioning**: URL path only (`/api/v1`). Breaking changes get a new path; backward-compatible additions are fine in-version.

### 6.2 User API endpoint catalogue

**Auth** (`/api/v1/auth`)
- `POST /signup` — create account, send phone OTP. 201; login blocked until phone verified.
- `POST /verify-otp` — verify signup OTP; sets `user_session` (web) or returns a bearer token pair (`X-Stampr-Client: mobile`, D30).
- `POST /otp/resend` — resend the signup OTP; `{otp_sent_at, resend_available_at}` (D23).
- `POST /login` — email+password; sets cookie (web) or returns a token pair (mobile); rate-limited 5/15min per email+IP, lockout 15min.
- `POST /token/refresh` — mobile only: single-use refresh token → new pair; reuse revokes the login (D30).
- `POST /logout` — 204; cookie: deletes the session; Bearer: revokes that token login.
- `POST /password/reset/request` — always 200 (no enumeration); token 30min.
- `POST /password/reset/confirm` — token + new password.
- `POST /password/change` — authed, two-step (`initiate` → OTP → `confirm`); invalidates other sessions.

**Account / Me** (`/api/v1/me`)
- `GET /me`, `PATCH /me` (limited fields: `email` verify-before-switch, `full_name`, `business_address`; responses carry `full_name` and `display_name`, D31, and the email-change state `email_change_pending` / `pending_email`, read from the account's unused, unexpired verification token; GET sends `pending_email: null`, PATCH omits it, when nothing is pending).
- `GET /me/consents`, `PATCH /me/consents` (grant/revoke, version snapshot).
- `POST /me/data-export` — 202, async job, emailed signed link.
- `POST /me/erasure-request` — 202, account → `pending_erasure`, immediate queued erasure.

**Applicants** (`/api/v1/me/applicants`)
- `GET /`, `POST /`, `GET /:id`, `PATCH /:id` (passport change forces passport re-upload), `DELETE /:id` (soft; `conflict` if active application).
- `GET /:id/documents`, `POST /:id/documents` (multipart, ≤10MB, 202 → scan queued), `GET /:id/documents/:doc_id`, `GET /:id/documents/:doc_id/download-url` (15-min signed URL), `DELETE /:id/documents/:doc_id`.

**Destinations** (`/api/v1/destinations`, public, CDN-cached 5min)
- `GET /`, `GET /suggest?q=`, `GET /:country_code`, `GET /:country_code/visa-types/:visa_type_code`, `POST /:country_code/visa-types/:visa_type_code/quote`.

**Bookings** (`/api/v1/bookings`)
- `POST /` (creates one application per applicant, locks pricing), `GET /`, `GET /:id`, `PATCH /:id` (draft only), `DELETE /:id` (draft/awaiting_payment only), `GET /:id/applications`.

**Applications** (`/api/v1/applications`)
- `GET /:id`, `GET /:id/status-history` (user-visible states only), `POST /:id/documents`, `GET /:id/preview` (server-rendered HTML; no PDF in v1).

**Payments** (`/api/v1/payments`)
- `POST /orders` — **Idempotency-Key required**; creates Razorpay order, booking → `awaiting_payment`.
- `POST /verify` — frontend signature verification courtesy (webhook is source of truth).
- `POST /webhooks/razorpay` — HMAC-verified on **raw body**; idempotent via `event.id`; always 200 within 5s; work dispatched to worker. Events: `payment.captured`, `payment.failed`, `refund.processed`, `refund.failed` (+`refund.created` logged).

**Notifications** (`/api/v1/notifications`)
- `GET /`, `GET /unread-count` (polled every 30s, rate-limited 60/min), `PATCH /:id/read`, `PATCH /read-all`.

**Content** (`/api/v1/content`, public, CDN-cached 15min)
- `GET /faqs`, `GET /blog-articles`, `GET /blog-articles/:slug`, `GET /testimonials`, `GET /pages/:slug`.

**Grievance** — `POST /api/v1/grievance` (DPDP, public; emails Grievance Officer; 7-day SLA ack).

### 6.3 Admin API endpoint catalogue (`/api/v1/admin/*`)

- **Auth**: `POST /auth/login` (email+password+TOTP), `POST /auth/logout`, `POST /auth/totp/enroll`, `POST /auth/totp/verify`.
- **Staff users** (admin only): `GET /staff-users`, `POST /staff-users`, `PATCH /staff-users/:id`, `POST /staff-users/:id/reset-password`.
- **Accounts**: `GET /accounts?search=`, `GET /accounts/:id`, `POST /accounts/:id/suspend`, `POST /accounts/:id/reinstate`.
- **Applications queue**: `GET /applications/queue?country=&unassigned=`, `GET /applications/queue/me`, `POST /applications/:id/claim`, `POST /applications/:id/assign`, `GET /applications/:id`, `POST /applications/:id/transition` (`{to_state, reason, applicant_message}`), `POST /applications/:id/notes`, `GET /applications/:id/documents/:doc_id/download-url` (logged).
- **Bookings & payments**: `GET /bookings?status=&from=&to=`, `GET /payments?status=`.
- **Refunds**: `POST /applications/:id/refund` (`{reason}`), `GET /refunds`, `POST /refunds/:id/mark-processed`.
- **Destinations & pricing**: `GET/POST /destinations`, `PATCH /destinations/:country_code`, `POST /destinations/:country_code/visa-types`, `PATCH /visa-types/:id`, `GET/POST /visa-types/:id/pricing`, `PATCH /pricing/:id`, `DELETE /pricing/:id` (soft).
- **Content**: `GET|POST|PATCH|DELETE /content/{faqs,blog-articles,testimonials}[/:id]`, `GET|PATCH /content/pages/:slug`, plus consent-version management (`/content/consent-versions`).
- **Reports** (admin/manager, all support `?format=csv`): `GET /reports/revenue`, `/reports/applications`, `/reports/worker-throughput`, `/reports/conversion-funnel`.
- **Audit log** (admin only): `GET /audit-log?…`, `GET /audit-log/export.csv`.
- **Grievances**: `GET /grievances`, `GET /grievances/:id`, `PATCH /grievances/:id`.

### 6.4 Ops endpoints & middleware order

- Root-mounted: `GET /healthz` (liveness — **implemented**), `GET /readyz` (checks DB + Redis, 503 if down — **implemented**), `GET /metrics` (Prometheus, internal interface only — pending).
- **Middleware order** (every request): request-id → request logging → recover (panic→500+Sentry) → CORS → security headers → rate limit → idempotency → authn (selective) → authz/role (selective) → body validation → handler → audit capture (post-handler, state-changing routes).

---

## 7. Async jobs & workers

All async work runs in `cmd/worker` via Asynq (Redis). Full detail in [spec 06](./spec/06-async-jobs.md). **Every handler must be idempotent** (jobs can be redelivered after a crash/visibility timeout).

### 7.1 Queues & retries

| Queue | Concurrency | Priority | Carries |
|-------|------------|----------|---------|
| `critical` | 5 | 6 | payment webhook processing, refund initiation |
| `default` | 10 | 3 | document scan, OCR, state side-effects |
| `notifications` | 5 | 2 | email + SMS dispatch |
| `low` | 2 | 1 | cleanup, scheduled, data exports |

Retry policy: transient (network/5xx) 3× exp 30s/5m/30m; persistent (4xx/validation) 0; webhook 5× exp 10s/1m/10m/1h/4h. Past max → DLQ → Sentry + Slack alert; manual replay via CLI (no UI in v1).

> Current `cmd/worker` registers `critical/default/low` only and no `notifications` queue — reconcile in [§14](#14-current-status--divergences-to-reconcile).

### 7.2 Job catalogue (naming `domain.action`)

- `document.scan` — ClamAV INSTREAM; clean → copy to `uploads-clean` (SSE-KMS) + delete raw; infected → quarantine + notify + audit; passport→enqueue OCR; re-evaluate application state.
- `document.ocr_passport` — Textract `AnalyzeID`; parse MRZ; encrypt + store; flag mismatches; best-effort (failure never blocks user).
- `webhook.razorpay.process` — per event type, transactional state updates; idempotent via `webhook_events(source, external_event_id)`.
- `payment.refund.initiate` — call Razorpay Refunds API (idempotency key = `refund_id`); webhook later moves to `processed`.
- `notification.dispatch` — fan out one notification row across channels; per-channel failure logged, doesn't fail the job.
- **Scheduled (cron, IST)**: `scheduled.passport_expiry_alerts` (daily 09:00, at 180/90/30 days), `scheduled.close_completed_bookings` (hourly), `scheduled.cleanup_stale_drafts` (daily), `scheduled.cleanup_expired_tokens` (hourly), `scheduled.audit_log_retention` (daily 03:00, the only DELETE path on `audit_log`, runs as `audit_retention_role`), `scheduled.cleanup_login_attempts` (daily).
- `data.export` — bundle all account data + documents into encrypted zip, signed URL (7-day) emailed.
- `data.erasure` — transactional PII null-out + S3 hard-delete; retains financial rows linked to anonymised account; one-shot (0 retries), failure alerts ops.

### 7.3 Idempotency patterns

Check-then-act (re-read, skip if done), deterministic external idempotency keys, and single-writer FSM transitions (a duplicate job trying to leave an already-left state no-ops). Each handler has a double-execution test.

---

## 8. Integrations

Every external dependency sits behind a Go **adapter interface** in its domain package, with concrete providers wired at startup and an in-memory/no-op provider for tests (ADR-005). Per-provider rate limiting lives inside the adapter. Switching providers is a config change, not a refactor. Full contracts and failure modes in [spec 07](./spec/07-integrations.md).

| Integration | Package | Purpose | Key rules |
|-------------|---------|---------|-----------|
| **Razorpay** | `internal/payment/razorpay` | orders, signature verify, webhooks, refunds | verify webhook on **raw body**; idempotency via `webhook_events`; invalid signature → 200 + Sentry (don't tip off attacker); live mode needs KYC (launch-blocker) |
| **MSG91** | `internal/sms/msg91` | OTP + transactional SMS | DLT-registered templates only; 6-char sender ID; 60s per-recipient OTP cooldown |
| **AWS SES** | `internal/email/smtp` (SES SMTP endpoint; D32) | transactional email | sandbox→prod access (launch-blocker); SPF/DKIM/DMARC; bounce/complaint via SNS→`email_suppressions`. Locally: Mailpit (`docker compose up -d mailpit`) |
| **AWS S3** | `internal/storage/s3` | raw / clean (SSE-KMS) / static buckets | server-generated keys; no public objects; 15-min signed URLs; lifecycle: raw 7d, quarantine 90d |
| **AWS Textract** | `internal/ocr/textract` | passport MRZ (`AnalyzeID`) | confidence ≥85 accepted; off the request path; failure → manual review |
| **ClamAV** | `internal/antivirus/clamav` | virus scan every upload | INSTREAM (no local disk); `freshclam` every 4h; FOUND → quarantine |
| **Sentry** | `internal/observability` | error tracking | reports panics/5xx/DLQ/suspicious; **scrubs** PII via `BeforeSend`; never reports 4xx/business errors |
| **CloudWatch** | `internal/observability` | logs + metrics + alarms | structured JSON logs; OTel EMF metrics |

**Secrets** (target): AWS Secrets Manager, loaded at startup via IAM role; no secret values in env vars or committed files. Names: `visa-portal/prod/{razorpay,msg91,database,redis,session-keys,field-encryption-master,sentry-dsn}`. Rotation manual in v1.

---

## 9. Security & compliance

Non-optional baseline. Full detail in [spec 09](./spec/09-security-and-compliance.md). The platform is a **Data Fiduciary** under DPDP Act 2023.

### 9.1 Authentication

- **Users**: email+password (bcrypt cost 12); password ≥8 chars with a letter and a number; lockout 5 fails/15min → 15min; phone OTP at signup + password change (not every login); server-side Redis sessions, cookie `user_session` (HTTPOnly, Secure, SameSite=Lax, domain `example.com`), 30-day sliding TTL.
- **Staff**: separate table/code/Redis keyspace; cookie `admin_session` on `admin.example.com`; password ≥12 with letter+number+special; **TOTP mandatory** (encrypted secret, 10 hashed backup codes); session 8h absolute / 30min idle; lockout 3 fails → 30min.
- Session ID: 256-bit random base64url; revocable individually (logout) or in bulk (password change).
- **Mobile clients** (D30): `X-Stampr-Client: mobile` on login/verify-otp returns an opaque access token (15 min) and refresh token (30 days, single use, rotated on every refresh) instead of the cookie. Tokens live in Redis as SHA-256 hashes only; a "login" groups one device's tokens so logout, refresh-token reuse, password change (all other logins) and password reset (all logins) revoke them at once. `Authorization: Bearer` is accepted wherever the cookie is, through the same session context (`session.FromContext`), so handlers do not care which was used.

### 9.2 Authorisation (RBAC)

Checked in middleware after authn, by `staff_users.role` + route group — **single point of enforcement**, no scattered checks. Country specialisation enforced at application-action endpoints. Role matrix (spec 2.11): Admin = full incl. staff mgmt + audit access + erasure; Manager = config/pricing/assign/refund/reports/content; Worker = self-pick queue, review, transition, notes. Helpers: `RequireRole(...)`, `RequireRoleForCountry(...)`, `RequireOwnership()`.

### 9.3 Encryption

- **In transit**: TLS 1.2+ (1.3 preferred), HSTS 1y, HTTP→HTTPS, TLS to RDS/Redis.
- **At rest (infra)**: RDS KMS, ElastiCache at-rest+in-transit, S3 `uploads-clean` SSE-KMS (customer CMK, annual rotation), EBS encrypted.
- **At rest (field-level)**: see [§4.3](#43-field-level-encryption). Test "would this single field enable identity theft alone?" → passport/Aadhaar/PAN yes; name+email no.

### 9.4 Document access control

Server-generated S3 keys; MIME checked against magic bytes (first 512 bytes), not just header; 10MB limit. Downloads only via 15-min signed URLs after an authorisation check (user→own; worker→assigned or in-specialisation queue; manager→specialisation; admin→any, every access audit-logged with reason). Infected files → quarantine bucket (90-day retention, admin-only forensic access).

### 9.5 Rate limiting & idempotency

Two layers: edge (WAF/nginx, 1000 req/min/IP) + application (Redis token bucket, per-route). Key per-route examples: signup 3/h per IP; login 5/15min per IP+email; OTP verify 10/h per phone; document upload 10/min per account; payment orders 5/min per account; general authed 100/min per account; admin 1000/min per staff. Payment idempotency: `Idempotency-Key` required, stored unique in `payments.idempotency_key`; same key+payload → replay original; same key+different payload → 409. General idempotency via `idempotency_records` (TTL 24h).

### 9.6 CORS & security headers

CORS allowlist: `https://example.com`, `https://www.example.com` (admin: `https://admin.example.com` only); webhooks no CORS; credentials allowed. Headers on every response: HSTS, CSP (allows `checkout.razorpay.com` script + `api.razorpay.com` frame), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: strict-origin-when-cross-origin`, `Permissions-Policy` locking down geolocation/mic/camera/payment, `Cache-Control: no-store` on API.

### 9.7 Audit log immutability

`audit_log` grants INSERT/SELECT only to `app_role`; **no UPDATE/DELETE**. App exposes only `audit.Append(...)` (no update function exists — compiler-enforced). Retention DELETE runs as a separate `audit_retention_role` from the daily job. SELECT via API is admin-only. Audited: all state transitions, staff actions on accounts/applications, document access, auth events, config changes, admin actions.

### 9.8 DPDP obligations

Granular consent with exact text snapshot + version + IP/UA; marketing opt-in default-off and unbundled. Data-principal rights wired: access (`/me/data-export`), correction (profile edits), erasure (`/me/erasure-request`, no cooling-off in v1 — ADR-007), grievance (`/grievance`, 7-day SLA). All data in `ap-south-1`. Logs and Sentry scrub a fixed sensitive-field list (passwords, passport/MRZ, Aadhaar/PAN, bank/card, OTP/TOTP, signatures, secrets, session/cookie). Legal launch-blockers (Pvt Ltd, Grievance Officer, GSTIN, DLT templates, Razorpay KYC, SES prod, counsel-reviewed policies) tracked in [§15](#15-open-items--v2).

---

## 10. Observability & operations

Pillars: logs (what happened), metrics (how often/slow), light tracing. Bar: on-call can answer "what happened, who's affected, where next" within 5 minutes. Full detail in [spec 10](./spec/10-observability-and-operations.md).

- **Logging**: structured JSON, one event/line, `slog`. Standard fields: `timestamp, level, message, request_id, service, env, release` + context (`account_id, application_id, staff_user_id, job_id, task_type, route, method, status_code, duration_ms`). Levels: debug (off in prod), info (business events), warn (recoverable), error (single-op failure). No fatal/panic writes — supervisor restarts. Verbose paths sampled 1% in prod; errors always kept. → CloudWatch (30d hot → S3 archive 1y). Sensitive fields scrubbed at emission ([§9.8](#98-dpdp-obligations)).
- **Metrics**: OpenTelemetry → CloudWatch EMF. Families: process (uptime/mem/goroutines/gc), HTTP (count/duration/size by route+method+status), worker/job (processed/duration/queue_depth/active/retries/dead_letter), DB (query duration, pool in_use/idle/wait), business (`application.created`, `application.state_transitioned`, `payment.captured[.amount_paise]`, `refund.*`, `document.uploaded`, `document.scan.result`, `notification.*`, `auth.*`), external (`external.<provider>.request.{duration_ms,count}`).
- **Alarms** (examples): `critical` queue depth >1000 for 5min → page; `document.scan.infected` >0 → ops alert; 5xx rate >1% over 5min → page; refund/webhook DLQ growth → alert.
- **Runbooks** live in `docs/runbooks/`; incident severities SEV-1..4 (spec 9.17).
- **Implemented**: `internal/observability` provides a JSON `slog` logger with base fields (`service`, `env`, `release`) and a configurable `LOG_LEVEL`, plus `RequestLogger` middleware that emits one structured line per request (`request_id`, `method`, `path`, `status`, `duration_ms`, `bytes`, `ip`) and injects a request-scoped logger (carrying `request_id`) into the context via `observability.LoggerFrom(ctx)`. Health probes are excluded from the access log. **Still pending**: sensitive-field scrubbing, metrics/OTel, Sentry.

---

## 11. Infrastructure & deployment

Two topologies, **same application code** — only config/infra differ. Full detail in [spec 08](./spec/08-infrastructure.md).

- **Launch (cost-optimised, ~₹9–15k/mo)**: single `t4g.small` EC2 running nginx (TLS) + `cmd/api` + `cmd/worker` + `clamd` under systemd; RDS `db.t4g.small` single-AZ (daily snapshot, 7-day retention); ElastiCache `cache.t4g.small` single node (AOF on); S3 ×3 + KMS; CloudFront for frontend/static. Single point of failure accepted; ~15min AMI recovery. DR targets RTO 8h / RPO 24h.
- **Target (ECS Fargate)**: ALB → Fargate `api` (2–6 tasks) + `worker` (1–3 tasks) with `clamd` sidecars; RDS `db.t4g.medium` Multi-AZ; ElastiCache Multi-AZ. Migration is mechanical (already containerised) — see spec 8.12.
- **Networking**: VPC `10.0.0.0/16` in `ap-south-1`, public/private-app/private-data subnets across 2 AZs; SGs least-privilege (db/redis ingress from app-sg only); VPC endpoints for S3/KMS/Secrets/ECR.
- **DNS/TLS**: Route 53 (`example.com`, `www`, `api`, `admin`, `mail`/SES, SPF/DKIM/DMARC, CAA); ACM wildcard (us-east-1 for CloudFront, ap-south-1 for ALB).
- **Environments**: `local` (docker-compose: postgres/redis/localstack/maildev/clamav/asynq-web), `staging` (mirror, test-mode integrations, basic-auth), `production`. 
- **IaC**: Terraform (`visa-portal-infra`), state per env, no manual prod changes, weekly drift detection.

---

## 12. CI/CD & release

Full detail in [spec 11](./spec/11-deployment-and-cicd.md).

### 12.1 Branching & PRs

- **`main`** is the release branch; **`dev`** is the integration branch. All feature work branches off `dev` and PRs back into `dev`; `main` is updated from `dev` at release. Both are protected (PR + 1 approval + green CI); no direct commits.
- **Branch naming**: one branch per Linear issue, named `feature/ST-<n>-<short-desc>`, `bugfix/ST-<n>-<short-desc>`, or `chore/ST-<n>-<short-desc>`, where `ST-<n>` is the Linear issue ID — e.g. `feature/ST-32-database-migrations`.
- **Conventional Commits** (`feat(db): …`), squash-merge.
- Reviewer checklist: tests added, **spec + this doc updated if behaviour changed**, no secrets, no unrelated changes.

### 12.2 CI pipeline (`.github/workflows/ci.yml`)

Setup (module cache) → `golangci-lint` → `gofmt -d -s` (must be empty) → sqlc generate + no-diff check → `go vet` → security (`gosec`, `govulncheck`) → `go build ./...` → unit tests (`-short`) → integration tests (testcontainers Postgres+Redis) → coverage (fail <70% on changed code) → Docker build (push to ECR only on `main`).

### 12.3 Deploys

- **staging**: auto on merge to `main` — migrate up → deploy → wait for `/healthz`+`/readyz` ×3 → smoke tests → Slack. Health fail auto-rolls back.
- **production**: manual on `v*.*.*` tag — approval gate → RDS pre-deploy snapshot → migrate up → deploy → canary 10%/5min (auto-rollback on 5xx/p95 breach) → full rollout → smoke → Slack.
- Rollback: re-run with previous tag within 24h; after that, forward-fix.

### 12.4 Database migrations

`golang-migrate`, `internal/db/migrations/NNNNN_name.{up,down}.sql`. One logical change per file. Live-safe up migrations (add nullable → backfill → constrain; never `ADD COLUMN NOT NULL` without default on hot tables). Downs written but not auto-run in prod. Two/three-step pattern for column changes. Run as `migration_role` (CI secret), never `app_role`.

### 12.5 Tooling & ADRs

sqlc (queries), golang-migrate, go-playground/validator (struct-tag validation), golangci-lint, gosec/govulncheck, testcontainers-go, Docker distroless, ECR. Significant decisions are immutable ADRs in `docs/adr/` (ADR-001 Postgres, -002 Chi, -003 modular monolith, -004 session auth, -005 adapter pattern, -006 append-only audit, -007 minimum-overhead erasure, -008 EC2→Fargate, -009 Asynq, -010 SES/MSG91/ClamAV).

---

## 13. Engineering conventions & how to add a feature

### 13.1 Conventions

- **Errors**: wrap with `fmt.Errorf("context: %w", err)`; repos return sentinel `repo.ErrNotFound` / `repo.ErrConflict`; services map domain errors → API error codes ([§6.1](#61-conventions)) at the handler boundary; user-facing 4xx are **not** sent to Sentry.
- **Context**: every repo/service/adapter call takes `ctx context.Context` first; honour cancellation and timeouts.
- **Transactions**: own them in the service layer; pass the `pgx.Tx` down; coordinated multi-entity changes ([§5.4](#54-cross-machine-coordination-spec-46)) happen in one transaction.
- **No business logic in handlers; no SQL outside `repo/postgres`; no concrete adapter imports outside wiring.**
- **Validation** via struct tags at the handler boundary; never trust client input; check MIME magic bytes on uploads.
- **Money** always integer paise; **time** always `timestamptz` UTC; **phone** E.164 at the boundary; **IDs** UUID v7.
- **Logging**: structured fields, never string-concat; never log a sensitive field ([§9.8](#98-dpdp-obligations)).
- **Tests**: table-driven unit tests for services and the FSM validator; integration tests (testcontainers) for repos and end-to-end flows; a double-execution test for every job handler; ≥70% coverage on changed code.
- `gofmt`/`goimports` clean; `golangci-lint` green; Conventional Commit messages.

### 13.2 Adding a feature end-to-end (the standard path)

1. **Read** the relevant spec section(s) + this doc. If behaviour is ambiguous or missing, file a `spec-clarification` issue — don't improvise.
2. **Migration** (if schema changes): add `internal/db/migrations/NNNNN_*.{up,down}.sql` from spec 03; keep it live-safe.
3. **Domain**: add/adjust structs + enums in `internal/domain`.
4. **Repo**: extend the interface in `internal/repo`, implement in `internal/repo/postgres` (replace the relevant stub), add the sqlc query.
5. **Service**: business logic + transactions in the domain package; go through `internal/state` for transitions and `audit.Append` for audited actions.
6. **Adapter** (if external): interface in the domain package + concrete provider + in-memory fake.
7. **HTTP**: handler in `internal/http/handlers` (or `…/admin`), wired into the chi router with the right middleware (authn/role/rate-limit/idempotency); return the standard envelope.
8. **Jobs** (if async): handler in `internal/jobs/<domain>`, registered in `internal/worker`, **idempotent**, with retry class chosen ([§7.1](#71-queues--retries)).
9. **Tests**: unit + integration + job double-execution.
10. **Docs**: update [§6](#6-api-surface)/[§4](#4-data-model)/[§5](#5-state-machines)/etc. here **and** the matching spec section, in the same PR. Add the [Change log](#16-change-log) line.

### 13.3 Definition of done (per change)

Green CI (lint, fmt, vet, gosec, govulncheck, build, unit, integration, coverage) · spec + this doc updated · audit events emitted for state-changing actions · no secrets/PII in logs or code · idempotency honoured where required · migration live-safe and reversible-by-forward-fix.

The launch-level definition of done is the **pre-launch checklist** in [spec 11.10](./spec/11-deployment-and-cicd.md) (legal, infra, application, ops, content gates).

---

## 14. Current status & divergences to reconcile

**Build stage** (2026-10-15): the user-side flow works end to end against fakes. A user can sign up, log in, add applicants with identity documents, browse the catalogue, book, pay, upload application documents, and track the application through status history and the preview. Next up: the worker plus notifications, then the admin queue and transitions.

### What exists

Live routes (all under `/api/v1` except the probes):

| Area | Routes |
|------|--------|
| Ops | `GET /healthz`, `GET /readyz` |
| Auth | `POST /auth/{signup,verify-otp,login,logout}`, `POST /auth/otp/resend`, `POST /auth/token/refresh`, `POST /auth/password/reset/{request,confirm}`, `POST /auth/password/change` |
| Me | `GET /me`, `PATCH /me`, `POST /me/email/verify` |
| Applicants | `GET/POST /me/applicants`, `GET/PATCH/DELETE /me/applicants/:id`, `GET/POST /me/applicants/:id/documents`, `GET/DELETE …/documents/:doc_id`, `GET …/documents/:doc_id/download-url` |
| Catalogue (public) | `GET /destinations`, `GET /destinations/suggest`, `GET /destinations/:cc`, `GET /destinations/:cc/visa-types/:code`, `POST …/quote` |
| Bookings | `GET/POST /bookings`, `GET/PATCH/DELETE /bookings/:id`, `GET /bookings/:id/applications` |
| Applications | `GET /applications/:id`, `GET /applications/:id/status-history`, `GET /applications/:id/preview`, `GET/POST /applications/:id/documents` |
| Documents | `GET/DELETE /documents/:id`, `GET /documents/:id/download-url` |
| Payments | `POST /payments/orders` (Idempotency-Key), `POST /payments/verify`, `POST /webhooks/razorpay` |

**Not built yet (v1 scope)**: `/me/consents`, data export, erasure, notifications, content, grievance, the whole admin API, `cmd/worker` and every async job, and the real S3/ClamAV/Textract/SES adapters. Live Razorpay `CreateOrder` is also still a stub, so payments only work against the fake gateway today.

### Known divergences (spec ↔ code) to reconcile as work proceeds

| # | Area | Spec / target | Current code | Status / action |
|---|------|---------------|--------------|-----------------|
| D1 | Go version | "1.22+" (spec) | `go 1.25.0` (go.mod) | Open. Update spec text to 1.25 |
| D2 | Config source | env → Secrets Manager → defaults | env-only loader | Open. Add Secrets Manager loader before prod |
| D3 | Field encryption | AWS Encryption SDK + KMS envelope | `internal/fieldcrypt` AES-256-GCM + HMAC blind index from env keys; version-byte prefixed | Partial. Swap in a KMS cipher behind the same interface before prod |
| D4 | Health endpoints | `/healthz` + `/readyz` (+`/metrics`) | `/healthz` + `/readyz` | **Resolved** (`/metrics` pending) |
| D5 | Worker / queues | worker binary, 4 queues incl. `notifications` | no worker; document scan runs inline in the request (fake scanner) | Deferred. Reintroduce with the first async job; move scan off the request path then |
| D6 | Package layout | spec 11.1 domain packages | see [§2.4](#24-current-layout-as-built) | Partial. Admin and jobs packages pending |
| D7 | Logger | JSON `slog` + scrubbing + standard fields | logger + request logging done | Partial. **Sensitive-field scrubbing** pending |
| D8 | Queries | sqlc | hand-written pgx behind `internal/repo` interfaces | Open. The repo interface is the seam; sqlc stays optional |
| D9 | Auth secret | session signing keys | `SESSION_SECRET` HMAC cookie | **Resolved** (Secrets Manager per D2) |
| D10 | UUID PK generation | `uuid_generate_v7()` | `gen_random_uuid()` everywhere | Deferred. Revisit on PG18 |
| D11 | Webhook path | `/api/v1/payments/webhooks/razorpay` (§6.2) | `/api/v1/webhooks/razorpay` | Open. Pick one before configuring the Razorpay dashboard |
| D12 | `application_state_history` | FK on `changed_by_staff_user_id`; optional DB transition trigger | no FK (no `staff_users` yet); no trigger | Deferred. Add the FK with the admin program |
| D13 | Booking cancel | cancelling a booking ends its applications | `DELETE /bookings/:id` cancels the booking, its applications (`draft`/`payment_pending → cancelled`, account actor, history written) and voids its open order in one transaction | **Resolved** (2026-12-21). `draft → cancelled` (account) edge added per spec 4.1's `cancelled` definition; index fixed by `000019` (D18) |
| D14 | Payment failure | spec 4.3/7.2: `payment.failed` marks the payment failed and rolls the booking back to `draft` | a failed attempt is recorded in `payment_attempts`; the order moves `created → attempted` and stays payable; booking and applications are untouched. `payments.status = failed` means voided (cancel, superseded) or expired. `state.Payment` adds `created → captured` and `failed → captured` (late capture) | Deliberate (review C1). Rollback of an abandoned checkout belongs to the expiry job (H2, not built): until then an unpaid `awaiting_payment` booking stays there; the account can retry in Checkout on the same order, replay its Idempotency-Key, or cancel |
| D15 | Captures that cannot be applied | not covered by spec 4.4/4.6 | a capture pays the booking only if amount + currency match the order and the booking is payable at that price (`awaiting_payment`, or `draft` after a rollback with an unchanged total and no applicant in checkout elsewhere; a draft goes `draft → awaiting_payment → paid`). Otherwise the money is recorded (order → `captured`) and the attempt flagged `refund_required` (booking cancelled/already paid/re-priced, or second capture on an order) or `amount_mismatch` (order left open, booking not paid, error log) for staff; `payment_attempts.flag_resolved_at` is for staff tooling | Open: the refund itself and the staff queue land with the refunds/admin program |
| D16 | Webhook processing | spec 5.7: always 200, processing on the worker | processed inline; `processed_at` set only on success; failures keep `processing_error` and return 5xx so Razorpay redelivers; `processing_attempts`/`last_attempted_at` added; malformed payloads are recorded and acknowledged (200) | Open: move to the worker with the outbox (T1); add reconciliation (T2) for events Razorpay stops retrying |
| D17 | Idempotency-Key scope | spec 3/7.2: `payments.idempotency_key` globally unique | unique per `(account_id, idempotency_key)`; `payments.account_id` denormalized from the booking; a replay returns the stored order only while it can still pay the booking at its current total, else 409 | Deliberate (review M7). Update spec 03 |
| D18 | Active-application uniqueness | spec 2.4: active = not in {visa_issued/delivered, rejected/closed, cancelled, refunded} | partial unique index covers `payment_pending` + post-payment non-terminal states (`state.CheckoutOrActiveStatuses`); drafts never block; `rejected`, `refund_initiated`, `refund_completed`, `cancelled`, `closed`, `delivered`, `visa_issued` are inactive. Booking create/PATCH refuses an applicant with a post-payment active application (409); a second booking for an applicant already in checkout is refused at `POST /payments/orders` | Deliberate (review T4, D13). Many drafts per applicant are allowed; only one can be in checkout or paid |
| D19 | Booking edits | spec 5.6: PATCH modifies a draft | PATCH keeps applications per applicant (same id, documents, history; fees and speed updated in place), inserts added ones and deletes dropped draft applications (their documents and history go with them); the write re-checks `status = draft` and the read `updated_at` under the booking lock, so an edit racing `POST /payments/orders` or another edit gets 409. Per-application `service_fee_paise` is net of its share of the group discount (largest-remainder split, so fees sum to the total) | Deliberate (review H6, C3, H7). Storage objects of a dropped application's documents are not deleted (same gap as M12) |
| D20 | Rate limiting | Redis token bucket on every route (§9.5): general authed 100/min, uploads 10/min, payment orders 5/min | Fixed-window Redis counters (`internal/ratelimit`) on the auth routes only: signup 3/h per IP, verify-otp 10/h per phone, reset request 3/h per IP+email, reset confirm 5/15 min per IP, login 5 failures/15 min per email+IP **and** per email. OTP sends (signup, `/auth/otp/resend`, password-change initiate) share a per-phone budget of 1 per 30 s and 5 per hour. Route limiters fail open on a Redis error; the OTP budget fails closed | Partial. Add the general, upload and payment limits with the next platform pass |
| D21 | CSRF | CORS allow-list + SameSite cookie (§9.6) | Also an Origin/Referer check on every unsafe method (403 `origin_not_allowed`). A request with neither header passes when it carries no session cookie (server-to-server); with the cookie it is refused outside development. `Authorization: Bearer` requests (cookies dropped) and `/webhooks/*` are exempt | Decided. Re-checked with mobile tokens (Phase 1): every request with a Bearer header loses its cookies before session loading, and `session.BearerToken` parses the header exactly like the CSRF check, so a Bearer request authenticates only by its token (a bad token is 401, never a cookie fallback). A browser cannot add the header cross-site without a preflight |
| D22 | Signup uniqueness | 409 when email or phone is in use (§5.2) | 409 only against a phone-verified account; an unverified one is replaced in the signup transaction. An HttpOnly `signup_binding` cookie ties verify-otp to the browser that signed up. Residual: cookie-less clients skip the binding check; a third party can spend a phone's 5 OTP sends per hour; an account whose email was never verified can still be phone-verified by whoever owns the phone | Open. Require email verification (or bind on email) before the email is treated as taken |
| D23 | OTP endpoints | `verify-otp` takes `purpose` signup or password_change; no resend endpoint | `verify-otp` accepts `signup` only (password-change codes are checked inside `/auth/password/change`, which needs a session). New `POST /auth/otp/resend` (`{phone, purpose: signup}`), same 200 for unknown phones | Decided |
| D24 | Post-response work | jobs on the worker (§7) | Reset-mail and resend-SMS lookups run on an in-process goroutine runner (`internal/async`) so the response time does not depend on whether the account exists; drained for 10 s on shutdown, lost on a crash | Interim. Move onto the worker/outbox with D5 |
| D25 | Password length | accept up to 200 chars and rely on bcrypt truncation (§9.1) | Rejected above 72 bytes (400). `x/crypto/bcrypt` refuses longer input, which used to surface as a 500 | Open. Update spec text, or pre-hash before bcrypt if long passphrases are wanted |
| D26 | Security headers | one CSP allowing Razorpay checkout on every response (§9.6) | The API sends `default-src 'none'; frame-ancestors 'none'` (it serves JSON; the web app sets its own CSP). The application preview HTML gets its own CSP (inline styles, framable only by `CORS_ALLOWED_ORIGINS`). HSTS outside development. One CORS list for all clients (no separate admin list yet) | Decided. Add the admin origin list with the admin API |
| D27 | Go toolchain | go 1.25 | `go 1.25.0` directive plus `toolchain go1.27.5`: go1.25.x is out of support and govulncheck reports reachable net/http and html/template CVEs. `x/crypto` stays at v0.55.0 (newer needs a go 1.26 directive); 3 advisories in packages we do not call remain | Open. Raise the go directive with D1 |
| D28 | Environments | staging mirrors production with test-mode integrations | Config fails closed: outside development the server refuses fake email/storage/scan/payment adapters, so staging cannot boot until the S3/ClamAV adapters exist (`ALLOW_FAKE_SMS=true` and `OTP_TEST_PHONES` are the staging exceptions). Email has a real adapter since Phase 1 (`EMAIL_PROVIDER=smtp`, D32) | Expected. Unblocks as the real adapters land |
| D29 | CI | sqlc check, coverage gate, testcontainers, ECR push (§12.2) | `.github/workflows/ci.yml`: build+vet, unit (`-race`), integration on Postgres 16/Redis 7 service containers (`TEST_REDIS_URL` runs the token flows against the real Redis), golangci-lint, gosec, govulncheck, Redocly lint, Docker build (no push). No sqlc or coverage gate | Partial |
| D30 | Mobile auth | v1 is responsive web only (OUT-16); session cookie auth (ADR-004) | Phase 1 adds mobile token mode: `X-Stampr-Client: mobile` on `POST /auth/login` and `POST /auth/verify-otp` returns `access_token` (opaque, 15 min), `refresh_token` (opaque, 30 days, single use), `token_type`, `expires_in`, and no session cookie. `POST /auth/token/refresh` rotates (the login's 30 days restart, like the web session's sliding TTL); presenting a retired refresh token revokes the whole login (strict: no grace window, so a client that refreshes twice in parallel signs itself out); 401 `invalid_refresh_token`; 30/min per IP. Redis keys `token:user:{login,access,refresh,account}:*` hold SHA-256 hashes, never tokens. Bearer is accepted wherever the cookie is via `session.Store.WithBearer`; a Redis failure while checking a Bearer token is 500 (the cookie path still answers 401). Logout with Bearer revokes that login; password change keeps the caller's login (cookie or token) and revokes all others; reset revokes all (`session.Revokers`). `verify-otp` no longer returns `session_id` | Decided (Phase 1 contract). Update ADR-004 and OUT-16. No absolute login lifetime yet (a device that refreshes at least every 30 days stays signed in); suspension does not revoke tokens yet (no admin API) |
| D31 | Account name | spec 03 `accounts` has no name column | Migration `000020`: nullable `accounts.full_name` (1-100 characters, CHECK). Required for new individual signups and not clearable for individuals (service layer, so pre-Phase-1 rows stay valid); optional for business. `display_name` (first word of full_name, else business legal name, else the email's local part) is computed, not stored. Names are trimmed; control characters are refused | Decided (Phase 1 contract). Add to spec 02/03 |
| D32 | Email provider | `internal/email/ses` on the AWS SDK (§8) | `internal/email/smtp` (stdlib `net/smtp`): STARTTLS by default (refuses a server without it), implicit TLS, or plain text in development only; PLAIN auth; per-send timeout (`SMTP_TIMEOUT`, default 10 s) plus the caller's context; 5xx → permanent, 4xx/network → transient. Works with SES's SMTP endpoint, so no SDK dependency. Mailpit replaces maildev in docker-compose. Outside development `EMAIL_FROM` must be set | Decided. Bounce/complaint handling (`email_suppressions`) still needs SES/SNS and is not built |
| D33 | OTP test phones | not in spec | `OTP_TEST_PHONES` (comma-separated E.164): those phones always get code `123456` and no SMS (store review, QA). Allowed in development and staging; config refuses it in production. Logged at warn on startup and on every code issued. The per-phone send budget still applies | Decided (Phase 1) |
| D34 | Email links | spec 05 mails the reset/verification token | Emails link to the web app: `{WEB_BASE_URL}/reset/confirm?token=…` and `{WEB_BASE_URL}/verify-email?token=…` (that page calls `POST /me/email/verify`). `WEB_BASE_URL` defaults to `http://localhost:3000` in development and is required elsewhere (https in production) | Decided (Phase 1 contract) |
| D35 | Consent `cookies_non_essential` | in the spec enum (03, 09) | Already in the `consent_type` enum since `000004`; Phase 1 accepts it at signup with placeholder v1.0 text | Open: replace the text once counsel signs off the cookie policy |
| D36 | MSG91 request | spec 07: flow API | Reviewed against the v5 flow API without live credentials: `mobiles` now sent without the leading `+`; `type: "error"` answered with HTTP 200 is a failure (it used to count as sent); the request id is read from `message`; 429 → rate limited, 5xx/408 → transient, other 3xx/4xx → permanent; redirects are not followed (the `authkey` header would be forwarded); error text truncated; 10 s timeout plus the caller's context | Open: verify against the real API with staging credentials and DLT templates |

These are **not** blockers; they are the reconciliation backlog. The rule stands: code and docs converge in the same PR.

---

## 15. Open items & v2

Full register in [spec 12](./spec/12-open-items-and-roadmap.md). Highlights:

- **Launch-blockers** (cannot accept prod users without): Pvt Ltd registration, Grievance Officer, Razorpay live KYC, SES out of sandbox, MSG91 DLT templates approved, GSTIN, counsel-reviewed Privacy/T&C/Cookie policies, one DR drill, pentest scheduled/done, backup restore validated.
- **Deferred decisions**: domain name, staff org, Grievance Officer identity, DLT entity reg, invoice SAC code, pentest vendor, status-page tool, launch country list, consent wording.
- **v1 non-goals**: direct e-visa APIs, partner logins, WebSocket push, self-serve refunds, SLA alerting, PDF download, fraud fingerprinting/velocity, multi-currency, multi-region, PITR, secrets auto-rotation, end-user 2FA, admin VPN/allowlist, mobile apps, multi-user Business, i18n, DB-level FSM trigger, WhatsApp/live-chat.
- **v2 buckets**: A operational maturity (Fargate, PITR, cross-region, SLA alerting), B fraud/security (fingerprinting, WebAuthn, secrets rotation), C embassy integrations + partner portal, D product expansion (mobile, Hindi, multi-tenant, public API), E compliance evolution (DPDP Rules, right to nominate, DPO).

---

## 16. Change log

| Date | Author | Change |
|------|--------|--------|
| 2026-12-21 | — | **Phase 1, accounts (`feature/P1-accounts`).** Migration `000020` (`accounts.full_name`); signup takes `full_name` (required for individuals) and the `cookies_non_essential` consent; `GET/PATCH /me` carry `full_name` and `display_name` (D31, D35); `GET /me` also returns `email_change_pending` and `pending_email` (contract addendum), PATCH reports a change started earlier too, and a verification mail that fails to send retires its token. Mobile token mode: `internal/auth/token` (opaque access/refresh tokens in Redis, hashes only, rotation, reuse detection), `X-Stampr-Client: mobile` on login/verify-otp, new `POST /auth/token/refresh`, Bearer accepted wherever the cookie is through the session middleware, Bearer logout, password change/reset revoke token logins too; `verify-otp` drops `session_id`; new error code `invalid_refresh_token` (D30, D21 re-checked). Email: `internal/email/smtp` (`EMAIL_PROVIDER=smtp`, `SMTP_*`), `WEB_BASE_URL` links in reset and verification mail, Mailpit in docker-compose (D32, D34). SMS: MSG91 adapter hardened (D36); `OTP_TEST_PHONES` (D33). Config fails closed on `WEB_BASE_URL`, `EMAIL_FROM`, `SMTP_TLS=none` and `OTP_TEST_PHONES` outside their environments. CORS allows `X-Stampr-Client`. `/auth/otp/resend` already answered `{otp_sent_at, resend_available_at}`; unchanged. |
| 2026-12-21 | — | **C1, out-of-order payment events.** Migration `000016`: `payment_attempts` (one row per Razorpay payment id, status `failed`/`captured`, flag `refund_required`/`amount_mismatch`); `uq_payments_active_booking` replaced by `uq_payments_open_booking` (open orders only). New `state.Payment` machine. `RecordCapture`/`RecordFailure` replace `MarkCaptured`/`MarkFailed`: a late failure never overwrites a capture; a failed attempt keeps the order open and the booking in checkout; a capture on a cancelled/paid/re-priced booking is recorded and flagged for refund; on an unchanged rolled-back draft it pays it. D14, D15. |
| 2026-12-21 | — | **C2, webhook retries.** Migration `000017`: `processing_attempts`, `last_attempted_at`; events stamped processed despite an error are re-opened. `processed_at` is set only on success; a failed run records `processing_error`, returns 5xx, and the redelivery is processed. Malformed payloads are recorded and acknowledged. D16. |
| 2026-12-21 | — | **C3, booking edited while its order is created.** Order creation locks the booking (`FOR UPDATE`) and re-checks draft status, total and currency before saving (409 if changed; the gateway order is discarded). `ReplaceDraft` replaced by `UpdateDraft`, which locks the booking and requires `status = draft` and an unchanged `updated_at`. Concurrency tests cover both interleavings plus a stress loop. |
| 2026-12-21 | — | **H1, cancel.** `BookingRepo.Cancel` replaces the unguarded `Update`: one transaction locks the booking, validates the cancel against `state.Booking`, cancels every application through `state.Application` (history, account actor) and voids open orders. A later capture on the voided order is flagged `refund_required`. Resolves D13. |
| 2026-12-21 | — | **H6, PATCH keeps applications.** Applications are diffed by applicant: kept (id, documents, history) with fees/speed updated in place, added, or deleted if dropped (draft only). D19. |
| 2026-12-21 | — | **H7, group discount per application.** The quote allocates the group discount across line items by service fee (largest remainder, exact in paise, order-deterministic; `QuoteLineItem.GroupDiscountPaise`, quote response unchanged). Bookings store net service fees, so application fees sum exactly to the booking total (checked on every pricing). |
| 2026-12-21 | — | **M6, captured amount check.** A capture whose amount or currency differs from the order is recorded, flagged `amount_mismatch`, logged at error level, and does not mark the booking paid. D15. |
| 2026-12-21 | — | **M7, idempotency keys per account.** Migration `000018`: `payments.account_id` (backfilled), unique `(account_id, idempotency_key)`. A replay checks ownership (key lookup is account-scoped) and that the order can still pay the booking. D17. |
| 2026-12-21 | — | **T4/D13, active-application index.** Migration `000019`: the index covers `payment_pending` and post-payment non-terminal states only; drafts never block rebooking; `refund_initiated` is inactive like `rejected`. Booking create/PATCH pre-check post-payment active applications; order creation refuses an applicant already in checkout elsewhere. D18. |
| 2026-12-21 | — | **M1 (payment and booking paths).** Every application status change in booking/payment code goes through `state.Application.Can` and writes `application_state_history` in the same transaction (`repo/postgres/transitions.go`); booking and payment status changes go through `state.Booking`/`state.Payment`. Writers lock the booking row first, then payment, attempt and application rows. New applications must start in `draft`. |
| 2026-12-21 | — | **P0 platform security (`feature/P0-platform-security`).** Auth: login writes only `last_login_at` (whole-row account `Update` removed; targeted writes everywhere); per-account login lockout and dummy bcrypt for unknown emails; signup in one transaction with OTP after commit, unverified accounts replaceable, `signup_binding` cookie; new `POST /auth/otp/resend`; per-phone OTP send budget; atomic OTP attempt claim; `verify-otp` signup only; sliding session refresh can no longer resurrect a revoked session; reset request answers before the lookup. Platform: `internal/http/middleware` (validated `X-Request-Id`, trusted-proxy client IP via `TRUSTED_PROXY_CIDRS`, panic envelope, security headers, CORS allow-list `CORS_ALLOWED_ORIGINS`, Origin/Referer CSRF, 1 MiB JSON body limit), 5xx logged with cause and route, `GET /openapi.yaml`, envelope 404/405. Config: `ENV` required and fail-closed outside development (`ALLOW_FAKE_SMS`, `DISABLE_RATE_LIMITS`). CI workflow, `.golangci.yml`, Dockerfile. Divergences D20–D29. No migrations. |
| 2026-10-15 | — | **Applications read API (Linear ST-81).** Migration `000015` adds `application_state_history` (spec 03; backfilled one row per existing application). Every status writer logs to it in the same transaction: booking create/replace (account actor) and payment order/capture/fail via `moveApplications` (system actor). New `GET /applications/:id/status-history` maps rows through `state.UserFacing` and collapses repeats. New `GET /applications/:id/preview` renders `html/template` from one account-scoped join that ignores catalogue `is_active` and applicant soft-delete, with `Cache-Control: no-store` and passport last 4 only. Fixed the fake gateway reusing order ids, which blocked payment retries. Doc refreshed: §2.4, §4.3, §4.4, §14 (D11–D13 added). |
| 2026-07-07 | — | **Applicant documents (Linear ST-75).** Migration `000014` (`applicant_documents`). Identity-document upload under `/me/applicants/:id/documents` (nested multipart), inline fake scan, passport pre-check and cleanup, per-account passport uniqueness. OCR deferred. |
| 2026-07-07 | — | **Application documents (Linear ST-68).** Migration `000013` (`application_documents`). `internal/storage` and `internal/scan` seams (fake impls), config, apierr 413/415. Upload/list under `/applications/:id/documents`, `/documents/:id` + signed download URL; repo scopes through application → booking → account. |
| 2026-07-06 | — | **Payments (Linear ST-61).** Migration `000012` (`payments`, `webhook_events`). Gateway seam with a fake plus Razorpay signature/HMAC verification (live order creation is a stub). `POST /payments/orders` (Idempotency-Key), `POST /payments/verify`, raw-body `POST /webhooks/razorpay` with event-id dedup. Capture/fail run as transactions moving the booking and its applications together. |
| 2026-07-06 | — | **Bookings (Linear ST-54).** Migration `000011` (`bookings`, `applications`, 20-state + user-facing enums). `internal/state` booking + application FSMs. Draft booking lifecycle with fees locked from the quote engine; `GET /applications/:id`. |
| 2026-07-01 | — | **Catalogue (Linear ST-47).** Migrations `000009` (destinations, visa types, pricing) + `000010` seed. Public browse/suggest/detail and `POST …/quote`. |
| 2026-07-01 | — | **Applicants CRUD (Linear ST-46).** Migration `000008`. `/me/applicants` with the passport number field-encrypted (`internal/fieldcrypt`) and a blind index. |
| 2026-06-28 | — | **Profile (Linear ST-45).** `PATCH /me` and an email change that only switches after the new address is verified (migration `000007`). |
| 2026-06-25 | — | **Password reset (ST-44) + login rate limit (AUD-43).** Migration `000006`; reset request/confirm via a fake email adapter (SES deferred). Redis login throttling, 5 failures per 15 min per email+IP. |
| 2026-06-23 | — | **Login, logout, GET /me (Linear ST-43)** and **Postman auto-sync from OpenAPI with example data (ST-42)**. |
| 2026-06-20 | — | **Auth signup + verify-otp (Linear ST-41).** Added `internal/auth/signup` service (account + consent creation, OTP issue, phone verification). Added `internal/consent` catalog (v1.0 text snapshots). Added `internal/http/handlers/auth` with `POST /api/v1/auth/signup` and `POST /api/v1/auth/verify-otp` (signup auto-login via `session.Create`). Wired via `internal/wiring/auth.go`. Added `e164` struct validation tag. OpenAPI updated. OTP lockout now returns `conflict`. |
| 2026-06-20 | — | **User sessions + password hashing (Linear ST-40).** Added `internal/auth/session` — Redis-backed store (`session:user:{id}`, `session:user:account:{accountID}`), HMAC-signed `user_session` cookie (HTTPOnly, Secure outside dev, SameSite=Lax, 30-day sliding TTL), `Load`/`RequireAuth` middleware, `DeleteAllForAccount`. Added `internal/auth/password` (bcrypt cost 12, v1 validation rules). Config: `SESSION_SECRET`, `SESSION_TTL`, `SESSION_COOKIE_*`, `SESSION_SECURE`. Wired via `internal/wiring/session.go`; `/api/v1` mounts `session.Load`. Unit tests (miniredis). Resolves D9 implementation. |
| 2026-06-20 | — | **Centralized message templates.** Added `internal/notify/template` — logical `Key` constants, in-repo SMS catalog (spec §7.3), `Registry` with preview rendering and `MSG91_FLOW_*` env overrides. `sms.Provider` now takes `template.Key`; fake logs rendered DLT preview text; msg91 resolves flow ids from registry. OTP service maps purpose → template key. |
| 2026-06-20 | — | **OTP service + SMS adapter (Linear ST-38).** Added migration `000005` (`otp_codes`). Added `internal/sms` (`Provider` interface + sentinel errors), `internal/sms/fake` (dev/test), `internal/sms/msg91` (v5 flow HTTP client), and `internal/wiring` (provider selection from `SMS_PROVIDER`). Added `internal/auth/otp` service (issue/verify; bcrypt-hashed codes; depends on `sms.Provider` + `OTPRepo`). Config: `SMS_PROVIDER`, `MSG91_*`. Switching SMS vendors = env change, not refactor (ADR-005). |
| 2026-06-20 | — | **Consents data layer (Linear ST-37).** Added migration `000004` (`consent_type` enum + `consents` table with partial active index). Added `internal/domain/consent.go`, `internal/repo/consent.go` (`ConsentRepo`: `Create`/`ListByAccount`/`Revoke`), and `internal/repo/postgres/consent.go` (pgx impl; inet stored, scanned via `::text`). Integration tests cover grant, list history, revoke, and re-grant. |
| 2026-06-20 | — | **HTTP foundation (Linear ST-36).** Added `internal/http/apierr` (canonical error codes + `Map` from `repo.ErrNotFound`/`ErrConflict`), `internal/http/response` (JSON success + standard error envelope with `request_id`), `internal/http/validate` (shared `go-playground/validator` instance), and `internal/http/handlers` (`DecodeJSON`, `DecodeAndValidate`, `WriteError`). Health handlers now use `response.WriteJSON`. Unit tests for error mapping, envelope shape, validation, and decode helpers. Advances D6. |
| 2026-06-20 | — | **API docs spec-first (Linear ST-35).** Added `docs/api/openapi.yaml` (OpenAPI 3.1) as the source of truth — documents `/healthz`, `/readyz`, and the shared `Error` envelope. Created the Postman spec *Stampr Backend API* (`53a5e2ed…`) in the **stampr** workspace and generated a collection. Sync is one-way (YAML → Postman). Workflow documented in §6.0. |
| 2026-06-20 | — | **Accounts data layer (Linear ST-34).** Re-added migrations `000002` (account enums) + `000003` (`accounts` table, with `gen_random_uuid()` PK — D10 returns). Added `internal/domain/account.go` (`Account` + enums), `internal/repo` (`AccountRepo` interface, `ErrNotFound`/`ErrConflict`), and `internal/repo/postgres/account.go` (pgx impl: `Create`/`GetByID`/`GetByEmail`/`GetByPhone`/`Update`; unique-violation → `ErrConflict`, no-rows → `ErrNotFound`; UUID/citext handled via text casts to avoid pgx type registration). Re-added `google/uuid` dep. Tests: unit (`mapWriteErr`, `marshalAddress`) + build-tagged integration (`TEST_DATABASE_URL`). Repo is hand-written pgx; sqlc is a planned fast-follow. |
| 2026-06-20 | — | **Structured request logging + observability logger (Linear ST-33).** Added `internal/observability`: JSON `slog` logger with base fields (`service`/`env`/`release`) and configurable `LOG_LEVEL` (`NewLogger`), and `RequestLogger` middleware emitting one structured line per request (`request_id`, `method`, `path`, `status`, `duration_ms`, `bytes`, `ip`) + a request-scoped logger in context (`LoggerFrom`). Wired into the chi router (RequestID → RealIP → RequestLogger → Recoverer); health probes excluded. Moved logger setup out of `main`. Added `LOG_LEVEL` config. Advances D7 (scrubbing still pending). |
| 2026-06-20 | — | **Rescoped ST-32 to migration setup only.** Removed the accounts enum (`000002`) and `accounts` table (`000003`) migrations — they return with the accounts feature. Kept the tooling + bootstrap `000001`. Dropped divergence D10 (the UUID-generation choice returns with the `accounts` table). Added a top-level `README.md` (prerequisites + quick start: docker compose → `.env` → `migrate-up` → `run/api` → health checks). |
| 2026-06-20 | — | **Migrations (Linear ST-32).** Wired golang-migrate via Makefile (`migrate-up/down/version/create/force`; `.env` auto-included; `MIGRATE_DATABASE_URL` → `migration_role`, else `DATABASE_URL`). Added `internal/db/migrations/` `000001` (citext + pgcrypto, `set_updated_at`), `000002` (account enums), `000003` (`accounts` table + checks/indexes/updated_at trigger), each with `.down`. Added `deploy/sql/roles.sql`. Established `dev` integration branch + `feature/ST-<n>-…` branch convention (§12.1). Removed `tasks.md` (Linear is the tracker); gitignored `.claude/`. |
| 2026-06-20 | — | Exposed all remaining DB/Redis pool knobs as optional env vars (`DB_MIN_CONNS`, `DB_MAX_CONN_LIFETIME`, `DB_MAX_CONN_IDLE_TIME`, `DB_HEALTH_CHECK_PERIOD`, `REDIS_MIN_IDLE_CONNS`, `REDIS_DIAL_TIMEOUT`, `REDIS_READ_TIMEOUT`, `REDIS_WRITE_TIMEOUT`) with the same defaults; documented all of them in `.env.example` and `.env`. Connection tuning is now fully env-driven. |
| 2026-06-20 | — | **Hardened DB + Redis connections for production.** `internal/db` and `internal/cache` now take a `Config` with pool sizing, connection lifetime/idle recycling (survives RDS failover), per-op timeouts, `application_name`, and a **time-bounded startup ping** (no more unbounded hang). Tunable via optional env (`DB_MAX_CONNS`, `DB_CONNECT_TIMEOUT`, `REDIS_POOL_SIZE`, `REDIS_CONNECT_TIMEOUT`) with sane defaults; config now validates malformed optional values. |
| 2026-06-20 | — | Added a zero-dependency `.env` loader (`internal/config/dotenv.go`) so local `go run` picks up `DATABASE_URL`/`REDIS_URL`; never overrides already-set env vars. Added `docker-compose.yml` (Postgres 16 + Redis 7) and a dev `.env`. |
| 2026-06-20 | — | **App reset to minimal foundation (ST-001).** Removed `internal/domain`, `internal/repo`, `internal/repo/postgres`, and `cmd/worker`. Trimmed `config` to ENV/PORT/DATABASE_URL/REDIS_URL; split health into `/healthz` + `/readyz` (Redis+Postgres readiness); JSON `slog` default; dropped `uuid`/`asynq` deps. Resolved D4 and D9; updated §2.4, §6.4, §14. |
| 2026-06-20 | — | Initial creation of this technical design & engineering reference, consolidated from `docs/spec/` (01–12) and the ST-001 scaffold. Recorded current build status and spec↔code divergences (D1–D9). |

> Add one row per meaningful change. Keep newest at the top.
