-- Idempotency keys are scoped per account (review M7). A key is client
-- generated, so two accounts may pick the same one; a global unique constraint
-- let one account's key collide with, or replay, another account's order.
-- payments.account_id is denormalized from the booking (set from the locked
-- booking row at insert) so the uniqueness can be enforced by an index.

ALTER TABLE payments
  ADD COLUMN account_id uuid REFERENCES accounts(id) ON DELETE RESTRICT;

UPDATE payments p
SET account_id = b.account_id
FROM bookings b
WHERE b.id = p.booking_id;

ALTER TABLE payments ALTER COLUMN account_id SET NOT NULL;

ALTER TABLE payments DROP CONSTRAINT payments_idempotency_key_key;
ALTER TABLE payments
  ADD CONSTRAINT uq_payments_account_idempotency_key UNIQUE (account_id, idempotency_key);
