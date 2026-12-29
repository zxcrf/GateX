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

// assertSegments checks the planner's contract: contiguous, non-overlapping,
// covering [start, end) exactly, whole slices on the summary layers.
func assertSegments(t *testing.T, segs []businessSegment, start, end time.Time) {
	t.Helper()
	if !end.After(start) {
		require.Empty(t, segs)
		return
	}
	require.NotEmpty(t, segs)
	prev := start
	for i, s := range segs {
		require.True(t, s.start.Equal(prev), "segment %d starts at %s, want %s", i, s.start, prev)
		require.True(t, s.end.After(s.start), "segment %d is empty", i)
		switch s.tier {
		case businessTierHourly:
			require.True(t, s.start.Equal(businessHourFloor(s.start)), "hourly segment %d is not on a UTC hour", i)
		case businessTierDaily:
			require.True(t, businessIsShanghaiMidnight(s.start), "daily segment %d is not on a Shanghai midnight", i)
		}
		prev = s.end
	}
	require.True(t, prev.Equal(end), "segments end at %s, want %s", prev, end)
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

	segs := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily}, tiersOf(segs))
	require.True(t, segs[0].start.Equal(start))
	require.True(t, segs[0].end.Equal(end))
}

func TestPlanSegmentsDailyHourlyRawGap(t *testing.T) {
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

	segs := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily, businessTierHourly, businessTierDaily}, tiersOf(segs))
	require.True(t, segs[1].start.Equal(mid), "the hourly layer covers exactly the missing day")
	require.True(t, segs[1].end.Equal(mid.AddDate(0, 0, 1)))
}

func TestPlanSegmentsInnerHourGapFallsBackToRaw(t *testing.T) {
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

	segs := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly, businessTierRaw, businessTierHourly}, tiersOf(segs))
	require.True(t, segs[1].start.Equal(hole))
	require.True(t, segs[1].end.Equal(hole.Add(time.Hour)))
	require.True(t, segs[0].start.Equal(start))
	require.True(t, segs[0].end.Equal(hole), "adjacent complete hours merge into one hourly segment")
}

func TestPlanSegmentsPartialDayFallsBack(t *testing.T) {
	// A day whose hourly layer is only half complete: no daily row (the writer
	// marked it partial or never finished) and the missing hours are raw.
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 1)
	now := end.Add(48 * time.Hour)
	half := d.Add(12 * time.Hour)
	cov := coverageOf(nil, hoursFrom(start, half))

	segs := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly, businessTierRaw}, tiersOf(segs))
	require.True(t, segs[0].end.Equal(half))
}

func TestPlanSegmentsWindowDelayTailIsRaw(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 2)
	// now is 13:15 into day 1; minus the 10m delay the settled hour ends at
	// 13:00, so [13:00, end) is raw.
	now := d.AddDate(0, 0, 1).Add(13*time.Hour + 15*time.Minute)
	cov := coverageOf(
		[]time.Time{d},
		hoursFrom(d.AddDate(0, 0, 1), d.AddDate(0, 0, 1).Add(13*time.Hour)),
	)

	segs := planBusinessSegments(start, end, now, businessShanghai, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierDaily, businessTierHourly, businessTierRaw}, tiersOf(segs))
	cut := d.AddDate(0, 0, 1).Add(13 * time.Hour)
	require.True(t, segs[2].start.Equal(cut))
	require.True(t, segs[2].end.Equal(end))
}

func TestPlanSegmentsOpenHourIsRawEvenWithCoverage(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.Add(2*time.Hour)
	// now is 5 minutes past the second hour: its delay has not elapsed, so the
	// hourly row the writer left for it must still be read raw; the first hour,
	// closed 65 minutes ago, is trusted from the hourly layer.
	now := end.Add(5 * time.Minute)
	cov := coverageOf(nil, hoursFrom(start, end))

	segs := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly, businessTierRaw}, tiersOf(segs))
	require.True(t, segs[1].start.Equal(start.Add(time.Hour)), "the hour still inside its delay is raw")
}

func TestPlanSegmentsUnalignedStartPrefixIsRaw(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start := d.Add(30 * time.Minute)
	end := d.Add(3 * time.Hour)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(nil, hoursFrom(d.Add(time.Hour), end))

	segs := planBusinessSegments(start, end, now, businessShanghai, false, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierRaw, businessTierHourly}, tiersOf(segs))
	require.True(t, segs[0].start.Equal(start))
	require.True(t, segs[0].end.Equal(d.Add(time.Hour)), "the unaligned prefix is raw")
}

func TestPlanSegmentsMicrosecondRange(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start := d.Add(10 * time.Microsecond)
	end := d.Add(20 * time.Microsecond)
	now := d.Add(48 * time.Hour)

	segs := planBusinessSegments(start, end, now, businessShanghai, true, businessCoverage{})
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierRaw}, tiersOf(segs))
}

func TestPlanSegmentsEmptyRange(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	require.Nil(t, planBusinessSegments(d, d, d, businessShanghai, true, businessCoverage{}))
	require.Nil(t, planBusinessSegments(d, d.Add(-time.Hour), d, businessShanghai, true, businessCoverage{}))
}

func TestPlanSegmentsNoDailyWithoutAllowDaily(t *testing.T) {
	d := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	start, end := d, d.AddDate(0, 0, 2)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(shanghaiDays(start, end), hoursFrom(start, end))

	segs := planBusinessSegments(start, end, now, businessShanghai, false, cov)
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

	segs := planBusinessSegments(start, end, now, loc, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
}

func TestPlanSegmentsHalfHourZoneIsRaw(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Kolkata") // UTC+05:30
	require.NoError(t, err)
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	now := end.Add(48 * time.Hour)
	cov := coverageOf(nil, hoursFrom(start, end))

	segs := planBusinessSegments(start, end, now, loc, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierRaw}, tiersOf(segs),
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

	segs := planBusinessSegments(start, end, now, loc, true, cov)
	assertSegments(t, segs, start, end)
	require.Equal(t, []businessTier{businessTierHourly}, tiersOf(segs))
}
