# 02 — Domain Model

## 2.1 Entity overview

The domain has nine primary entities, plus a set of supporting entities for content, audit, and operations. Naming conventions: singular noun for entities, snake_case for fields and table names.

```
Account (Individual | Business)
  │
  ├── owns ──► Applicant (1..N)
  │             │
  │             └── has ──► ApplicantDocument (0..N)
  │
  ├── creates ──► Booking (0..N)
  │                 │
  │                 ├── for one ──► Destination + VisaType
  │                 │
  │                 ├── contains ──► Application (1..N)
  │                 │                  │
  │                 │                  ├── for one ──► Applicant
  │                 │                  ├── has ──► ApplicationDocument (0..N)
  │                 │                  ├── has ──► ApplicationStateHistory (1..N)
  │                 │                  └── has ──► ApplicationNote (0..N, internal)
  │                 │
  │                 └── has one ──► Payment ──► Refund (0..N)
  │
  ├── grants ──► Consent (1..N, versioned, granular)
  └── receives ──► Notification (0..N)

StaffUser (Admin | Manager | Worker)
  │
  ├── reviews ──► Application
  └── acts on ──► AuditLog (every action)

Destination
  └── has many ──► VisaType
                     └── has many ──► PricingMatrix entries
                                        (by speed × validity × entry_type)

Content: FAQ, BlogArticle, Testimonial, StaticPage
```

## 2.2 Account

Represents a login-holder. One row, one credential pair.

### Fields (logical)

- `id` (uuid, PK)
- `account_type`: enum `individual` | `business`
- `email` (unique, lowercased)
- `phone` (E.164, unique)
- `password_hash` (bcrypt cost 12)
- `email_verified_at`, `phone_verified_at` (nullable timestamps)
- `status`: enum `active` | `suspended` | `pending_erasure` | `erased`
- `business_details` (nullable, only for `account_type = business`): legal name, GSTIN, PAN, billing address
- `created_at`, `updated_at`, `last_login_at`

### Business rules

- An Individual account, upon creation, automatically creates one Applicant record where the applicant fields are seeded from account email/phone. The Individual account holder is "applicant #1" by default but can mark themselves as not applying when starting a booking.
- A Business account does **not** automatically create an Applicant. Applicants are added explicitly.
- Email and phone are both unique across all accounts. Reusing either across account types is disallowed.
- An account in `pending_erasure` status cannot log in. A scheduled job processes erasure after the cooling-off window (currently zero — minimum-overhead retention per round 5).
- Soft delete is via `status = erased` with PII fields hashed/nulled per the retention rules in [Section 09](./09-security-and-compliance.md).

### Account-staff scoping (Business only)

A Business account can have multiple Account-Users (employees of the business) sharing access. This is modelled as a join table `account_user` with role-within-account (`owner`, `member`). v1 ships with single-user Business accounts; the join table exists but the UI exposes only the owner login. Multi-user Business support is a v2 item but requires no schema change.

## 2.3 Applicant

The person for whom a visa is applied. One Applicant belongs to one Account.

### Fields (logical)

- `id` (uuid, PK)
- `account_id` (FK → accounts)
- `first_name`, `last_name`, `middle_name` (nullable)
- `date_of_birth`
- `gender`: enum `male` | `female` | `other`
- `nationality` (ISO 3166-1 alpha-3, default `IND`)
- `passport_number` (field-encrypted; see Section 09)
- `passport_expiry_date`
- `passport_issuing_country`
- `passport_mrz_data` (field-encrypted JSON blob, OCR extracted)
- `phone`, `email` (optional; for non-account applicants like family members)
- `address` (JSONB: line1, line2, city, state, pincode, country)
- `created_at`, `updated_at`, `deleted_at` (nullable soft delete)

### Business rules

- Each applicant has exactly one current passport on file. Uploading a new passport overwrites the previous one. Old passport scans are hard-deleted from S3.
- `passport_expiry_date` is computed/validated against passport MRZ on each upload. Mismatches between user-claimed expiry and MRZ-parsed expiry are flagged for staff review but do not block upload.
- Passport expiry alerts fire at 180, 90, and 30 days before expiry via the notification system.
- An Applicant is unique within an Account by `(account_id, passport_number)` — preventing accidental duplicates. A passport_number can exist across multiple accounts (rare but possible: divorce, custody, agent representation).

### Uniqueness constraint on application

The **business invariant** (enforced at the database level via a partial unique index):

> One applicant can have at most one *active* application for a given (country, visa_type) pair.

An "active" application is one whose status is not in the terminal set `{visa_issued_delivered, rejected_closed, cancelled, refunded}`. Once an application is closed, a new one can be created.

## 2.4 ApplicantDocument

Reusable documents stored at the applicant level. Documents are stored in S3; this table holds metadata.

### Fields (logical)

- `id` (uuid, PK)
- `applicant_id` (FK → applicants)
- `document_type`: enum (see types below)
- `s3_key`
- `original_filename`
- `mime_type`
- `file_size_bytes`
- `uploaded_at`
- `staleness_threshold_days` (nullable; document type-specific)
- `scan_status`: enum `pending` | `clean` | `infected` | `error`
- `ocr_status`: enum `not_applicable` | `pending` | `complete` | `failed`
- `ocr_data` (JSONB, nullable; e.g. parsed MRZ for passports)
- `verified_by_staff_user_id` (nullable, set when staff confirms document is acceptable)
- `verified_at` (nullable)

### Document types

| Type | Stale after | OCR | Notes |
|------|-------------|-----|-------|
| `passport_scan` | Never (expires by passport date) | Yes (MRZ) | Only one active per applicant |
| `photo` | 6 months | No | Must meet visa photo spec |
| `address_proof` | 12 months | No | Aadhaar / utility bill / rental agreement |
| `employment_letter` | 6 months | No | Salary, position, leave-approval typical |
| `bank_statement` | 90 days | No | Last 3 months |
| `itr` | 1 financial year | No | Income Tax Return |
| `pan_card` | Never | No | Identity proof |
| `aadhaar` | Never | No | Identity proof; sensitive |
| `education_certificate` | Never | No | For student/work visas |

### Business rules

- Staleness is computed at booking-start time. A stale document is flagged in the UI with "Upload fresh recommended" but the user can choose to reuse. The internal review step will catch genuinely-stale documents and request a re-upload via the `additional_info_requested` state.
- A document failing virus scan is moved to a quarantine bucket and the user is notified. The metadata row is retained for audit but marked `infected`.

## 2.5 Booking

A booking is a payment + management container. Always for exactly one country and one visa type.

### Fields (logical)

- `id` (uuid, PK)
- `account_id` (FK → accounts)
- `destination_country_code`
- `visa_type_id` (FK → visa_types)
- `processing_speed`: enum `normal` | `express` | `super_express`
- `validity_period_id` (FK → validity options for this visa type, nullable for single-option visas)
- `entry_type`: enum `single` | `multiple` (nullable, applicable per visa type)
- `total_amount_paise` (int, sum of all applications in this booking + any group adjustments)
- `currency` (char(3), `INR` for v1)
- `status`: enum `draft` | `awaiting_payment` | `paid` | `processing` | `closed` | `cancelled`
- `cancelled_at`, `cancellation_reason`
- `created_at`, `updated_at`

### Business rules

- A booking starts in `draft`. It can be edited (add/remove applicants, change documents) until payment is initiated.
- Once the user clicks "Pay", booking moves to `awaiting_payment` and is locked — no edits to applicant set.
- A booking moves to `paid` on Razorpay webhook confirmation. The `processing` state is set automatically when at least one of its applications moves into internal review.
- A booking is `closed` only when **all** its applications are in a terminal state.
- A booking can be `cancelled` only while in `draft` or `awaiting_payment`. Once `paid`, individual applications can be cancelled but the booking itself remains for invoicing.

### Group discount logic

If a booking contains more than one applicant for the same destination + visa type, a group discount may apply. The discount is configured at the visa-type level (e.g., "5% off when 4+ applicants"). Computed at quote time, locked into the booking record.

## 2.6 Application

The atomic unit of work. One application = one applicant × one country × one visa type, within the context of one booking.

### Fields (logical)

- `id` (uuid, PK)
- `booking_id` (FK → bookings)
- `applicant_id` (FK → applicants)
- `service_fee_paise` (int, locked at booking creation)
- `embassy_fee_paise` (int, locked at booking creation)
- `internal_status`: enum (12+ states, see [Section 04](./04-state-machines.md))
- `user_facing_status`: enum (5 states, derived from internal)
- `assigned_worker_id` (FK → staff_users, nullable)
- `partner_id` (FK → partners, nullable, **reserved for v2**)
- `submitted_to_embassy_at` (nullable)
- `decision_received_at` (nullable)
- `decision_outcome`: enum `approved` | `rejected` | `withdrawn` (nullable)
- `decision_notes` (text, nullable)
- `visa_number` (nullable, if approved)
- `visa_validity_from`, `visa_validity_to` (nullable, if approved)
- `created_at`, `updated_at`

### Business rules

- An application inherits its country, visa type, processing speed, validity, entry type from its parent booking. These are denormalised onto the application row for query performance (cheap data, hot path).
- Service fee and embassy fee are stored per-application (not per-booking) so refund of one applicant in a multi-applicant booking is straightforward.
- A worker can only be assigned to applications matching one of their `country_specializations`. Enforced both at API layer and database trigger.
- An application can be `cancelled` by the account holder while in `draft` or `documents_pending`. After payment, only an Admin or Manager can cancel.
- Refund eligibility: service fee is refundable on `cancelled` or `rejected` (per round 2). Embassy fee is never refundable.

## 2.7 ApplicationDocument

Trip-specific documents. Linked to a specific application, not reused across applications.

### Fields (logical)

Same shape as `ApplicantDocument` but with `application_id` instead of `applicant_id`, and a different `document_type` enum.

### Document types

| Type | Notes |
|------|-------|
| `travel_itinerary` | Flight itinerary or trip outline |
| `hotel_booking` | Hotel confirmation |
| `flight_booking` | Confirmed flight reservation (some embassies require this) |
| `invitation_letter` | If visiting friends/family/business host |
| `cover_letter` | Purpose of visit, often required for Schengen |
| `sponsor_documents` | When trip is sponsored (financial proof of sponsor) |
| `additional_supporting` | Catch-all for embassy-requested additional info |

## 2.8 ApplicationStateHistory

Every state transition writes a row. This is the basis for both the audit trail (for that resource) and future SLA reporting.

### Fields (logical)

- `id` (uuid, PK)
- `application_id` (FK → applications)
- `from_state` (nullable for initial state)
- `to_state`
- `changed_by_account_id` (nullable; set if user-initiated)
- `changed_by_staff_user_id` (nullable; set if staff-initiated)
- `changed_by_system` (boolean; set if system-initiated like webhook)
- `reason` (text, nullable; required for certain transitions — see Section 04)
- `metadata` (JSONB, nullable; for ad-hoc context like webhook event ID)
- `changed_at` (timestamp, indexed)

## 2.9 ApplicationNote

Internal-only notes by staff. Not shown to applicant.

### Fields (logical)

- `id` (uuid, PK)
- `application_id` (FK → applications)
- `author_staff_user_id` (FK → staff_users)
- `note_text`
- `is_pinned` (boolean, default false)
- `created_at`

## 2.10 Destination & VisaType

### Destination

- `country_code` (PK, ISO 3166-1 alpha-3)
- `display_name`
- `image_url` (CDN reference, used for hero on detail page)
- `description` (markdown text)
- `is_active` (boolean; allows soft-disabling a country without delete)
- `popularity_rank` (integer, used for "Popular destinations" home section)

### VisaType

- `id` (uuid, PK)
- `country_code` (FK → destinations)
- `code` (e.g., `tourist`, `business`, `transit`, `student`, `medical`)
- `display_name`
- `description`
- `requirements_markdown` (rendered on visa type detail page)
- `default_processing_days` (integer, embassy-standard turnaround)
- `is_active` (boolean)

### PricingMatrix entry

A flat table where each row is a unique combination:

- `id` (uuid, PK)
- `visa_type_id` (FK → visa_types)
- `processing_speed`: enum
- `validity_label`: e.g., `30_days`, `90_days`, `6_months`, `1_year`, `5_years` (nullable)
- `entry_type`: enum `single` | `multiple` (nullable)
- `applicant_age_band`: enum `adult` | `minor` (default `adult`)
- `service_fee_paise` (int)
- `embassy_fee_paise` (int)
- `min_applicants_for_group_discount` (nullable int)
- `group_discount_percent` (nullable int)
- `is_active` (boolean)

Pricing matrix is queried at quote time by the unique (visa_type, speed, validity, entry, age) tuple. A null on validity/entry/age means "applies to all".

## 2.11 StaffUser

Internal user. Fully separate auth domain from Account.

### Fields (logical)

- `id` (uuid, PK)
- `email` (unique within staff_users)
- `password_hash` (bcrypt cost 12, stricter policy than user accounts)
- `full_name`
- `role`: enum `admin` | `manager` | `worker`
- `country_specializations` (string array of ISO 3166-1 alpha-3 codes; only relevant for workers, can also apply to managers)
- `totp_secret` (encrypted; required for all staff)
- `totp_enrolled_at` (nullable)
- `status`: enum `active` | `suspended` | `deactivated`
- `last_login_at`
- `created_at`, `updated_at`

### Role permissions matrix

| Capability | Admin | Manager | Worker |
|------------|:-----:|:-------:|:------:|
| Create / disable staff users | ✓ | ✗ | ✗ |
| Add / edit destinations, visa types, pricing | ✓ | ✓ | ✗ |
| Assign applications to workers | ✓ | ✓ | ✗ |
| Self-pick from unassigned queue | ✓ | ✓ | ✓ |
| Review documents, update application status | ✓ | ✓ | ✓ |
| Add internal notes | ✓ | ✓ | ✓ |
| Communicate with applicant (notifications) | ✓ | ✓ | ✓ |
| Initiate refunds | ✓ | ✓ | ✗ |
| View financial reports | ✓ | ✓ | ✗ |
| Edit content (FAQ, blog, testimonials) | ✓ | ✓ | ✗ |
| View / export audit log | ✓ | ✗ | ✗ |
| Manage consent text versions | ✓ | ✗ | ✗ |
| Process erasure requests | ✓ | ✗ | ✗ |

## 2.12 Payment & Refund

### Payment

- `id` (uuid, PK)
- `booking_id` (FK → bookings, unique — one payment per booking in v1)
- `razorpay_order_id` (Razorpay's reference)
- `razorpay_payment_id` (nullable until captured)
- `razorpay_signature` (verified server-side)
- `amount_paise` (int)
- `currency` (char(3))
- `status`: enum `created` | `attempted` | `captured` | `failed` | `refunded` | `partially_refunded`
- `payment_method` (UPI / card / netbanking — from Razorpay)
- `captured_at` (nullable)
- `failure_reason` (nullable)
- `idempotency_key` (unique, supplied by client on order creation)
- `created_at`, `updated_at`

### Refund

- `id` (uuid, PK)
- `payment_id` (FK → payments)
- `application_id` (FK → applications; refund is per-application)
- `razorpay_refund_id`
- `amount_paise` (int, must equal service_fee_paise of the application)
- `reason` (text, required)
- `initiated_by_staff_user_id` (FK → staff_users)
- `status`: enum `pending` | `processed` | `failed`
- `processed_at` (nullable)
- `failure_reason` (nullable)
- `created_at`, `updated_at`

### Business rules

- A refund is always against a single application's service fee (not embassy fee, not multi-application aggregate).
- Refund amount is fixed at the application's `service_fee_paise`. No partial refunds in v1 — either full service fee back or nothing.
- Initiating a refund moves the application to `refund_initiated` status. On Razorpay webhook confirmation, it moves to `refund_completed`.
- Refund failures are alerted to operations. Manual reconciliation via Razorpay dashboard, then admin marks `processed` with override note.

## 2.13 Consent

Captured granular consents per DPDP Act 2023.

### Fields (logical)

- `id` (uuid, PK)
- `account_id` (FK → accounts)
- `consent_type`: enum `processing` | `embassy_sharing` | `marketing_email` | `marketing_sms` | `cookies_non_essential`
- `consent_version` (string, references the consent text version active at grant time)
- `granted_at`
- `revoked_at` (nullable)
- `text_snapshot` (text, the exact consent language shown to the user at grant time, denormalised for legal defensibility)
- `ip_address`
- `user_agent`

## 2.14 Notification

Persisted notifications. Each row may be delivered via in-app, email, SMS, or any combination, per notification-type configuration.

### Fields (logical)

- `id` (uuid, PK)
- `account_id` (FK → accounts)
- `notification_type` (string; e.g., `application_status_changed`, `additional_info_requested`, `payment_received`, `passport_expiry_warning`)
- `title` (string, for in-app display)
- `body` (text, for in-app display)
- `payload` (JSONB; data referenced by the notification, e.g., application ID for click-through)
- `channels_attempted` (string array: `in_app`, `email`, `sms`)
- `channels_delivered` (string array)
- `read_at` (nullable, marks in-app read)
- `created_at`

## 2.15 AuditLog

Append-only. Application code can only call `audit.append()`. Database-level prevention: no UPDATE or DELETE grants on the table for the application role.

### Fields (logical)

- `id` (uuid, PK)
- `actor_type`: enum `account` | `staff_user` | `system`
- `actor_id` (nullable for system actions)
- `action` (string, e.g., `application.status_changed`, `document.viewed`, `refund.initiated`)
- `resource_type` (e.g., `application`, `document`, `account`)
- `resource_id`
- `before` (JSONB, nullable — state before)
- `after` (JSONB, nullable — state after)
- `metadata` (JSONB; ip_address, user_agent, reason, etc.)
- `created_at` (indexed)

Retention: 1 year per round 5 decision. A scheduled job hard-deletes rows older than 365 days.

## 2.16 Content entities

Briefly:

- **FAQ**: id, question, answer (markdown), category, sort_order, is_published, updated_by_staff_user_id, updated_at
- **BlogArticle**: id, slug (unique), title, body (markdown), hero_image_url, author_name, published_at (nullable), tags (array), is_published
- **Testimonial**: id, applicant_display_name, content, country_visited, rating (1–5), photo_url (nullable), is_featured, is_published
- **StaticPage**: id, slug (unique, e.g., `about-us`, `privacy-policy`), title, body (markdown), updated_by_staff_user_id, updated_at

## 2.17 Cross-cutting business rules

1. **Currency**: Stored in paise (integer). Never stored as floats. v1 is INR-only; the `currency` column exists for forward-compatibility.
2. **Soft delete**: Most domain entities support soft delete via `deleted_at` nullable timestamp. Hard delete only for documents flagged infected and per DPDP erasure flows.
3. **Idempotency**: All write endpoints accept an optional `Idempotency-Key` header. Required for payment order creation; recommended elsewhere.
4. **Timestamps**: All timestamps are stored as `timestamptz` in UTC. Display in user's locale at the frontend layer.
5. **Identifiers**: All primary keys are UUIDs (v7 preferred for time-orderable inserts). Externally-visible IDs in URLs use the UUID directly (no separate "public ID").
6. **Phone format**: E.164 throughout (`+919876543210`). Conversion at API boundary, never stored in any other format.

## 2.18 ER diagram (textual)

For full Postgres DDL with foreign keys and indexes, see [Section 03](./03-data-model.md).

```
accounts ─┬─────► applicants ─┬─► applicant_documents
          │                   └─► applications ◄──┬─ applicant_documents (via applicant)
          │                                       │
          ├─────► bookings ────► applications ────┴─► application_documents
          │         │                │
          │         │                ├─► application_state_history
          │         │                ├─► application_notes
          │         │                └─► refunds ◄── payments
          │         │
          │         └─► payments
          │
          ├─────► consents
          ├─────► notifications
          └─────► (audit_log entries)

destinations ─► visa_types ─► pricing_matrix

staff_users ──┬─► (assigned to) applications
              ├─► (author of) application_notes
              ├─► (initiator of) refunds
              └─► (actor on) audit_log

content: faqs, blog_articles, testimonials, static_pages (independent)
partners (reserved, v2): applications.partner_id FK
```
