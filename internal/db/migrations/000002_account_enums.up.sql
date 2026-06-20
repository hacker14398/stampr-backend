-- Enum types used by the accounts table.

CREATE TYPE account_type   AS ENUM ('individual', 'business');
CREATE TYPE account_status AS ENUM ('active', 'suspended', 'pending_erasure', 'erased');
