-- Append-only log of every application internal_status change (spec 03,
-- §4.7). The user-facing status history endpoint reads it; admin views and the
-- audit trail will too. Writers insert a row in the same transaction as the
-- status change.
--
-- Divergences from spec 03: gen_random_uuid() instead of uuid_generate_v7()
-- (D10), and no FK on changed_by_staff_user_id because staff_users lands with
-- the admin program (same as applications.assigned_worker_id).

CREATE TABLE application_state_history (
  id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  application_id           uuid NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  from_state               application_internal_status,
  to_state                 application_internal_status NOT NULL,
  changed_by_account_id    uuid REFERENCES accounts(id) ON DELETE SET NULL,
  changed_by_staff_user_id uuid,
  changed_by_system        boolean NOT NULL DEFAULT false,
  reason                   text,
  metadata                 jsonb,
  changed_at               timestamptz NOT NULL DEFAULT now(),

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

-- Backfill: applications created before this table get one system row for
-- their current state so the history endpoint is never empty.
INSERT INTO application_state_history (application_id, from_state, to_state, changed_by_system, changed_at)
SELECT id, NULL, internal_status, true, updated_at FROM applications;
