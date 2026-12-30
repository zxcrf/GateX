-- GateX: the slicer indexes of the operations report (#200). The report's
-- slicers narrow a window range by a value, never by the row hierarchy:
--
--   models=...           → model      = ANY(...)
--   task_categories=...  → task_macro = ANY(...)
--
-- so each fact table gets a (value, bucket) index per slicer column: the window
-- range is the second key column, which keeps the scan inside the partitions of
-- the window instead of reading every model of a month. New monthly partitions
-- inherit them from the parent (a partitioned index), so the engine's later
-- partitions need no migration.
--
-- Transactional on purpose: PostgreSQL refuses a non-blocking (concurrent)
-- build of an index on a partitioned table, and a *_notx.sql migration may only
-- carry the non-blocking index statements (migrations_runner.go,
-- validateMigrationExecutionMode) — which is exactly what is impossible here.
-- The 5s lock_timeout keeps the brief SHARE lock under a bounded wait.
--
-- Idempotent (IF NOT EXISTS everywhere) and immutable once released.

SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_model_bucket
  ON gatex_usage_daily (model, bucket_day);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_task_bucket
  ON gatex_usage_daily (task_macro, bucket_day);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_model_hour
  ON gatex_usage_hourly (model, bucket_hour);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_task_hour
  ON gatex_usage_hourly (task_macro, bucket_hour);
