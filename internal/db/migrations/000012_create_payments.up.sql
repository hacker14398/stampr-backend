-- Payments turn an awaiting_payment booking into a paid one via Razorpay
-- (spec §2.12, §3.4, §7.2). One payment drives the booking + all its
-- applications through the paid transition on webhook confirmation.
-- Refunds (which FK staff_users) land with the admin-auth program.

CREATE TYPE payment_status AS ENUM (
  'created', 'attempted', 'captured', 'failed', 'refunded', 'partially_refunded'
);

CREATE TABLE payments (
  id                    uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  booking_id            uuid NOT NULL REFERENCES bookings(id) ON DELETE RESTRICT,
  razorpay_order_id     text NOT NULL UNIQUE,
  razorpay_payment_id   text UNIQUE,
  razorpay_signature    text,
  amount_paise          bigint NOT NULL CHECK (amount_paise > 0),
  currency              char(3) NOT NULL DEFAULT 'INR',
  status                payment_status NOT NULL DEFAULT 'created',
  payment_method        text,
  captured_at           timestamptz,
  failure_reason        text,
  -- Client-supplied Idempotency-Key for order creation (spec §2.13, §7.2).
  idempotency_key       text NOT NULL UNIQUE,
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now()
);

-- At most one non-failed payment per booking: a failed attempt can be retried
-- with a fresh order + idempotency_key, but only one active payment exists at a
-- time (reconciles spec §3.4 UNIQUE(booking_id) with the §4.4 retry rule).
CREATE UNIQUE INDEX uq_payments_active_booking
  ON payments(booking_id)
  WHERE status <> 'failed';

CREATE INDEX idx_payments_status ON payments(status);
CREATE INDEX idx_payments_razorpay_payment ON payments(razorpay_payment_id)
  WHERE razorpay_payment_id IS NOT NULL;

CREATE TRIGGER trg_set_updated_at_payments
  BEFORE UPDATE ON payments
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Webhook idempotency + audit: every received Razorpay event is recorded once,
-- keyed by its provider event id, so retries are deduped (spec §7.2, §6.3.3).
CREATE TABLE webhook_events (
  id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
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
