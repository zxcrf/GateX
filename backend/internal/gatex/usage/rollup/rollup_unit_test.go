//go:build unit

package rollup

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The hour and day boundaries a window is clamped to, over a day whose UTC date
// differs from its Asia/Shanghai date.
func TestBucketBoundaries(t *testing.T) {
	at := time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC)
	require.True(t, time.Date(2026, 3, 1, 23, 0, 0, 0, time.UTC).Equal(hourFloor(at)))
	// 23:30 UTC is 07:30 of 3/2 in Asia/Shanghai, whose midnight is 16:00 UTC of
	// 3/1.
	require.True(t, time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC).Equal(shanghaiDayStart(at)))
	require.Equal(t, 0, shanghaiDayStart(at).Hour())
	require.Equal(t, "202603", monthName(at))
}

// The advisory-lock days of a range: ascending, one per UTC date touched.
func TestUTCDaysAscending(t *testing.T) {
	start := time.Date(2026, 3, 1, 22, 0, 0, 0, time.UTC)
	end := time.Date(2026, 3, 3, 2, 0, 0, 0, time.UTC)
	days := utcDays(start, end)
	require.Len(t, days, 3)
	for i := 1; i < len(days); i++ {
		require.True(t, days[i-1].Before(days[i]))
		require.EqualValues(t, 1, epochDay(days[i])-epochDay(days[i-1]))
	}
	// Partial days still count: a range inside one day locks that day only.
	require.Len(t, utcDays(start, start.Add(time.Hour)), 1)
}

// The locks of the two classes are distinct even for the same day, so the day
// pass takes its hour locks and its day locks in one fixed order.
func TestLockClassesAreDistinct(t *testing.T) {
	require.NotEqual(t, hourLockClass, dayLockClass)
	require.NotEqual(t, hourLockClass, bootstrapLockClass)
	require.NotEqual(t, dayLockClass, bootstrapLockClass)
}

// A rebuild validates its boundary before it touches the database: these errors
// come back without a database connection.
func TestRebuildHoursValidation(t *testing.T) {
	s := New(nil, Options{Now: func() time.Time { return time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC) }})
	ctx := context.Background()
	whole := time.Date(2026, 3, 5, 10, 0, 0, 0, time.UTC)

	_, err := s.RebuildHours(ctx, whole.Add(30*time.Minute), whole.Add(time.Hour))
	require.ErrorIs(t, err, ErrMisaligned)
	_, err = s.RebuildHours(ctx, whole, whole)
	require.ErrorIs(t, err, ErrEmptyRange)
	// The hour still being written cannot be rebuilt.
	_, err = s.RebuildHours(ctx, whole.Add(3*time.Hour), whole.Add(4*time.Hour))
	require.ErrorIs(t, err, ErrOpenHour)
	// A day compaction needs Asia/Shanghai midnights and a day before today.
	_, err = s.CompactDays(ctx, whole, whole.Add(24*time.Hour))
	require.ErrorIs(t, err, ErrMisaligned)
	_, err = s.CompactDays(ctx, shanghaiDayStart(whole), shanghaiDayStart(whole).AddDate(0, 0, 2))
	require.ErrorIs(t, err, ErrOpenDay)
	_, err = s.CompactDays(ctx, shanghaiDayStart(whole), shanghaiDayStart(whole))
	require.ErrorIs(t, err, ErrEmptyRange)
}

// Detach only accepts the tables this package owns.
func TestDetachRejectsForeignTables(t *testing.T) {
	s := New(nil, Options{})
	_, err := s.DetachMonth(context.Background(), "usage_logs", time.Now())
	require.ErrorIs(t, err, ErrUnknownTable)
}
