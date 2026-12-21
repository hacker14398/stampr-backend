ALTER TABLE accounts DROP CONSTRAINT IF EXISTS accounts_full_name_length;
ALTER TABLE accounts DROP COLUMN IF EXISTS full_name;
