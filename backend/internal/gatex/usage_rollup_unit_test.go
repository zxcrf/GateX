//go:build unit

package gatex

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
)

// The hourly window of a closed trigger: the hour that just closed plus the two
// before it (allowed lateness), clamped to today's Asia/Shanghai midnight.
func TestUsageHourlyWindow(t *testing.T) {
	// 21:15 in Asia/Shanghai on 2026-03-02; today started at 16:00 UTC of 3/1.
	now := time.Date(2026, 3, 2, 13, 15, 0, 0, time.UTC)
	cases := []struct {
		name      string
		win       jobs.Window
		wantStart time.Time
		wantEnd   time.Time
		wantOK    bool
	}{
		{
			name:      "the closed hour plus its two predecessors",
			win:       jobs.Window{Start: time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 2, 13, 0, 0, 0, time.UTC)},
			wantStart: time.Date(2026, 3, 2, 10, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 3, 2, 13, 0, 0, 0, time.UTC),
			wantOK:    true,
		},
		{
			name:      "a lookback never reaches back into yesterday",
			win:       jobs.Window{Start: time.Date(2026, 3, 1, 17, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC)},
			wantStart: time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC),
			wantEnd:   time.Date(2026, 3, 1, 18, 0, 0, 0, time.UTC),
			wantOK:    true,
		},
		{
			name:   "an hour that belongs to yesterday is the daily reconcile's",
			win:    jobs.Window{Start: time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC), End: time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC)},
			wantOK: false,
		},
		{
			name:   "a multi-day outage window is skipped entirely",
			win:    jobs.Window{Start: time.Date(2026, 2, 28, 3, 0, 0, 0, time.UTC), End: time.Date(2026, 2, 28, 4, 0, 0, 0, time.UTC)},
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, ok := usageHourlyWindow(tc.win, now)
			require.Equal(t, tc.wantOK, ok)
			if !tc.wantOK {
				return
			}
			require.True(t, tc.wantStart.Equal(start), "start %s", start)
			require.True(t, tc.wantEnd.Equal(end), "end %s", end)
		})
	}
}

// The daily window is the day that just closed, never today.
func TestUsageDailyWindow(t *testing.T) {
	// 00:20 on 2026-03-03 in Asia/Shanghai.
	now := time.Date(2026, 3, 2, 16, 20, 0, 0, time.UTC)
	win := jobs.Window{
		Start: time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 3, 2, 16, 0, 0, 0, time.UTC),
	}
	start, end, ok := usageDailyWindow(win, now)
	require.True(t, ok)
	require.True(t, time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC).Equal(start), "yesterday")
	require.True(t, time.Date(2026, 3, 2, 16, 0, 0, 0, time.UTC).Equal(end), "today's midnight")

	// A window that ends in the future is clamped to today rather than skipped.
	future := jobs.Window{End: time.Date(2026, 3, 5, 16, 0, 0, 0, time.UTC)}
	start, end, ok = usageDailyWindow(future, now)
	require.True(t, ok)
	require.True(t, end.Equal(time.Date(2026, 3, 2, 16, 0, 0, 0, time.UTC)))
	require.True(t, start.Equal(time.Date(2026, 3, 1, 16, 0, 0, 0, time.UTC)))
}
