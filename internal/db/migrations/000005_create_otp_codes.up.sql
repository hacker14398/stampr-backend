-- Short-lived OTP storage for signup and password change (spec §3.6).

CREATE TABLE otp_codes (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id    uuid REFERENCES accounts(id) ON DELETE CASCADE,
  phone         text NOT NULL,
  purpose       text NOT NULL CHECK (purpose IN ('signup', 'password_change')),
  code_hash     text NOT NULL,
  attempts      integer NOT NULL DEFAULT 0,
  max_attempts  integer NOT NULL DEFAULT 5,
  expires_at    timestamptz NOT NULL,
  consumed_at   timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),

  CONSTRAINT phone_format CHECK (phone ~ '^\+[1-9][0-9]{7,14}$')
);

CREATE INDEX idx_otp_codes_phone_purpose ON otp_codes(phone, purpose)
  WHERE consumed_at IS NULL AND expires_at > now();
