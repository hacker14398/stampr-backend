-- Drops the retry bookkeeping. Re-opened events (processed_at NULL with a
-- processing_error) stay re-opened; the old code reprocesses them on the next
-- redelivery, which is safe because processing is idempotent.
ALTER TABLE webhook_events
  DROP COLUMN IF EXISTS last_attempted_at,
  DROP COLUMN IF EXISTS processing_attempts;
