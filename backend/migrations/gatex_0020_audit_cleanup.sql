-- GateX: the retention of the usage audit's results (用量审计 → 审计设置:
-- 审计记录保留, 请求号保留; docs/gatex/audit-tokenmaxxing.md).
--
-- Every instance applies it once an hour: the request ids (gatex_audit_requests)
-- of a finished run whose window ended before the request id retention are
-- deleted in batches, and the run marked here once none remain; a finished run
-- whose window ended before the record retention is deleted with its sources.
-- A queued or running run is never touched.
-- Immutable once released. Changes only a table of our own.

SET LOCAL lock_timeout = '5s';

-- When the run's request ids were deleted (NULL: it still holds them, or the
-- cleanup has not reached it).
ALTER TABLE gatex_audit_runs ADD COLUMN IF NOT EXISTS requests_purged_at TIMESTAMPTZ;
