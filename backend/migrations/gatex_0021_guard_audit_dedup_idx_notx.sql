-- GateX: the two audit dedup indexes, built without blocking the audit worker.
--
-- The write path is a plain INSERT now, so nothing infers a unique index and the
-- old uq_gatex_guard_events_dedup has to go: it is unique on (dedup_key,
-- dedup_bucket), and a second row carrying the same dedup_key would be rejected
-- with 23505. gatex_0020 drops dedup_bucket, and PostgreSQL drops the indexes
-- that depend on a dropped column with it, so on a database that ran the old set
-- this drop is already a no-op.
--
-- It stays as an idempotent backstop for the one case a DROP COLUMN cannot cover:
-- an index left INVALID by an interrupted CONCURRENTLY build. A CONCURRENTLY
-- build that finds a same-named invalid index silently skips it, and the
-- migration is then recorded as applied and never re-runs, so the index would
-- stay missing for good. The runner's dropInvalidIndexIfPresent exists for the
-- same reason.
--
-- The two replacements are read-side only. The console lists the repeats of one
-- hit newest first, and the retention sweep prunes by age, so one index leads
-- with created_at and the other with dedup_key.
--
-- Built CONCURRENTLY because gatex_guard_events holds tens of millions of rows
-- and a plain build would block the audit worker's inserts for the length of the
-- scan, which drops rows on the compliance path.
--
-- The runner splits a *_notx.sql file on the statement terminator before it
-- strips comments, so no comment in this file may contain that character: the
-- fragment after it would be executed as a statement of its own.
DROP INDEX CONCURRENTLY IF EXISTS uq_gatex_guard_events_dedup;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_guard_events_dedup_created
  ON gatex_guard_events (created_at DESC, dedup_key) WHERE dedup_key <> '';

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_gatex_guard_events_dedup_key
  ON gatex_guard_events (dedup_key, created_at DESC) WHERE dedup_key <> '';
