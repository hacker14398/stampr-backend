-- Applicants are the people an account files visas for (spec §2, §3, §5.3).
-- The passport number is field-encrypted (spec §9.3): the reversible ciphertext
-- lives in passport_number_enc, a non-reversible blind index in
-- passport_number_hash enforces per-account uniqueness, and last4 is kept in
-- plain text for display/search. Names, contact, DOB and gender rely on RDS
-- at-rest encryption and are stored plainly.

CREATE TYPE gender AS ENUM ('male', 'female', 'other');

CREATE TABLE applicants (
  id                       uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id               uuid NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
  first_name               text NOT NULL,
  middle_name              text,
  last_name                text NOT NULL,
  date_of_birth            date NOT NULL,
  gender                   gender NOT NULL,
  nationality              char(3) NOT NULL DEFAULT 'IND',

  -- Field-encrypted passport number (spec §9.3) and its searchable derivatives.
  passport_number_enc      bytea,
  passport_number_hash     bytea,  -- HMAC blind index for uniqueness
  passport_number_last4    text,
  passport_expiry_date     date,
  passport_issuing_country char(3),

  phone                    text,
  email                    citext,
  address                  jsonb,

  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  deleted_at               timestamptz,

  CONSTRAINT phone_format_applicant CHECK (
    phone IS NULL OR phone ~ '^\+[1-9][0-9]{7,14}$'
  )
);

CREATE INDEX idx_applicants_account ON applicants(account_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_applicants_passport_last4 ON applicants(passport_number_last4)
  WHERE deleted_at IS NULL;

-- Application-layer passport uniqueness per account, via the blind index so the
-- check never touches plaintext (spec §3 note: no uniqueness on last4).
CREATE UNIQUE INDEX idx_applicants_passport_hash ON applicants(account_id, passport_number_hash)
  WHERE passport_number_hash IS NOT NULL AND deleted_at IS NULL;

CREATE TRIGGER trg_set_updated_at_applicants
  BEFORE UPDATE ON applicants
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
