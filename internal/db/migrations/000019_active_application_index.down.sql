-- Restores the 000011 predicate. Fails if an applicant now has two
-- non-terminal applications for the same destination and visa type (e.g. two
-- drafts); resolve those rows first. Down migrations are not run in prod.
DROP INDEX IF EXISTS uq_one_active_app_per_applicant_destination;

CREATE UNIQUE INDEX uq_one_active_app_per_applicant_destination
  ON applications(applicant_id, destination_country_code, visa_type_id)
  WHERE internal_status NOT IN (
    'visa_issued', 'delivered', 'closed', 'cancelled', 'rejected', 'refund_completed'
  );
