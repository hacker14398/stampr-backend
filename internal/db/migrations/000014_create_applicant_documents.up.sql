-- Applicant identity documents (spec §2.3, §3.4): passport scans, photos, and
-- supporting proofs attached to an applicant (reusable across bookings). Same
-- upload → scan → store model as application_documents; current bucket is
-- derived from scan_status. Reuses the document_scan_status enum from 000013.
--
-- OCR columns (ocr_status/ocr_completed_at/ocr_data) are created now but inert:
-- passport OCR (Textract) lands with the async worker as a behavior-only slice.
-- ocr_data is bytea because it is encrypted at rest (like passport_number_enc),
-- not queryable jsonb. Staff verification (verified_by_staff_user_id) has no FK
-- until the admin-auth program.

CREATE TYPE applicant_doc_type AS ENUM (
  'passport_scan', 'photo', 'address_proof', 'employment_letter',
  'bank_statement', 'itr', 'pan_card', 'aadhaar', 'education_certificate'
);

CREATE TYPE document_ocr_status AS ENUM ('not_applicable', 'pending', 'complete', 'failed');

CREATE TABLE applicant_documents (
  id                        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  applicant_id              uuid NOT NULL REFERENCES applicants(id) ON DELETE CASCADE,
  document_type             applicant_doc_type NOT NULL,
  s3_key                    text NOT NULL UNIQUE,
  original_filename         text NOT NULL,
  mime_type                 text NOT NULL,
  file_size_bytes           bigint NOT NULL CHECK (file_size_bytes > 0),
  uploaded_at               timestamptz NOT NULL DEFAULT now(),
  scan_status               document_scan_status NOT NULL DEFAULT 'pending',
  scan_completed_at         timestamptz,
  ocr_status                document_ocr_status NOT NULL DEFAULT 'not_applicable',
  ocr_completed_at          timestamptz,
  ocr_data                  bytea,
  verified_by_staff_user_id uuid,
  verified_at               timestamptz,
  is_active                 boolean NOT NULL DEFAULT true
);

CREATE INDEX idx_applicant_docs_applicant ON applicant_documents(applicant_id)
  WHERE is_active = true;
CREATE INDEX idx_applicant_docs_type ON applicant_documents(applicant_id, document_type)
  WHERE is_active = true;
CREATE INDEX idx_applicant_docs_scan_pending ON applicant_documents(scan_status)
  WHERE scan_status = 'pending';

-- At most one active passport per applicant (spec §2.3).
CREATE UNIQUE INDEX uq_one_active_passport_per_applicant
  ON applicant_documents(applicant_id)
  WHERE document_type = 'passport_scan' AND is_active = true;
