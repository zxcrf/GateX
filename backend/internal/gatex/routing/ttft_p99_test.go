//go:build unit

package routing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTTFTP99ThresholdAndWindow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	makeSamples := func(vals ...float64) []TTFTWindowSample {
		out := make([]TTFTWindowSample, 0, len(vals))
		for i, v := range vals {
			out = append(out, TTFTWindowSample{
				RecordedAtMs: now.Add(-time.Duration(len(vals)-i) * time.Second).UnixMilli(),
				TTFTMs:       v,
			})
		}
		return out
	}

	// Fewer than 10 baseline samples: dynamic threshold does not activate even on 3 slow requests.
	fewSamples := makeSamples(100, 100, 100, 900, 900, 900)
	hFew := AccountHealth{AccountID: 1, Found: true, TTFTWindow: fewSamples}
	_, validFew := TTFTP99Threshold(0, hFew, now)
	require.False(t, validFew)
	require.False(t, TTFTP99Exceeded(0, hFew, now))

	// 10 baseline samples at 100ms -> dynamic threshold = max(150, 100+500) = 600ms.
	base := []float64{100, 100, 100, 100, 100, 100, 100, 100, 100, 100}

	// Minor jitter (150ms, +50%) or a single 700ms spike must NOT trip dynamic overflow.
	hJitter := AccountHealth{AccountID: 1, Found: true, TTFTWindow: makeSamples(append(append([]float64(nil), base...), 150, 150, 150)...)}
	require.False(t, TTFTP99Exceeded(0, hJitter, now))

	hSingleSpike := AccountHealth{AccountID: 1, Found: true, TTFTWindow: makeSamples(append(append([]float64(nil), base...), 100, 100, 700)...)}
	require.False(t, TTFTP99Exceeded(0, hSingleSpike, now))

	// 3 consecutive samples at 700ms (> 600ms) trip dynamic overflow.
	hBreach := AccountHealth{AccountID: 1, Found: true, TTFTWindow: makeSamples(append(append([]float64(nil), base...), 700, 700, 700)...)}
	thresh, valid := TTFTP99Threshold(0, hBreach, now)
	require.True(t, valid)
	require.InDelta(t, 600.0, thresh, 1e-6)
	require.True(t, TTFTP99Exceeded(0, hBreach, now))

	// Configured explicit threshold overrides dynamic P99 (still requires 3 consecutive breaches).
	require.False(t, TTFTP99Exceeded(800, hBreach, now))
	require.True(t, TTFTP99Exceeded(500, hBreach, now))
	require.False(t, TTFTP99Exceeded(500, hSingleSpike, now))

	// After 3 minutes (> 2m freshness), sample ages out -> enters half-open probe state.
	later := now.Add(3 * time.Minute)
	require.False(t, TTFTP99Exceeded(0, hBreach, later))
	require.True(t, TTFTP99HalfOpen(0, hBreach, later))
}

func TestEvaluateTTFTP99_PrimaryOverflowAndHalfOpen(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	// EvaluateTTFTP99 is region-agnostic and evaluates whichever primary candidates are passed
	// (e.g. mixed internal + external, all internal, or all external).
	cands := []Candidate{
		{AccountID: 1, Priority: 1}, // internal primary
		{AccountID: 2, Priority: 1}, // external primary
	}
	providers := map[int64]ProviderAttr{
		1: {AccountID: 1, Region: RegionInternal, TTFTP99ThresholdMs: 500},
		2: {AccountID: 2, Region: RegionExternal, TTFTP99ThresholdMs: 500},
	}

	burst := func(ms float64) []TTFTWindowSample {
		return []TTFTWindowSample{
			{RecordedAtMs: now.Add(-30 * time.Second).UnixMilli(), TTFTMs: ms},
			{RecordedAtMs: now.Add(-20 * time.Second).UnixMilli(), TTFTMs: ms},
			{RecordedAtMs: now.Add(-10 * time.Second).UnixMilli(), TTFTMs: ms},
		}
	}

	// Case 1: Only primary account 1 exceeds (3 consecutive) -> OverflowToFallback=false, exclude 1, keep 2.
	health := map[int64]AccountHealth{
		1: {AccountID: 1, Found: true, TTFTWindow: burst(900)},
		2: {AccountID: 2, Found: true, TTFTWindow: burst(200)},
	}
	d := EvaluateTTFTP99(cands, providers, health, true, NewProbeLeaseManager(), now)
	require.False(t, d.OverflowToFallback)
	require.Contains(t, d.ExcludedIDs, int64(1))
	require.NotContains(t, d.ExcludedIDs, int64(2))

	// Case 2: Both primary accounts exceed -> OverflowToFallback=true, RescuePrimaryIDs=[1,2].
	health[2] = AccountHealth{AccountID: 2, Found: true, TTFTWindow: burst(800)}
	d = EvaluateTTFTP99(cands, providers, health, true, NewProbeLeaseManager(), now)
	require.True(t, d.OverflowToFallback)
	require.ElementsMatch(t, []int64{1, 2}, d.RescuePrimaryIDs)

	// Case 3: 3 minutes later (> 2m freshness) -> half-open admits ONE probe request per primary, blocks concurrent second.
	probes := NewProbeLeaseManager()
	later := now.Add(3 * time.Minute)
	d1 := EvaluateTTFTP99(cands, providers, health, true, probes, later)
	require.False(t, d1.OverflowToFallback)
	require.ElementsMatch(t, []int64{1, 2}, d1.ProbeClaimedIDs)

	// Second concurrent request sees leases busy -> excludes both & overflows to fallback.
	d2 := EvaluateTTFTP99(cands, providers, health, true, probes, later.Add(time.Second))
	require.True(t, d2.OverflowToFallback)

	// Case 4: Redis outage (healthReadable=false) fails open inside primary pool (no blind overflow).
	dFail := EvaluateTTFTP99(cands, providers, nil, false, probes, now)
	require.False(t, dFail.OverflowToFallback)
	require.Empty(t, dFail.ExcludedIDs)
}
