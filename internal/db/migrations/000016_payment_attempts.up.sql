-- Payment attempts (review C1, M6). A Razorpay order can see several payment
-- attempts, each with its own payment id, delivered in any order. Each attempt
-- is recorded once per razorpay_payment_id so a late `payment.failed` can never
-- overwrite a capture, and a captured attempt that could not be applied to its
-- booking (booking cancelled, already paid, re-priced, or the captured amount or
-- currency does not match the order) is flagged here for staff. The refund
-- itself lands with the refunds program.

CREATE TYPE payment_attempt_status AS ENUM ('failed', 'captured');

CREATE TYPE payment_attempt_flag AS ENUM ('refund_required', 'amount_mismatch');

CREATE TABLE payment_attempts (
  id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  payment_id           uuid NOT NULL REFERENCES payments(id) ON DELETE RESTRICT,
  razorpay_payment_id  text NOT NULL UNIQUE,
  status               payment_attempt_status NOT NULL,
  -- As reported by the gateway (paise); compared with the order on capture.
  amount_paise         bigint CHECK (amount_paise IS NULL OR amount_paise >= 0),
  currency             char(3),
  payment_method       text,
  error_code           text,
  error_description    text,
  failed_at            timestamptz,
  captured_at          timestamptz,
  -- Set when a captured attempt needs staff action; cleared only by staff
  -- tooling (flag_resolved_at), never by webhook processing.
  flag                 payment_attempt_flag,
  flag_reason          text,
  flagged_at           timestamptz,
  flag_resolved_at     timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),

  CONSTRAINT payment_attempts_flag_consistent CHECK ((flag IS NULL) = (flagged_at IS NULL)),
  CONSTRAINT payment_attempts_flag_only_on_capture CHECK (flag IS NULL OR status = 'captured')
);

CREATE INDEX idx_payment_attempts_payment ON payment_attempts(payment_id);
-- Staff work queue: captured money that still needs a refund or review.
CREATE INDEX idx_payment_attempts_open_flags ON payment_attempts(flagged_at)
  WHERE flag IS NOT NULL AND flag_resolved_at IS NULL;

CREATE TRIGGER trg_set_updated_at_payment_attempts
  BEFORE UPDATE ON payment_attempts
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Only an open order (created/attempted) is exclusive per booking. Captured
-- orders are no longer covered, so a second capture for the same booking (a
-- late capture on a voided order, or a double payment) can still be recorded
-- and flagged instead of failing on the index.
DROP INDEX uq_payments_active_booking;
CREATE UNIQUE INDEX uq_payments_open_booking
  ON payments(booking_id)
  WHERE status IN ('created', 'attempted');
