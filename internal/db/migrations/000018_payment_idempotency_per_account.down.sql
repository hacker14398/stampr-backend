-- Restores the global unique key. Fails if two accounts now share a key;
-- resolve those rows first. Down migrations are not run in prod (forward-fix).
ALTER TABLE payments DROP CONSTRAINT IF EXISTS uq_payments_account_idempotency_key;
ALTER TABLE payments
  ADD CONSTRAINT payments_idempotency_key_key UNIQUE (idempotency_key);
ALTER TABLE payments DROP COLUMN IF EXISTS account_id;
