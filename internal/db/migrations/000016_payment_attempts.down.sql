-- Restores the 000012 index. Fails if a booking now has more than one
-- non-failed payment (possible after a flagged second capture); resolve those
-- rows first. Down migrations are not run in prod (forward-fix).
DROP INDEX IF EXISTS uq_payments_open_booking;
CREATE UNIQUE INDEX uq_payments_active_booking
  ON payments(booking_id)
  WHERE status <> 'failed';

DROP TABLE IF EXISTS payment_attempts;
DROP TYPE IF EXISTS payment_attempt_flag;
DROP TYPE IF EXISTS payment_attempt_status;
