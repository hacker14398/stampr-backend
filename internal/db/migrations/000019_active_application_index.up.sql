-- Active-application uniqueness (review T4, divergence D13).
--
-- 000011 counted drafts as active (a stale draft, or the draft of a cancelled
-- booking, blocked booking that applicant again) and treated rejected as
-- inactive but refund_initiated as active (a rejected application that later
-- moved to refund_initiated could clash with the re-application).
--
-- The index now covers an application from the moment its booking enters
-- checkout (payment_pending) until it reaches a terminal or post-decision
-- state. Pre-checkout rows (draft, documents_pending) never block: any number
-- of draft bookings may exist, and the clash surfaces when a second one starts
-- payment, before any money is taken. Inactive: draft, documents_pending,
-- visa_issued, delivered, closed, cancelled, rejected, refund_initiated,
-- refund_completed. Booking creation separately refuses an applicant who
-- already has a post-payment active application (repo pre-check), matching
-- spec 05 `POST /bookings` 409.
--
-- Keep in sync with state.CheckoutOrActiveStatuses.

DROP INDEX uq_one_active_app_per_applicant_destination;

CREATE UNIQUE INDEX uq_one_active_app_per_applicant_destination
  ON applications(applicant_id, destination_country_code, visa_type_id)
  WHERE internal_status IN (
    'payment_pending', 'payment_completed', 'internal_review',
    'query_raised_internal', 'additional_info_requested', 'ready_for_submission',
    'submitted_to_embassy', 'embassy_processing', 'decision_received',
    'approved', 'on_hold'
  );
