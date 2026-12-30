-- GateX: the organisation and identity slicer indexes of the operations report
-- (#201). A dept / user / api_key picker narrows a window range by an id, never
-- by the row hierarchy:
--
--   dept_ids=...      → user_id    = ANY(...)   (the picked teams' current members)
--   user_ids=...      → user_id    = ANY(...)
--   api_key_ids=...   → api_key_id = ANY(...)   (0 for "no key")
--
-- The primary keys of the two fact tables lead with the bucket, so they serve
-- the window range well but leave the id as the third key column. These
-- (value, bucket) indexes are the transposed form the model/task slicers got in
-- gatex_0057: the ids stay an equality prefix and the window range keeps the
-- scan inside the partitions of the window. New monthly partitions inherit them
-- from the parent (a partitioned index), so the engine's later partitions need
-- no migration.
--
-- Transactional on purpose: PostgreSQL refuses a non-blocking (concurrent)
-- build of an index on a partitioned table, and a *_notx.sql migration may only
-- carry the non-blocking index statements (migrations_runner.go,
-- validateMigrationExecutionMode) — which is exactly what is impossible here.
-- The 5s lock_timeout keeps the brief SHARE lock under a bounded wait.
--
-- Idempotent (IF NOT EXISTS everywhere) and immutable once released.

SET LOCAL lock_timeout = '5s';

CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_user_bucket
  ON gatex_usage_daily (user_id, bucket_day);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_key_bucket
  ON gatex_usage_daily (api_key_id, bucket_day);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_user_hour
  ON gatex_usage_hourly (user_id, bucket_hour);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_key_hour
  ON gatex_usage_hourly (api_key_id, bucket_hour);
