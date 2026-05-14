# 09 — Security & Compliance

This section is the security baseline and DPDP Act 2023 compliance specification. Items here are not optional and not deferrable to v2 unless explicitly marked.

## 9.1 DPDP Act 2023 — operational posture

The platform is a **Data Fiduciary** under the Digital Personal Data Protection Act 2023. Concrete obligations:

### Legal-entity prerequisites (launch-blockers)
- Pvt Ltd company registered with name on Privacy Policy as the Data Fiduciary.
- Grievance Officer appointed; name, designation, email, and 7-day response SLA published on `/grievance` and in the Privacy Policy footer.
- GSTIN obtained for B2B invoicing.

### Consent management
- Captured per `consents` table (§3.4). Every consent stores the **exact text snapshot** shown at grant time, plus the IP and user agent.
- Granular: separate consents for `processing`, `embassy_sharing`, `marketing_email`, `marketing_sms`, `cookies_non_essential`.
- Marketing consents are **opt-in by default off**. Cannot be bundled with terms acceptance.
- Withdrawal: any consent is revocable from `/me/consents`. Revoking `processing` triggers an erasure flow.
- Consent text versions are managed by Admin under `/api/v1/admin/content/consent-versions`. Changes don't invalidate prior consents — those remain bound to the version-snapshot shown at grant time.

### Data principal rights
1. **Right to access (data export)**: `POST /api/v1/me/data-export`. Async job bundles all the account's data + documents into an encrypted zip, signed-URL emailed within 30 days (typically minutes). Encryption password sent separately to verified phone.
2. **Right to correction**: profile/applicant edit endpoints.
3. **Right to erasure**: `POST /api/v1/me/erasure-request`. Minimum-overhead retention plan (§9.6).
4. **Right to grievance redressal**: `POST /api/v1/grievance` (public, no auth). Emails grievance officer. 7-day SLA tracked.
5. **Right to nominate**: not implemented in v1. Tracked in [Section 12](./12-open-items-and-roadmap.md). DPDP Act allows nomination but is silent on implementation specifics; awaiting rules clarification.

### Purpose limitation
- Personal data collected for visa application processing must not be used for any other purpose without separate consent.
- Cross-purpose use of data is prevented in code by design: marketing service uses only the marketing-consenting subset, embassy-sharing data flows only on the embassy-shared subset.

### Data minimization audit
- Reviewed during schema design (§3). Examples of conscious choices:
  - We collect DOB (required by all embassies) but not Aadhaar number unless legitimately required (we have a slot, default empty).
  - We collect phone for transactional comms; secondary phone is optional.
  - We don't collect occupation/income except as part of the per-trip employment letter (which is a doc, not structured fields).

### Breach notification
- A data breach affecting personal data must be notified to the Data Protection Board and affected data principals "in such form and manner as may be prescribed."
- Specific timelines under final DPDP Rules will be incorporated into the incident response runbook (§10.8).
- Internal target: detect, contain, and notify within 72 hours.

### Cross-border transfer
- No personal data leaves India in v1 (all storage and processing in ap-south-1).
- Future direct e-visa integrations may transfer data to embassy systems abroad. Each such integration requires consent capture (`embassy_sharing` consent covers this), and the embassy/VFS qualifies as the data fiduciary at destination.

## 9.2 Authentication

### End-user authentication (Account)

- **Login**: email + password.
- **Password hashing**: bcrypt, cost 12.
- **Password rules**: minimum 8 characters, at least one letter and at least one number. No maximum length artificially imposed (bcrypt truncates at 72 bytes; we accept up to 200 chars and rely on bcrypt).
- **Lockout**: 5 failed attempts in 15 minutes locks the account for 15 minutes. Lockout counter resets on successful login.
- **OTP**: phone OTP at signup (mandatory verification) and at password change. Not at every login.
- **Sessions**: server-side, Redis-backed. Cookie name `user_session`, HTTPOnly, Secure, SameSite=Lax, Domain=`example.com`. TTL 30 days with sliding expiry.
- **Logout**: deletes session from Redis and clears cookie.
- **Password change**: requires current password + OTP. Invalidates all other sessions for the account.
- **Password reset**: email-based, token expires 30 minutes, single-use, invalidates all sessions on completion.

### Staff authentication

- Fully separate code path, separate database table (`staff_users`), separate session store (Redis keyspace `staff_session:*` vs `user_session:*`).
- Cookie name `admin_session`, Domain=`admin.example.com`, otherwise same flags.
- **Password rules**: minimum 12 characters, at least one letter, one number, one special character.
- **TOTP 2FA mandatory**: every staff user enrolls at first login. TOTP secret encrypted at rest. Backup codes (10 codes, single-use, hashed) issued at enrollment.
- **Session TTL**: 8 hours absolute, 30 min idle.
- **Lockout**: 3 failed attempts → 30 min lock.

### Session security

- Session ID: 256-bit cryptographically random, base64url encoded.
- Server-side session record: `account_id`, `created_at`, `last_seen_at`, `ip_address`, `user_agent`.
- Sessions can be revoked individually (logout) or in bulk (password change).
- Suspicious activity (IP change for staff, multiple parallel sessions): logged, no automatic action in v1.

## 9.3 Authorisation (RBAC)

### Permission model
- Permissions are checked in middleware after authentication, based on `staff_users.role` and the route group.
- A route specifies its minimum role(s) and any additional checks.
- Country specialisation enforced at application-action endpoints: a worker cannot view, claim, or transition an application outside their `country_specializations`.

### Permission decisions table
Reference matrix in §2.11. Permission middleware is the single point of enforcement. No permission checks scattered in handlers.

```go
// internal/middleware/auth.go
RequireRole(Admin, Manager)            // any of these
RequireRoleForCountry(Worker, Manager) // must also match application country
RequireOwnership()                     // user can only access their own resources
```

### Country specialisation check

```go
// internal/staff/permissions.go
func CanAccessApplication(staff StaffUser, app Application) bool {
    if staff.Role == RoleAdmin {
        return true
    }
    if len(staff.CountrySpecializations) == 0 {
        return true // empty means all countries
    }
    return slices.Contains(staff.CountrySpecializations, app.DestinationCountryCode)
}
```

## 9.4 Encryption strategy

### In transit
- TLS 1.2 minimum, 1.3 preferred. Enforced at ALB/nginx via security policy.
- HSTS header: `max-age=31536000; includeSubDomains; preload`.
- HTTP redirected to HTTPS at ALB/nginx.
- Internal calls (app → DB, app → Redis): TLS enabled (RDS and ElastiCache support it).

### At rest — infrastructure layer
- RDS Postgres: encryption with AWS-managed KMS key (default for the region).
- ElastiCache Redis: encryption at rest and in transit.
- S3 `uploads-clean`: SSE-KMS with customer-managed CMK (`alias/visa-portal-documents-prod`).
- S3 other buckets: SSE-S3 (AWS-managed).
- EBS volumes: encrypted with default KMS key.

### At rest — application layer (field-level)

For high-sensitivity fields, the application encrypts before INSERT and decrypts on SELECT. Even a stolen DB dump is unreadable without the KMS key.

**Encrypted fields**:
- `applicants.passport_number_enc`
- `applicants.passport_mrz_data_enc`
- `applicants.aadhaar_number_enc` (if collected — currently profile slot exists but optional)
- `applicants.pan_number_enc` (if collected)
- `staff_users.totp_secret_enc`
- `otp_codes.code_hash` — bcrypt hashed (not field-encrypted), single comparison only
- `notifications.payload` (when payload contains decrypted PII) — case-by-case

**Encryption scheme**: AWS Encryption SDK for Go, envelope encryption.
- Master key: KMS-managed CMK, never leaves AWS HSM.
- Data keys: generated per-field per-record (one data key per encryption call), wrapped by KMS master.
- Stored format: base64-encoded encrypted blob, prefixed with version byte to allow future scheme upgrades.

**What is NOT field-encrypted** (RDS encryption is sufficient):
- Names, phone, email, address, DOB, gender
- Application metadata, payment metadata, audit logs

The line is drawn at "would this single field, if leaked, enable identity theft on its own?" Passport number, Aadhaar, PAN — yes. Name + email — these are sensitive but commonly found together in many systems, and field-encrypting every single PII column adds operational burden without proportionate security gain.

### Key management
- Customer-managed KMS keys for documents and field encryption. Annual rotation enabled.
- Key access via IAM role attached to compute. No human direct access to keys.
- Key deletion: 30-day window, disabled in production (requires explicit unlock).

## 9.5 Document access control

### Upload
- User uploads via authenticated multipart POST.
- Server streams to `uploads-raw` S3 bucket with server-side key generation (path includes UUIDs, never user-controlled).
- Filename sanitised; original name retained in DB only for display.
- MIME type checked against magic bytes (not just Content-Type header) — first 512 bytes inspected.
- File size limit: 10 MB per file enforced at API and S3 multipart.

### Storage
- `uploads-clean` bucket policy: deny all access except via signed URLs from app IAM role.
- No object is publicly accessible.

### Retrieval
- All downloads via 15-minute signed S3 URLs.
- Issued only after authorisation check:
  - **User**: only documents tied to their own applicant profiles or applications.
  - **Worker**: only documents for applications they're assigned to OR in their country specialisation's unassigned queue.
  - **Manager**: documents in their country specialisation.
  - **Admin**: any document, but every access logged with reason.
- Audit log entry per signed URL generation: `document.signed_url_issued`, with `actor_id`, `document_id`, `reason` (admin only).

### Quarantine
- Infected documents move to a separate quarantine bucket, never accessible by user or non-admin staff.
- Quarantine retention: 90 days, then auto-deleted.
- Forensic access by Admin requires explicit DB query and is heavily audit-logged.

## 9.6 Data retention and erasure

### Standard retention (no erasure request)
- Application data, bookings, payments, refunds: retained as long as the account is active, plus 7 years post-closure for tax/audit (Income Tax Act §44AA).
- Audit log: 1 year, then hard-deleted by `scheduled.audit_log_retention` job.
- Login attempts: 30 days.
- OTP codes: until consumed or expired (then deleted by cleanup job within an hour).
- Sessions: until TTL expiry.
- Documents in `uploads-clean`: retained as long as referenced by an active applicant/application row.

### Erasure flow (DPDP)

User triggers via `POST /api/v1/me/erasure-request`.

Account immediately moves to `pending_erasure` (cannot log in). The `data.erasure` job runs without cooling-off (round 5 decision: minimum overhead).

Steps in the job (transactional):

1. Hard-delete every S3 object referenced by this account's applicant_documents and application_documents.
2. Null out PII fields on `accounts`:
   - `email` → `erased+<random-uuid>@deleted.local`
   - `phone` → `+0000000<random-9-digits>`
   - `password_hash` → null
   - `business_legal_name` → `(erased)`
   - `business_address` → null
3. Null out PII on `applicants`:
   - `first_name`, `middle_name`, `last_name` → `(erased)`
   - `phone`, `email` → null
   - `address` → null
   - `passport_number_enc`, `passport_mrz_data_enc` → null
   - `passport_number_last4`, `passport_issuing_country` → null
   - **Retained**: DOB, gender, nationality (statistical retention, no direct identification)
4. Delete applicant_documents and application_documents rows.
5. `accounts.status = erased`.
6. Audit log: `account.erased` (the audit row remains, as it's a record of the erasure event itself — required for defensibility).

**What's retained after erasure**:
- Payment, refund, invoice rows: amount, dates, GST particulars. Linked to a now-anonymised account row.
- Application metadata: country, visa type, outcome dates, fees. Linked to a now-anonymised applicant row.
- Audit log entries up to 1 year, then deleted by retention job.

**Reversibility**: none. Erasure is permanent. The 30-day cooling-off (recommended as best practice) is **not** implemented in v1 to keep overhead minimum, per round 5. If abuse appears, add cooling-off as a v2 patch.

## 9.7 Rate limiting

### Layer 1 — CloudFront WAF (target topology) / nginx (launch)
- IP-based: 1000 requests per minute per IP, hard ceiling.
- Geo: no restrictions in v1 (open to all geographies for the user portal). Admin panel may add geo-restrict to India + named ops countries in v2.
- AWS Managed Rules: common ruleset + known-bad-inputs ruleset enabled.

### Layer 2 — Application (Redis token bucket)

Per-endpoint policies enforced in middleware. Counters keyed by `(route, ip)` and/or `(route, account_id)`.

| Route pattern | Limit | Counter key |
|---------------|-------|-------------|
| `POST /auth/signup` | 3 per hour | IP |
| `POST /auth/login` | 5 per 15 min | IP + email |
| `POST /auth/verify-otp` | 10 per hour | phone |
| `POST /auth/password/reset/request` | 3 per hour | IP + email |
| `POST /auth/password/reset/confirm` | 5 per 15 min | IP |
| `POST /api/v1/me/applicants/:id/documents` (upload) | 10 per minute | account_id |
| `GET /api/v1/notifications/unread-count` | 60 per minute | account_id (polling endpoint) |
| `POST /api/v1/payments/orders` | 5 per minute | account_id |
| General authenticated API | 100 per minute | account_id |
| `POST /webhooks/razorpay` | No limit | — (signature verified) |
| Admin endpoints | 1000 per minute | staff_user_id |

Exceeded → HTTP 429 with `Retry-After` header.

## 9.8 Webhook security

### Razorpay
- HMAC SHA-256 verification on raw request body against webhook secret.
- Webhook secret rotated when staff change or on suspected leak.
- Idempotency via `webhook_events.external_event_id` unique constraint.
- Always respond 200 within 5 seconds (don't make Razorpay retry on processing errors — handle in worker, not in handler).
- Failed signature: log to Sentry as suspicious, respond 200 silently (do not advertise the failure to potential attackers).

## 9.9 Idempotency

### Payment order creation
- `Idempotency-Key` header **required**. Stored in `payments.idempotency_key` unique column.
- Replay with same key, same payload → return original response.
- Replay with same key, different payload → 409 `idempotency_key_replay`.

### Other endpoints
- Idempotency keys optional but recommended on all POST/PATCH.
- Stored in a `idempotency_records` table (TTL 24h) when supplied:
  - Key, route, payload hash, response status, response body.
- If a duplicate comes in within the TTL with the same key, return the stored response without re-executing.

## 9.10 CORS

- API CORS allowlist (strict): `https://example.com`, `https://www.example.com`.
- Admin API: `https://admin.example.com` only.
- Webhooks (`/webhooks/*`): no CORS (server-to-server).
- Credentials allowed for cookie-based session.

## 9.11 Security headers

Applied by middleware on every response:

```
Strict-Transport-Security: max-age=31536000; includeSubDomains; preload
Content-Security-Policy: default-src 'self'; script-src 'self' https://checkout.razorpay.com; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://cdn.example.com; connect-src 'self' https://api.example.com; frame-src https://api.razorpay.com
X-Content-Type-Options: nosniff
X-Frame-Options: DENY
Referrer-Policy: strict-origin-when-cross-origin
Permissions-Policy: geolocation=(), microphone=(), camera=(), payment=()
Cache-Control: no-store (on API responses)
```

CSP details refined as frontend stabilises. Razorpay Checkout requires their script + frame domains; those are explicitly listed.

## 9.12 Admin panel hardening

### Per round 5: Option A (open to internet with mandatory TOTP)
- Admin panel served from `admin.example.com`.
- Mandatory TOTP 2FA on every staff login.
- WAF rate limiting more aggressive than user-facing API.
- Failed login alerting: 3 failures in 5 min → ops alert.

### Future hardening (v2)
- Device fingerprint registration (recognise device, alert on new device).
- VPN or IP allowlist when team grows past 20 staff or office becomes fixed.
- Hardware security keys (WebAuthn) replacing TOTP.

## 9.13 Audit log immutability

- `audit_log` table grants: `INSERT, SELECT` only for `app_role`. **No UPDATE, no DELETE.**
- Application code exposes only `audit.Append(...)`. No `audit.Update()` exists. Compiler-enforced.
- Retention deletion runs as a dedicated DB role (`audit_retention_role`) with `DELETE` permission. This role is not used by the application; only by the scheduled cleanup job.
- Audit log SELECT access via API is restricted to Admin role.

### What gets audited
- All state transitions on applications, bookings, payments, refunds.
- All staff actions on accounts and applications.
- All document access (uploads, signed URL generations, deletions, scan results).
- All authentication events (login success/failure, logout, password change, OTP issue).
- All configuration changes (destinations, pricing, content).
- All admin actions (staff create/disable, refund initiation, audit log access).

### Audit event schema
- `actor_type`, `actor_id`, `action`, `resource_type`, `resource_id`, `before`, `after`, `metadata` (IP, user agent, reason).

## 9.14 Anti-fraud (v1 baseline)

Per round 5: minimum baseline in v1.

- Razorpay's own fraud detection (3DS, velocity, BIN checks). No platform override.
- Rate limiting (§9.7).
- OTP at signup (deters bulk fake-account creation).
- Lockouts on failed login attempts.
- Disposable email blocklist on signup (curated list maintained in repo, updatable).

Not in v1:
- Device fingerprinting (FingerprintJS or similar)
- Velocity rules (e.g., same passport applying to 5 countries in 24h)
- ML-based risk scoring
- IP reputation lookups (MaxMind etc.)

## 9.15 Vulnerability management

### Dependencies
- `govulncheck` runs in CI on every PR.
- Dependabot/Renovate for Go module updates, weekly.
- Critical CVEs in upstream libraries: patch within 7 days.

### Static analysis
- `gosec` in CI for Go.
- `semgrep` with security ruleset for general patterns.

### Penetration testing
- Pre-launch: lightweight third-party pentest, scope = OWASP Top 10 + auth flows. Budget ₹50,000–100,000.
- Post-launch: annual.

## 9.16 Logging and PII

- Structured JSON logs.
- A small list of fields are flagged sensitive and scrubbed at log emission:
  - `password`, `password_hash`, `current_password`, `new_password`
  - `passport_number`, `passport_mrz_data`
  - `aadhaar_number`, `pan`
  - `bank_account_number`, `cvv`, `card_number`
  - `otp_code`, `totp_code`, `totp_secret`
  - `razorpay_signature`, `webhook_secret`, `api_key`
  - `session_id`, `cookie`
- Logging library has a built-in field allowlist for these — values become `[REDACTED]`.
- Sentry events pass through the same scrubber.
- CloudWatch Logs encrypted at rest with KMS.

## 9.17 Security incident response (preview)

Detailed runbook in [Section 10](./10-observability-and-operations.md). Summary of severity levels:

| Severity | Definition | Response time |
|----------|-----------|---------------|
| SEV-1 | Data breach, system fully down | Immediate, all hands |
| SEV-2 | Critical function impaired (payments, login) | < 1 hour |
| SEV-3 | Non-critical impaired, some users affected | < 4 hours |
| SEV-4 | Minor, single-user reports | Best effort |
