package rollup

import (
	"context"
	"fmt"
	"time"
)

// dayKeyColumns is the grain of the daily table.
const dayKeyColumns = "bucket_day, user_id, api_key_id, model, task_macro"

// dayUpsertSQL compresses [dayStart, dayEnd) of the hourly table into the daily
// table in one differential statement: the same 18 sums over the hour rows, the
// same upsert-with-IS-DISTINCT-FROM, the deletion of the day keys the hourly
// table no longer has, and one coverage row per Asia/Shanghai day (empty days
// included). The caller holds the hour-class locks of the UTC days the range
// touches, then the day-class locks, so it can never deadlock against an hourly
// rebuild.
//
// $3 is the coverage status: 'partial' marks a range whose hours could not all
// be rebuilt because the raw tables no longer reach back that far.
var dayUpsertSQL = `
WITH agg AS (
  SELECT (h.bucket_hour AT TIME ZONE 'Asia/Shanghai')::date AS bucket_day,
         h.user_id AS user_id,
         h.api_key_id AS api_key_id,
         h.model AS model,
         h.task_macro AS task_macro,
         ` + sumOfHourly("requests") + `,
         ` + sumOfHourly("input_tokens") + `,
         ` + sumOfHourly("cache_creation_tokens") + `,
         ` + sumOfHourly("cache_read_tokens") + `,
         ` + sumOfHourly("output_tokens") + `,
         ` + sumOfHourly("actual_cost") + `,
         ` + sumOfHourly("total_cost") + `,
         ` + sumOfHourly("account_cost") + `,
         ` + sumOfHourly("usage_requests") + `,
         ` + sumOfHourly("decode_tokens") + `,
         ` + sumOfHourly("decode_ms") + `,
         ` + sumOfHourly("ttft_sum_ms") + `,
         ` + sumOfHourly("ttft_samples") + `,
         ` + sumOfHourly("ttft_censored") + `,
         ` + sumOfHourly("ttft_le_1000_count") + `,
         ` + sumOfHourly("ttft_gt_3000_count") + `,
         ` + sumOfHourly("duration_sum_ms") + `,
         ` + sumOfHourly("duration_samples") + `
    FROM ` + hourlyTable + ` h
   WHERE h.bucket_hour >= $1 AND h.bucket_hour < $2
   GROUP BY 1, 2, 3, 4, 5
), per_day AS (
  SELECT bucket_day, COUNT(*) AS groups FROM agg GROUP BY 1
), ` + beforeCTE(dailyTable, dayKeyColumns) + `written AS (
  INSERT INTO ` + dailyTable + ` (` + dayKeyColumns + `, ` + additiveColumns + `)
  SELECT ` + dayKeyColumns + `, ` + additiveColumns + ` FROM agg
  ON CONFLICT (` + dayKeyColumns + `) DO UPDATE
     SET ` + additiveAssignments() + `
   WHERE ` + changedRow(dailyTable, "EXCLUDED") + `
  RETURNING 1
), removed AS (
  DELETE FROM ` + dailyTable + ` d
   WHERE d.bucket_day >= ($1::timestamptz AT TIME ZONE 'Asia/Shanghai')::date
     AND d.bucket_day < ($2::timestamptz AT TIME ZONE 'Asia/Shanghai')::date
     AND NOT EXISTS (
       SELECT 1 FROM agg a
        WHERE a.bucket_day = d.bucket_day AND a.user_id = d.user_id
          AND a.api_key_id = d.api_key_id AND a.model = d.model AND a.task_macro = d.task_macro)
  RETURNING 1
), covered AS (
  INSERT INTO ` + coverageTable + ` (granularity, bucket_start, status, row_count, computed_at, reconciled_at)
  SELECT 'day', gs AT TIME ZONE 'Asia/Shanghai', $3, COALESCE(pd.groups, 0), now(), now()
    FROM generate_series($1::timestamptz AT TIME ZONE 'Asia/Shanghai',
                         ($2::timestamptz - interval '1 second') AT TIME ZONE 'Asia/Shanghai',
                         interval '1 day') AS gs
    LEFT JOIN per_day pd ON pd.bucket_day = gs::date
  ON CONFLICT (granularity, bucket_start) DO UPDATE
     SET status = EXCLUDED.status, row_count = EXCLUDED.row_count,
         computed_at = EXCLUDED.computed_at, reconciled_at = EXCLUDED.reconciled_at
  RETURNING 1
)
SELECT (SELECT COUNT(*) FROM agg),
       (SELECT existing FROM before),
       (SELECT updated FROM before),
       (SELECT COUNT(*) FROM removed)`

// sumOfHourly is one column of the daily compaction: the sum of the hourly
// version, aliased back to the same name.
func sumOfHourly(col string) string { return "SUM(h." + col + ") AS " + col }

// CompactDays compresses the closed Asia/Shanghai days [dayStart, dayEnd) from
// the hourly table into the daily table. Both bounds must be Asia/Shanghai
// midnights and dayEnd must not reach today.
//
// The hourly slices of the range are completed first (an hour with no coverage
// row is rebuilt from the raw tables, when they still reach back that far);
// when they do not, the day is still compacted from what the hourly table holds
// and its coverage row is marked partial instead of pretending completeness.
func (s *Store) CompactDays(ctx context.Context, dayStart, dayEnd time.Time) (Stats, error) {
	startLocal := dayStart.In(AsiaShanghai)
	endLocal := dayEnd.In(AsiaShanghai)
	if !startLocal.Equal(shanghaiDayStart(startLocal)) || !endLocal.Equal(shanghaiDayStart(endLocal)) {
		return Stats{}, fmt.Errorf("%w: day compaction needs Asia/Shanghai midnights, got %s..%s", ErrMisaligned, dayStart, dayEnd)
	}
	start, end := startLocal, endLocal
	if !start.Before(end) {
		return Stats{}, ErrEmptyRange
	}
	if closed := s.todayStart(); end.After(closed) {
		return Stats{}, fmt.Errorf("%w: %s..%s reaches past today's start %s", ErrOpenDay,
			start.Format(time.RFC3339), end.Format(time.RFC3339), closed.Format(time.RFC3339))
	}

	status := "complete"
	missing, err := s.MissingHours(ctx, start, end)
	if err != nil {
		return Stats{}, err
	}
	if len(missing) > 0 {
		if _, err := s.RebuildHours(ctx, start, end); err != nil {
			if !isBeforeRetention(err) {
				return Stats{}, err
			}
			// The raw tables no longer reach this far back: compact the hours
			// that are there, and say so on the coverage row.
			status = "partial"
			s.log.Warn("gatex usage rollup: day compacted from a partial hourly slice (before retention)",
				"start", start.Format(time.RFC3339), "end", end.Format(time.RFC3339), "missing_hours", len(missing))
		}
	}
	if err := s.ensurePartitions(ctx, dailyTable, start, end); err != nil {
		return Stats{}, err
	}
	before, err := s.sumRequests(ctx, dailyTable, "bucket_day", start, end)
	if err != nil {
		return Stats{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Stats{}, fmt.Errorf("rollup: begin day compact: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// One global lock order: every hour-class day first (ascending), then every
	// day-class day (ascending).
	if err := lockDays(ctx, tx, hourLockClass, start, end); err != nil {
		return Stats{}, err
	}
	if err := lockDays(ctx, tx, dayLockClass, start, end); err != nil {
		return Stats{}, err
	}
	var rows, existing, updated, deleted int64
	if err := tx.QueryRowContext(ctx, dayUpsertSQL, start, end, status).Scan(&rows, &existing, &updated, &deleted); err != nil {
		return Stats{}, fmt.Errorf("rollup: compact days: %w", err)
	}
	inserted := rows - existing
	if err := tx.Commit(); err != nil {
		return Stats{}, fmt.Errorf("rollup: commit day compact: %w", err)
	}

	after, err := s.sumRequests(ctx, dailyTable, "bucket_day", start, end)
	if err != nil {
		return Stats{}, err
	}
	stats := Stats{
		Slices:    int(end.Sub(start) / (24 * time.Hour)),
		Rows:      rows,
		Inserted:  inserted,
		Updated:   updated,
		Deleted:   deleted,
		BeforeSum: before,
		AfterSum:  after,
	}
	s.log.Info("gatex usage rollup: days compacted",
		"start", start.Format(time.RFC3339), "end", end.Format(time.RFC3339),
		"days", stats.Slices, "rows", stats.Rows, "inserted", stats.Inserted,
		"updated", stats.Updated, "deleted", stats.Deleted,
		"requests_before", stats.BeforeSum, "requests_after", stats.AfterSum, "status", status)
	return stats, nil
}
