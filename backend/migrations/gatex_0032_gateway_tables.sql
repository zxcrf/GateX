-- The two tables whose names AIStack's database also uses get GateX's prefix,
-- so both can live in one schema (docs/gatex/shared-database-plan.md):
--   users      -> gatex_gateway_users   (the gateway accounts: balance, keys, usage)
--   audit_logs -> gatex_audit_logs
--
-- Foreign keys, views, triggers and indexes follow a rename by themselves; no
-- database function names either table. The running version must be stopped
-- first: it still reads the old names.
--
-- Upstream migrations written after this one name the old tables. They sort
-- before it on a new database and after it on an existing one, so a migration
-- merged from upstream that touches them must be renamed to gatex_NNNN_*.sql
-- and use the new names (TestMigrationsAfterTheRenameUseTheNewNames).
--
-- Immutable once released: never edit, add gatex_NNNN_*.sql instead.

SET LOCAL lock_timeout = '5s';

-- AIStack's own users table (uuid keys) must never be renamed.
DO $$
BEGIN
  IF (SELECT data_type FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'id') IS DISTINCT FROM 'bigint' THEN
    RAISE EXCEPTION 'public.users is not the gateway''s table: this database must be prepared as docs/gatex/shared-database-plan.md describes';
  END IF;
END $$;

ALTER TABLE users RENAME TO gatex_gateway_users;
ALTER INDEX users_pkey RENAME TO gatex_gateway_users_pkey;
ALTER SEQUENCE users_id_seq RENAME TO gatex_gateway_users_id_seq;

ALTER TABLE audit_logs RENAME TO gatex_audit_logs;
ALTER INDEX audit_logs_pkey RENAME TO gatex_audit_logs_pkey;
ALTER SEQUENCE audit_logs_id_seq RENAME TO gatex_audit_logs_id_seq;
