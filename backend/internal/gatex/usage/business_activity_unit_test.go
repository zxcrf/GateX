//go:build unit

package usage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestBusinessActivityBucketFoldsHours pins the daily experience figures of the
// activity series (#196): a day's TTFT is the mean of its own samples folded from
// the hour buckets (never a percentile), and its throughput is the token-weighted
// decode rate of the same hours.
func TestBusinessActivityBucketFoldsHours(t *testing.T) {
	res := &BusinessActivityResult{Weekdays: make([]BusinessWeekday, 7), Hours: make([]BusinessHour, 24)}
	b := newBusinessActivityBucket(res, map[string]*BusinessDaily{})
	day := func(hour, minute int) time.Time { return time.Date(2026, 3, 7, hour, minute, 0, 0, time.UTC) }

	b.add(day(9, 0), 2, 300, 0.5, 200, 100, businessMetrics{ttftSumMs: 1200, ttftSamples: 2, decodeTokens: 100, decodeMs: 1000})
	b.add(day(10, 0), 1, 150, 0.25, 100, 50, businessMetrics{ttftSumMs: 900, ttftSamples: 1, decodeTokens: 50, decodeMs: 500})

	d := b.byDate["2026-03-07"]
	require.NotNil(t, d)
	require.EqualValues(t, 3, d.Requests)
	require.EqualValues(t, 450, d.TotalTokens)
	require.InDelta(t, 0.75, d.Cost, 1e-9)
	require.EqualValues(t, 300, d.PromptTokens)
	require.EqualValues(t, 150, d.OutputTokens)
	require.EqualValues(t, 3, d.TTFTSamples)
	require.InDelta(t, 700, *d.TTFTMs, 1e-9, "600 + 600 + 900 over three samples, not the middle one")
	require.InDelta(t, 100, *d.OutputTPS, 1e-9, "150 tokens over 1.5 s of decoding")

	// The weekday and hour distributions take the same buckets.
	require.EqualValues(t, 3, res.Weekdays[5].Requests, "2026-03-07 is a Saturday")
	require.EqualValues(t, 2, res.Hours[9].Requests)
	require.EqualValues(t, 1, res.Hours[10].Requests)

	// A bucket with no sample says nothing rather than zero: the day's figures of
	// the earlier hours stand.
	b.add(day(11, 0), 0, 0, 0, 0, 0, businessMetrics{})
	require.EqualValues(t, 3, b.byDate["2026-03-07"].TTFTSamples)
	require.InDelta(t, 700, *b.byDate["2026-03-07"].TTFTMs, 1e-9)
}
