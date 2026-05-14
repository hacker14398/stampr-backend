# 06 — Async Jobs & Workers

All async work is processed by the `cmd/worker` binary, which is the same Go module as `cmd/api` but a different entrypoint. Jobs are enqueued to Redis via Asynq, picked up by worker processes, and retried per per-job policy.

## 6.1 Queue topology

Single Redis instance, multiple Asynq queues for priority and isolation.

| Queue | Concurrency | Priority | Description |
|-------|-------------|----------|-------------|
| `critical` | 5 | 6 | Payment webhook processing, refund initiation |
| `default` | 10 | 3 | Document scan, OCR, state transitions side effects |
| `notifications` | 5 | 2 | Email and SMS dispatch |
| `low` | 2 | 1 | Cleanup jobs, scheduled tasks, data exports |

Asynq weighted round-robin across queues, with strict priority when `critical` has pending jobs.

## 6.2 Retry policy

| Job class | Max retries | Backoff |
|-----------|-------------|---------|
| Transient (network, 5xx upstream) | 3 | Exponential: 30s, 5min, 30min |
| Persistent (validation, 4xx upstream) | 0 | N/A |
| Long-running external (embassy API, v2) | 5 | Exponential up to 2 hours |
| Webhook processing | 5 | Exponential: 10s, 1min, 10min, 1hr, 4hr |

Dead-letter queue receives anything past max retries. A Sentry alert fires on DLQ entry. Manual replay via admin tooling (CLI command, no UI in v1).

## 6.3 Job catalogue

Every job type is enumerated. Naming convention: `domain.action` (e.g., `document.scan`).

### 6.3.1 Document scanning

**`document.scan`** — scan uploaded file for malware.

- **Trigger**: enqueued from document upload handler.
- **Payload**: `{document_id, document_kind: "applicant" | "application"}`
- **Steps**:
  1. Load document row, fetch from `uploads-raw` S3 bucket.
  2. Invoke ClamAV sidecar over Unix socket or TCP. Stream the file.
  3. On clean: copy file to `uploads-clean` (SSE-KMS), delete from `uploads-raw`, update document row `scan_status=clean`, `s3_key` updated.
  4. On infected: move file to `uploads-quarantine`, update row `scan_status=infected`, enqueue `notification.dispatch` with type `document_infected`, log to audit.
  5. On scan error: leave file in raw, set `scan_status=error`, retry.
- **Side effect**: if document is a passport, enqueue `document.ocr_passport` after clean.
- **Side effect**: if all required documents for an application are now clean and present, evaluate application state transition (`documents_pending` → `payment_pending` etc.).
- **Retry**: 3, transient.

### 6.3.2 Passport OCR

**`document.ocr_passport`** — extract MRZ data via AWS Textract.

- **Trigger**: enqueued after `document.scan` clean for passport_scan documents.
- **Payload**: `{document_id}`
- **Steps**:
  1. Read file from `uploads-clean`.
  2. Call Textract `AnalyzeID` API (designed for ID documents incl. passports).
  3. Parse MRZ: passport number, name, date of birth, gender, expiry, issuing country.
  4. Encrypt MRZ data with KMS envelope encryption.
  5. Update `applicant_documents.ocr_data` (encrypted) and `applicants` row (passport_number_enc, passport_mrz_data_enc, passport_number_last4, passport_expiry_date, passport_issuing_country).
  6. If user-claimed passport_expiry_date differs from OCR result, flag via `application_notes` (when in a booking context) or log to a `data_mismatches` table.
- **Failure mode**: OCR is best-effort. If Textract fails or returns low confidence, mark `ocr_status=failed`, do not block the user. Staff sees the document in review and can manually verify.
- **Retry**: 3, transient.

### 6.3.3 Payment webhook processing

**`webhook.razorpay.process`** — process a verified Razorpay webhook event.

- **Trigger**: enqueued by `POST /api/v1/webhooks/razorpay` handler after signature verification.
- **Payload**: `{webhook_event_id}` (references `webhook_events` row).
- **Steps** (per event type):
  - `payment.captured`:
    1. Begin transaction.
    2. Update `payments` row: `status=captured`, `razorpay_payment_id`, `captured_at`.
    3. Update parent `bookings` row: `status=paid`.
    4. Update all `applications` in booking: `payment_pending` → `payment_completed`. Insert state history rows.
    5. Commit.
    6. Enqueue `notification.dispatch` for `payment_received`.
    7. Mark `webhook_events.processed_at`.
  - `payment.failed`: update payment to `failed`, booking back to `draft`. Notify user.
  - `refund.processed`: update refund to `processed`, application to `refund_completed`. Adjust parent payment to `partially_refunded` or `refunded`. Notify user.
  - `refund.failed`: update refund to `failed`, alert ops via Sentry.
- **Idempotency**: enforced via `webhook_events` unique constraint on `(source, external_event_id)`. Duplicate deliveries are no-ops.
- **Retry**: 5, persistent on validation errors. DLQ alerts ops.

### 6.3.4 Refund dispatch

**`payment.refund.initiate`** — call Razorpay to actually process a refund.

- **Trigger**: enqueued by admin refund endpoint.
- **Payload**: `{refund_id}`
- **Steps**:
  1. Load refund row.
  2. Call Razorpay Refunds API with idempotency key = `refund_id`.
  3. On success: update refund row with `razorpay_refund_id`. State stays `pending` (webhook will move it to `processed`).
  4. On failure: update to `failed`, alert ops.
- **Retry**: 3, transient.

### 6.3.5 Notification dispatch

**`notification.dispatch`** — fan out a notification to configured channels.

- **Trigger**: enqueued by any code that emits a user notification.
- **Payload**: `{notification_id}` (the `notifications` row already inserted).
- **Steps**:
  1. Load notification row + notification type config (which channels for which types — defined in code).
  2. For each channel (`in_app` is no-op since row already exists, `email` calls SES adapter, `sms` calls MSG91 adapter).
  3. Update `channels_attempted`, `channels_delivered` arrays.
  4. On per-channel failure: log, continue to other channels. Don't fail the whole job.
- **Retry**: 3, transient (e.g., SES rate limiting).

### 6.3.6 Passport expiry alerts

**`scheduled.passport_expiry_alerts`** — cron, runs daily at 9 AM IST.

- **Trigger**: Asynq schedule.
- **Steps**:
  1. Query applicants with `passport_expiry_date - now()` in {180, 90, 30} days.
  2. Enqueue `notification.dispatch` for each, deduplicated against any already-sent alert for that applicant + threshold (tracked in a small `passport_expiry_alerts_sent` table or via notification metadata).
- **Retry**: standard.

### 6.3.7 Booking auto-close

**`scheduled.close_completed_bookings`** — cron, runs hourly.

- **Steps**:
  1. Find bookings with `status=processing` where all child applications are in terminal states.
  2. Update to `closed`.

### 6.3.8 Stale draft cleanup

**`scheduled.cleanup_stale_drafts`** — cron, runs daily.

- **Steps**:
  1. Find bookings in `draft` status older than 30 days with no activity. Soft-delete.
  2. Find applications in `draft` whose parent booking was deleted. Hard-delete.

### 6.3.9 OTP and password reset token cleanup

**`scheduled.cleanup_expired_tokens`** — cron, hourly.

- Delete `otp_codes` and `password_reset_tokens` past `expires_at`.

### 6.3.10 Audit log retention

**`scheduled.audit_log_retention`** — cron, daily at 3 AM IST.

- Delete `audit_log` rows older than 365 days.
- This is the **only** code path with `DELETE` permission on `audit_log`. The job runs as a dedicated DB role with limited grant (`audit_retention_role`).

### 6.3.11 Login attempt cleanup

**`scheduled.cleanup_login_attempts`** — cron, daily.

- Delete `login_attempts` older than 30 days.

### 6.3.12 Data export

**`data.export`** — generate DPDP data export.

- **Trigger**: user requests via `POST /api/v1/me/data-export`.
- **Payload**: `{account_id, export_job_id}`
- **Steps**:
  1. Query all rows across all tables where account is the actor or subject.
  2. Render to JSON. Decrypt encrypted fields before export.
  3. Bundle documents from S3 into a zip (with file-level encryption for transport via password sent separately to phone).
  4. Upload zip to a temp S3 location with 7-day expiry.
  5. Generate signed URL (7-day) and email to user.
- **Retry**: 3, transient.

### 6.3.13 Account erasure

**`data.erasure`** — execute erasure.

- **Trigger**: user requests via `POST /api/v1/me/erasure-request`.
- **Payload**: `{account_id}`
- **Steps** (per the minimum-overhead retention plan from round 5):
  1. Begin transaction.
  2. Hard-delete S3 objects for all this account's documents (applicant_documents and application_documents).
  3. Null out PII on `accounts`: email → `erased+<uuid>@deleted.local`, phone → `+0000000<random>`, password_hash → null, business address → null, business name → `(erased)`.
  4. Null out PII on `applicants`: first/middle/last_name → `(erased)`, address → null, phone/email → null. Keep DOB and gender for statistical retention.
  5. Null out passport encrypted blobs. Keep `passport_number_last4` as null.
  6. Delete `applicant_documents` and `application_documents` rows (S3 objects already deleted).
  7. Set `accounts.status = erased`.
  8. Commit.
  9. Insert audit log entry: `account.erased`.
- **Note**: payments, refunds, applications, bookings rows are retained. Their links to the account remain but the account row has no PII. Tax/financial defensibility preserved.
- **Retry**: 0. Erasure is one-shot; failures alert ops for manual completion.

### 6.3.14 Document staleness flagging

Not a job — staleness is computed at read time (or at booking-start time) from `uploaded_at + staleness_threshold_days` per document type. No background work needed.

## 6.4 Scheduled jobs registry

Asynq supports cron-style schedules. Registered at worker startup.

```go
// internal/worker/scheduler.go
scheduler := asynq.NewScheduler(redisOpt, nil)

scheduler.Register("0 9 * * *",   asynq.NewTask("scheduled.passport_expiry_alerts", nil))
scheduler.Register("0 * * * *",   asynq.NewTask("scheduled.close_completed_bookings", nil))
scheduler.Register("0 4 * * *",   asynq.NewTask("scheduled.cleanup_stale_drafts", nil))
scheduler.Register("0 * * * *",   asynq.NewTask("scheduled.cleanup_expired_tokens", nil))
scheduler.Register("0 3 * * *",   asynq.NewTask("scheduled.audit_log_retention", nil))
scheduler.Register("0 4 * * *",   asynq.NewTask("scheduled.cleanup_login_attempts", nil))
```

Schedules use IST in our deployment (timezone configured at scheduler init).

## 6.5 Worker process lifecycle

- Startup: connect to Redis, register handlers, register scheduler, expose `/healthz` on a separate port.
- Shutdown: graceful — finish in-flight jobs (up to a 60s grace period), then exit.
- Concurrency: configurable per environment. Defaults in §6.1.
- Failure: if a worker pod crashes, in-flight jobs return to the queue after Asynq's visibility timeout (default 30 min). All job handlers must be idempotent to handle redelivery.

## 6.6 Idempotency requirements for handlers

Every job handler must be safe to run more than once. Common patterns:

- **Check-then-act**: re-read the resource, check if work is already done, skip if so.
- **Idempotency keys**: pass deterministic keys to external services (Razorpay refund accepts `Idempotency-Key`).
- **Single-writer state transitions**: state machine validates `from_state` matches current. If a duplicate job tries to transition from a state that's already been left, the transition fails and the job no-ops.

Idempotency violations are bugs. Tests cover each handler with double-execution.

## 6.7 Observability for jobs

- Every job emits structured logs with `job_id`, `task_type`, `attempt`, `duration_ms`, `outcome`.
- Asynq Web UI is deployed alongside but bound only to internal admin VPN/SSH-tunnel access. **Not public.**
- Job duration p50/p95/p99 metrics exported to CloudWatch via OpenTelemetry.
- Failed jobs (DLQ) alert via Sentry + Slack webhook.

## 6.8 Job code organisation

```
internal/
  jobs/
    types.go                  # Task constants, payload structs
    document/
      scan.go
      ocr_passport.go
    payment/
      webhook_razorpay.go
      refund_initiate.go
    notification/
      dispatch.go
    scheduled/
      passport_expiry_alerts.go
      close_completed_bookings.go
      cleanup_stale_drafts.go
      audit_log_retention.go
      ...
    data/
      export.go
      erasure.go
  worker/
    server.go                 # Asynq server setup
    scheduler.go              # Cron registration
```

## 6.9 Backpressure and rate limiting

External APIs (Razorpay, Textract, SES, MSG91) have rate limits. The worker respects them:

- Per-provider rate limiter (token bucket, in-process). Drains at the provider's documented rate.
- When the limiter blocks, the worker thread holds (it's fine — that's why the queue is async).
- If hold times become regularly long, scale up the provider plan or add a dedicated queue with lower concurrency.

## 6.10 Job priorities and SLA expectations (informal)

Not enforced as hard SLAs in v1, but informally:

- Document scan: < 30 seconds typical.
- Passport OCR: < 60 seconds typical.
- Notification dispatch (email/SMS): < 2 minutes typical.
- Webhook processing: < 10 seconds typical.
- Scheduled jobs: best effort, eventually consistent.

If these slip in production, investigate before adding more workers — frequently the issue is upstream latency, not throughput.
