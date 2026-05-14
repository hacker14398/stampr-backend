# 11 — CI/CD & Release Process

## 11.1 Repository layout

Single Go monorepo. Frontend lives in a separate repo (out of scope for this backend spec).

```
visa-portal/
├── cmd/
│   ├── api/
│   │   └── main.go
│   └── worker/
│       └── main.go
├── internal/
│   ├── auth/
│   ├── account/
│   ├── applicant/
│   ├── booking/
│   ├── application/
│   ├── payment/
│   │   └── razorpay/
│   ├── document/
│   ├── sms/
│   │   └── msg91/
│   ├── email/
│   │   └── ses/
│   ├── storage/
│   │   └── s3/
│   ├── ocr/
│   │   └── textract/
│   ├── antivirus/
│   │   └── clamav/
│   ├── state/
│   ├── audit/
│   ├── consent/
│   ├── notification/
│   ├── jobs/
│   ├── worker/
│   ├── http/
│   │   ├── middleware/
│   │   ├── handlers/
│   │   └── admin/
│   ├── db/
│   │   ├── queries/         # sqlc-generated
│   │   └── migrations/
│   ├── config/
│   ├── crypto/              # field encryption helpers
│   ├── ratelimit/
│   └── observability/
├── pkg/                     # rarely used; only for public APIs (none in v1)
├── docs/
│   ├── spec/                # this specification (markdown files)
│   ├── runbooks/
│   ├── diagrams/
│   └── adr/                 # architecture decision records
├── deploy/
│   ├── docker/
│   │   ├── api.Dockerfile
│   │   ├── worker.Dockerfile
│   │   └── clamav.Dockerfile
│   ├── terraform/           # infra as code (could be a separate repo, TBD)
│   └── scripts/
├── tests/
│   ├── integration/
│   └── e2e/
├── .github/
│   └── workflows/
├── sqlc.yaml
├── Makefile
├── go.mod
└── go.sum
```

## 11.2 Tooling

| Concern | Tool | Notes |
|---------|------|-------|
| Build | Go 1.22+ | Multi-arch (amd64, arm64) for cross-platform images |
| DB queries | sqlc | Type-safe Go from SQL |
| Migrations | golang-migrate | File-based up/down |
| Validation | go-playground/validator | Struct-tag based |
| Linting | golangci-lint | Includes govet, errcheck, staticcheck |
| Security scan | gosec, govulncheck | In CI |
| Test runner | go test + testcontainers-go | Real Postgres/Redis in integration tests |
| Coverage | go test -cover | Reported in PRs |
| Container | Docker | Multi-stage builds, distroless base |
| Registry | AWS ECR (private) | Tagged with Git SHA |
| CI/CD | GitHub Actions | |
| IaC | Terraform | Separate or same repo, TBD |

## 11.3 Branching model

- `main` is always deployable. Protected branch: requires PR + 1 approval + green CI.
- Feature branches: `feat/<short-desc>`, `fix/<short-desc>`, `chore/<short-desc>`.
- Direct commits to `main` disallowed.
- Hot-fix branches off `main`, merged back via PR.

### Commit messages
- Conventional Commits format: `feat(payment): add idempotency key to order creation`.
- Squash-merge on PR close — keeps `main` history clean.

## 11.4 Pull request workflow

1. Developer opens PR against `main`.
2. CI runs (see §11.5). Must be green.
3. At least one approval required from another engineer.
4. Reviewer checks: tests added, spec updated if behavior changed, no secrets, no unrelated changes.
5. Author merges (squash).
6. CI deploys to staging automatically.

## 11.5 Continuous Integration pipeline

Workflow: `.github/workflows/ci.yml`. Runs on every PR and push to `main`.

### Jobs
1. **Setup**: cache Go modules.
2. **Lint**: `golangci-lint run` — fails on any warning above configured severity.
3. **Format check**: `gofmt -d -s .` — must be empty.
4. **Generate check**: regenerate `sqlc` outputs and verify no diff.
5. **Vet**: `go vet ./...`.
6. **Security scan**:
   - `gosec ./...` — fails on high/critical findings.
   - `govulncheck ./...` — fails on known vulnerabilities in dependencies.
7. **Build**: `go build ./...` — verify all packages compile.
8. **Unit tests**: `go test -short ./...`.
9. **Integration tests**: `go test -tags=integration ./tests/integration/...` — uses testcontainers for Postgres and Redis. Slower but required.
10. **Coverage**: report to PR comment; fail if below 70% on changed code.
11. **Docker build**: build `api` and `worker` images, **don't push** on PR. On `main` push, tag and push to ECR.

### Branch-specific behavior
- **PR**: all jobs above, no push to ECR, no deploy.
- **Push to `main`**: all jobs + push image to ECR + auto-deploy to staging.
- **Tag matching `v*.*.*`**: all jobs + push image + open prod deploy PR (manual approval required to merge).

## 11.6 Database migrations

### File format

```
internal/db/migrations/
├── 00001_create_accounts.up.sql
├── 00001_create_accounts.down.sql
├── 00002_create_applicants.up.sql
├── 00002_create_applicants.down.sql
...
```

### Conventions
- One logical change per migration. Don't add a column and rename another in the same file.
- Up migrations must be safe to run on a live database — no `ALTER TABLE ... ADD COLUMN NOT NULL` without default on hot tables; instead, add as nullable, backfill, then add constraint.
- Down migrations written but **not auto-run in production**. Forward-fix is the rollback strategy.
- Migrations are idempotent where possible (`CREATE TABLE IF NOT EXISTS`, etc.).

### Application sequence
1. CI runs `migrate up` against staging DB before deploying staging.
2. On prod tagged release: `migrate up` against prod DB, then deploy new app version.
3. Two-step migrations for schema changes:
   - **Step 1**: add new column, backfill, deploy code that writes to both old and new.
   - **Step 2**: deploy code that reads from new, stop writing to old.
   - **Step 3**: drop old column in a later migration.

### Migration role
- `migration_role` DB user (separate from `app_role`).
- Credentials in CI secrets, not in application config.

## 11.7 Deploy to staging (automatic)

Workflow: `.github/workflows/deploy-staging.yml`. Trigger: push to `main`.

### Steps
1. Wait for CI workflow to succeed.
2. Pull image tagged with merged SHA from ECR.
3. Run database migrations (`migrate up`) against staging RDS.
4. Update Fargate service (if target topology) or SSH+systemd restart (if launch topology) with new image.
5. Wait for health checks: `/healthz` and `/readyz` return 200 on 3 consecutive polls.
6. Run post-deploy smoke tests (small set of GET endpoints + a synthetic signup → cancel flow).
7. Slack notification: `deployed visa-portal-staging@<SHA>` with diff link.

### Failure handling
- Health check fails: auto-rollback to previous image (Fargate handles via deployment circuit breaker; launch topology needs manual systemd restart with previous image tag).
- Smoke test fails: alert engineering Slack, don't rollback automatically (might be flake).

## 11.8 Deploy to production (manual)

Workflow: `.github/workflows/deploy-production.yml`. Trigger: GitHub release tag `v*.*.*` pushed.

### Steps
1. Manual approval gate: an engineer with `deployer` GitHub team membership clicks "approve" in the workflow.
2. RDS manual snapshot taken (named `pre-deploy-<tag>-<timestamp>`).
3. Run migrations against prod RDS.
4. Update Fargate/EC2 with new image tag.
5. Canary: if Fargate, route 10% of traffic to new tasks for 5 minutes. Monitor 5xx and p95. Auto-rollback on threshold breach.
6. Full rollout after canary passes.
7. Post-deploy smoke tests.
8. Slack notification with rollout summary.

### Rollback procedure
- Within 24 hours of deploy: re-run workflow with previous tag selected. Migrations are forward-only; downstream incompatibility is handled at code level.
- After 24 hours: rollback may be too late if schema has diverged; fix forward with a new tagged release.

## 11.9 Release versioning

- Semantic versioning: `MAJOR.MINOR.PATCH`.
- v1 launch: `v1.0.0`.
- Patch (`v1.0.1`): bug fixes, no API changes.
- Minor (`v1.1.0`): new endpoints, backward-compatible changes.
- Major (`v2.0.0`): breaking changes — should be rare and well-communicated. New API path version preferred over breaking changes (e.g., `/api/v2/*`).

## 11.10 Pre-launch checklist

Before declaring v1 ready for production traffic, all items below must be ✅. This is the explicit definition of "done" for the launch milestone.

### Legal & compliance
- [ ] Pvt Ltd company registered, name on Privacy Policy and footer.
- [ ] GSTIN obtained.
- [ ] Grievance Officer appointed, contact published.
- [ ] Privacy Policy, Terms, Cookie Policy reviewed by counsel and live.
- [ ] DLT templates registered with TRAI for SMS.
- [ ] Razorpay KYC complete, live mode activated.
- [ ] AWS SES production access granted (out of sandbox).
- [ ] MSG91 production approved.

### Infrastructure
- [ ] Terraform apply on production environment clean (no drift).
- [ ] RDS encryption verified, backups taken successfully.
- [ ] ElastiCache encrypted in transit + at rest.
- [ ] S3 buckets policy reviewed, no public access except static assets.
- [ ] KMS keys provisioned, rotation enabled.
- [ ] CloudWatch alarms configured per §10.6.
- [ ] Sentry organisation set up, DSNs in secrets.
- [ ] Status page created.
- [ ] DNS records correct (including SPF, DKIM, DMARC).
- [ ] TLS cert valid and auto-renewing.

### Application
- [ ] All API endpoints tested in staging end-to-end.
- [ ] Razorpay test mode full happy path: signup → booking → payment → status → refund.
- [ ] DPDP data export and erasure tested.
- [ ] Field-level encryption verified (look at DB rows, confirm encrypted).
- [ ] Document upload → scan → OCR → storage tested.
- [ ] Webhook signature verification tested.
- [ ] All scheduled jobs running on cron.
- [ ] Admin panel: TOTP enrollment, all roles tested.
- [ ] Rate limiting verified.
- [ ] Audit log captures all expected events.

### Operations
- [ ] On-call rotation defined.
- [ ] Runbooks committed for top 10 likely incidents.
- [ ] Backup restore tested (restore staging from snapshot, verify).
- [ ] One full DR drill performed.
- [ ] Pentest scheduled or completed.
- [ ] Cost budget alarms set.
- [ ] Documentation reviewed by team for clarity.

### Content
- [ ] FAQs populated (at least 20 entries).
- [ ] Initial blog content (at least 5 articles).
- [ ] Destination catalog populated for launch countries.
- [ ] Pricing matrix complete for launch countries.

## 11.11 Post-launch operations cadence

### Daily
- Review Sentry new issues.
- Skim CloudWatch ops dashboard.
- Check DLQ.

### Weekly
- Sprint review / retrospective.
- Dependency updates (Dependabot/Renovate).
- Slow query review on RDS.
- Cost spot-check.

### Monthly
- Reconcile Razorpay revenue against DB.
- Review user reports / grievances.
- Update runbooks based on incidents.

### Quarterly
- DR drill.
- Pentest (post-launch).
- Capacity review.
- Roadmap and v2 prioritisation.

## 11.12 Documentation expectations

Every change that affects:
- Public API → update [Section 05](./05-api-reference.md) plus client-facing changelog.
- Database schema → migration file + update [Section 03](./03-data-model.md).
- State machine → update [Section 04](./04-state-machines.md).
- Integration behaviour → update [Section 07](./07-integrations.md).
- Security / compliance posture → update [Section 09](./09-security-and-compliance.md).

PRs that change behaviour without updating the spec must be sent back for revision in code review.

## 11.13 Architecture Decision Records (ADRs)

Significant decisions documented as ADRs in `/docs/adr/`. Format: numbered markdown, immutable once accepted.

Initial ADRs (from this spec work):

- ADR-001: Postgres over MongoDB
- ADR-002: Chi over Fiber
- ADR-003: Modular monolith (api + worker) over microservices
- ADR-004: Session-based auth over JWT
- ADR-005: Adapter pattern for all external integrations
- ADR-006: Append-only audit log via DB role separation
- ADR-007: Minimum-overhead DPDP erasure (no cooling-off in v1)
- ADR-008: Single EC2 launch with Fargate as migration target
- ADR-009: Asynq + Redis for async jobs
- ADR-010: AWS SES + MSG91 + ClamAV provider defaults
