# 07 — Integrations

Every external dependency is accessed through an adapter interface defined in `internal/<domain>/`. This section documents the contract for each, the failure modes, and the v1 implementation.

## 7.1 Adapter pattern principles

For every third-party integration:

1. Define a Go interface in the domain package (`internal/sms`, `internal/email`, `internal/storage`, etc.).
2. Implement one or more providers behind that interface (`internal/sms/msg91`, `internal/sms/twilio`).
3. The provider is wired up at startup based on configuration; calling code never references the concrete provider type.
4. A no-op or in-memory provider exists for tests.
5. Per-provider rate limiting is enforced inside the adapter.

This means switching providers later is a config change, not a refactor.

```go
// Example: internal/sms/sms.go

package sms

import "context"

type Provider interface {
    SendOTP(ctx context.Context, phone E164Phone, code string) (MessageID, error)
    SendTransactional(ctx context.Context, phone E164Phone, templateID string, vars map[string]string) (MessageID, error)
}

type MessageID string
type E164Phone string

// Errors that callers can switch on
var (
    ErrInvalidPhone    = errors.New("invalid phone number")
    ErrRateLimited     = errors.New("provider rate limited")
    ErrPermanent       = errors.New("permanent provider failure")
    ErrTransient       = errors.New("transient provider failure")
)
```

## 7.2 Razorpay (payments)

### Purpose
- Create payment orders for bookings.
- Verify payment signatures from frontend callbacks.
- Process inbound webhooks for canonical state (payment captured/failed, refund processed/failed).
- Initiate refunds.

### v1 implementation
- Library: `github.com/razorpay/razorpay-go` (official SDK).
- Endpoint: Razorpay Standard Checkout (frontend) + server-side Orders/Refunds APIs.
- Webhook secret stored in AWS Secrets Manager, rotated manually.

### Order creation flow

```
Client                 API                    Razorpay
  │                     │                         │
  ├── POST /payments/orders ─►                    │
  │  (with Idempotency-Key)  │                    │
  │                     │                         │
  │                     ├── Orders.Create ────────►
  │                     │                         │
  │                     │◄────── order_id ────────┤
  │                     │                         │
  │ ◄─── order_id ──────┤                         │
  │                     │                         │
  │── Open Razorpay Checkout (browser) ──────────►│
  │                                               │
  │◄── Payment success callback ──────────────────┤
  │                                               │
  ├── POST /payments/verify ─►                    │
  │  (signature payload)     │                    │
  │                     │                         │
  │                     │── Verify signature ─────│
  │                     │                         │
  │ ◄── verified ───────┤                         │
  │                     │                         │
  │                     │◄── Webhook payment.captured ──┤
  │                     │                         │
  │                     │── Worker processes ────►│
  │                     │── State transitions    │
  │                     │── Notification queued  │
```

### Server-side signature verification

```go
// internal/payment/razorpay/verify.go

func VerifyPaymentSignature(orderID, paymentID, signature, secret string) bool {
    payload := orderID + "|" + paymentID
    expected := hmacSHA256(payload, secret)
    return hmac.Equal([]byte(expected), []byte(signature))
}

func VerifyWebhookSignature(rawBody []byte, signature, webhookSecret string) bool {
    expected := hmacSHA256(string(rawBody), webhookSecret)
    return hmac.Equal([]byte(expected), []byte(signature))
}
```

**Critical**: webhook verification must operate on the **raw body**, not unmarshalled JSON. The middleware must capture and pass the raw bytes before any parsing.

### Webhook events consumed in v1

| Event | What we do |
|-------|------------|
| `payment.captured` | Mark payment captured, booking paid, applications payment_completed, notify user |
| `payment.failed` | Mark payment failed, booking back to draft, notify user |
| `refund.processed` | Mark refund processed, application refund_completed, adjust payment status, notify user |
| `refund.failed` | Mark refund failed, alert ops |
| `refund.created` | Logged, no action (we initiate refunds; this is just an ack) |

Other Razorpay events: ignored, but logged in `webhook_events` for visibility.

### Idempotency
- Webhook events deduplicated via `webhook_events` unique `(source, external_event_id)`.
- Order creation idempotency via client-supplied `Idempotency-Key` header. We store the key in `payments.idempotency_key` (unique). If the same key arrives with a different booking, reject with 409.

### Failure modes
- Razorpay API 5xx: retry job with exponential backoff. Surface to user after sustained failure as "payment temporarily unavailable, please try again."
- Razorpay API 4xx (invalid order, etc.): permanent. Log + Sentry + don't retry. Surface as "payment error, please contact support."
- Network timeout: same as 5xx.
- Webhook signature invalid: respond 200 (don't tell attacker we noticed), log to Sentry as suspicious, don't process.

### Razorpay environment
- Test mode in staging with test API keys.
- Live mode in production. Activation requires KYC submission (Pvt Ltd registration, GSTIN, bank account) — flagged as launch-blocker in [Section 12](./12-open-items-and-roadmap.md).

## 7.3 MSG91 (SMS)

### Purpose
- Send OTP for signup and password change.
- Send transactional SMS notifications (application status, payment received, additional info requested).

### v1 implementation
- Library: HTTP client wrapper around MSG91 v5 API.
- Auth: `authkey` header from Secrets Manager.
- DLT compliance: India-mandatory. All templates must be pre-registered with TRAI under DLT (Distributed Ledger Technology) and approved before sending. We register templates as part of pre-launch ops.

### Template IDs registered for v1

| Template | Purpose | Example text |
|----------|---------|--------------|
| `OTP_SIGNUP` | Signup OTP | "{{otp}} is your OTP for VisaPortal signup. Valid for 10 min. Don't share." |
| `OTP_PWD_CHANGE` | Password change OTP | "{{otp}} is your OTP for password change on VisaPortal. Valid for 10 min." |
| `APP_STATUS_UPDATE` | Application status changed | "Your visa application for {{country}} is now: {{status}}. View details on VisaPortal." |
| `ADDL_INFO_REQUEST` | Additional info requested | "Action required on your {{country}} visa application. Please log in to VisaPortal." |
| `PAYMENT_RECEIVED` | Payment confirmation | "Payment of ₹{{amount}} received for your {{country}} visa application. Booking #{{booking_id}}." |
| `PASSPORT_EXPIRY` | Passport expiry warning | "Your passport expires in {{days}} days. Most visas require 6 months validity. — VisaPortal." |
| `REFUND_PROCESSED` | Refund completed | "Refund of ₹{{amount}} processed for your {{country}} visa application." |

### Sender ID
- 6-character alphabetic sender ID approved on DLT (e.g., `VISAPL`). Must match registered entity name.

### Rate limits
- MSG91 plan-dependent. Plan for ~500 SMS/day at launch, headroom to 5000/day.
- Per-recipient cooldown of 60s on OTP messages enforced in our code to prevent abuse.

### Failure modes
- 4xx (invalid number, blocked, opted out): permanent. Mark notification channel failed; do not retry.
- 5xx / network: retry per default policy.
- DLT template mismatch: permanent. Log loudly. Indicates a configuration error.

## 7.4 AWS SES (email)

### Purpose
- Transactional emails: OTP fallback, payment receipts, status updates, password reset, grievance acknowledgements.
- Future: marketing emails (gated by consent, separate sending identity).

### v1 implementation
- AWS SDK for Go v2, `sesv2` client.
- Verified sending domain (e.g., `mail.example.com`) with SPF, DKIM, DMARC configured at Route 53.
- All templates as SES Email Templates (server-side rendering with `{{var}}` placeholders).

### Sandbox to production
- SES starts in sandbox mode — only verified addresses can receive. Production access requires AWS support request explaining use case, expected volume, bounce/complaint handling.
- **Launch-blocker**: SES production access request. Should be filed during early development; AWS typically responds in 1–3 business days.

### Bounce and complaint handling
- SES posts bounces and complaints to an SNS topic.
- A worker job (`webhook.ses.bounce`) consumes the topic via SQS subscription, marks the affected email address as `bounced` or `complained` in a `email_suppressions` table, and stops sending to it.
- Hard bounces immediately suppress. Soft bounces suppress after 3 occurrences in 7 days.

### Email templates

Templates stored in SES, version-controlled in repo as JSON:

```json
{
  "TemplateName": "application_status_update",
  "Subject": "Your {{country}} visa application update",
  "HtmlPart": "<html>...{{user_name}}...{{status}}...</html>",
  "TextPart": "Hi {{user_name}},\n\nYour {{country}} visa application is now: {{status}}.\n\n..."
}
```

Template list for v1:

- `signup_welcome`
- `otp_email_fallback` (when SMS fails)
- `password_reset`
- `password_changed_confirmation`
- `payment_receipt`
- `application_status_update`
- `additional_info_requested`
- `visa_approved`
- `visa_rejected`
- `refund_processed`
- `data_export_ready`
- `grievance_acknowledgement`

All include a footer with grievance officer contact and unsubscribe link (only for non-essential categories; transactional emails are not subject to unsubscribe under Indian law).

### Rate limits
- SES Mumbai region: 200 emails/second sustained after sandbox exit, 50,000/day default.
- Far above our v1 needs.

### Failure modes
- Sandbox throttling: short-term issue during development.
- Transient AWS 5xx: retry standard.
- Permanent bounce: mark suppression and stop.

## 7.5 AWS S3 (storage)

### Purpose
- Three buckets, three purposes:
  - `visa-portal-uploads-raw-prod` — newly-uploaded files awaiting virus scan.
  - `visa-portal-uploads-clean-prod` — scanned, encrypted, durable.
  - `visa-portal-static-assets-prod` — public, CDN-fronted (destination images, blog hero images, testimonial photos).

### Encryption
- `uploads-raw`: SSE-S3 (AWS-managed). Transient — files live here at most a few minutes.
- `uploads-clean`: SSE-KMS with a customer-managed KMS key (`alias/visa-portal-documents-prod`). Key rotation enabled (annual).
- `static-assets`: SSE-S3 only. Content is public.

### Bucket policies
- All three: block public access except specific paths in `static-assets` allowed for CloudFront OAC.
- `uploads-clean`: deny all access except via signed URLs from the application IAM role.
- Cross-account access: denied.

### Access patterns
- Application uploads: server receives multipart, streams to `uploads-raw` using AWS SDK. Path convention: `applicant/{applicant_id}/{document_id}/{filename}`.
- Worker scan: reads from raw, writes to clean (or quarantine), deletes raw.
- User downloads: signed URL with 15-minute expiry, generated by API handler after authorization check.
- Staff downloads: same signed URL pattern, but audit log records the URL generation with `actor_id`, `document_id`, `reason` (worker: reason not required; admin: reason required per round 5).

### Lifecycle policies
- `uploads-raw`: delete objects after 7 days regardless (safety net for scan jobs that fail).
- `uploads-clean`: no automatic deletion; controlled by application logic (erasure flow deletes objects, profile passport replacement deletes old object).
- `static-assets`: no expiry.
- Quarantine objects: retain 90 days for forensics, then auto-delete.

### CloudFront for static-assets
- Origin Access Control (OAC) — bucket not public, CloudFront serves with signed identity.
- 1-day TTL on static assets, with `Cache-Control` headers honored from S3 metadata.

## 7.6 AWS Textract (OCR)

### Purpose
- Extract Machine-Readable Zone (MRZ) data from passport scans.

### v1 implementation
- AWS SDK Go v2, `textract.AnalyzeID` API (purpose-built for ID documents).
- Synchronous call (passport scans are small, response in < 5s typical).
- Called from `document.ocr_passport` job, never from the request path.

### Extracted fields
Textract `AnalyzeID` returns labelled fields. We use:

| Textract field | Maps to |
|----------------|---------|
| `MRZ_CODE` | Raw MRZ text |
| `DOCUMENT_NUMBER` | passport_number |
| `FIRST_NAME` / `LAST_NAME` | name validation |
| `DATE_OF_BIRTH` | DOB validation |
| `GENDER` | gender validation |
| `EXPIRATION_DATE` | passport_expiry_date |
| `ISSUING_COUNTRY` | passport_issuing_country |

### Confidence handling
- Each field has a confidence score (0–100). We accept fields with score ≥ 85.
- For fields below threshold: mark `ocr_status=failed`, log, fall back to user-entered data, flag for manual staff review.

### Failure modes
- Textract 4xx (unsupported format, file too large): permanent, fall back to manual.
- Textract 5xx: retry.
- Confidence below threshold: not retried; flagged.

### Cost note
- AnalyzeID costs ~$0.06 per page in Mumbai region.
- 1000 passports/month = ~$60. Fine.
- Set a per-day budget alert at $20 to catch runaway loops.

## 7.7 ClamAV (antivirus)

### Purpose
- Scan every uploaded document before it's accepted into permanent storage.

### v1 implementation
- ClamAV daemon (`clamd`) running as a separate process on the same EC2 host (later, sidecar container in Fargate).
- Communication via Unix socket in v1, TCP in Fargate.
- Library: `github.com/dutchcoders/go-clamd` or similar lightweight Go client.

### Signature updates
- `freshclam` runs every 4 hours via systemd timer (v1) or sidecar cron (Fargate).
- Stale signatures (>24h since update) trigger an alert.

### Scan flow

```
Worker reads S3 object → streams to clamd via INSTREAM command → clamd returns OK or FOUND
```

INSTREAM avoids needing local disk space; the file streams from S3 to clamd to /dev/null with the scan result returned.

### Detection action
- OK: proceed to clean bucket.
- FOUND: move to quarantine bucket, mark `infected`, notify user, log to audit, alert ops.

### Limitations
- ClamAV catches known malware signatures. Polymorphic / zero-day threats may pass. This is acceptable risk at v1 scale — ClamAV is industry standard.
- For higher assurance later, evaluate GuardDuty Malware Protection for S3 or VirusTotal API.

### Resource usage
- clamd is memory-hungry (~1.5 GB resident with full signature database). Sized into EC2/Fargate task accordingly.

## 7.8 Sentry (error tracking)

### Purpose
- Capture unhandled errors, manual error events, and performance traces.
- Alert on new error patterns.

### v1 implementation
- `getsentry/sentry-go` SDK.
- Both `cmd/api` and `cmd/worker` initialise Sentry at startup.
- Environment tag: `staging` or `production`.
- Release tag: Git SHA, injected at build time.

### What gets reported
- Recovered panics from HTTP middleware.
- Explicit `sentry.CaptureException(err)` calls at top of handler/job boundary when err is not a user-facing validation error.
- DLQ entries from Asynq.
- Webhook signature failures (suspicious).

### What does NOT get reported
- 4xx validation errors (user input issues).
- Expected business errors (e.g., "active application exists").
- Health check failures.

### PII scrubbing
- Sentry's default scrubber enabled.
- Custom scrubber for known sensitive fields: `password`, `password_hash`, `passport_number`, `pan`, `aadhaar`, `bank_account_number`, `otp_code`, `razorpay_signature`.
- `BeforeSend` hook drops any event with these keys nested anywhere in the payload.

## 7.9 CloudWatch (logs + metrics)

### Purpose
- Centralised log aggregation for both `api` and `worker`.
- Custom metrics for business KPIs and ops health.
- Alarms for prod incidents.

### v1 implementation
- Logs via `awslogs` driver from Docker (Fargate) or CloudWatch agent (EC2).
- Metrics via OpenTelemetry SDK with CloudWatch EMF (Embedded Metric Format) exporter.

### Log format

Structured JSON, one event per line:

```json
{
  "timestamp": "2026-05-14T10:00:00.000Z",
  "level": "info",
  "message": "Application status transitioned",
  "request_id": "req_01HXY...",
  "actor_type": "staff_user",
  "actor_id": "uuid",
  "application_id": "uuid",
  "from_state": "internal_review",
  "to_state": "ready_for_submission"
}
```

### Custom metrics

| Metric | Type | Dimensions |
|--------|------|------------|
| `application.created` | counter | country, visa_type |
| `application.state_transitioned` | counter | from_state, to_state |
| `payment.captured` | counter | (none) |
| `payment.amount_paise` | sum | (none) |
| `refund.initiated` | counter | reason_category |
| `document.uploaded` | counter | document_type |
| `document.scan.infected` | counter | (none) — alarm at >0 |
| `job.duration_ms` | histogram | task_type, outcome |
| `http.request.duration_ms` | histogram | route, method, status |
| `worker.queue_depth` | gauge | queue_name |

### Alarms
See [Section 10](./10-observability-and-operations.md) for the full list. Examples:
- `worker.queue_depth` > 1000 for 5 min on `critical` queue → page on-call.
- `document.scan.infected` > 0 → alert ops.
- 5xx rate > 1% over 5 min → page on-call.

## 7.10 Future integrations (v2)

Listed for awareness; not implemented in v1.

### Embassy / VFS APIs
- Per-country adapters under `internal/embassy/<country>/`.
- Common interface: `Submit`, `CheckStatus`, `Withdraw`.
- First candidates: Turkey e-visa, UAE e-visa, Sri Lanka ETA, Kenya eTA.

### Partner portal
- Partners get their own login at `partners.example.com`.
- Partner can update application status for applications assigned to them.
- Schema reserved (§3.4 `partners` table).

### Communication: WhatsApp Business
- For status notifications. Currently SMS-only. WhatsApp Business API integration via Meta or aggregators like Gupshup or Karix.

### Live chat / support
- Intercom or Crisp for in-app support.

## 7.11 Integration secrets management

All credentials stored in AWS Secrets Manager. Conventions:

| Secret name | Contents |
|-------------|----------|
| `visa-portal/prod/razorpay` | `{key_id, key_secret, webhook_secret}` |
| `visa-portal/prod/msg91` | `{auth_key, sender_id, dlt_entity_id}` |
| `visa-portal/prod/database` | `{host, port, user, password, db}` |
| `visa-portal/prod/redis` | `{host, port, password}` |
| `visa-portal/prod/session-keys` | `{user_signing_key, admin_signing_key}` |
| `visa-portal/prod/field-encryption-master` | KMS-wrapped envelope master key |
| `visa-portal/prod/sentry-dsn` | DSN string |

Application loads these at startup via IAM role attached to the compute resource (EC2 instance profile or Fargate task role). No secret values in env vars, no `.env` files committed to git, no fallback to plaintext config.

Rotation: manual in v1. Recommended cadence: Razorpay keys every 12 months (or on suspected leak), DB password every 6 months, session signing keys every 12 months (with key versioning to avoid breaking active sessions).
