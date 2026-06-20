-- Bootstrap: extensions and the shared updated_at trigger function.
-- One-time foundation that later migrations build on.

CREATE EXTENSION IF NOT EXISTS citext;   -- case-insensitive email storage
CREATE EXTENSION IF NOT EXISTS pgcrypto; -- gen_random_uuid(), gen_random_bytes()

-- Shared trigger function: keeps updated_at current on every UPDATE.
-- Attached to individual tables in their own migrations.
CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
