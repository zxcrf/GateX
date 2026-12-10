//go:build unit

package qos

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestComputeRawCapacity_ThreeTiersAndHealthFilter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	future := now.Add(5 * time.Minute)
	past := now.Add(-5 * time.Minute)

	// Tier 3: sum healthy bounded primary sources; exclude error/disabled/circuit-broken.
	m := &ModelSnapshot{
		ID:   1,
		Code: "deepseek-r1",
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 1, Status: "active", Schedulable: true, Concurrency: 20},
			{AccountID: 2, Status: "active", Schedulable: true, Concurrency: 30, RateLimitResetAt: &past},
			{AccountID: 3, Status: "error", Schedulable: true, Concurrency: 50},
			{AccountID: 4, Status: "active", Schedulable: false, Concurrency: 50},
			{AccountID: 5, Status: "active", Schedulable: true, Concurrency: 50, OverloadUntil: &future},
			{AccountID: 6, Status: "active", Schedulable: true, Concurrency: 50, TempUnschedulableUntil: &future},
		},
	}
	cm, pt, srcs := m.ComputeRawCapacity(now)
	require.Equal(t, 50, cm)
	require.False(t, pt)
	require.Len(t, srcs, 6)
	require.True(t, srcs[0].Counted)
	require.True(t, srcs[1].Counted)
	require.False(t, srcs[2].Counted)
	require.False(t, srcs[3].Counted)
	require.False(t, srcs[4].Counted)
	require.False(t, srcs[5].Counted)

	// Tier 2: healthy primary with concurrency=0 enters passthrough unless CappedCM > 0.
	m.PrimarySources = append(m.PrimarySources, ModelPrimarySourceState{
		AccountID: 7, Status: "active", Schedulable: true, Concurrency: 0,
	})
	cm, pt, srcs = m.ComputeRawCapacity(now)
	require.Equal(t, 0, cm)
	require.True(t, pt)
	require.True(t, srcs[6].Counted)

	// Unhealthy unlimited source does not trigger passthrough.
	m.PrimarySources[len(m.PrimarySources)-1].Schedulable = false
	cm, pt, srcs = m.ComputeRawCapacity(now)
	require.Equal(t, 50, cm)
	require.False(t, pt)
	require.False(t, srcs[6].Counted)

	// CappedCM caps finite sum down (min(CappedCM, healthySum)) and never invents capacity.
	m2 := &ModelSnapshot{
		ID:       2,
		Code:     "capped-model",
		CappedCM: 10,
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 1, Status: "active", Schedulable: true, Concurrency: 6},
			{AccountID: 2, Status: "active", Schedulable: true, Concurrency: 6},
		},
	}
	cm, pt, _ = m2.ComputeRawCapacity(now)
	require.Equal(t, 10, cm)
	require.False(t, pt)

	// One node becomes unhealthy -> sum (6) < CappedCM (10) -> drops to 6.
	m2.PrimarySources[1].Status = "error"
	cm, pt, _ = m2.ComputeRawCapacity(now)
	require.Equal(t, 6, cm)
	require.False(t, pt)

	// All primary sources unhealthy -> capacity is 0 even with CappedCM > 0.
	m2.PrimarySources[0].Schedulable = false
	cm, pt, _ = m2.ComputeRawCapacity(now)
	require.Equal(t, 0, cm)
	require.False(t, pt)

	// Tier 1 with unlimited healthy source: CappedCM > 0 overrides passthrough.
	m.PrimarySources[len(m.PrimarySources)-1].Schedulable = true
	m.CappedCM = 40
	cm, pt, _ = m.ComputeRawCapacity(now)
	require.Equal(t, 40, cm)
	require.False(t, pt)
}

func TestCapacityTracker_ImmediateDecreaseAnd30sUpwardDebounce(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := NewCapacityTracker(30*time.Second, func() time.Time { return now })

	// Initial observation commits immediately.
	res := tr.Evaluate("deepseek-r1", 100, false)
	require.True(t, res.Changed)
	require.Equal(t, 100, res.EffectiveCM)
	require.False(t, res.DebouncePending)

	// Decrease (100 -> 60) applies immediately for safety.
	now = now.Add(time.Second)
	res = tr.Evaluate("deepseek-r1", 60, false)
	require.True(t, res.Changed)
	require.Equal(t, 60, res.EffectiveCM)
	require.False(t, res.DebouncePending)

	// Upward recovery (60 -> 100) holds at 60 until stable for 30s.
	now = now.Add(time.Second)
	res = tr.Evaluate("deepseek-r1", 100, false)
	require.False(t, res.Changed)
	require.Equal(t, 60, res.EffectiveCM)
	require.True(t, res.DebouncePending)

	now = now.Add(29 * time.Second)
	res = tr.Evaluate("deepseek-r1", 100, false)
	require.False(t, res.Changed)
	require.Equal(t, 60, res.EffectiveCM)
	require.True(t, res.DebouncePending)

	// Brief flap down to 60 resets the timer.
	res = tr.Evaluate("deepseek-r1", 60, false)
	require.False(t, res.Changed)
	require.False(t, res.DebouncePending)

	// Re-start upward recovery and sustain 30s continuously.
	now = now.Add(1 * time.Second)
	res = tr.Evaluate("deepseek-r1", 100, false)
	require.False(t, res.Changed)
	require.True(t, res.DebouncePending)

	now = now.Add(30 * time.Second)
	res = tr.Evaluate("deepseek-r1", 100, false)
	require.True(t, res.Changed)
	require.Equal(t, 100, res.EffectiveCM)
	require.False(t, res.DebouncePending)

	// Upward transition to passthrough also debounces 30s; downward transition out
	// of passthrough is immediate.
	res = tr.Evaluate("deepseek-r1", 0, true)
	require.False(t, res.Changed)
	require.True(t, res.DebouncePending)
	require.False(t, res.Passthrough)

	now = now.Add(30 * time.Second)
	res = tr.Evaluate("deepseek-r1", 0, true)
	require.True(t, res.Changed)
	require.True(t, res.Passthrough)

	// Sudden drop from passthrough back to finite capacity 40 takes effect at once.
	now = now.Add(time.Second)
	res = tr.Evaluate("deepseek-r1", 40, false)
	require.True(t, res.Changed)
	require.False(t, res.Passthrough)
	require.Equal(t, 40, res.EffectiveCM)
}

func TestCapacityTracker_ZeroRevivalImmediateAndStagedUpwardNoReset(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := NewCapacityTracker(30*time.Second, func() time.Time { return now })

	// 1. 50 -> 0 immediate drop, then 0 -> 25 revives immediately (no 30s lockout).
	res := tr.Evaluate("m1", 50, false)
	require.True(t, res.Changed)

	now = now.Add(time.Second)
	res = tr.Evaluate("m1", 0, false)
	require.True(t, res.Changed)
	require.Equal(t, 0, res.EffectiveCM)

	now = now.Add(time.Second)
	res = tr.Evaluate("m1", 25, false)
	require.True(t, res.Changed)
	require.Equal(t, 25, res.EffectiveCM)
	require.False(t, res.DebouncePending)

	// Non-zero further expansion 25 -> 50 still obeys 30s debounce.
	now = now.Add(time.Second)
	res = tr.Evaluate("m1", 50, false)
	require.False(t, res.Changed)
	require.Equal(t, 25, res.EffectiveCM)
	require.True(t, res.DebouncePending)

	// 2. Staged upward expansion 10 -> 25 (t=0) -> 50 (t=20s) must NOT reset timer:
	// commits 25 at t=30s (continuing debounce for 50), then commits 50 at t=60s.
	tr.Evaluate("m2", 10, false)
	res = tr.Evaluate("m2", 25, false)
	require.False(t, res.Changed)
	require.True(t, res.DebouncePending)

	now = now.Add(20 * time.Second)
	res = tr.Evaluate("m2", 50, false)
	require.False(t, res.Changed)
	require.Equal(t, 10, res.EffectiveCM)
	require.True(t, res.DebouncePending)

	now = now.Add(10 * time.Second) // t=30s from first increase
	res = tr.Evaluate("m2", 50, false)
	require.True(t, res.Changed)
	require.Equal(t, 25, res.EffectiveCM)
	require.True(t, res.DebouncePending)

	now = now.Add(30 * time.Second) // t=60s
	res = tr.Evaluate("m2", 50, false)
	require.True(t, res.Changed)
	require.Equal(t, 50, res.EffectiveCM)
	require.False(t, res.DebouncePending)

	// 3. Partial pullback 10 -> 50 (t=0) -> 30 (t=20s) keeps original timer and commits 30 at t=30s.
	tr.Evaluate("m3", 10, false)
	tr.Evaluate("m3", 50, false)
	now = now.Add(20 * time.Second)
	res = tr.Evaluate("m3", 30, false)
	require.False(t, res.Changed)
	require.True(t, res.DebouncePending)

	now = now.Add(10 * time.Second)
	res = tr.Evaluate("m3", 30, false)
	require.True(t, res.Changed)
	require.Equal(t, 30, res.EffectiveCM)
	require.False(t, res.DebouncePending)
}

func TestComputeRawCapacity_ModelRateLimits(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	future := now.Add(10 * time.Minute).Format(time.RFC3339)
	past := now.Add(-10 * time.Minute).Format(time.RFC3339)

	// parseModelRateLimits handles empty, {}, malformed JSON, object entries, and bare RFC3339 strings.
	require.Nil(t, parseModelRateLimits(nil))
	require.Nil(t, parseModelRateLimits([]byte("{}")))
	require.Nil(t, parseModelRateLimits([]byte("not-json")))
	parsed := parseModelRateLimits([]byte(`{
		"DeepSeek-R1": {"rate_limit_reset_at": "` + future + `"},
		"Expired-Model": {"rate_limit_reset_at": "` + past + `"},
		"Bare-Scope": "` + future + `",
		"Bad-Entry": {"rate_limit_reset_at": "invalid-time"}
	}`))
	require.Len(t, parsed, 3)
	require.True(t, now.Before(parsed["deepseek-r1"]))
	require.False(t, now.Before(parsed["expired-model"]))
	require.True(t, now.Before(parsed["bare-scope"]))

	// Model A's upstream_model is rate-limited on Account 1, while Account 2 remains healthy.
	modelA := &ModelSnapshot{
		ID:   1,
		Code: "model-a",
		PrimarySources: []ModelPrimarySourceState{
			{
				AccountID:       1,
				UpstreamModel:   "DeepSeek-R1",
				Status:          "active",
				Schedulable:     true,
				Concurrency:     100,
				ModelRateLimits: parsed,
			},
			{
				AccountID:     2,
				UpstreamModel: "DeepSeek-R1",
				Status:        "active",
				Schedulable:   true,
				Concurrency:   50,
			},
		},
	}
	cm, pt, srcs := modelA.ComputeRawCapacity(now)
	require.Equal(t, 50, cm)
	require.False(t, pt)
	require.Len(t, srcs, 2)
	require.False(t, srcs[0].Counted)
	require.Equal(t, "unschedulable", srcs[0].Health)
	require.True(t, srcs[1].Counted)
	require.Equal(t, "healthy", srcs[1].Health)

	// Model B sharing Account 1 with a different (or expired) upstream_model stays healthy.
	modelB := &ModelSnapshot{
		ID:   2,
		Code: "model-b",
		PrimarySources: []ModelPrimarySourceState{
			{
				AccountID:       1,
				UpstreamModel:   "Expired-Model",
				Status:          "active",
				Schedulable:     true,
				Concurrency:     100,
				ModelRateLimits: parsed,
			},
		},
	}
	cmB, _, srcsB := modelB.ComputeRawCapacity(now)
	require.Equal(t, 100, cmB)
	require.True(t, srcsB[0].Counted)
	require.Equal(t, "healthy", srcsB[0].Health)

	// Family key ("claude-fable-5") and account-wide credit key ("aicredits") also exclude matching models.
	fableLimits := parseModelRateLimits([]byte(`{"claude-fable-5": {"rate_limit_reset_at": "` + future + `"}}`))
	modelFable := &ModelSnapshot{
		ID:   3,
		Code: "claude-fable-5-1m",
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 3, UpstreamModel: "claude-fable-5[1m]", Status: "active", Schedulable: true, Concurrency: 40, ModelRateLimits: fableLimits},
		},
	}
	cmF, _, srcsF := modelFable.ComputeRawCapacity(now)
	require.Equal(t, 0, cmF)
	require.False(t, srcsF[0].Counted)
	require.Equal(t, "unschedulable", srcsF[0].Health)

	creditLimits := parseModelRateLimits([]byte(`{"AICredits": {"rate_limit_reset_at": "` + future + `"}}`))
	modelCredits := &ModelSnapshot{
		ID:   4,
		Code: "glm-5.3",
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 4, UpstreamModel: "glm-5.3", Status: "active", Schedulable: true, Concurrency: 40, ModelRateLimits: creditLimits},
		},
	}
	cmC, _, srcsC := modelCredits.ComputeRawCapacity(now)
	require.Equal(t, 0, cmC)
	require.False(t, srcsC[0].Counted)
}
