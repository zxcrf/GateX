package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// rawAggregateExprs are the source expressions of the 18 columns over
// usage_logs (aliased ul), joined to gatex_response_ids (aliased x) for the
// task macro. They reuse the report's own predicates (usage.Rollup*) so the
// summary can never define a token, a latency sample or a cost differently from
// the raw report.
//
// The duration pair is the one exception to "reuse a usage.Rollup* fragment":
// the report's AvgDurationMs / DurationSampleCount (business_board.go,
// businessSummaryCurrent) filter on `duration_ms > 0`, not on the TPOT latency
// sample, so a non-streamed call or one below the TPOT output floor still counts
// its duration. #180 compares the summary with that read row by row.
var rawAggregateExprs = `COUNT(*) AS requests,
  COALESCE(SUM(ul.input_tokens), 0) AS input_tokens,
  COALESCE(SUM(ul.cache_creation_tokens), 0) AS cache_creation_tokens,
  COALESCE(SUM(ul.cache_read_tokens), 0) AS cache_read_tokens,
  COALESCE(SUM(ul.output_tokens), 0) AS output_tokens,
  ` + usage.RollupActualCost + ` AS actual_cost,
  COALESCE(SUM(ul.total_cost), 0) AS total_cost,
  ` + usage.RollupAccountCost + ` AS account_cost,
  COUNT(*) FILTER (WHERE ` + usage.RollupHasUsage + `) AS usage_requests,
  COALESCE(SUM(ul.output_tokens) FILTER (WHERE ` + usage.RollupLatencySample + `), 0) AS decode_tokens,
  COALESCE(SUM((ul.duration_ms - ul.first_token_ms)::bigint) FILTER (WHERE ` + usage.RollupLatencySample + `), 0) AS decode_ms,
  COALESCE(SUM(` + usage.RollupCensoredTTFT + `), 0) AS ttft_sum_ms,
  COUNT(` + usage.RollupCensoredTTFT + `) AS ttft_samples,
  COUNT(*) FILTER (WHERE ` + usage.RollupTTFTCensoredRow + `) AS ttft_censored,
  COUNT(*) FILTER (WHERE (` + usage.RollupCensoredTTFT + `) <= 1000) AS ttft_le_1000_count,
  COUNT(*) FILTER (WHERE (` + usage.RollupCensoredTTFT + `) > 3000) AS ttft_gt_3000_count,
  COALESCE(SUM(ul.duration_ms::bigint) FILTER (WHERE ul.duration_ms > 0), 0) AS duration_sum_ms,
  COUNT(*) FILTER (WHERE ul.duration_ms > 0) AS duration_samples`

// hourKeyColumns is the grain of the hourly table.
const hourKeyColumns = "bucket_hour, user_id, api_key_id, model, task_macro"

// hourlyUpsertSQL is the whole differential rebuild of [start, end) in one
// statement: aggregate the raw rows, upsert only the row groups whose figures
// changed (IS DISTINCT FROM leaves an unchanged slice with zero dead tuples),
// delete the keys the source no longer has, and write one coverage row per hour
// — including the empty hours, so a continuous range has no false hole. The
// caller holds the advisory locks of every UTC day in the range.
//
// before counts what the write will insert (the aggregated keys the table does
// not hold yet) and rewrite, reading the target in the same snapshot the upsert
// sees, so Stats never depends on table statistics.
var hourlyUpsertSQL = `
WITH agg AS (
  SELECT date_trunc('hour', ul.created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_hour,
         ul.user_id AS user_id,
         COALESCE(ul.api_key_id, 0) AS api_key_id,
         COALESCE(ul.model, '') AS model,
         COALESCE(x.task_macro, 'unlabelled') AS task_macro,
         ` + rawAggregateExprs + `
    FROM usage_logs ul
    LEFT JOIN gatex_response_ids x ON x.request_id = ul.request_id
   WHERE ul.created_at >= $1 AND ul.created_at < $2
   GROUP BY 1, 2, 3, 4, 5
), per_hour AS (
  SELECT bucket_hour, COUNT(*) AS groups FROM agg GROUP BY 1
), ` + beforeCTE(hourlyTable, hourKeyColumns) + `written AS (
  INSERT INTO ` + hourlyTable + ` (` + hourKeyColumns + `, ` + additiveColumns + `)
  SELECT ` + hourKeyColumns + `, ` + additiveColumns + ` FROM agg
  ON CONFLICT (` + hourKeyColumns + `) DO UPDATE
     SET ` + additiveAssignments() + `
   WHERE ` + changedRow(hourlyTable, "EXCLUDED") + `
  RETURNING 1
), removed AS (
  DELETE FROM ` + hourlyTable + ` h
   WHERE h.bucket_hour >= $1 AND h.bucket_hour < $2
     AND NOT EXISTS (
       SELECT 1 FROM agg a
        WHERE a.bucket_hour = h.bucket_hour AND a.user_id = h.user_id
          AND a.api_key_id = h.api_key_id AND a.model = h.model AND a.task_macro = h.task_macro)
  RETURNING 1
), covered AS (
  INSERT INTO ` + coverageTable + ` (granularity, bucket_start, status, row_count, computed_at)
  SELECT 'hour', g, 'complete', COALESCE(ph.groups, 0), now()
    FROM generate_series($1::timestamptz, $2::timestamptz - interval '1 hour', interval '1 hour') AS g
    LEFT JOIN per_hour ph ON ph.bucket_hour = g
  ON CONFLICT (granularity, bucket_start) DO UPDATE
     SET status = EXCLUDED.status, row_count = EXCLUDED.row_count, computed_at = EXCLUDED.computed_at
  RETURNING 1
)
SELECT (SELECT COUNT(*) FROM agg),
       (SELECT existing FROM before),
       (SELECT updated FROM before),
       (SELECT COUNT(*) FROM removed)`

// RebuildHours recomputes the closed UTC hours [start, end) from the raw tables.
// Both bounds must be whole UTC hours, end must not reach into the hour still
// being written, and the range must not start before the raw retention floor
// when the summary still holds rows there (ErrBeforeRetention). The write is
// idempotent: rerunning a slice with no source change updates zero rows.
func (s *Store) RebuildHours(ctx context.Context, start, end time.Time) (Stats, error) {
	return s.rebuildHours(ctx, start, end, false)
}

// ForceRebuildHours is RebuildHours without the retention guard: for an
// operator who knows the raw tables no longer hold the rows and accepts that
// the rebuilt slice is only as complete as what is left.
func (s *Store) ForceRebuildHours(ctx context.Context, start, end time.Time) (Stats, error) {
	return s.rebuildHours(ctx, start, end, true)
}

func (s *Store) rebuildHours(ctx context.Context, start, end time.Time, force bool) (Stats, error) {
	if !start.Equal(hourFloor(start)) || !end.Equal(hourFloor(end)) {
		return Stats{}, fmt.Errorf("%w: an hour rebuild needs whole UTC hours, got %s..%s",
			ErrMisaligned, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	}
	if !start.Before(end) {
		return Stats{}, ErrEmptyRange
	}
	if closed := s.lastClosedHour(); end.After(closed) {
		return Stats{}, fmt.Errorf("%w: %s..%s reaches past %s", ErrOpenHour, start.Format(time.RFC3339), end.Format(time.RFC3339), closed.Format(time.RFC3339))
	}
	if err := s.checkRetention(ctx, hourlyTable, "bucket_hour", start, end, force); err != nil {
		return Stats{}, err
	}
	if err := s.ensurePartitions(ctx, hourlyTable, start, end); err != nil {
		return Stats{}, err
	}
	before, err := s.sumRequests(ctx, hourlyTable, "bucket_hour", start, end)
	if err != nil {
		return Stats{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Stats{}, fmt.Errorf("rollup: begin hour rebuild: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockDays(ctx, tx, hourLockClass, start, end); err != nil {
		return Stats{}, err
	}
	var rows, existing, updated, deleted int64
	if err := tx.QueryRowContext(ctx, hourlyUpsertSQL, start, end).Scan(&rows, &existing, &updated, &deleted); err != nil {
		return Stats{}, fmt.Errorf("rollup: rebuild hours: %w", err)
	}
	inserted := rows - existing
	if err := tx.Commit(); err != nil {
		return Stats{}, fmt.Errorf("rollup: commit hour rebuild: %w", err)
	}

	after, err := s.sumRequests(ctx, hourlyTable, "bucket_hour", start, end)
	if err != nil {
		return Stats{}, err
	}
	stats := Stats{
		Slices:    int(end.Sub(start) / time.Hour),
		Rows:      rows,
		Inserted:  inserted,
		Updated:   updated,
		Deleted:   deleted,
		BeforeSum: before,
		AfterSum:  after,
	}
	s.log.Info("gatex usage rollup: hours rebuilt",
		"start", start.Format(time.RFC3339), "end", end.Format(time.RFC3339),
		"hours", stats.Slices, "rows", stats.Rows, "inserted", stats.Inserted,
		"updated", stats.Updated, "deleted", stats.Deleted,
		"requests_before", stats.BeforeSum, "requests_after", stats.AfterSum, "force", force)
	return stats, nil
}

// rawFloor reports the oldest instant usage_logs still holds, and whether it
// holds anything at all. It is also the label floor: the response rows are
// pruned at MIN(usage_logs.created_at) - 1 day (reqlog.ResponseStore), so every
// hour the raw table still covers still has its task labels, and an hour below
// this floor has neither.
func (s *Store) rawFloor(ctx context.Context) (time.Time, bool, error) {
	var usageMin sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(created_at) FROM usage_logs`).Scan(&usageMin); err != nil {
		return time.Time{}, false, fmt.Errorf("rollup: raw usage floor: %w", err)
	}
	if !usageMin.Valid {
		return time.Time{}, false, nil
	}
	return usageMin.Time, true, nil
}

// checkRetention refuses to rebuild a slice that still holds rows while the raw
// tables no longer start at the slice start: the rebuild would zero the missing
// hours (or relabel them unlabelled), i.e. destroy summary the source can no
// longer reproduce. An empty slice is always safe to rebuild.
func (s *Store) checkRetention(ctx context.Context, table, bucketColumn string, start, end time.Time, force bool) error {
	if force {
		return nil
	}
	occupied, err := s.sliceHasRows(ctx, table, bucketColumn, start, end)
	if err != nil || !occupied {
		return err
	}
	floor, any, err := s.rawFloor(ctx)
	if err != nil {
		return err
	}
	if !any {
		return fmt.Errorf("%w: %s..%s holds rows but the raw tables are empty", ErrBeforeRetention, start.Format(time.RFC3339), end.Format(time.RFC3339))
	}
	if start.Before(hourFloor(floor)) {
		return fmt.Errorf("%w: %s..%s starts before %s", ErrBeforeRetention, start.Format(time.RFC3339), end.Format(time.RFC3339), floor.Format(time.RFC3339))
	}
	if table != hourlyTable {
		return nil
	}
	// The labels have a floor of their own: rebuilding a slice whose labelled
	// row groups are older than the response rows would turn them into the
	// unlabelled bucket. The two tables are pruned together (the response store
	// deletes at MIN(usage_logs) - 1 day), so this only fires on a truncated
	// gatex_response_ids.
	labelFloor, hasLabels, err := s.labelFloor(ctx)
	if err != nil {
		return err
	}
	degraded := false
	if hasLabels {
		degraded, err = s.hasLabelledRows(ctx, start, end, hourFloor(labelFloor))
	} else {
		// No response row exists at all: any label the summary holds cannot be
		// reproduced.
		degraded, err = s.hasLabelledRows(ctx, start, end, time.Time{})
	}
	if err != nil {
		return err
	}
	if degraded {
		return fmt.Errorf("%w: %s..%s holds labelled rows older than the task-label floor %s",
			ErrBeforeRetention, start.Format(time.RFC3339), end.Format(time.RFC3339), labelFloor.Format(time.RFC3339))
	}
	return nil
}

// labelFloor is the oldest response row (the task labels). labelled is false when
// gatex_response_ids is empty, i.e. no label exists at all.
func (s *Store) labelFloor(ctx context.Context) (time.Time, bool, error) {
	var floor sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(created_at) FROM gatex_response_ids`).Scan(&floor); err != nil {
		return time.Time{}, false, fmt.Errorf("rollup: task-label floor: %w", err)
	}
	return floor.Time, floor.Valid, nil
}

// hasLabelledRows reports whether the summary holds a labelled row group in the
// slice older than the given instant (a zero before matches any labelled row).
func (s *Store) hasLabelledRows(ctx context.Context, start, end, before time.Time) (bool, error) {
	query := `SELECT EXISTS (SELECT 1 FROM ` + hourlyTable + `
	  WHERE bucket_hour >= $1 AND bucket_hour < $2 AND task_macro <> 'unlabelled')`
	args := []any{start, end}
	if !before.IsZero() {
		query = `SELECT EXISTS (SELECT 1 FROM ` + hourlyTable + `
		  WHERE bucket_hour >= $1 AND bucket_hour < $2
		    AND task_macro <> 'unlabelled' AND bucket_hour < $3)`
		args = append(args, before)
	}
	var present bool
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&present); err != nil {
		return false, fmt.Errorf("rollup: inspect labelled rows: %w", err)
	}
	return present, nil
}

// sliceHasRows reports whether the summary still holds any row in the range.
func (s *Store) sliceHasRows(ctx context.Context, table, bucketColumn string, start, end time.Time) (bool, error) {
	var present bool
	query := fmt.Sprintf(`SELECT EXISTS (SELECT 1 FROM %s WHERE %s >= $1 AND %s < $2)`, table, bucketColumn, bucketColumn)
	if err := s.db.QueryRowContext(ctx, query, start, end).Scan(&present); err != nil {
		return false, fmt.Errorf("rollup: inspect %s slice: %w", table, err)
	}
	return present, nil
}

// sumRequests is the request total of a slice, used to log the calibration
// difference a rebuild made.
func (s *Store) sumRequests(ctx context.Context, table, bucketColumn string, start, end time.Time) (int64, error) {
	var total int64
	query := fmt.Sprintf(`SELECT COALESCE(SUM(requests), 0) FROM %s WHERE %s >= $1 AND %s < $2`, table, bucketColumn, bucketColumn)
	if err := s.db.QueryRowContext(ctx, query, start, end).Scan(&total); err != nil {
		return 0, fmt.Errorf("rollup: sum %s requests: %w", table, err)
	}
	return total, nil
}

// MarkReconciled stamps the coverage rows of a range as re-read by the daily
// calibration pass (#179 §3), so an operator can tell a slice the incremental
// writer produced from one the reconcile double-checked.
func (s *Store) MarkReconciled(ctx context.Context, granularity string, start, end time.Time) error {
	if granularity != GranularityHour && granularity != GranularityDay {
		return fmt.Errorf("%w: granularity %q", ErrUnknownTable, granularity)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE `+coverageTable+` SET reconciled_at = now()
		  WHERE granularity = $1 AND bucket_start >= $2 AND bucket_start < $3`,
		granularity, start, end); err != nil {
		return fmt.Errorf("rollup: mark %s slices reconciled: %w", granularity, err)
	}
	return nil
}

// Coverage lists the coverage rows of a granularity in [start, end), ascending.
func (s *Store) Coverage(ctx context.Context, granularity string, start, end time.Time) ([]Coverage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT granularity, bucket_start, status, row_count, computed_at, reconciled_at
		   FROM `+coverageTable+`
		  WHERE granularity = $1 AND bucket_start >= $2 AND bucket_start < $3
		  ORDER BY bucket_start`, granularity, start, end)
	if err != nil {
		return nil, fmt.Errorf("rollup: read %s coverage: %w", granularity, err)
	}
	defer func() { _ = rows.Close() }()
	out := []Coverage{}
	for rows.Next() {
		var c Coverage
		var reconciled sql.NullTime
		if err := rows.Scan(&c.Granularity, &c.BucketStart, &c.Status, &c.RowCount, &c.ComputedAt, &reconciled); err != nil {
			return nil, fmt.Errorf("rollup: scan coverage: %w", err)
		}
		if reconciled.Valid {
			at := reconciled.Time
			c.ReconciledAt = &at
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rollup: read %s coverage: %w", granularity, err)
	}
	return out, nil
}

// MissingHours lists the hours of [start, end) with no coverage row, so the
// daily pass knows whether the hourly layer it compresses is complete.
func (s *Store) MissingHours(ctx context.Context, start, end time.Time) ([]time.Time, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT g FROM generate_series($1::timestamptz, $2::timestamptz - interval '1 hour', interval '1 hour') AS g
		  WHERE NOT EXISTS (
		    SELECT 1 FROM `+coverageTable+` c
		     WHERE c.granularity = 'hour' AND c.bucket_start = g)`, start, end)
	if err != nil {
		return nil, fmt.Errorf("rollup: read missing hours: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []time.Time{}
	for rows.Next() {
		var h time.Time
		if err := rows.Scan(&h); err != nil {
			return nil, fmt.Errorf("rollup: scan missing hour: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rollup: read missing hours: %w", err)
	}
	return out, nil
}

// isBeforeRetention reports whether err is the retention guard (the wiring
// treats it as "skip the history, keep what is there").
func isBeforeRetention(err error) bool { return errors.Is(err, ErrBeforeRetention) }
