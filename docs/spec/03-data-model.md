# 03 — Data Model (PostgreSQL)

This section is the complete database schema. Every table, column, type, index, constraint, and trigger that v1 needs is here. Treat this as the authoritative reference; if code disagrees with this document, the spec is right and the code is buggy.

## 3.1 Conventions

- **PostgreSQL version**: 16 or later.
- **Primary keys**: `uuid`, generated with `uuid_generate_v7()` (via `pg_uuidv7` extension) for time-orderable, index-friendly inserts.
- **Timestamps**: `timestamptz`, stored in UTC.
- **Money**: integer paise, never float. Column type `bigint` to guard against absurd totals.
- **Soft delete**: nullable `deleted_at timestamptz` where applicable.
- **Naming**: snake_case, plural table names (`accounts`, not `account`).
- **Foreign keys**: always named explicitly, `ON DELETE` behaviour spelled out per case.
- **Enums**: Postgres native `CREATE TYPE ... AS ENUM`. Alternative considered (`text` + `CHECK`) — rejected because enums are clearer in `psql` and `\d`.
- **JSONB**: used for genuinely-variable structures (addresses, OCR data, audit metadata). Not as a substitute for proper columns.

## 3.2 Extensions

```sql
CREATE EXTENSION IF NOT EXISTS "pg_uuidv7";
CREATE EXTENSION IF NOT EXISTS "pgcrypto";    -- for gen_random_bytes if needed
CREATE EXTENSION IF NOT EXISTS "citext";      -- case-insensitive email storage
```

## 3.3 Enum types

```sql
CREATE TYPE account_type AS ENUM ('individual', 'business');
CREATE TYPE account_status AS ENUM ('active', 'suspended', 'pending_erasure', 'erased');

CREATE TYPE gender AS ENUM ('male', 'female', 'other');

CREATE TYPE document_scan_status AS ENUM ('pending', 'clean', 'infected', 'error');
CREATE TYPE document_ocr_status AS ENUM ('not_applicable', 'pending', 'complete', 'failed');

CREATE TYPE applicant_doc_type AS ENUM (
  'passport_scan', 'photo', 'address_proof', 'employment_letter',
  'bank_statement', 'itr', 'pan_card', 'aadhaar', 'education_certificate'
);

CREATE TYPE application_doc_type AS ENUM (
  'travel_itinerary', 'hotel_booking', 'flight_booking',
  'invitation_letter', 'cover_letter', 'sponsor_documents', 'additional_supporting'
);

CREATE TYPE processing_speed AS ENUM ('normal', 'express', 'super_express');
CREATE TYPE entry_type AS ENUM ('single', 'multiple');
CREATE TYPE age_band AS ENUM ('adult', 'minor');

CREATE TYPE booking_status AS ENUM (
  'draft', 'awaiting_payment', 'paid', 'processing', 'closed', 'cancelled'
);

CREATE TYPE application_internal_status AS ENUM (
  'draft',
  'documents_pending',
  'payment_pending',
  'payment_completed',
  'internal_review',
  'query_raised_internal',
  'additional_info_requested',
  'ready_for_submission',
  'submitted_to_embassy',
  'embassy_processing',
  'decision_received',
  'approved',
  'rejected',
  'visa_issued',
  'delivered',
  'closed',
  'on_hold',
  'cancelled',
  'refund_initiated',
  'refund_completed'
);

CREATE TYPE application_user_facing_status AS ENUM (
  'draft', 'submitted', 'processing', 'decision', 'closed'
);

CREATE TYPE decision_outcome AS ENUM ('approved', 'rejected', 'withdrawn');

CREATE TYPE staff_role AS ENUM ('admin', 'manager', 'worker');
CREATE TYPE staff_status AS ENUM ('active', 'suspended', 'deactivated');

CREATE TYPE payment_status AS ENUM (
  'created', 'attempted', 'captured', 'failed', 'refunded', 'partially_refunded'
);

CREATE TYPE refund_status AS ENUM ('pending', 'processed', 'failed');

CREATE TYPE consent_type AS ENUM (
  'processing', 'embassy_sharing', 'marketing_email',
  'marketing_sms', 'cookies_non_essential'
);

CREATE TYPE audit_actor_type AS ENUM ('account', 'staff_user', 'system');
```

## 3.4 Core tables

### accounts

```sql
CREATE TABLE accounts (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_type    account_type NOT NULL,
  email           citext NOT NULL UNIQUE,
  phone           text NOT NULL UNIQUE,
  password_hash   text NOT NULL,
  email_verified_at  timestamptz,
  phone_verified_at  timestamptz,
  status          account_status NOT NULL DEFAULT 'active',

  -- Business-only fields (NULL for individual)
  business_legal_name text,
  business_gstin      text,
  business_pan        text,
  business_address    jsonb,

  last_login_at   timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),

  CONSTRAINT phone_format CHECK (phone ~ '^\+[1-9][0-9]{7,14}$'),
  CONSTRAINT business_fields_consistent CHECK (
    (account_type = 'individual' AND business_legal_name IS NULL)
    OR
    (account_type = 'business' AND business_legal_name IS NOT NULL)
  )
);

CREATE INDEX idx_accounts_status ON accounts(status) WHERE status != 'erased';
CREATE INDEX idx_accounts_email_lower ON accounts(email);
```

### account_users (multi-user Business support, dormant in v1)

```sql
CREATE TABLE account_users (
  account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  user_email      citext NOT NULL,
  role_within     text NOT NULL CHECK (role_within IN ('owner', 'member')),
  invited_at      timestamptz,
  accepted_at     timestamptz,
  PRIMARY KEY (account_id, user_email)
);
```

### applicants

```sql
CREATE TABLE applicants (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id               uuid NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
  first_name               text NOT NULL,
  middle_name              text,
  last_name                text NOT NULL,
  date_of_birth            date NOT NULL,
  gender                   gender NOT NULL,
  nationality              char(3) NOT NULL DEFAULT 'IND',

  -- Field-encrypted (see Section 09 for encryption scheme)
  passport_number_enc      bytea,
  passport_mrz_data_enc    bytea,

  -- Plain searchable derivatives (the actual encrypted blob is above)
  passport_number_last4    text,   -- For search/display: "Passport ending in 4321"
  passport_expiry_date     date,
  passport_issuing_country char(3),

  phone                    text,
  email                    citext,
  address                  jsonb,

  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  deleted_at               timestamptz,

  CONSTRAINT phone_format_applicant CHECK (
    phone IS NULL OR phone ~ '^\+[1-9][0-9]{7,14}$'
  )
);

CREATE INDEX idx_applicants_account ON applicants(account_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_applicants_passport_last4 ON applicants(passport_number_last4)
  WHERE deleted_at IS NULL;
CREATE INDEX idx_applicants_passport_expiry ON applicants(passport_expiry_date)
  WHERE deleted_at IS NULL AND passport_expiry_date IS NOT NULL;
```

> **Note on passport uniqueness**: We deliberately do not add a unique constraint on `(account_id, passport_number_last4)` because last4 collisions are possible. Uniqueness is enforced at application layer using the decrypted passport number when needed (e.g., on profile creation).

### applicant_documents

```sql
CREATE TABLE applicant_documents (
  id                        uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  applicant_id              uuid NOT NULL REFERENCES applicants(id) ON DELETE CASCADE,
  document_type             applicant_doc_type NOT NULL,
  s3_key                    text NOT NULL UNIQUE,
  original_filename         text NOT NULL,
  mime_type                 text NOT NULL,
  file_size_bytes           bigint NOT NULL CHECK (file_size_bytes > 0),
  uploaded_at               timestamptz NOT NULL DEFAULT now(),
  scan_status               document_scan_status NOT NULL DEFAULT 'pending',
  scan_completed_at         timestamptz,
  ocr_status                document_ocr_status NOT NULL DEFAULT 'not_applicable',
  ocr_completed_at          timestamptz,
  ocr_data                  jsonb,
  verified_by_staff_user_id uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  verified_at               timestamptz,
  is_active                 boolean NOT NULL DEFAULT true
);

CREATE INDEX idx_applicant_docs_applicant ON applicant_documents(applicant_id)
  WHERE is_active = true;
CREATE INDEX idx_applicant_docs_type ON applicant_documents(applicant_id, document_type)
  WHERE is_active = true;
CREATE INDEX idx_applicant_docs_scan_pending ON applicant_documents(scan_status)
  WHERE scan_status = 'pending';

-- One active passport per applicant (business rule from §2.3)
CREATE UNIQUE INDEX uq_one_active_passport_per_applicant
  ON applicant_documents(applicant_id)
  WHERE document_type = 'passport_scan' AND is_active = true;
```

### destinations

```sql
CREATE TABLE destinations (
  country_code     char(3) PRIMARY KEY,
  display_name     text NOT NULL,
  image_url        text,
  description      text,
  is_active        boolean NOT NULL DEFAULT true,
  popularity_rank  integer,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_destinations_active_popular ON destinations(popularity_rank)
  WHERE is_active = true;
```

### visa_types

```sql
CREATE TABLE visa_types (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  country_code             char(3) NOT NULL REFERENCES destinations(country_code),
  code                     text NOT NULL,
  display_name             text NOT NULL,
  description              text,
  requirements_markdown    text,
  default_processing_days  integer NOT NULL,
  is_active                boolean NOT NULL DEFAULT true,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),

  UNIQUE (country_code, code)
);

CREATE INDEX idx_visa_types_country ON visa_types(country_code) WHERE is_active = true;
```

### pricing_matrix

```sql
CREATE TABLE pricing_matrix (
  id                                  uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  visa_type_id                        uuid NOT NULL REFERENCES visa_types(id) ON DELETE CASCADE,
  processing_speed                    processing_speed NOT NULL,
  validity_label                      text,
  entry_type                          entry_type,
  applicant_age_band                  age_band NOT NULL DEFAULT 'adult',
  service_fee_paise                   bigint NOT NULL CHECK (service_fee_paise >= 0),
  embassy_fee_paise                   bigint NOT NULL CHECK (embassy_fee_paise >= 0),
  min_applicants_for_group_discount   integer,
  group_discount_percent              integer CHECK (
    group_discount_percent IS NULL
    OR (group_discount_percent >= 0 AND group_discount_percent <= 100)
  ),
  is_active                           boolean NOT NULL DEFAULT true,
  created_at                          timestamptz NOT NULL DEFAULT now(),
  updated_at                          timestamptz NOT NULL DEFAULT now()
);

-- Unique tuple within active rows
CREATE UNIQUE INDEX uq_pricing_matrix_tuple ON pricing_matrix (
  visa_type_id, processing_speed,
  COALESCE(validity_label, ''),
  COALESCE(entry_type::text, ''),
  applicant_age_band
) WHERE is_active = true;
```

### bookings

```sql
CREATE TABLE bookings (
  id                        uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id                uuid NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
  destination_country_code  char(3) NOT NULL REFERENCES destinations(country_code),
  visa_type_id              uuid NOT NULL REFERENCES visa_types(id),
  processing_speed          processing_speed NOT NULL,
  validity_label            text,
  entry_type                entry_type,
  total_amount_paise        bigint NOT NULL DEFAULT 0,
  currency                  char(3) NOT NULL DEFAULT 'INR',
  status                    booking_status NOT NULL DEFAULT 'draft',
  cancelled_at              timestamptz,
  cancellation_reason       text,
  created_at                timestamptz NOT NULL DEFAULT now(),
  updated_at                timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_bookings_account_status ON bookings(account_id, status);
CREATE INDEX idx_bookings_status_created ON bookings(status, created_at DESC);
```

### applications

```sql
CREATE TABLE applications (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  booking_id               uuid NOT NULL REFERENCES bookings(id) ON DELETE RESTRICT,
  applicant_id             uuid NOT NULL REFERENCES applicants(id) ON DELETE RESTRICT,
  service_fee_paise        bigint NOT NULL CHECK (service_fee_paise >= 0),
  embassy_fee_paise        bigint NOT NULL CHECK (embassy_fee_paise >= 0),

  -- Denormalised from booking for query performance
  destination_country_code char(3) NOT NULL,
  visa_type_id             uuid NOT NULL,
  processing_speed         processing_speed NOT NULL,

  internal_status          application_internal_status NOT NULL DEFAULT 'draft',
  user_facing_status       application_user_facing_status NOT NULL DEFAULT 'draft',

  assigned_worker_id       uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  partner_id               uuid,  -- FK reserved for v2 (no partners table yet enforced)

  submitted_to_embassy_at  timestamptz,
  decision_received_at     timestamptz,
  decision_outcome         decision_outcome,
  decision_notes           text,
  visa_number              text,
  visa_validity_from       date,
  visa_validity_to         date,

  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

-- One active application per (applicant, country, visa_type) — the key business invariant
CREATE UNIQUE INDEX uq_one_active_app_per_applicant_destination
  ON applications(applicant_id, destination_country_code, visa_type_id)
  WHERE internal_status NOT IN (
    'visa_issued', 'delivered', 'closed', 'cancelled',
    'rejected', 'refund_completed'
  );

CREATE INDEX idx_applications_booking ON applications(booking_id);
CREATE INDEX idx_applications_applicant ON applications(applicant_id);
CREATE INDEX idx_applications_assigned_worker ON applications(assigned_worker_id)
  WHERE assigned_worker_id IS NOT NULL;
CREATE INDEX idx_applications_internal_status ON applications(internal_status);
CREATE INDEX idx_applications_unassigned_queue ON applications(destination_country_code, created_at)
  WHERE assigned_worker_id IS NULL
    AND internal_status IN ('internal_review', 'additional_info_requested');
```

### application_documents

```sql
CREATE TABLE application_documents (
  id                         uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  application_id             uuid NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  document_type              application_doc_type NOT NULL,
  s3_key                     text NOT NULL UNIQUE,
  original_filename          text NOT NULL,
  mime_type                  text NOT NULL,
  file_size_bytes            bigint NOT NULL CHECK (file_size_bytes > 0),
  uploaded_at                timestamptz NOT NULL DEFAULT now(),
  scan_status                document_scan_status NOT NULL DEFAULT 'pending',
  scan_completed_at          timestamptz,
  verified_by_staff_user_id  uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  verified_at                timestamptz,
  is_active                  boolean NOT NULL DEFAULT true
);

CREATE INDEX idx_application_docs_application ON application_documents(application_id)
  WHERE is_active = true;
CREATE INDEX idx_application_docs_scan_pending ON application_documents(scan_status)
  WHERE scan_status = 'pending';
```

### application_state_history

```sql
CREATE TABLE application_state_history (
  id                         uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  application_id             uuid NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  from_state                 application_internal_status,
  to_state                   application_internal_status NOT NULL,
  changed_by_account_id      uuid REFERENCES accounts(id) ON DELETE SET NULL,
  changed_by_staff_user_id   uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  changed_by_system          boolean NOT NULL DEFAULT false,
  reason                     text,
  metadata                   jsonb,
  changed_at                 timestamptz NOT NULL DEFAULT now(),

  -- Exactly one actor type must be set
  CONSTRAINT exactly_one_actor CHECK (
    (changed_by_account_id IS NOT NULL)::int +
    (changed_by_staff_user_id IS NOT NULL)::int +
    (changed_by_system)::int = 1
  )
);

CREATE INDEX idx_state_history_application_time
  ON application_state_history(application_id, changed_at DESC);
CREATE INDEX idx_state_history_to_state_time
  ON application_state_history(to_state, changed_at DESC);
```

### application_notes

```sql
CREATE TABLE application_notes (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  application_id           uuid NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  author_staff_user_id     uuid NOT NULL REFERENCES staff_users(id) ON DELETE RESTRICT,
  note_text                text NOT NULL,
  is_pinned                boolean NOT NULL DEFAULT false,
  created_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_application_notes_app ON application_notes(application_id, created_at DESC);
```

### staff_users

```sql
CREATE TABLE staff_users (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  email                    citext NOT NULL UNIQUE,
  password_hash            text NOT NULL,
  full_name                text NOT NULL,
  role                     staff_role NOT NULL,
  country_specializations  char(3)[] NOT NULL DEFAULT '{}',
  totp_secret_enc          bytea,
  totp_enrolled_at         timestamptz,
  status                   staff_status NOT NULL DEFAULT 'active',
  last_login_at            timestamptz,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_staff_users_role ON staff_users(role) WHERE status = 'active';
CREATE INDEX idx_staff_users_specializations ON staff_users USING GIN(country_specializations)
  WHERE status = 'active';
```

### payments

```sql
CREATE TABLE payments (
  id                    uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  booking_id            uuid NOT NULL UNIQUE REFERENCES bookings(id) ON DELETE RESTRICT,
  razorpay_order_id     text NOT NULL UNIQUE,
  razorpay_payment_id   text UNIQUE,
  razorpay_signature    text,
  amount_paise          bigint NOT NULL CHECK (amount_paise > 0),
  currency              char(3) NOT NULL DEFAULT 'INR',
  status                payment_status NOT NULL DEFAULT 'created',
  payment_method        text,
  captured_at           timestamptz,
  failure_reason        text,
  idempotency_key       text NOT NULL UNIQUE,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_payments_status ON payments(status);
CREATE INDEX idx_payments_razorpay_payment ON payments(razorpay_payment_id)
  WHERE razorpay_payment_id IS NOT NULL;
```

### refunds

```sql
CREATE TABLE refunds (
  id                            uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  payment_id                    uuid NOT NULL REFERENCES payments(id) ON DELETE RESTRICT,
  application_id                uuid NOT NULL UNIQUE REFERENCES applications(id) ON DELETE RESTRICT,
  razorpay_refund_id            text UNIQUE,
  amount_paise                  bigint NOT NULL CHECK (amount_paise > 0),
  reason                        text NOT NULL,
  initiated_by_staff_user_id    uuid NOT NULL REFERENCES staff_users(id) ON DELETE RESTRICT,
  status                        refund_status NOT NULL DEFAULT 'pending',
  processed_at                  timestamptz,
  failure_reason                text,
  created_at                    timestamptz NOT NULL DEFAULT now(),
  updated_at                    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_refunds_payment ON refunds(payment_id);
CREATE INDEX idx_refunds_status ON refunds(status);
```

### consents

```sql
CREATE TABLE consents (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  consent_type    consent_type NOT NULL,
  consent_version text NOT NULL,
  granted_at      timestamptz NOT NULL DEFAULT now(),
  revoked_at      timestamptz,
  text_snapshot   text NOT NULL,
  ip_address      inet,
  user_agent      text
);

CREATE INDEX idx_consents_account_type_active ON consents(account_id, consent_type)
  WHERE revoked_at IS NULL;
```

### notifications

```sql
CREATE TABLE notifications (
  id                  uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id          uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  notification_type   text NOT NULL,
  title               text NOT NULL,
  body                text NOT NULL,
  payload             jsonb,
  channels_attempted  text[] NOT NULL DEFAULT '{}',
  channels_delivered  text[] NOT NULL DEFAULT '{}',
  read_at             timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_notifications_account_unread ON notifications(account_id, created_at DESC)
  WHERE read_at IS NULL;
CREATE INDEX idx_notifications_account_all ON notifications(account_id, created_at DESC);
```

### audit_log

```sql
CREATE TABLE audit_log (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  actor_type      audit_actor_type NOT NULL,
  actor_id        uuid,
  action          text NOT NULL,
  resource_type   text NOT NULL,
  resource_id     uuid,
  before          jsonb,
  after           jsonb,
  metadata        jsonb,
  created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_audit_log_resource ON audit_log(resource_type, resource_id, created_at DESC);
CREATE INDEX idx_audit_log_actor ON audit_log(actor_type, actor_id, created_at DESC);
CREATE INDEX idx_audit_log_action_time ON audit_log(action, created_at DESC);
CREATE INDEX idx_audit_log_created_at ON audit_log(created_at);

-- Append-only: revoke UPDATE/DELETE from app role
-- (Run with DB superuser after creating the app role)
-- REVOKE UPDATE, DELETE ON audit_log FROM app_role;
-- GRANT INSERT, SELECT ON audit_log TO app_role;
```

### partners (reserved, dormant in v1)

```sql
CREATE TABLE partners (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  legal_name      text NOT NULL,
  country_codes   char(3)[] NOT NULL DEFAULT '{}',
  contact_email   citext,
  contact_phone   text,
  is_active       boolean NOT NULL DEFAULT true,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);

-- Now we can add the FK on applications.partner_id
ALTER TABLE applications
  ADD CONSTRAINT applications_partner_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE SET NULL;
```

## 3.5 Content tables

### faqs

```sql
CREATE TABLE faqs (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  question                 text NOT NULL,
  answer_markdown          text NOT NULL,
  category                 text NOT NULL DEFAULT 'general',
  sort_order               integer NOT NULL DEFAULT 0,
  is_published             boolean NOT NULL DEFAULT false,
  updated_by_staff_user_id uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_faqs_published_category ON faqs(category, sort_order)
  WHERE is_published = true;
```

### blog_articles

```sql
CREATE TABLE blog_articles (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  slug                     text NOT NULL UNIQUE,
  title                    text NOT NULL,
  body_markdown            text NOT NULL,
  hero_image_url           text,
  author_name              text NOT NULL,
  published_at             timestamptz,
  tags                     text[] NOT NULL DEFAULT '{}',
  is_published             boolean NOT NULL DEFAULT false,
  updated_by_staff_user_id uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_blog_articles_published ON blog_articles(published_at DESC)
  WHERE is_published = true;
CREATE INDEX idx_blog_articles_tags ON blog_articles USING GIN(tags)
  WHERE is_published = true;
```

### testimonials

```sql
CREATE TABLE testimonials (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  applicant_display_name   text NOT NULL,
  content                  text NOT NULL,
  country_visited          char(3),
  rating                   integer NOT NULL CHECK (rating BETWEEN 1 AND 5),
  photo_url                text,
  is_featured              boolean NOT NULL DEFAULT false,
  is_published             boolean NOT NULL DEFAULT false,
  updated_by_staff_user_id uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_testimonials_published_featured ON testimonials(is_featured DESC, created_at DESC)
  WHERE is_published = true;
```

### static_pages

```sql
CREATE TABLE static_pages (
  id                       uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  slug                     text NOT NULL UNIQUE,
  title                    text NOT NULL,
  body_markdown            text NOT NULL,
  updated_by_staff_user_id uuid REFERENCES staff_users(id) ON DELETE SET NULL,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);
```

## 3.6 Auxiliary tables

### otp_codes

Short-lived OTP storage. Cleaned up by a periodic job.

```sql
CREATE TABLE otp_codes (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id      uuid REFERENCES accounts(id) ON DELETE CASCADE,
  phone           text NOT NULL,
  purpose         text NOT NULL CHECK (purpose IN ('signup', 'password_change')),
  code_hash       text NOT NULL,  -- bcrypt of OTP code, NOT plaintext
  attempts        integer NOT NULL DEFAULT 0,
  max_attempts    integer NOT NULL DEFAULT 5,
  expires_at      timestamptz NOT NULL,
  consumed_at     timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_otp_codes_phone_purpose ON otp_codes(phone, purpose)
  WHERE consumed_at IS NULL AND expires_at > now();
```

### password_reset_tokens

```sql
CREATE TABLE password_reset_tokens (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  account_id      uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  token_hash      text NOT NULL UNIQUE,
  expires_at      timestamptz NOT NULL,
  consumed_at     timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_password_reset_active ON password_reset_tokens(account_id)
  WHERE consumed_at IS NULL AND expires_at > now();
```

### webhook_events

Idempotency record for inbound webhook deliveries.

```sql
CREATE TABLE webhook_events (
  id                  uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  source              text NOT NULL CHECK (source IN ('razorpay')),
  external_event_id   text NOT NULL,
  event_type          text NOT NULL,
  payload             jsonb NOT NULL,
  signature_valid     boolean NOT NULL,
  processed_at        timestamptz,
  processing_error    text,
  received_at         timestamptz NOT NULL DEFAULT now(),

  UNIQUE (source, external_event_id)
);

CREATE INDEX idx_webhook_events_unprocessed ON webhook_events(received_at)
  WHERE processed_at IS NULL;
```

### login_attempts

For rate limiting and lockout enforcement.

```sql
CREATE TABLE login_attempts (
  id              uuid PRIMARY KEY DEFAULT uuid_generate_v7(),
  email           citext NOT NULL,
  is_staff        boolean NOT NULL DEFAULT false,
  ip_address      inet,
  succeeded       boolean NOT NULL,
  failure_reason  text,
  attempted_at    timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_login_attempts_email_recent ON login_attempts(email, attempted_at DESC);
CREATE INDEX idx_login_attempts_ip_recent ON login_attempts(ip_address, attempted_at DESC);
```

> A scheduled cleanup job deletes `login_attempts` older than 30 days.

## 3.7 Triggers

### updated_at maintenance

```sql
CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Apply to every table that has updated_at
CREATE TRIGGER trg_set_updated_at_accounts
  BEFORE UPDATE ON accounts
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- (repeat for applicants, applications, bookings, payments, refunds,
--  destinations, visa_types, pricing_matrix, staff_users, faqs, blog_articles,
--  testimonials, static_pages)
```

### Worker assignment validation

Enforce that workers can only be assigned to applications matching their country specialisations.

```sql
CREATE OR REPLACE FUNCTION enforce_worker_country_specialization()
RETURNS TRIGGER AS $$
DECLARE
  worker_specs char(3)[];
  worker_role staff_role;
BEGIN
  IF NEW.assigned_worker_id IS NULL THEN
    RETURN NEW;
  END IF;

  SELECT country_specializations, role INTO worker_specs, worker_role
  FROM staff_users WHERE id = NEW.assigned_worker_id;

  -- Admins are not subject to country restrictions
  IF worker_role = 'admin' THEN
    RETURN NEW;
  END IF;

  -- Empty specs means "all countries" for managers/workers
  IF cardinality(worker_specs) = 0 THEN
    RETURN NEW;
  END IF;

  IF NOT (NEW.destination_country_code = ANY(worker_specs)) THEN
    RAISE EXCEPTION 'Worker % is not specialized for country %',
      NEW.assigned_worker_id, NEW.destination_country_code;
  END IF;

  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_enforce_worker_specialization
  BEFORE INSERT OR UPDATE OF assigned_worker_id ON applications
  FOR EACH ROW EXECUTE FUNCTION enforce_worker_country_specialization();
```

## 3.8 Roles and grants

Two database roles:

- `app_role` — used by `cmd/api` and `cmd/worker` runtime. Granted minimum required privileges.
- `migration_role` — used by CI/CD to apply migrations. Granted DDL.

```sql
CREATE ROLE app_role LOGIN PASSWORD '<from secrets manager>';
CREATE ROLE migration_role LOGIN PASSWORD '<from secrets manager>';

-- Schema-wide grants for app_role
GRANT USAGE ON SCHEMA public TO app_role;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO app_role;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO app_role;

-- Append-only override
REVOKE UPDATE, DELETE ON audit_log FROM app_role;

-- Future tables default to same privileges
ALTER DEFAULT PRIVILEGES IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO app_role;

-- Migration role: full DDL
GRANT ALL PRIVILEGES ON SCHEMA public TO migration_role;
```

## 3.9 Index strategy

Most indexes are declared inline above. Categories used:

- **Lookup**: foreign-key columns that drive `JOIN`s.
- **Filter**: columns used in `WHERE` clauses on hot queries (`status`, `is_active`).
- **Partial**: index only the rows you'll actually query (e.g., active applicants only).
- **Composite for sort**: `(account_id, created_at DESC)` for paginated dashboards.
- **GIN**: for array and JSONB containment (`country_specializations`, `tags`).

No index is created speculatively. Add indexes only when query plans show seq scans on hot paths in staging load testing.

## 3.10 Migrations

- Tooling: `golang-migrate` with file-based up/down migrations.
- Naming: `00001_create_accounts.up.sql`, `00001_create_accounts.down.sql`.
- Convention: one logical change per migration. No mixed concerns (e.g., don't add a column and rename another in the same file).
- Migrations are applied automatically by CI on deploy. See [Section 11](./11-deployment-and-cicd.md).
- Down migrations are written but never auto-run in production. Rollback strategy is forward-fix.

## 3.11 Backup and recovery

- RDS automated daily snapshots, 7-day retention. Sufficient given our RTO 8h / RPO 24h targets at v1.
- Manual snapshot before every production deploy (CI step).
- For higher confidence later, enable PITR — flagged in [Section 12](./12-open-items-and-roadmap.md).
