package usage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// The read path of the two-layer usage rollup (#180, docs/gatex/design/usage-rollup.md).
//
// The write side (#179, internal/gatex/usage/rollup) keeps two additive summaries
// of usage_logs and a coverage watermark per completed slice. This file turns a
// requested window into a contiguous, non-overlapping chain of read segments,
// each read from the coldest layer that provably covers it:
//
//	day    gatex_usage_daily    a complete Asia/Shanghai day before today
//	hour   gatex_usage_hourly   a closed UTC hour whose end is at least
//	                            businessRollupWindowDelay in the past
//	raw    usage_logs           everything else: the open hour and its delay, a
//	                            missing or partial slice, an inner hole after a
//	                            restart, and any window the summaries cannot
//	                            bucket exactly (see businessWholeHourZone)
//
// The planner only trusts coverage rows with status 'complete'. A missing row or
// a 'partial' one is a hole: the segment falls back one layer at a time, daily to
// hourly to raw, so a figure never drops to zero while a slice is still being
// backfilled. The tables are the migration's (gatex_0054); they are mirrored here
// rather than imported because the rollup package already imports this one for
// the shared predicates, and importing it back would be a cycle.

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
	businessTierRaw businessTier = iota
	businessTierHourly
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

// planBusinessSegments cuts [start, end) into contiguous segments, coldest layer
// first, merging adjacent segments of the same layer. now is the clock that says
// which hours have settled; allowDaily is false for the reads that need an hour
// grain (the activity hour histogram), and for those only hourly and raw are
// planned.
//
// The invariants are the acceptance criteria of #180: segments are non-empty,
// non-overlapping, cover [start, end) exactly, and each is a whole slice of its
// layer (a UTC hour or a Shanghai day) except the raw ones, which may be the
// unaligned prefix, the partial last hour and the tail after the settled hour.
func planBusinessSegments(start, end, now time.Time, loc *time.Location, allowDaily bool, cov businessCoverage) []businessSegment {
	if !end.After(start) {
		return nil
	}
	shanghai := loc != nil && loc.String() == businessShanghaiZoneName
	wholeHour := businessWholeHourZone(loc, start, end)

	// Only hours that closed at least the window delay ago are trusted from the
	// summaries; the open hour and its delay are always raw.
	settled := businessHourFloor(now.Add(-businessRollupWindowDelay))
	cut := end
	if settled.Before(cut) {
		cut = settled
	}
	if cut.Before(start) {
		cut = start
	}

	var segs []businessSegment
	pos := start
	// The unaligned prefix up to the next UTC hour is raw: an hour slice must
	// start on its boundary.
	if floor := businessHourFloor(pos); !pos.Equal(floor) {
		next := floor.Add(time.Hour)
		if next.After(cut) {
			next = cut
		}
		if next.After(pos) {
			segs = append(segs, businessSegment{businessTierRaw, pos, next})
			pos = next
		}
	}
	for pos.Before(cut) {
		if shanghai && allowDaily && businessIsShanghaiMidnight(pos) {
			dayEnd := pos.AddDate(0, 0, 1)
			if !dayEnd.After(cut) && cov.dailyComplete(pos) {
				segs = append(segs, businessSegment{businessTierDaily, pos, dayEnd})
				pos = dayEnd
				continue
			}
		}
		hourEnd := pos.Add(time.Hour)
		if wholeHour && !hourEnd.After(cut) && cov.hourlyComplete(pos) {
			segs = append(segs, businessSegment{businessTierHourly, pos, hourEnd})
			pos = hourEnd
			continue
		}
		step := hourEnd
		if step.After(cut) {
			step = cut
		}
		segs = append(segs, businessSegment{businessTierRaw, pos, step})
		pos = step
	}
	if pos.Before(end) {
		segs = append(segs, businessSegment{businessTierRaw, pos, end})
	}
	return mergeBusinessSegments(segs)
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

// businessSegmentsHaveRollup reports whether any segment is read from a summary.
// When none is, the caller keeps its existing raw query: no coverage, no rollup
// and the switched-off deployment all take the untouched path.
func businessSegmentsHaveRollup(segs []businessSegment) bool {
	// A pathological alternation (a hole every other hour) would build a huge
	// UNION ALL for no gain; fall back to the single raw query instead.
	if len(segs) > 200 {
		return false
	}
	for _, s := range segs {
		if s.tier != businessTierRaw {
			return true
		}
	}
	return false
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
	return planBusinessSegments(start, end, s.now(), loc, allowDaily, cov), nil
}
