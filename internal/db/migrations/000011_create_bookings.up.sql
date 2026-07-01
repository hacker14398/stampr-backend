-- Bookings turn a catalogue quote into a persisted order (spec §2.5, §2.6, §3.4).
-- A booking has one application per applicant; each application snapshots the
-- fees that were locked at creation (paise). Payments, documents, admin review,
-- refunds, and state history land in later features.

CREATE TYPE booking_status AS ENUM (
  'draft', 'awaiting_payment', 'paid', 'processing', 'closed', 'cancelled'
);

-- The 20-state internal machine (spec §3.4, §4.1). Mapped to a 5-value
-- user-facing status written alongside it (spec §4.2).
CREATE TYPE application_internal_status AS ENUM (
  'draft', 'documents_pending', 'payment_pending', 'payment_completed',
  'internal_review', 'query_raised_internal', 'additional_info_requested',
  'ready_for_submission', 'submitted_to_embassy', 'embassy_processing',
  'decision_received', 'approved', 'rejected', 'visa_issued', 'delivered',
  'closed', 'on_hold', 'cancelled', 'refund_initiated', 'refund_completed'
);

CREATE TYPE application_user_facing_status AS ENUM (
  'draft', 'submitted', 'processing', 'decision', 'closed'
);

CREATE TYPE decision_outcome AS ENUM ('approved', 'rejected', 'withdrawn');

CREATE TABLE bookings (
  id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id               uuid NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
  destination_country_code char(3) NOT NULL REFERENCES destinations(country_code) ON DELETE RESTRICT,
  visa_type_id             uuid NOT NULL REFERENCES visa_types(id) ON DELETE RESTRICT,
  processing_speed         processing_speed NOT NULL,
  validity_label           text,
  entry_type               entry_type,
  total_amount_paise       bigint NOT NULL DEFAULT 0 CHECK (total_amount_paise >= 0),
  currency                 char(3) NOT NULL DEFAULT 'INR',
  status                   booking_status NOT NULL DEFAULT 'draft',
  cancelled_at             timestamptz,
  cancellation_reason      text,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX idx_bookings_account_status ON bookings(account_id, status);
CREATE INDEX idx_bookings_status_created ON bookings(status, created_at DESC);

CREATE TABLE applications (
  id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  booking_id               uuid NOT NULL REFERENCES bookings(id) ON DELETE RESTRICT,
  applicant_id             uuid NOT NULL REFERENCES applicants(id) ON DELETE RESTRICT,

  -- Fees locked at booking creation, per application so single-applicant
  -- refunds are clean (spec §2.6).
  service_fee_paise        bigint NOT NULL CHECK (service_fee_paise >= 0),
  embassy_fee_paise        bigint NOT NULL CHECK (embassy_fee_paise >= 0),

  -- Denormalized from the booking for hot-path queue queries (spec §2.6).
  destination_country_code char(3) NOT NULL,
  visa_type_id             uuid NOT NULL,
  processing_speed         processing_speed NOT NULL,

  internal_status          application_internal_status NOT NULL DEFAULT 'draft',
  user_facing_status       application_user_facing_status NOT NULL DEFAULT 'draft',

  -- Worker assignment: staff_users does not exist yet, so no FK until the admin
  -- program lands (spec §2.11). Nullable; set when a worker claims/assigned.
  assigned_worker_id       uuid,
  partner_id               uuid, -- reserved for v2 partner logins; no FK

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

CREATE INDEX idx_applications_booking ON applications(booking_id);
CREATE INDEX idx_applications_applicant ON applications(applicant_id);
CREATE INDEX idx_applications_internal_status ON applications(internal_status);
CREATE INDEX idx_applications_assigned_worker ON applications(assigned_worker_id)
  WHERE assigned_worker_id IS NOT NULL;

-- At most one active application per (applicant, destination, visa type):
-- terminal states are excluded so a new application can be filed after a prior
-- one closes (spec §2.4, §3.4).
CREATE UNIQUE INDEX uq_one_active_app_per_applicant_destination
  ON applications(applicant_id, destination_country_code, visa_type_id)
  WHERE internal_status NOT IN (
    'visa_issued', 'delivered', 'closed', 'cancelled', 'rejected', 'refund_completed'
  );

CREATE TRIGGER trg_set_updated_at_bookings
  BEFORE UPDATE ON bookings
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TRIGGER trg_set_updated_at_applications
  BEFORE UPDATE ON applications
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
