-- Enum types used by the accounts table. The remaining domain enums are
-- created alongside the tables that use them in later migrations.

CREATE TYPE account_type   AS ENUM ('individual', 'business');
CREATE TYPE account_status AS ENUM ('active', 'suspended', 'pending_erasure', 'erased');
