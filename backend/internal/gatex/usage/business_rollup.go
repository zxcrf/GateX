package usage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// The read path of the two-layer usage rollup (#180/#197,
// docs/gatex/design/usage-rollup.md).
//
// The write side (#179, internal/gatex/usage/rollup) keeps two additive summaries
// of usage_logs and a coverage watermark per completed slice. The operations
// report reads these summaries only (rollup-only mode, #197): a window is cut at
// its Event-Time Watermark — the end of the contiguous complete-hour prefix of
// the window, capped at the newest hour whose rows had time to land — and the
// segments of that prefix are read from the coldest layer that covers them:
//
//	day    gatex_usage_daily    a complete Asia/Shanghai day before today
//	hour   gatex_usage_hourly   a closed UTC hour whose end is at least
//	                            businessRollupWindowDelay in the past
//
// usage_logs is never read: a missing or partial slice is a hole and simply has
// no segment (the gap UI of #198 is what tells the reader), and a window the
// summaries cannot bucket exactly (a half-hour zone, an unaligned range) is
// ErrRollupWindowUnsupported rather than a silent scan of the raw table.
//
// The tables are the migration's (gatex_0054); they are mirrored here rather than
// imported because the rollup package already imports this one for the shared
// predicates, and importing it back would be a cycle.

// ErrRollupWindowUnsupported: rollup-only mode cannot bucket this window exactly
// (a half-hour time zone, or a range that does not start/end on a UTC hour), and
// it refuses to fall back to usage_logs.
var ErrRollupWindowUnsupported = errors.New("gatex usage: the rollup summaries cannot bucket this window exactly")

const (
	// businessRollupWindowDelay is how long after an hour closes its rows are
	// still considered to be landing (a usage row is written when the call
	// finishes). It matches the writer's usage.rollup.hourly WindowDelay
	// (jobs_wiring.go), so the reader trusts an hour exactly when the writer has
	// had its first chance to rebuild it.
	businessRollupWindowDelay = 10 * time.Minute

	// businessRollupHourlyTable / DailyTable / CoverageTable are the #179
	// tables (gatex_0054).
	businessRollupHourlyTable   = "gatex_usage_hourly"
	businessRollupDailyTable    = "gatex_usage_daily"
	businessRollupCoverageTable = "gatex_usage_rollup_coverage"

	// businessShanghaiZoneName is the only zone the daily layer may serve: the
	// daily table's grain is the Asia/Shanghai calendar day.
	businessShanghaiZoneName = "Asia/Shanghai"
)

// businessShanghai is the reporting zone of the daily layer.
var businessShanghai = func() *time.Location {
	loc, err := time.LoadLocation(businessShanghaiZoneName)
	if err != nil {
		panic("usage: Asia/Shanghai is missing from the time zone database: " + err.Error())
	}
	return loc
}()

// businessTier is the layer a segment is read from; the order is coldest first.
type businessTier int

const (
	businessTierHourly businessTier = iota
	businessTierDaily
)

// businessSegment is one contiguous read of a window from one layer.
type businessSegment struct {
	tier       businessTier
	start, end time.Time
}

// businessCoverage is the set of complete slices of a window, keyed by the Unix
// second of the slice start so map lookups never depend on a Location.
type businessCoverage struct {
	daily  map[int64]bool
	hourly map[int64]bool
}

func (c businessCoverage) dailyComplete(t time.Time) bool  { return c.daily[t.Unix()] }
func (c businessCoverage) hourlyComplete(t time.Time) bool { return c.hourly[t.Unix()] }

// businessHourFloor is the start of t's UTC hour, the slice boundary of the
// hourly layer.
func businessHourFloor(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// businessIsShanghaiMidnight reports whether t is exactly an Asia/Shanghai
// midnight, the slice boundary of the daily layer.
func businessIsShanghaiMidnight(t time.Time) bool {
	l := t.In(businessShanghai)
	y, m, d := l.Date()
	return l.Equal(time.Date(y, m, d, 0, 0, 0, 0, businessShanghai))
}

// businessWholeHourZone reports whether every instant of [start, end) has a UTC
// offset that is a whole number of hours, so a UTC hour slice maps exactly onto
// a local hour (and a local midnight onto a UTC hour). DST zones qualify (their
// shifts are whole hours); a half-hour zone (Asia/Kolkata, Australia/Adelaide)
// does not, and the planner then falls back to raw for that window rather than
// mis-assigning an hour that straddles a local boundary.
func businessWholeHourZone(loc *time.Location, start, end time.Time) bool {
	if loc == nil {
		loc = time.UTC
	}
	whole := func(t time.Time) bool {
		_, off := t.In(loc).Zone()
		return off%3600 == 0
	}
	if !whole(start) || !whole(end) {
		return false
	}
	// Offsets change only at transitions; checking each day boundary catches one
	// inside the window. (A zone is never whole-hour on both sides of a half-hour
	// transition, so this is exact for the zones the product accepts.)
	for d := start; d.Before(end); d = d.Add(24 * time.Hour) {
		if !whole(d) {
			return false
		}
	}
	return true
}

// planBusinessSegments cuts the covered prefix of [start, end) into contiguous
// segments, coldest layer first, merging adjacent segments of the same layer.
// now is the clock that says which hours have settled; allowDaily is false for
// the reads that need an hour grain (the activity hour histogram).
//
// Rollup-only (#197): every segment is a whole slice of a summary layer (a UTC
// hour or an Asia/Shanghai day); a missing or partial slice yields no segment at
// all, so a window is exactly as complete as its watermark. A window whose
// bounds are not UTC hours, or whose zone has a half-hour offset, cannot be
// bucketed by the summaries and is ErrRollupWindowUnsupported.
func planBusinessSegments(start, end, now time.Time, loc *time.Location, allowDaily bool, cov businessCoverage) ([]businessSegment, error) {
	if !end.After(start) {
		return nil, nil
	}
	if !start.Equal(businessHourFloor(start)) || !end.Equal(businessHourFloor(end)) ||
		!businessWholeHourZone(loc, start, end) {
		return nil, ErrRollupWindowUnsupported
	}
	shanghai := loc != nil && loc.String() == businessShanghaiZoneName

	// The newest hour whose rows had time to land; a caller outside the watermark
	// path (a finished window read straight from its bounds) is still held here.
	if settled := businessHourFloor(now.Add(-businessRollupWindowDelay)); settled.Before(end) {
		end = settled
	}
	if !end.After(start) {
		return nil, nil
	}

	var segs []businessSegment
	for pos := start; pos.Before(end); {
		if shanghai && allowDaily && businessIsShanghaiMidnight(pos) {
			dayEnd := pos.AddDate(0, 0, 1)
			if !dayEnd.After(end) && cov.dailyComplete(pos) {
				segs = append(segs, businessSegment{businessTierDaily, pos, dayEnd})
				pos = dayEnd
				continue
			}
		}
		hourEnd := pos.Add(time.Hour)
		if cov.hourlyComplete(pos) {
			segs = append(segs, businessSegment{businessTierHourly, pos, hourEnd})
		}
		pos = hourEnd
	}
	return mergeBusinessSegments(segs), nil
}

// mergeBusinessSegments joins adjacent segments of the same layer and drops any
// empty one, so the chain stays minimal and free of seams.
func mergeBusinessSegments(segs []businessSegment) []businessSegment {
	out := make([]businessSegment, 0, len(segs))
	for _, s := range segs {
		if !s.end.After(s.start) {
			continue
		}
		if n := len(out); n > 0 && out[n-1].tier == s.tier && out[n-1].end.Equal(s.start) {
			out[n-1].end = s.end
			continue
		}
		out = append(out, s)
	}
	return out
}

// readBusinessCoverage reads the complete slices of [start, end) in the read
// transaction's snapshot. Only status 'complete' is trusted; a partial row is
// left out, which makes the planner fall back a layer.
func readBusinessCoverage(ctx context.Context, tx *sql.Tx, start, end time.Time) (businessCoverage, error) {
	cov := businessCoverage{daily: map[int64]bool{}, hourly: map[int64]bool{}}
	if !end.After(start) {
		return cov, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT granularity, EXTRACT(EPOCH FROM bucket_start)::bigint
		   FROM `+businessRollupCoverageTable+`
		  WHERE status = 'complete' AND bucket_start >= $1 AND bucket_start < $2`,
		start, end)
	if err != nil {
		return cov, fmt.Errorf("gatex usage: read rollup coverage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			granularity string
			epoch       int64
		)
		if err := rows.Scan(&granularity, &epoch); err != nil {
			return cov, fmt.Errorf("gatex usage: scan rollup coverage: %w", err)
		}
		switch granularity {
		case "day":
			cov.daily[epoch] = true
		case "hour":
			cov.hourly[epoch] = true
		}
	}
	if err := rows.Err(); err != nil {
		return cov, fmt.Errorf("gatex usage: read rollup coverage: %w", err)
	}
	return cov, nil
}

// businessPlanSegments plans the window's read from the coverage watermark, in
// the current read transaction.
func (s *Service) businessPlanSegments(ctx context.Context, tx *sql.Tx, start, end time.Time, loc *time.Location, allowDaily bool) ([]businessSegment, error) {
	cov, err := readBusinessCoverage(ctx, tx, start, end)
	if err != nil {
		return nil, err
	}
	return planBusinessSegments(start, end, s.now(), loc, allowDaily, cov)
}

// RollupWatermark is the Event-Time Watermark of rollup-only mode (#197): the end
// of the contiguous prefix of complete hours from start, capped at the newest
// hour whose rows had time to land. The first missing or partial hour stops it,
// so the report never shows a window whose summaries have a hole in it; a period
// whose first hour has not closed yet yields start itself (the empty state).
//
// The hourly writer writes a coverage row for every hour (zero traffic
// included), so a mid-window hole is a real stall, not an empty slice. Gaps are
// marked separately (#198); this function only decides where the read stops.
func (s *Service) RollupWatermark(ctx context.Context, start, now time.Time) (time.Time, error) {
	from := businessHourFloor(start)
	settled := businessHourFloor(now.Add(-businessRollupWindowDelay))
	if !settled.After(from) {
		return start, nil
	}
	var firstHole sql.NullTime
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT MIN(h.bucket_start)
  FROM generate_series($1::timestamptz, $2::timestamptz - INTERVAL '1 hour', INTERVAL '1 hour') AS h(bucket_start)
 WHERE NOT EXISTS (
         SELECT 1 FROM `+businessRollupCoverageTable+` c
          WHERE c.granularity = 'hour' AND c.status = 'complete' AND c.bucket_start = h.bucket_start)`,
			from, settled).Scan(&firstHole)
	})
	if err != nil {
		return time.Time{}, fmt.Errorf("gatex usage: read rollup watermark: %w", err)
	}
	watermark := settled
	if firstHole.Valid {
		watermark = firstHole.Time
	}
	if watermark.Before(start) {
		return start, nil
	}
	return watermark, nil
}
