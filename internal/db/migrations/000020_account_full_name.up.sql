-- Phase 1 (accounts): the account holder's name.
--
-- Nullable: accounts created before Phase 1 have none, and it is optional for
-- business accounts. The signup service requires it for new individual
-- accounts and PATCH /me refuses to clear it for them; the database only
-- guards the length (1-100 characters, trimmed by the application).
-- Adding a nullable column without a default is a metadata-only change; the
-- CHECK scans accounts once, which is small at this stage.
ALTER TABLE accounts ADD COLUMN full_name text;

ALTER TABLE accounts ADD CONSTRAINT accounts_full_name_length
  CHECK (full_name IS NULL OR char_length(full_name) BETWEEN 1 AND 100);
