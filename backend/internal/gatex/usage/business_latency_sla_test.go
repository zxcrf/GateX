//go:build integration

// The ratio-based latency SLI (#199) over the real read path: the summary's
// fast/slow rates equal the raw read when the rollup carries the two bucket
// counters, read as null when a slice predates gatex_0056 (samples counted, no
// bucket), and are filled again by rebuilding that slice.
package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBusinessRollupLatencySLA(t *testing.T) {
	e := newEnv(t)
	sh := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	dayStart := shanghaiMidnight(t, 2026, 3, 7)
	at := func(hour int) time.Time { return dayStart.Add(time.Duration(hour) * time.Hour) }
	// Two streams: one 300 ms (fast), one 4000 ms (slow), each a TTFT sample.
	e.bizReportRow(ann.NativeUserID, key, "m-a", "r-fast", 300, [4]int{10, 5, 0, 0}, 0, 900, true, at(10))
	e.bizReportRow(ann.NativeUserID, key, "m-a", "r-slow", 4000, [4]int{20, 8, 0, 0}, 0, 5000, true, at(11))
	// A non-streamed call: no TTFT sample, so neither bucket moves.
	e.bizReportRow(ann.NativeUserID, key, "m-a", nil, nil, [4]int{1, 0, 0, 0}, 0, 700, false, at(12))

	pin := time.Date(2026, 3, 9, 6, 5, 0, 0, time.UTC)
	e.svc.SetNowForTest(func() time.Time { return pin })
	window := bizWindow(sh, dayStart, dayStart.AddDate(0, 0, 1))

	e.svc.SetUsageRollupEnabled(false)
	raw, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), window)
	require.NoError(t, err)
	require.EqualValues(t, 2, raw.Totals.TTFTSamples)
	require.InDelta(t, 0.5, *raw.Totals.TTFTFastRate, 1e-9)
	require.InDelta(t, 0.5, *raw.Totals.TTFTSlowRate, 1e-9)

	e.bizBuildRollup(pin, dayStart.UTC(), dayStart.AddDate(0, 0, 1).UTC(), dayStart, dayStart.AddDate(0, 0, 1))
	e.svc.SetUsageRollupEnabled(true)
	sum, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), window)
	require.NoError(t, err)
	require.Equal(t, raw.Totals, sum.Totals, "the summary reads the rollup's own buckets")

	// A slice written before gatex_0056: samples counted, no bucket counter.
	_, err = e.db.Exec(`UPDATE gatex_usage_daily SET ttft_le_1000_count = 0, ttft_gt_3000_count = 0
WHERE bucket_day = $1`, dayStart)
	require.NoError(t, err)
	notBackfilled, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), window)
	require.NoError(t, err)
	require.EqualValues(t, 2, notBackfilled.Totals.TTFTSamples)
	require.InDelta(t, 2150, *notBackfilled.Totals.TTFTMs, 1e-9, "the mean is still the stored sum")
	require.Nil(t, notBackfilled.Totals.TTFTFastRate, "an unbackfilled slice is unknown, never 0%")
	require.Nil(t, notBackfilled.Totals.TTFTSlowRate)

	// Rebuilding the day fills the counters back.
	e.bizBuildRollup(pin, dayStart.UTC(), dayStart.UTC(), dayStart, dayStart.AddDate(0, 0, 1))
	backfilled, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), window)
	require.NoError(t, err)
	require.InDelta(t, 0.5, *backfilled.Totals.TTFTFastRate, 1e-9)
	require.InDelta(t, 0.5, *backfilled.Totals.TTFTSlowRate, 1e-9)

	// A window without a sample answers null on both sides, never 0%.
	empty := bizWindow(sh, dayStart.AddDate(0, 0, 1), dayStart.AddDate(0, 0, 2))
	e.bizBuildRollup(pin, dayStart.AddDate(0, 0, 1).UTC(), dayStart.AddDate(0, 0, 2).UTC(),
		dayStart.AddDate(0, 0, 1), dayStart.AddDate(0, 0, 2))
	none, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), empty)
	require.NoError(t, err)
	require.Zero(t, none.Totals.TTFTSamples)
	require.Nil(t, none.Totals.TTFTFastRate)
	require.Nil(t, none.Totals.TTFTSlowRate)
}
