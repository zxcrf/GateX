-- GateX: the two-layer usage rollup (#179), the write side of the operations
-- report (#165/#167). Truth stays in usage_logs + gatex_response_ids; these
-- tables are derived, rebuildable summaries.
--
--   gatex_usage_hourly  closed UTC hours, grain
--                       (bucket_hour, user_id, api_key_id, model, task_macro)
--   gatex_usage_daily   closed Asia/Shanghai calendar days (only < today), same
--                       grain over bucket_day, compressed from the hourly table
--                       by the daily reconcile (single writer)
--   gatex_usage_rollup_coverage
--                       one row per covered hour/day slice, zero-traffic slices
--                       included so a continuous time boundary has no holes
--   gatex_usage_rollup_bootstrap
--                       the one-shot cold-start backfill claim (#179 §4)
--
-- Both fact tables are declarative RANGE partitions by month: 3 years is 36
-- partitions (planning time 0.2-5.2 ms in the #177 benchmark) instead of 1,095
-- day partitions (7.4-86 ms). Only the primary key and the narrow bucket index
-- are kept: #177 measured the 211 MB covering index as never chosen by the
-- planner.
--
-- The 16 atomic columns are fully additive (Kimball), so any parent equals the
-- sum of its children and both layers can be summed across partitions:
-- requests, the four token kinds, the three costs, the usage sample count, the
-- decode pair, the censored TTFT sum/samples/censored count and the duration
-- sum/sample count. Costs are NUMERIC(20,10) like usage_logs. dept/team_id are
-- deliberately not stored (SCD Type 1: read the current membership when
-- reporting), matching gatex_0048 member moves.
--
-- Write semantics (see docs/gatex/design/usage-rollup.md): a transaction of
-- advisory-locked differential upserts (ON CONFLICT DO UPDATE ... IS DISTINCT
-- FROM, plus deletion of the keys the source no longer has). Never TRUNCATE:
-- #177 measured TRUNCATE PARTITION holding ACCESS EXCLUSIVE and blocking reads
-- for 7.5 s, while the differential upsert takes RowExclusiveLock only.
-- autovacuum_vacuum_scale_factor = 0.02 keeps the rewritten slices compact
-- (10 DELETE+INSERT rounds without it bloated 10.8x).
--
-- Idempotent (IF NOT EXISTS everywhere) and immutable once released.

SET LOCAL lock_timeout = '5s';

-- ---------------------------------------------------------------------------
-- Hourly: one closed UTC hour per row group.
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS gatex_usage_hourly (
  bucket_hour           TIMESTAMPTZ     NOT NULL,
  user_id               BIGINT          NOT NULL,
  -- 0 for a usage row without a key (kept NOT NULL so the grain never has a
  -- NULL component, which a primary key could not deduplicate anyway).
  api_key_id            BIGINT          NOT NULL DEFAULT 0,
  model                 TEXT            NOT NULL DEFAULT '',
  -- the tasktag macro, or 'unlabelled' when gatex_response_ids has no row
  -- (distinct from tasktag's own 'unknown').
  task_macro            TEXT            NOT NULL DEFAULT 'unlabelled',
  requests              BIGINT          NOT NULL DEFAULT 0,
  input_tokens          BIGINT          NOT NULL DEFAULT 0,
  cache_creation_tokens BIGINT          NOT NULL DEFAULT 0,
  cache_read_tokens     BIGINT          NOT NULL DEFAULT 0,
  output_tokens         BIGINT          NOT NULL DEFAULT 0,
  actual_cost           NUMERIC(20, 10) NOT NULL DEFAULT 0,
  total_cost            NUMERIC(20, 10) NOT NULL DEFAULT 0,
  account_cost          NUMERIC(20, 10) NOT NULL DEFAULT 0,
  usage_requests        BIGINT          NOT NULL DEFAULT 0,
  decode_tokens         BIGINT          NOT NULL DEFAULT 0,
  decode_ms             BIGINT          NOT NULL DEFAULT 0,
  ttft_sum_ms           DOUBLE PRECISION NOT NULL DEFAULT 0,
  ttft_samples          BIGINT          NOT NULL DEFAULT 0,
  ttft_censored         BIGINT          NOT NULL DEFAULT 0,
  duration_sum_ms       BIGINT          NOT NULL DEFAULT 0,
  duration_samples      BIGINT          NOT NULL DEFAULT 0,
  PRIMARY KEY (bucket_hour, user_id, api_key_id, model, task_macro)
) PARTITION BY RANGE (bucket_hour);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_hourly_bucket_hour
  ON gatex_usage_hourly (bucket_hour);

-- A partitioned table carries no storage, so the autovacuum setting goes on
-- every leaf partition (below, and for later months in the engine).

COMMENT ON TABLE gatex_usage_hourly IS
  'Closed-hour GateX usage rollup, monthly UTC partitions (#179). Rebuildable from usage_logs + gatex_response_ids.';
COMMENT ON COLUMN gatex_usage_hourly.bucket_hour IS 'UTC hour start (a closed hour only).';
COMMENT ON COLUMN gatex_usage_hourly.task_macro IS 'tasktag macro, or unlabelled without a gatex_response_ids row.';
COMMENT ON COLUMN gatex_usage_hourly.account_cost IS
  'SUM(COALESCE(account_stats_cost, total_cost) * COALESCE(account_rate_multiplier, 1)), as the dashboard model stats read it.';
COMMENT ON COLUMN gatex_usage_hourly.duration_sum_ms IS
  'SUM(duration_ms) over the rows with duration_ms > 0 (the business board''s AvgDurationMs).';

-- ---------------------------------------------------------------------------
-- Daily: one closed Asia/Shanghai calendar day per row group (< today only).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS gatex_usage_daily (
  bucket_day            DATE            NOT NULL,
  user_id               BIGINT          NOT NULL,
  api_key_id            BIGINT          NOT NULL DEFAULT 0,
  model                 TEXT            NOT NULL DEFAULT '',
  task_macro            TEXT            NOT NULL DEFAULT 'unlabelled',
  requests              BIGINT          NOT NULL DEFAULT 0,
  input_tokens          BIGINT          NOT NULL DEFAULT 0,
  cache_creation_tokens BIGINT          NOT NULL DEFAULT 0,
  cache_read_tokens     BIGINT          NOT NULL DEFAULT 0,
  output_tokens         BIGINT          NOT NULL DEFAULT 0,
  actual_cost           NUMERIC(20, 10) NOT NULL DEFAULT 0,
  total_cost            NUMERIC(20, 10) NOT NULL DEFAULT 0,
  account_cost          NUMERIC(20, 10) NOT NULL DEFAULT 0,
  usage_requests        BIGINT          NOT NULL DEFAULT 0,
  decode_tokens         BIGINT          NOT NULL DEFAULT 0,
  decode_ms             BIGINT          NOT NULL DEFAULT 0,
  ttft_sum_ms           DOUBLE PRECISION NOT NULL DEFAULT 0,
  ttft_samples          BIGINT          NOT NULL DEFAULT 0,
  ttft_censored         BIGINT          NOT NULL DEFAULT 0,
  duration_sum_ms       BIGINT          NOT NULL DEFAULT 0,
  duration_samples      BIGINT          NOT NULL DEFAULT 0,
  PRIMARY KEY (bucket_day, user_id, api_key_id, model, task_macro)
) PARTITION BY RANGE (bucket_day);

CREATE INDEX IF NOT EXISTS idx_gatex_usage_daily_bucket_day
  ON gatex_usage_daily (bucket_day);

COMMENT ON TABLE gatex_usage_daily IS
  'Closed Asia/Shanghai day GateX usage rollup, monthly partitions (#179). Compressed from gatex_usage_hourly.';
COMMENT ON COLUMN gatex_usage_daily.bucket_day IS 'Asia/Shanghai calendar day; only days before today are written.';

-- ---------------------------------------------------------------------------
-- Coverage watermarks: one row per hour/day slice the writer has completed,
-- zero-traffic slices included. bucket_start is the slice start (a UTC hour or
-- an Asia/Shanghai midnight expressed as TIMESTAMPTZ).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS gatex_usage_rollup_coverage (
  granularity  TEXT        NOT NULL
    CONSTRAINT gatex_usage_rollup_coverage_granularity_chk CHECK (granularity IN ('hour', 'day')),
  bucket_start TIMESTAMPTZ NOT NULL,
  status       TEXT        NOT NULL DEFAULT 'complete'
    CONSTRAINT gatex_usage_rollup_coverage_status_chk CHECK (status IN ('complete', 'partial')),
  row_count    BIGINT      NOT NULL DEFAULT 0,
  computed_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  -- set by the daily reconcile pass that re-reads the slice, NULL for a slice
  -- only the incremental writer has touched.
  reconciled_at TIMESTAMPTZ,
  PRIMARY KEY (granularity, bucket_start)
);

COMMENT ON TABLE gatex_usage_rollup_coverage IS
  'Completed rollup slices of #179; a missing row is a hole, a row with row_count 0 is a covered empty slice.';

-- ---------------------------------------------------------------------------
-- Cold-start bootstrap claim: exactly one row, so a restart (or a second
-- replica) never enqueues the historical backfill twice. enqueued_at NULL means
-- a replica claimed it but crashed before enqueueing, and the next startup
-- resumes (idempotent window keys make the resume safe).
-- ---------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS gatex_usage_rollup_bootstrap (
  id               SMALLINT    NOT NULL DEFAULT 1
    CONSTRAINT gatex_usage_rollup_bootstrap_single_chk CHECK (id = 1),
  oldest_day       DATE        NOT NULL,
  today_start      TIMESTAMPTZ NOT NULL,
  last_closed_hour TIMESTAMPTZ NOT NULL,
  claimed_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  enqueued_at      TIMESTAMPTZ,
  PRIMARY KEY (id)
);

COMMENT ON TABLE gatex_usage_rollup_bootstrap IS
  'The one-shot #179 cold-start backfill claim; at most one row ever exists.';

-- ---------------------------------------------------------------------------
-- Pre-create the current month and its neighbours for both fact tables, so the
-- first write after the migration never has to create a partition. The engine
-- keeps doing this for later months (rollup.ensurePartitions).
-- ---------------------------------------------------------------------------
DO $$
DECLARE
  part_month DATE;
BEGIN
  FOR i IN -1..2 LOOP
    part_month := (date_trunc('month', (now() AT TIME ZONE 'UTC'))::date
                   + make_interval(months => i))::date;
    EXECUTE format(
      'CREATE TABLE IF NOT EXISTS gatex_usage_hourly_p%s PARTITION OF gatex_usage_hourly FOR VALUES FROM (%L) TO (%L)',
      to_char(part_month, 'YYYYMM'), part_month, part_month + INTERVAL '1 month');
    EXECUTE format(
      'ALTER TABLE gatex_usage_hourly_p%s SET (autovacuum_vacuum_scale_factor = 0.02)',
      to_char(part_month, 'YYYYMM'));
    EXECUTE format(
      'CREATE TABLE IF NOT EXISTS gatex_usage_daily_p%s PARTITION OF gatex_usage_daily FOR VALUES FROM (%L) TO (%L)',
      to_char(part_month, 'YYYYMM'), part_month, part_month + INTERVAL '1 month');
    EXECUTE format(
      'ALTER TABLE gatex_usage_daily_p%s SET (autovacuum_vacuum_scale_factor = 0.02)',
      to_char(part_month, 'YYYYMM'));
  END LOOP;
END $$;
