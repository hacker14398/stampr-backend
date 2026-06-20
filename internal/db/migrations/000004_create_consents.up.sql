-- Consent capture for DPDP compliance (spec §03 consents, §09.1).

CREATE TYPE consent_type AS ENUM (
  'processing',
  'embassy_sharing',
  'marketing_email',
  'marketing_sms',
  'cookies_non_essential'
);

CREATE TABLE consents (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id       uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  consent_type     consent_type NOT NULL,
  consent_version  text NOT NULL,
  granted_at       timestamptz NOT NULL DEFAULT now(),
  revoked_at       timestamptz,
  text_snapshot    text NOT NULL,
  ip_address       inet,
  user_agent       text
);

CREATE INDEX idx_consents_account_type_active ON consents(account_id, consent_type)
  WHERE revoked_at IS NULL;
