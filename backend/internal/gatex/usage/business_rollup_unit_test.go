//go:build unit

package usage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// coverageOf builds a coverage set from the given complete slice starts.
func coverageOf(days, hours []time.Time) businessCoverage {
	c := businessCoverage{daily: map[int64]bool{}, hourly: map[int64]bool{}}
	for _, d := range days {
		c.daily[d.Unix()] = true
	}
	for _, h := range hours {
		c.hourly[h.Unix()] = true
	}
	return c
}

// hoursFrom lists the UTC hours of [start, end).
func hoursFrom(start, end time.Time) []time.Time {
	var out []time.Time
	for h := start.UTC(); h.Before(end); h = h.Add(time.Hour) {
		out = append(out, h)
	}
	return out
}

// shanghaiDays lists the Asia/Shanghai midnights of the days [start, end).
func shanghaiDays(start, end time.Time) []time.Time {
	var out []time.Time
	for d := start.In(businessShanghai); d.Before(end.In(businessShanghai)); d = d.AddDate(0, 0, 1) {
		y, m, dd := d.Date()
		out = append(out, time.Date(y, m, dd, 0, 0, 0, 0, businessShanghai))
	}
	return out
}

// assertSegments checks the rollup-only planner's contract: ordered,
// non-overlapping segments inside [start, end), each a whole slice of its layer
// (a UTC hour or a Shanghai day). A hole simply has no segment, so the segments
// need not cover the window.
func assertSegments(t *testing.T, segs []businessSegment, start, end time.Time) {
	t.Helper()
	prev := start
	for i, s := range segs {
		require.False(t, s.start.Before(prev), "segment %d starts at %s, before %s", i, s.start, prev)
		require.True(t, s.end.After(s.start), "segment %d is empty", i)
		require.False(t, s.end.After(end), "segment %d ends past the window", i)
		switch s.tier {
		case businessTierHourly:
			require.True(t, s.start.Equal(businessHourFloor(s.start)), "hourly segment %d does not start on a UTC hour", i)
			require.True(t, s.end.Equal(businessHourFloor(s.end)), "hourly segment %d does not end on a UTC hour", i)
		case businessTierDaily:
			require.True(t, businessIsShanghaiMidnight(s.start), "daily segment %d is not on a Shanghai midnight", i)
		}
		prev = s.end
	}
}

func tiersOf(segs []businessSegment) []businessTier {
	out := make([]businessTier, len(segs))
	for i, s := range segs {
		out[i] = s.tier
	}
	return out
}

func TestPlanSegmentsFullDaily(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 3)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(shanghaiDays(start, end), nil)

	segs, err := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily}, tiersOf(segs))
	require.True(t, segs[0].start.Equal(start))
	require.True(t, segs[0].end.Equal(end))
}

func TestPlanSegmentsDailyGapServedHourly(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 3)
	now := end.Add(48 * time.Hour)
	// Day 0 and day 2 are complete days; day 1 has no day row but every hour is
	// complete, so it is served hourly between the two daily segments.
	mid := d.AddDate(0, 0, 1)
	cov := coverageOf(
		[]time.Time{d, d.AddDate(0, 0, 2)},
		hoursFrom(mid, mid.AddDate(0, 0, 1)),
	)

	segs, err := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily, businessTierHourly, businessTierDaily}, tiersOf(segs))
	require.True(t, segs[1].start.Equal(mid), "the hourly layer covers exactly the missing day")
	require.True(t, segs[1].end.Equal(mid.AddDate(0, 0, 1)))
}

func TestPlanSegmentsInnerHourGapHasNoSegment(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 1)
	now := end.Add(48 * time.Hour)
	hours := hoursFrom(start, end)
	// Every hour is complete except 09:00, an inner hole left by a restart.
	var complete []time.Time
	var hole time.Time
	for _, h := range hours {
		if h.Equal(start.Add(9 * time.Hour)) {
			hole = h
			continue
		}
		complete = append(complete, h)
	}
	cov := coverageOf(nil, complete)

	segs, err := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly, businessTierHourly}, tiersOf(segs))
	require.True(t, segs[0].end.Equal(hole), "the hole is not read from usage_logs")
	require.True(t, segs[1].start.Equal(hole.Add(time.Hour)))
	require.True(t, segs[1].end.Equal(end))
}

func TestPlanSegmentsPartialDayStopsAtTheHole(t *testing.T) {
	// A day whose hourly layer is only half complete: no daily row (the writer
	// marked it partial or never finished) and the missing hours are not read.
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 1)
	now := end.Add(48 * time.Hour)
	half := d.Add(12 * time.Hour)
	cov := coverageOf(nil, hoursFrom(start, half))

	segs, err := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
	require.True(t, segs[0].end.Equal(half))
}

func TestPlanSegmentsWindowDelayTailIsTrimmed(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 2)
	// now is 13:15 into day 1; minus the 10m delay the settled hour ends at
	// 13:00, so [13:00, end) is past the watermark and has no segment.
	now := d.AddDate(0, 0, 1).Add(13*time.Hour + 15*time.Minute)
	cov := coverageOf(
		[]time.Time{d},
		hoursFrom(d.AddDate(0, 0, 1), d.AddDate(0, 0, 1).Add(13*time.Hour)),
	)

	segs, err := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily, businessTierHourly}, tiersOf(segs))
	cut := d.AddDate(0, 0, 1).Add(13 * time.Hour)
	require.True(t, segs[1].end.Equal(cut))
}

func TestPlanSegmentsOpenHourIsNotRead(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.Add(2*time.Hour)
	// now is 5 minutes past the second hour: its delay has not elapsed, so its
	// rows have not landed; the first hour, closed 65 minutes ago, is read.
	now := end.Add(5 * time.Minute)
	cov := coverageOf(nil, hoursFrom(start, end))

	segs, err := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
	require.True(t, segs[0].end.Equal(start.Add(time.Hour)), "the hour still inside its delay has no segment")
}

func TestPlanSegmentsUnalignedStartIsUnsupported(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start := d.Add(30 * time.Minute)
	end := d.Add(3 * time.Hour)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(nil, hoursFrom(d.Add(time.Hour), end))

	_, err := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	require.ErrorIs(t, err, ErrRollupWindowUnsupported)
}

func TestPlanSegmentsMicrosecondRangeIsUnsupported(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start := d.Add(10 * time.Microsecond)
	end := d.Add(20 * time.Microsecond)

	_, err := planBusinessSegments(start, end, d.Add(48*time.Hour), businessShanghai, true, businessCoverage{})
	require.ErrorIs(t, err, ErrRollupWindowUnsupported)
}

func TestPlanSegmentsEmptyRange(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	segs, err := planBusinessSegments(d, d, d, businessShanghai, true, businessCoverage{})
	require.NoError(t, err)
	require.Nil(t, segs)
	segs, err = planBusinessSegments(d, d.Add(-time.Hour), d, businessShanghai, true, businessCoverage{})
	require.NoError(t, err)
	require.Nil(t, segs)
}

func TestPlanSegmentsNoCoverageIsEmpty(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	segs, err := planBusinessSegments(d, d.AddDate(0, 0, 1), d.AddDate(0, 0, 2), businessShanghai, true, businessCoverage{})
	require.NoError(t, err)
	require.Empty(t, segs, "no complete slice means no read at all, never usage_logs")
}

func TestPlanSegmentsNoDailyWithoutAllowDaily(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 2)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(shanghaiDays(start, end), hoursFrom(start, end))

	segs, err := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
}

func TestPlanSegmentsNonShanghaiNeverDaily(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	start := time.Date(2026, 3, 1, 9, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 2)
	now := end.Add(48 * time.Hour)
	// The daily rows exist (they are written for Asia/Shanghai days) but a New
	// York window must not read them: only the hourly layer is eligible.
	cov := coverageOf(shanghaiDays(start, end), hoursFrom(start, end))

	segs, err := planBusinessSegments(start, end, now, loc, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
}

func TestPlanSegmentsHalfHourZoneIsUnsupported(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Kolkata") // UTC+05:30
	require.NoError(t, err)
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(nil, hoursFrom(start, end))

	_, err = planBusinessSegments(start, end, now, loc, true, cov)
	require.ErrorIs(t, err, ErrRollupWindowUnsupported,
		"a half-hour offset cannot map a UTC hour slice onto a local hour or day")
}

func TestPlanSegmentsDSTCrossing(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	// 2026-03-08 spring-forward: the local day is 23 hours long.
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	end := time.Date(2026, 3, 9, 0, 0, 0, 0, loc)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(nil, hoursFrom(start, end))

	segs, err := planBusinessSegments(start, end, now, loc, true, cov)
	require.NoError(t, err)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
	require.True(t, segs[0].end.Equal(end))
}

/* ---- the rollup-only window cut ---- */

func TestCutBusinessRollupWindow(t *testing.T) {
	sh := businessShanghai
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, sh)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, sh)
	now := time.Date(2026, 3, 9, 6, 5, 0, 0, time.UTC)
	w, err := BusinessWindowOf(PivotPeriodMonth, start, end, start.AddDate(0, -1, 0), start, now, sh)
	require.NoError(t, err)

	watermark := time.Date(2026, 3, 9, 5, 0, 0, 0, time.UTC)
	got := CutBusinessRollupWindow(w, watermark)
	require.True(t, got.RollupOnly)
	require.True(t, got.EffectiveEnd.Equal(watermark))
	require.True(t, got.IsPartial)
	// The comparison window is the same elapsed stretch of the previous month.
	require.True(t, got.PrevEffectiveEnd.Equal(got.PrevStart.Add(watermark.Sub(start))))
	require.Equal(t, 9, got.ElapsedDays)
	require.NoError(t, got.validate())

	// A finished period keeps its bounds.
	finished, err := BusinessWindowOf(PivotPeriodMonth, start, end, start.AddDate(0, -1, 0), start, end.Add(time.Hour), sh)
	require.NoError(t, err)
	kept := CutBusinessRollupWindow(finished, watermark)
	require.True(t, kept.RollupOnly)
	require.True(t, kept.EffectiveEnd.Equal(end))
	require.True(t, kept.PrevEffectiveEnd.Equal(start))

	// A watermark before the window leaves it empty: a legal first-hour answer.
	empty := CutBusinessRollupWindow(w, start.Add(-48*time.Hour))
	require.True(t, empty.EffectiveEnd.Equal(start))
	require.True(t, empty.PrevEffectiveEnd.Equal(empty.PrevStart))
	require.Zero(t, empty.ElapsedDays)
	require.NoError(t, empty.validate(), "an empty rollup-only window is not an invalid range")

	// The same empty window outside rollup-only mode stays invalid.
	empty.RollupOnly = false
	require.ErrorIs(t, empty.validate(), ErrInvalidRange)
}
