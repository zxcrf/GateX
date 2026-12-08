//go:build integration

package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// A stream the upstream left silent for half an hour (no first token, no
// usage) is part of the latency figures: its TTFT is at least its duration, it
// counts as censored and incomplete, and it does not shrink ISL/OSL.
func TestLatencySummaryCountsStuckStreams(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	e.lput(lrow{user: e.u1, key: e.k1, model: "m-stuck", stream: true, in: 10, out: 20, cost: 0.1, duration: 1100, ttft: 100, at: h1})
	e.lput(lrow{user: e.u1, key: e.k1, model: "m-stuck", stream: true, duration: 1_800_000, at: h1})

	got, err := e.svc.LatencySummary(ctx, dashStart, dashEnd, usage.DashboardFilter{Model: "m-stuck"})
	require.NoError(t, err)
	require.EqualValues(t, 2, got.Requests)
	require.EqualValues(t, 2, got.StreamRequests)
	require.EqualValues(t, 1, got.TTFTCensored)
	require.EqualValues(t, 1, got.Incomplete)
	// TTFT 100 and 1 800 000 (the stuck stream's duration).
	requireStats(t, "ttft", 2, [5]*float64{ptr(900_050), ptr(900_050), ptr(1_620_010), ptr(1_710_005), ptr(1_782_001)}, got.TTFT)
	require.EqualValues(t, 1, got.TPOT.SampleCount, "TPOT covers 1 of 2 streams")

	// The seeded rows: every stream has a first token and usage.
	all, err := e.svc.LatencySummary(ctx, dashStart, dashEnd, usage.DashboardFilter{Model: "m-a"})
	require.NoError(t, err)
	require.EqualValues(t, []int64{2, 2, 0, 0}, []int64{all.Requests, all.StreamRequests, all.TTFTCensored, all.Incomplete})
}

// The per-user TTFT (and the ranking by it) and the TTFT trend follow the same
// rule: a stream without a first token counts with its duration instead of
// dropping out, so the user whose requests hang ranks first, not last.
func TestUserLatencyAndTrendCountStuckStreams(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	f := usage.DashboardFilter{Model: "m-stuck"}
	e.lput(lrow{user: e.u2, key: e.k1, model: "m-stuck", stream: true, in: 10, out: 20, duration: 1100, ttft: 100, at: h1})
	e.lput(lrow{user: e.u3, key: e.k1, model: "m-stuck", stream: true, duration: 600_000, at: h1})

	r := e.rankActive(t, f, usage.RankingQuery{SortBy: "ttft"})
	require.Equal(t, []int64{e.u3, e.u2}, rankIDs(r), "the user whose stream hangs is the slowest")
	require.EqualValues(t, 1, r.Items[0].Latency.TTFTSamples)
	require.InDelta(t, 600_000, *r.Items[0].Latency.TTFTP90, 1e-9)
	require.EqualValues(t, 0, r.Items[0].Latency.TPOTSamples)

	trend, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, usage.GranularityDay, f)
	require.NoError(t, err)
	require.Len(t, trend.Buckets, 1)
	b := trend.Buckets[0]
	require.EqualValues(t, 2, b.TTFTSampleCount)
	require.InDelta(t, 300_050, *b.AverageTTFTMS, 1e-9)
	require.InDelta(t, 540_010, *b.TTFTP90MS, 1e-9, "100 + 0.9 × 599 900")
	require.InDelta(t, 10, *b.PrefillInputAvg, 1e-9, "the prefill mean leaves the stuck stream out")
}

func TestModelProvidersCountStuckStreams(t *testing.T) {
	e := newRulesEnv(t)
	e.lput(lrow{user: e.user, key: e.apiKey, account: e.a, model: "m-y", stream: true, duration: 600_000, at: mpT1.Add(3 * time.Minute)})
	res, err := e.svc.ModelProviders(context.Background(), mpStart, mpEnd, "m-y", usage.GranularityHour)
	require.NoError(t, err)
	require.Len(t, res.Providers, 1)
	p := res.Providers[0]
	require.EqualValues(t, 4, p.Requests)
	require.EqualValues(t, 3, p.UsageRequests)
	require.EqualValues(t, 4, p.StreamRequests)
	require.EqualValues(t, 1, p.TTFTCensored)
	require.EqualValues(t, 1, p.Incomplete)
	fp(t, 350.0/3, p.ISL, "isl over the requests with usage")
	fp(t, 75.0/3, p.OSL, "osl over the requests with usage")
	require.EqualValues(t, 4, p.TTFT.Samples, "the stuck stream is a TTFT sample (its duration)")
	require.EqualValues(t, 2, p.TPOT.Samples)
	// TTFT 100, 200, 300, 600 000: P99 = 300 + 0.97 × 599 700.
	fp(t, 582_009, p.TTFT.P99, "p99 reaches the stuck stream")
}

func TestLiveLatencyMergesInFlight(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	start, end := h1.Add(-time.Minute), h1.Add(30*time.Minute)
	in := usage.InflightValues{TTFT: []float64{60_000, 300}, TTFTCensored: 1, Duration: []float64{60_000, 5_000}, TPOT: []float64{70}}
	got, err := e.svc.LiveLatency(ctx, start, end, usage.DashboardFilter{Model: "m-a"}, in)
	require.NoError(t, err)
	require.EqualValues(t, []int64{2, 2, 0, 0}, []int64{got.CompletedRequests, got.StreamRequests, got.TTFTCensored, got.Incomplete})
	require.Equal(t, 1, got.InFlightTTFTCensored)

	// Finished: A (ttft 100, dur 1100, tpot 50) and B (200, 2200, 40).
	requireStats(t, "completed ttft", 2, [5]*float64{ptr(150), ptr(150), ptr(190), ptr(195), ptr(199)}, got.Completed.TTFT)
	requireStats(t, "completed tpot", 2, [5]*float64{ptr(45), ptr(45), ptr(49), ptr(49.5), ptr(49.9)}, got.Completed.TPOT)
	// With in-flight: TTFT 100, 200, 300, 60000.
	requireStats(t, "ttft", 4, [5]*float64{ptr(15_150), ptr(250), ptr(42_090), ptr(51_045), ptr(58_209)}, got.WithInFlight.TTFT)
	// Duration 1100, 2200, 5000, 60000; TPOT 40, 50, 70.
	requireStats(t, "duration", 4, [5]*float64{ptr(17_075), ptr(3_600), ptr(43_500), ptr(51_750), ptr(58_350)}, got.WithInFlight.Duration)
	requireStats(t, "tpot", 3, [5]*float64{ptr(160.0 / 3), ptr(50), ptr(66), ptr(68), ptr(69.6)}, got.WithInFlight.TPOT)

	// Nothing in flight: both blocks agree.
	none, err := e.svc.LiveLatency(ctx, start, end, usage.DashboardFilter{Model: "m-a"}, usage.InflightValues{})
	require.NoError(t, err)
	require.Equal(t, none.Completed, none.WithInFlight)

	_, err = e.svc.LiveLatency(ctx, start, start.Add(usage.MaxLiveWindow+time.Second), usage.DashboardFilter{}, in)
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
	_, err = e.svc.LiveLatency(ctx, end, start, usage.DashboardFilter{}, in)
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}
