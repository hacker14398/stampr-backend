-- Webhook retries (review C2). processed_at is now set only when processing
-- succeeds; a failed attempt keeps processed_at NULL and records
-- processing_error, so the provider's redelivery is processed again.
-- processing_attempts counts processing runs (first delivery + redeliveries).

ALTER TABLE webhook_events
  ADD COLUMN processing_attempts integer NOT NULL DEFAULT 0
    CHECK (processing_attempts >= 0),
  ADD COLUMN last_attempted_at timestamptz;

-- Every event recorded so far was processed once.
UPDATE webhook_events
SET processing_attempts = 1,
    last_attempted_at = COALESCE(processed_at, received_at);

-- Events the old code stamped processed despite an error are re-opened so the
-- next redelivery processes them.
UPDATE webhook_events
SET processed_at = NULL
WHERE processing_error IS NOT NULL;
