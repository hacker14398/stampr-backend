-- Database roles for staging/production.
--
-- Run once per environment by an admin, with passwords sourced from Secrets
-- Manager. Local dev uses the default superuser from docker-compose and can
-- skip this file entirely.
--
-- Usage:
--   psql "$ADMIN_DATABASE_URL" \
--     -v app_password="$APP_PW" -v migration_password="$MIGRATION_PW" \
--     -f deploy/sql/roles.sql

-- App runtime role: used by cmd/api (and later cmd/worker).
CREATE ROLE app_role LOGIN PASSWORD :'app_password';

-- Migration role: used by CI/ops to apply migrations. Never used by the app.
CREATE ROLE migration_role LOGIN PASSWORD :'migration_password';

GRANT USAGE ON SCHEMA public TO app_role;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO app_role;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO app_role;

-- Future tables inherit the same app privileges.
ALTER DEFAULT PRIVILEGES IN SCHEMA public
  GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO app_role;

-- Append-only audit_log: re-apply this REVOKE once the audit_log table exists.
-- REVOKE UPDATE, DELETE ON audit_log FROM app_role;

-- Migration role gets full DDL on the schema.
GRANT ALL PRIVILEGES ON SCHEMA public TO migration_role;
