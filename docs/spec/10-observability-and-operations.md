# 10 — Observability & Operations

## 10.1 Observability philosophy

Three pillars: **logs** (what happened), **metrics** (how often / how slow), **traces** (what called what). At v1, prioritise logs and metrics; tracing is light.

The bar: when something breaks at 3 AM, the on-call engineer should answer "what happened, who's affected, and where do I look next" within 5 minutes of opening Sentry/CloudWatch.

## 10.2 Logging

### Format
- Structured JSON, one event per line.
- Standard fields on every log line:
  - `timestamp` (ISO 8601, UTC, millisecond precision)
  - `level` (debug | info | warn | error)
  - `message` (short, lowercase, present tense)
  - `request_id` (UUID, propagated from middleware)
  - `service` (`api` or `worker`)
  - `env` (`staging` or `production`)
  - `release` (Git SHA from build)
- Context fields added as appropriate: `account_id`, `application_id`, `staff_user_id`, `job_id`, `task_type`, `route`, `method`, `status_code`, `duration_ms`.

### Log library
- `zerolog` or `slog` (Go 1.21+ stdlib). `slog` preferred for stdlib-first stance.
- Globally scrubbed for sensitive fields per §9.16.

### Log levels
- `debug`: not enabled in production by default. Toggleable per-env.
- `info`: business events (application created, payment captured, state transition).
- `warn`: recoverable issues (job retried, deprecated path used, rate limit hit).
- `error`: unrecoverable for a single operation, but system continues (validation failure on a webhook, DB conflict).
- No `fatal`/`panic` writes — if the process dies, supervisor (systemd / ECS) restarts it.

### Sampling
- Verbose paths (e.g., `/healthz`, `/notifications/unread-count`) sampled at 1% in production.
- All ERROR-level messages always retained.

### Routing
- stdout → captured by Docker / awslogs / CloudWatch agent → CloudWatch Logs.
- Log groups:
  - `/visa-portal/prod/api`
  - `/visa-portal/prod/worker`
  - `/visa-portal/prod/nginx` (launch topology)
- Retention: 30 days in CloudWatch (hot), then exported to S3 `logs-archive-prod` with 1-year retention via Lifecycle.

### Correlating logs to traces
- Every HTTP request has `X-Request-Id` (generated in middleware, echoed in response).
- Jobs propagate request_id from the originating HTTP request when applicable.

## 10.3 Metrics

### Collection
- OpenTelemetry SDK in Go.
- CloudWatch EMF (Embedded Metric Format) exporter — emit metrics as part of structured logs, parsed into metrics automatically by CloudWatch.
- Local development: stdout export for visibility.

### Standard metric types
- **Counters**: monotonically increasing.
- **Gauges**: current value at a point in time.
- **Histograms**: distribution of values (latencies).

### Metric naming
- snake_case, prefixed with domain: `application.created`, `payment.amount_paise`, `http.request.duration_ms`.

### Service-level metrics (every service emits these)
- `process.uptime_seconds`
- `process.memory.rss_bytes`
- `process.goroutines.count`
- `process.gc.pause_ms` (histogram)

### HTTP server metrics
- `http.request.count` — counter, dimensions: route, method, status.
- `http.request.duration_ms` — histogram, dimensions: route, method.
- `http.request.size_bytes` — histogram.
- `http.response.size_bytes` — histogram.

### Worker / job metrics
- `job.processed.count` — counter, dimensions: task_type, outcome (`success` | `failure` | `dead_letter`).
- `job.duration_ms` — histogram, dimensions: task_type.
- `worker.queue_depth` — gauge, dimensions: queue_name.
- `worker.active_jobs` — gauge, dimensions: task_type.
- `worker.retries.count` — counter.
- `worker.dead_letter.count` — counter — alarms on increase.

### Database metrics
- `db.query.duration_ms` — histogram, dimensions: query_name (named queries via sqlc tags).
- `db.connection_pool.in_use` — gauge.
- `db.connection_pool.idle` — gauge.
- `db.connection_pool.wait_count` — counter.

### Business metrics
- `application.created.count` — counter, dimensions: country, visa_type.
- `application.state_transitioned.count` — counter, dimensions: from_state, to_state.
- `payment.captured.count` — counter.
- `payment.captured.amount_paise` — sum, dimensions: country.
- `payment.failed.count` — counter, dimensions: reason_category.
- `refund.initiated.count` — counter.
- `refund.amount_paise` — sum.
- `document.uploaded.count` — counter, dimensions: document_type.
- `document.scan.result.count` — counter, dimensions: result (`clean` | `infected` | `error`).
- `notification.sent.count` — counter, dimensions: channel, type.
- `notification.delivery_failed.count` — counter, dimensions: channel.
- `auth.login.count` — counter, dimensions: outcome.
- `auth.signup.count` — counter.

### External integration metrics
- `external.razorpay.request.duration_ms` — histogram, dimensions: operation.
- `external.razorpay.request.count` — counter, dimensions: operation, status_class.
- Same shape for `msg91`, `ses`, `textract`, `s3`, `clamav`.

## 10.4 Dashboards

CloudWatch Dashboards (defined in Terraform).

### Dashboard 1 — Operational health (`prod-ops`)
- p50/p95/p99 of `http.request.duration_ms` (by route).
- 5xx and 4xx rate over time.
- `worker.queue_depth` per queue.
- `worker.dead_letter.count` cumulative.
- `db.connection_pool.in_use` and `wait_count`.
- Process memory and goroutine count.
- Top 10 slow routes (last 1 hour).
- External integration latency p95.

### Dashboard 2 — Business KPIs (`prod-business`)
- Applications created per hour / per day, stacked by country.
- Payments captured per hour, total amount.
- State funnel: draft → submitted → approved/rejected.
- Conversion: signups → first booking → first payment.
- Refund rate.
- Notification delivery success by channel.

### Dashboard 3 — Security (`prod-security`)
- Failed login attempts.
- Rate limit hits.
- Document scan results (infected counts).
- Webhook signature failures.
- Audit log volume.

## 10.5 Tracing

### v1 minimum
- OpenTelemetry instrumentation on:
  - HTTP server (Chi middleware).
  - Outbound HTTP client (Razorpay, MSG91 calls).
  - PostgreSQL driver (`pgx` has otel support).
  - Asynq workers (manual span around handlers).
- Export: AWS X-Ray (free tier covers low volume, easy to enable).
- Sampling: 5% of all requests in production, 100% for any request that returned 5xx.

### v2
- Honeycomb or self-hosted Tempo for richer query/exploration.

## 10.6 Alerting

CloudWatch Alarms forward to SNS topics, which fan out to:
- Slack channel `#visa-portal-alerts` (all alerts).
- PagerDuty (SEV-1 and SEV-2 alarms only, with on-call rotation).
- Email to ops list (low-priority alarms).

### Alarm catalogue

| Alarm | Threshold | Severity | Action |
|-------|-----------|----------|--------|
| API 5xx rate | > 1% over 5 min | SEV-2 | Page on-call |
| API p99 latency | > 2000 ms over 5 min | SEV-3 | Slack only |
| Worker queue depth (critical) | > 100 for 10 min | SEV-2 | Page on-call |
| Worker dead letter | any non-zero | SEV-3 | Slack |
| RDS CPU | > 80% for 10 min | SEV-3 | Slack |
| RDS storage | > 80% used | SEV-2 | Page on-call |
| RDS connection count | > 80% of max | SEV-3 | Slack |
| Redis evictions | > 0 over 5 min | SEV-3 | Slack |
| Redis memory | > 80% | SEV-3 | Slack |
| Razorpay webhook signature failure | > 0 over 5 min | SEV-2 | Page on-call + security review |
| Document scan infected | any non-zero | SEV-4 | Slack ops |
| Failed staff login | > 3 in 5 min for one account | SEV-3 | Slack security |
| Health check fail | > 1 minute | SEV-1 | Page on-call |
| Sentry new issue | any | SEV-3 | Slack |
| Daily Textract spend | > $20 | SEV-3 | Slack (runaway loop check) |

### On-call rotation (post-launch)
- v1: founder + lead engineer alternating weekly.
- Documented escalation: primary → secondary → CTO.
- Acknowledge SLA: 15 min for SEV-1, 30 min for SEV-2.

## 10.7 Runbooks

Runbooks live in the repo `/docs/runbooks/`. Each is a markdown file with the same structure:

1. **Symptoms** — what an operator will see (alarm name, error pattern, user reports).
2. **Severity assessment** — how to triage.
3. **Investigation steps** — commands to run, dashboards to check, logs to query.
4. **Mitigation** — short-term fix.
5. **Resolution** — long-term fix.
6. **Post-incident** — what to follow up on.

### Runbook list (created during pre-launch)
- `01-api-5xx-spike.md`
- `02-worker-queue-backlog.md`
- `03-rds-connection-exhaustion.md`
- `04-razorpay-webhook-failures.md`
- `05-document-scan-stuck-pending.md`
- `06-stuck-application-states.md`
- `07-deploy-rollback.md`
- `08-data-breach-response.md`
- `09-credentials-rotation.md`
- `10-restore-from-backup.md`

## 10.8 Incident response

### Severity definitions

| Severity | Definition |
|----------|------------|
| **SEV-1** | Complete outage, data breach, irrecoverable data loss, ongoing fraud, or material legal exposure |
| **SEV-2** | Critical function down (payments, login, document upload) for many users; significant data integrity issue |
| **SEV-3** | Degraded performance, partial functionality loss for some users, important non-blocking issues |
| **SEV-4** | Minor issue, single user impact, cosmetic, low-priority bug |

### SEV-1 response flow

1. **Acknowledge** — primary on-call ACKs page within 15 min.
2. **Assemble** — secondary on-call and incident commander notified.
3. **Communicate** — status page update within 30 min; user notification within 1 hour if user-facing.
4. **Mitigate** — restore service to "working" state; perfect can wait.
5. **Contain** — if security incident, ensure no further data exposure.
6. **Recover** — full restoration of functionality.
7. **Postmortem** — blameless postmortem within 5 business days, action items tracked, distributed to all engineers.

### Data breach specific (SEV-1)

Additional steps beyond standard SEV-1:
1. Engage Grievance Officer and legal counsel immediately.
2. Preserve evidence — snapshots of relevant systems, logs.
3. Identify scope: which data subjects, which categories of data, how exposed, how long.
4. Notify Data Protection Board per DPDP Act prescribed form (specific timelines TBD as rules finalise).
5. Notify affected data principals — email plus SMS for severe cases.
6. Document everything in incident log.
7. External communication aligned with legal counsel only.

## 10.9 Operational tasks (scheduled and manual)

### Scheduled (automated)
- Daily 03:00 IST — audit log retention cleanup.
- Daily 04:00 IST — stale draft cleanup, login attempts cleanup.
- Daily 09:00 IST — passport expiry alerts.
- Hourly — booking auto-close, OTP cleanup.

### Weekly manual
- Review Sentry error trends, triage new issues into linear/issue tracker.
- Review failed worker jobs in DLQ.
- Review staff user list, deactivate any that haven't logged in for 30 days (alert first).
- Snapshot RDS manually before deploys (CI does this too — belt and braces).

### Monthly manual
- Review CloudWatch costs — surprises usually indicate runaway log volumes.
- Review S3 storage growth.
- Review Razorpay reconciliation: revenue records in DB vs Razorpay reports, refund records, any anomalies.
- Review denied requests / rate-limit hits for emerging abuse patterns.

### Quarterly manual
- Disaster recovery drill (per §8.11).
- Penetration test (post-launch, externally).
- Review access list: who has what AWS/Sentry/Razorpay access, revoke stale.
- KMS key access review.

## 10.10 Capacity planning

### Triggers to scale up

| Signal | Action |
|--------|--------|
| API p95 > 500ms sustained | Migrate launch → Fargate, or add worker concurrency |
| Worker queue depth > 100 sustained | Increase worker concurrency or add task |
| RDS CPU > 70% sustained | Upsize instance, evaluate slow queries |
| RDS storage > 70% | Add storage (gp3 supports online growth) |
| Redis memory > 70% | Upsize instance, review eviction policy |
| ALB request count growing | Plan Fargate task count increase |

### Forecast model
- Linear extrapolation of weekly growth, with 2× safety margin.
- Re-run forecast monthly, adjust capacity 1 month ahead.

## 10.11 Status page

- External communication during incidents via a public status page.
- v1: Atlassian Statuspage free tier (or BetterStack Status).
- Subscribed via email/SMS by users who opt in.
- Update during all SEV-1, SEV-2.

## 10.12 Operational visibility for non-engineers

- Founders and ops staff should have read-only access to:
  - Business KPI dashboard (CloudWatch).
  - Sentry (read-only).
  - Status page admin.
- Without engineering bottleneck for "how many applications today" type questions.

## 10.13 Cost monitoring

- AWS Cost Explorer enabled, monthly review.
- Budget alarm: $200/month threshold for v1, alarms at 80% and 100%.
- Per-service cost attribution via resource tagging (`Environment`, `Service`, `Owner`).
- Outlier detection: CloudWatch Anomaly Detection on monthly spend.
