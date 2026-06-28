-- Single-use, short-lived tokens for the email-change verification flow
-- (spec §5.3, PATCH /me). The account's current email is left untouched until
-- the new address is verified, so the pending address is carried on the token.
-- The raw token is emailed to the NEW address; only its hash is stored here.

CREATE TABLE email_verification_tokens (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  new_email   citext NOT NULL,
  token_hash  text NOT NULL,
  expires_at  timestamptz NOT NULL,
  consumed_at timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- Lookup is by token hash; tokens are random so the hash is effectively unique.
CREATE UNIQUE INDEX idx_email_verification_tokens_hash ON email_verification_tokens(token_hash);

-- Used to invalidate any prior active tokens when a fresh change is requested.
CREATE INDEX idx_email_verification_tokens_account ON email_verification_tokens(account_id)
  WHERE consumed_at IS NULL;
