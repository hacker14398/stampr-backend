# Visa Application Portal — Backend Technical Specification

**Version**: 1.0 (Draft)
**Date**: May 2026
**Status**: Pre-build, requirements locked
**Audience**: Backend engineering, DevOps, founders, legal/compliance reviewers

---

## Purpose of this document

This is the consolidated technical specification for the backend of the Visa Application Portal, derived from five rounds of structured requirements gathering against the original vendor proposal. It is the source of truth for what gets built in v1. Anything not in this document is out of scope unless explicitly added through a documented change.

Every decision in this document has a rationale either inline or traceable to a requirements round. Where a decision was deliberately deferred, it is marked **[v2]** or **[OPEN]**. Where a decision differs from the original vendor proposal, the divergence is called out.

---

## Document structure

This specification is split into eleven focused sections plus this index. Each section is independently readable but cross-references the others where relevant.

| # | Section | What it covers |
|---|---------|----------------|
| 01 | [Overview & Scope](./01-overview-and-scope.md) | Product summary, in-scope vs. out-of-scope, glossary, success criteria |
| 02 | [Domain Model](./02-domain-model.md) | Entity definitions, relationships, ER diagram, business rules |
| 03 | [Data Model (Postgres)](./03-data-model.md) | Every table, column, type, index, constraint, with DDL |
| 04 | [State Machines](./04-state-machines.md) | Application lifecycle (internal + user-facing), payment, refund, booking states with transition matrices |
| 05 | [API Reference](./05-api-reference.md) | Every endpoint, method, request/response shape, auth, errors |
| 06 | [Async Jobs & Workers](./06-async-jobs.md) | All background jobs, triggers, retry policies, side effects |
| 07 | [Integrations](./07-integrations.md) | Razorpay, MSG91, SES, S3, Textract, ClamAV — contracts and failure modes |
| 08 | [Infrastructure & Deployment Topology](./08-infrastructure.md) | AWS architecture, launch shape vs Fargate migration shape, env strategy |
| 09 | [Security & Compliance](./09-security-and-compliance.md) | DPDP Act 2023, encryption strategy, RBAC, rate limiting, headers |
| 10 | [Observability & Operations](./10-observability-and-operations.md) | Logging, metrics, tracing, alerting, runbooks |
| 11 | [CI/CD & Release Process](./11-deployment-and-cicd.md) | GitHub Actions pipeline, environments, migrations, rollback |
| 12 | [Open Items & v2 Roadmap](./12-open-items-and-roadmap.md) | Explicit non-goals, deferred items, future work |

---

## Key stack decisions at a glance

| Layer | Choice | Why |
|-------|--------|-----|
| Language | Go 1.22+ | Team strength, performance, single-binary deployment |
| HTTP framework | `go-chi/chi/v5` | Idiomatic `net/http`, ecosystem-compatible, no fasthttp pitfalls |
| Database | PostgreSQL 16 (RDS) | Relational data, ACID for payments, JSONB where flexible |
| DB access | `pgx/v5` + `sqlc` | Type-safe SQL, no ORM magic |
| Cache / Sessions / Queue | Redis (ElastiCache) | Single backing store for three concerns |
| Async queue | Asynq | Go-native, Redis-backed, BullMQ-equivalent |
| File storage | AWS S3 | Encrypted, signed-URL access |
| OCR | AWS Textract | MRZ parsing on passport scans |
| Antivirus | ClamAV sidecar | Free, mature |
| SMS | MSG91 | Indian carrier coverage, DLT compliance |
| Email | AWS SES | Cost-effective on AWS |
| Payments | Razorpay | India-first, UPI-native |
| Error tracking | Sentry | Industry standard |
| CDN | CloudFront | Frontend + static assets only, not API |
| DNS / TLS | Route 53 + ACM | Native AWS integration |
| Compute (launch) | Single EC2 + systemd | Cost-minimal start |
| Compute (migration target) | ECS Fargate | Zero-downtime deploys, auto-scaling |
| Observability | CloudWatch + Sentry + OpenTelemetry | AWS-native + best-in-class errors |

---

## Change log

| Version | Date | Author | Notes |
|---------|------|--------|-------|
| 1.0 | 2026-05-14 | Initial draft | Derived from requirements rounds 1–5 |

---

## How to use this document

- **Engineering**: Read sections 02 → 03 → 04 → 05 → 06 in order before writing code. Section 07 when wiring an integration. Section 08 when deploying. Section 09 throughout.
- **DevOps**: Sections 08, 10, 11 are your primary references. Section 09 for security configuration.
- **Founders / non-technical**: Read sections 01 and 12 plus the docx versions of any sections that interest you.
- **Legal / compliance**: Section 09 is the focus. Section 01 for scope context.

If anything is ambiguous, contradictory, or missing, file an issue tagged `spec-clarification` rather than improvising. The cost of a clarification round is much smaller than the cost of an architectural rework.
