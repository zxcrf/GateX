//go:build unit

package usage

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	return loc
}

func TestCheckGranularityLimits(t *testing.T) {
	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	require.NoError(t, CheckGranularity(GranularityMinute, start, start.Add(MaxMinuteRange)))
	require.ErrorIs(t, CheckGranularity(GranularityMinute, start, start.Add(MaxMinuteRange+time.Second)), ErrMinuteRangeTooLarge)
	require.NoError(t, CheckGranularity(GranularityHour, start, start.Add(MaxHourlyRange)))
	require.ErrorIs(t, CheckGranularity(GranularityHour, start, start.Add(MaxHourlyRange+time.Second)), ErrHourlyRangeTooLarge)
	require.NoError(t, CheckGranularity(GranularityDay, start, start.Add(MaxRange)))
	for _, g := range []string{"", "week", "Minute", "second"} {
		err := CheckGranularity(g, start, start.Add(time.Hour))
		require.True(t, errors.Is(err, ErrInvalidGranularity), "%q: %v", g, err)
	}
	f, err := granularityFormat(GranularityMinute, start, start.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "YYYY-MM-DD HH24:MI", f)
	_, err = granularityFormat(GranularityMinute, start, start.Add(25*time.Hour))
	require.ErrorIs(t, err, ErrMinuteRangeTooLarge)
}

func TestBucketKeysInMinute(t *testing.T) {
	// Every minute of the range, in the zone, the end exclusive; the first is the
	// minute the start falls in.
	sh := mustLoc(t, "Asia/Shanghai")
	start := time.Date(2026, 11, 20, 14, 58, 30, 0, sh)
	require.Equal(t, []string{"2026-11-20 14:58", "2026-11-20 14:59", "2026-11-20 15:00", "2026-11-20 15:01"},
		BucketKeysIn(sh, start, time.Date(2026, 11, 20, 15, 2, 0, 0, sh), GranularityMinute))

	// A whole day is 1440 minutes, from midnight to 23:59.
	day := BucketKeysIn(sh, time.Date(2026, 11, 20, 0, 0, 0, 0, sh), time.Date(2026, 11, 21, 0, 0, 0, 0, sh), GranularityMinute)
	require.Len(t, day, 1440)
	require.Equal(t, "2026-11-20 00:00", day[0])
	require.Equal(t, "2026-11-20 23:59", day[1439])

	// A half-hour zone: 10:00 UTC is 15:30 in Kolkata, by the minute and by the hour.
	in := mustLoc(t, "Asia/Kolkata")
	u := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	require.Equal(t, []string{"2026-11-20 15:30", "2026-11-20 15:31", "2026-11-20 15:32"}, BucketKeysIn(in, u, u.Add(3*time.Minute), GranularityMinute))
	require.Equal(t, []string{"2026-11-20 15:00", "2026-11-20 16:00"}, BucketKeysIn(in, u, u.Add(time.Hour), GranularityHour))
	// The same instants keyed in UTC.
	require.Equal(t, []string{"2026-11-20 10:00", "2026-11-20 10:01"}, BucketKeysIn(time.UTC, u, u.Add(2*time.Minute), GranularityMinute))
	require.Empty(t, BucketKeysIn(in, u, u.Add(time.Hour), "week"))
}

func TestBucketKeysInMinuteAcrossClockChanges(t *testing.T) {
	la := mustLoc(t, "America/Los_Angeles")
	// Clocks set back at 02:00 PDT on 2026-11-01: 01:00-01:59 happens twice. The
	// database keys both passes alike, so the grid has each key once, in order.
	start := time.Date(2026, 11, 1, 0, 58, 0, 0, la) // PDT
	end := start.Add(2*time.Hour + 3*time.Minute)    // 02:01 PST
	keys := BucketKeysIn(la, start, end, GranularityMinute)
	require.Len(t, keys, 2+60+1, "00:58, 00:59, 01:00-01:59 once, 02:00")
	require.Equal(t, "2026-11-01 00:58", keys[0])
	require.Equal(t, "2026-11-01 01:59", keys[61])
	require.Equal(t, "2026-11-01 02:00", keys[62])
	seen := map[string]bool{}
	for _, k := range keys {
		require.False(t, seen[k], "%s twice", k)
		seen[k] = true
	}
	// The team trend's minutes are instants: the repeated hour is 60 more buckets.
	require.Len(t, bucketStarts(start, end, GranularityMinute, la), 2+60+60+1)

	// Clocks set forward at 02:00 PST on 2026-03-08: 02:00-02:59 never happens.
	spring := time.Date(2026, 3, 8, 1, 58, 0, 0, la)
	require.Equal(t, []string{"2026-03-08 01:58", "2026-03-08 01:59", "2026-03-08 03:00", "2026-03-08 03:01"},
		BucketKeysIn(la, spring, spring.Add(4*time.Minute), GranularityMinute))
	require.Len(t, bucketStarts(spring, spring.Add(4*time.Minute), GranularityMinute, la), 4)
}

func TestBucketKeysInHourAndDayUnchanged(t *testing.T) {
	la := mustLoc(t, "America/Los_Angeles")
	// The 25-hour day: 01:00 once by the hour, the day once.
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, la)
	end := time.Date(2026, 11, 2, 0, 0, 0, 0, la)
	hours := BucketKeysIn(la, start, end, GranularityHour)
	require.Len(t, hours, 24)
	for i, k := range hours {
		require.Equal(t, fmt.Sprintf("2026-11-01 %02d:00", i), k)
	}
	require.Equal(t, []string{"2026-11-01"}, BucketKeysIn(la, start, end, GranularityDay))
	// A day bucket starts at the midnight before the start.
	require.Equal(t, []string{"2026-11-01", "2026-11-02"}, BucketKeysIn(la, start.Add(15*time.Hour), end.Add(time.Hour), GranularityDay))
}
