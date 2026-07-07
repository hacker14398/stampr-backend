-- Per-application supporting documents (spec §2.7, §3.4). A document is uploaded,
-- virus-scanned, and stored; its current bucket is derived from scan_status
-- (pending=raw, clean=clean, infected=quarantine), so no bucket column is kept.
-- OCR is passport-only and lives on applicant_documents, so there are no OCR
-- columns here. Staff verification (verified_by_staff_user_id) has no FK yet —
-- staff_users lands with the admin-auth program.

CREATE TYPE document_scan_status AS ENUM ('pending', 'clean', 'infected', 'error');

CREATE TYPE application_doc_type AS ENUM (
  'travel_itinerary', 'hotel_booking', 'flight_booking',
  'invitation_letter', 'cover_letter', 'sponsor_documents', 'additional_supporting'
);

CREATE TABLE application_documents (
  id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  application_id            uuid NOT NULL REFERENCES applications(id) ON DELETE CASCADE,
  document_type             application_doc_type NOT NULL,
  s3_key                    text NOT NULL UNIQUE,
  original_filename         text NOT NULL,
  mime_type                 text NOT NULL,
  file_size_bytes           bigint NOT NULL CHECK (file_size_bytes > 0),
  uploaded_at               timestamptz NOT NULL DEFAULT now(),
  scan_status               document_scan_status NOT NULL DEFAULT 'pending',
  scan_completed_at         timestamptz,
  -- No FK: staff_users does not exist yet (added with the admin program).
  verified_by_staff_user_id uuid,
  verified_at               timestamptz,
  is_active                 boolean NOT NULL DEFAULT true
);

CREATE INDEX idx_application_docs_application ON application_documents(application_id)
  WHERE is_active = true;
CREATE INDEX idx_application_docs_scan_pending ON application_documents(scan_status)
  WHERE scan_status = 'pending';
