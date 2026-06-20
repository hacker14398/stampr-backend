-- Root entity: the login-holder (individual or business).
--
-- NOTE on id: spec 03 specifies uuid_generate_v7() via the pg_uuidv7 extension,
-- which is not available on stock postgres:16 or Amazon RDS. We default to the
-- built-in gen_random_uuid() (UUIDv4) for portability; revisit UUIDv7 when on
-- PG18 (native uuidv7()) or with a vetted function. See TECHNICAL-DESIGN.md §14 (D10).

CREATE TABLE accounts (
  id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_type        account_type NOT NULL,
  email               citext NOT NULL UNIQUE,
  phone               text   NOT NULL UNIQUE,
  password_hash       text   NOT NULL,
  email_verified_at   timestamptz,
  phone_verified_at   timestamptz,
  status              account_status NOT NULL DEFAULT 'active',

  -- Business-only fields (NULL for individual accounts).
  business_legal_name text,
  business_gstin      text,
  business_pan        text,
  business_address    jsonb,

  last_login_at       timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),

  CONSTRAINT phone_format CHECK (phone ~ '^\+[1-9][0-9]{7,14}$'),
  CONSTRAINT business_fields_consistent CHECK (
    (account_type = 'individual' AND business_legal_name IS NULL)
    OR
    (account_type = 'business'   AND business_legal_name IS NOT NULL)
  )
);

CREATE INDEX idx_accounts_status      ON accounts(status) WHERE status <> 'erased';
CREATE INDEX idx_accounts_email_lower ON accounts(email);

CREATE TRIGGER trg_set_updated_at_accounts
  BEFORE UPDATE ON accounts
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();
