-- GateX: repair the monthly partitions of gatex_usage_hourly whose bounds were
-- laid out in the database session time zone instead of UTC (#190).
--
-- gatex_0054 created the first months with untyped DATE literals:
--
--   CREATE TABLE ... PARTITION OF gatex_usage_hourly
--     FOR VALUES FROM ('2026-12-01') TO ('2027-01-01')
--
-- bucket_hour is TIMESTAMPTZ, so a session in Asia/Shanghai (+08) read those
-- literals as 2026-11-30T16:00Z..2026-12-31T16:00Z: every hourly partition
-- started 8 hours early (and a negative offset starts them late). The write
-- engine (rollup.ensurePartitions) always creates exact UTC months, so the two
-- shapes overlap as soon as a rebuild reaches across the month boundary and
-- PostgreSQL refuses the new partition with "would overlap partition ...".
--
-- The repair is idempotent and timezone-free: the stored bounds are parsed out
-- of pg_get_expr(), which always renders an explicit offset, and compared as
-- absolute instants against make_timestamptz(..., 'UTC'). A correct database
-- (UTC sessions, or one already repaired) takes the zero-lock RETURN path;
-- there is no SET timezone anywhere, so the session zone is never touched.
--
-- When a shifted partition is found, all of them are stashed into a temp table,
-- dropped as a set, and recreated with explicit +00 literals — recreating one
-- at a time would overlap the still-shifted neighbour. The target months are
-- the stashed partitions' own months UNION the UTC months their rows actually
-- fall into: a +08 boundary shifts rows up to 8h backwards (into the previous
-- month), a negative offset shifts them forwards (into the next month), and in
-- both cases that month may not have a partition yet. Rows are restored through
-- the parent and the row count is verified before the transaction commits.

SET LOCAL lock_timeout = '5s';

DO $gatex_0055$
DECLARE
  suffix_re constant text := '^gatex_usage_hourly_p([0-9]{6})$';
  bounds_re constant text := 'FROM \(''([^'']+)''\) TO \(''([^'']+)''\)';
  part record;
  bounds text[];
  month_text text;
  expected_lo timestamptz;
  expected_hi timestamptz;
  offset_count integer := 0;
  stash_count bigint;
  restored_count bigint;
  target_month date;
  part_name text;
  from_literal text;
  to_literal text;
BEGIN
  CREATE TEMP TABLE _gatex_0055_offset_partitions (
    part_name text PRIMARY KEY,
    part_month date NOT NULL
  ) ON COMMIT DROP;

  FOR part IN
    SELECT c.relname AS name, pg_get_expr(c.relpartbound, c.oid) AS bound
      FROM pg_inherits i
      JOIN pg_class c ON c.oid = i.inhrelid
      JOIN pg_namespace n ON n.oid = c.relnamespace
     WHERE i.inhparent = 'gatex_usage_hourly'::regclass
       AND n.nspname = current_schema()
  LOOP
    IF part.name !~ suffix_re THEN
      CONTINUE;
    END IF;
    bounds := regexp_match(part.bound, bounds_re);
    IF bounds IS NULL THEN
      CONTINUE; -- MINVALUE/MAXVALUE or a DEFAULT partition: not ours to move.
    END IF;
    month_text := substring(part.name from suffix_re);
    expected_lo := make_timestamptz(substring(month_text, 1, 4)::int,
                                    substring(month_text, 5, 2)::int,
                                    1, 0, 0, 0, 'UTC');
    -- Calendar month arithmetic on a plain timestamp: timestamptz + interval
    -- would resolve the month in the session time zone and land days off in a
    -- DST zone (2026-03 in America/New_York becomes 03-28 23:00Z).
    expected_hi := (expected_lo AT TIME ZONE 'UTC' + interval '1 month') AT TIME ZONE 'UTC';
    IF bounds[1]::timestamptz = expected_lo AND bounds[2]::timestamptz = expected_hi THEN
      CONTINUE;
    END IF;
    -- The month as a calendar date must be read back in UTC: in a negative
    -- offset a UTC midnight is still the previous day locally.
    INSERT INTO _gatex_0055_offset_partitions
      VALUES (part.name, (expected_lo AT TIME ZONE 'UTC')::date);
    offset_count := offset_count + 1;
  END LOOP;

  IF offset_count = 0 THEN
    RETURN;
  END IF;

  LOCK TABLE gatex_usage_hourly IN ACCESS EXCLUSIVE MODE;

  CREATE TEMP TABLE _gatex_0055_hourly_stash (LIKE gatex_usage_hourly) ON COMMIT DROP;

  -- Stash every shifted partition and drop them all before recreating any, so
  -- no recreate can overlap a neighbour that is still shifted.
  FOR part IN SELECT p.part_name AS name FROM _gatex_0055_offset_partitions p ORDER BY p.part_name LOOP
    EXECUTE format('INSERT INTO _gatex_0055_hourly_stash SELECT * FROM %I', part.name);
    EXECUTE format('DROP TABLE %I', part.name);
  END LOOP;

  CREATE TEMP TABLE _gatex_0055_target_months (month_start date PRIMARY KEY) ON COMMIT DROP;
  INSERT INTO _gatex_0055_target_months SELECT part_month FROM _gatex_0055_offset_partitions;
  INSERT INTO _gatex_0055_target_months
    SELECT DISTINCT (date_trunc('month', bucket_hour AT TIME ZONE 'UTC'))::date
      FROM _gatex_0055_hourly_stash
    ON CONFLICT DO NOTHING;

  FOR target_month IN SELECT month_start FROM _gatex_0055_target_months ORDER BY 1 LOOP
    part_name := 'gatex_usage_hourly_p' || to_char(target_month, 'YYYYMM');
    from_literal := to_char(target_month, 'YYYY-MM-DD') || ' 00:00:00+00';
    to_literal := to_char(target_month + interval '1 month', 'YYYY-MM-DD') || ' 00:00:00+00';
    EXECUTE format(
      'CREATE TABLE IF NOT EXISTS %I PARTITION OF gatex_usage_hourly FOR VALUES FROM (%L) TO (%L)',
      part_name, from_literal, to_literal);
    EXECUTE format('ALTER TABLE %I SET (autovacuum_vacuum_scale_factor = 0.02)', part_name);
  END LOOP;

  SELECT count(*) INTO stash_count FROM _gatex_0055_hourly_stash;
  INSERT INTO gatex_usage_hourly SELECT * FROM _gatex_0055_hourly_stash;
  GET DIAGNOSTICS restored_count = ROW_COUNT;
  IF restored_count <> stash_count THEN
    RAISE EXCEPTION 'gatex_0055: restored % rows from a stash of %', restored_count, stash_count;
  END IF;
END
$gatex_0055$;
