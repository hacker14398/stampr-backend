-- Single-use, short-lived tokens for the forgot-password flow (spec §5.2).
-- The raw token is emailed to the user; only its hash is stored here.

CREATE TABLE password_reset_tokens (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  token_hash  text NOT NULL,
  expires_at  timestamptz NOT NULL,
  consumed_at timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- Lookup is by token hash; tokens are random so the hash is effectively unique.
CREATE UNIQUE INDEX idx_password_reset_tokens_hash ON password_reset_tokens(token_hash);

-- Used to invalidate any prior active tokens when a fresh one is requested.
CREATE INDEX idx_password_reset_tokens_account ON password_reset_tokens(account_id)
  WHERE consumed_at IS NULL;
