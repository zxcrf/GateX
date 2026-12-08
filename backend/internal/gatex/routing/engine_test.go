//go:build unit

package routing

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newTestRoutingFixture(t *testing.T) (*Service, *HealthStore, *Engine, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := New(nil, rdb, Options{})
	hs := NewHealthStore(rdb, time.Now, nil)
	t.Cleanup(func() { hs.Stop(context.Background()) })
	eng := NewEngine(svc, hs)
	return svc, hs, eng, mr
}

func TestEngine_FourTemplatesAndVIPFastTier(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	now := time.Now()

	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{ID: 1, Code: "def", SelectionMode: ModeDefault, VIPFastTierEnabled: true, ModelFallbackEnabled: true, Enabled: true, IsDefault: true}
	snap.Policies[2] = &Policy{ID: 2, Code: "ttft", SelectionMode: ModeTTFT, VIPFastTierEnabled: true, Enabled: true}
	snap.Policies[3] = &Policy{ID: 3, Code: "tpot", SelectionMode: ModeTPOT, VIPFastTierEnabled: true, Enabled: true}
	snap.Policies[4] = &Policy{ID: 4, Code: "weight", SelectionMode: ModeWeight, VIPFastTierEnabled: true, Enabled: true}
	snap.Providers[1] = ProviderAttr{AccountID: 1, Region: RegionInternal, PerformanceTier: TierNormal}
	snap.Providers[2] = ProviderAttr{AccountID: 2, Region: RegionInternal, PerformanceTier: TierFast}
	snap.Providers[3] = ProviderAttr{AccountID: 3, Region: RegionInternal, PerformanceTier: TierNormal}
	svc.ReplaceSnapshotForTest(snap)

	ctx := context.Background()
	require.NoError(t, hs.RecordSync(ctx, 1, true, 300, 40))
	require.NoError(t, hs.RecordSync(ctx, 2, true, 200, 20))
	require.NoError(t, hs.RecordSync(ctx, 3, true, 100, 10))

	cands := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, InUse: 5, LoadRate: 50, LoadFactor: 1},
		{AccountID: 2, Priority: 1, Concurrency: 10, InUse: 8, LoadRate: 80, LoadFactor: 2},
		{AccountID: 3, Priority: 2, Concurrency: 10, InUse: 0, LoadRate: 0, LoadFactor: 3},
	}

	// Default mode: strict priority 1 before 2; within tier 1, account 1 has lower LoadRate (50 < 80).
	out := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: cands, Now: now})
	require.Equal(t, []int64{1, 2, 3}, out.OrderedIDs)

	// VIP fast-tier prefer_only: within tier 1, account 2 (fast) jumps ahead of account 1 (normal), while tier 2 stays after tier 1.
	outVIP := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, IsVIP: true, Candidates: cands, Now: now})
	require.Equal(t, []int64{2, 1, 3}, outVIP.OrderedIDs)

	// VIP fast-tier hard_filter: non-fast accounts (1 and 3) are strictly excluded for VIP requests;
	// non-VIP requests are unaffected and still get [1, 2, 3].
	snap.Policies[5] = &Policy{
		ID:                 5,
		Code:               "vip-hard",
		SelectionMode:      ModeDefault,
		VIPFastTierEnabled: true,
		StrategyParams:     StrategyParams{VIPFastTierAction: VIPActionHardFilter},
		Enabled:            true,
	}
	outVIPHard := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 5, IsVIP: true, Candidates: cands, Now: now})
	require.Equal(t, []int64{2}, outVIPHard.OrderedIDs)
	outNonVIP := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 5, IsVIP: false, Candidates: cands, Now: now})
	require.Equal(t, []int64{1, 2, 3}, outNonVIP.OrderedIDs)
	// When no fast candidate exists, VIP hard_filter returns empty (never falls back to normal nodes).
	outVIPNone := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 5, IsVIP: true, Candidates: []Candidate{cands[0], cands[2]}, Now: now})
	require.Empty(t, outVIPNone.OrderedIDs)

	// TTFT mode within same priority tier: 100ms (id=3) < 200ms (id=2) < 300ms (id=1).
	sameTier := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, LoadFactor: 1},
		{AccountID: 2, Priority: 1, Concurrency: 10, LoadFactor: 2},
		{AccountID: 3, Priority: 1, Concurrency: 10, LoadFactor: 3},
	}
	outTTFT := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 2, Candidates: sameTier, Now: now})
	require.Equal(t, []int64{3, 2, 1}, outTTFT.OrderedIDs)

	// TPOT mode within same priority tier: 10ms (id=3) < 20ms (id=2) < 40ms (id=1).
	outTPOT := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 3, Candidates: sameTier, Now: now})
	require.Equal(t, []int64{3, 2, 1}, outTPOT.OrderedIDs)

	// Weight mode distributes proportionally to LoadFactor (1:2:3).
	counts := map[int64]int{}
	for i := 0; i < 60; i++ {
		r := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 4, Candidates: sameTier, Now: now})
		require.NotEmpty(t, r.OrderedIDs)
		counts[r.OrderedIDs[0]]++
		r.WeightSelection.Commit(r.OrderedIDs[0])
	}
	require.Equal(t, 10, counts[1])
	require.Equal(t, 20, counts[2])
	require.Equal(t, 30, counts[3])
}

func TestEngine_SoftDriftAndPrimaryFallbackAndSecurityHooks(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	now := time.Now()

	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{
		ID:                     1,
		Code:                   "p99",
		SelectionMode:          ModeDefault,
		TTFTP99FallbackEnabled: true,
		ModelFallbackEnabled:   true,
		Enabled:                true,
		IsDefault:              true,
	}
	snap.Providers[1] = ProviderAttr{AccountID: 1, Region: RegionInternal, MaxDataLevel: 2, TTFTP99ThresholdMs: 400}
	snap.Providers[2] = ProviderAttr{AccountID: 2, Region: RegionInternal, MaxDataLevel: 4}
	snap.Providers[3] = ProviderAttr{AccountID: 3, Region: RegionExternal, MaxDataLevel: 4}
	snap.Models["deepseek-r1"] = &ModelRoutingView{
		ModelID:              10,
		Code:                 "deepseek-r1",
		PrimaryAccountIDs:    map[int64]struct{}{1: {}, 2: {}},
		FallbackAccountOrder: []int64{3},
		FallbackModelCodes:   []string{"qwen3-32b"},
	}
	svc.ReplaceSnapshotForTest(snap)

	ctx := context.Background()
	cands := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, InUse: 10, LoadRate: 100},
		{AccountID: 2, Priority: 1, Concurrency: 10, InUse: 1, LoadRate: 10},
		{AccountID: 3, Priority: 1, Concurrency: 10, InUse: 0, LoadRate: 0},
	}

	// Normal path excludes fallback-only account 3; sticky account 1 at 100% triggers SoftDriftSticky under QoS.
	out := eng.RankCandidates(ctx, RankInput{
		ModelCode:       "deepseek-r1",
		StickyAccountID: 1,
		QoSEnforced:     true,
		Candidates:      cands,
		Now:             now,
	})
	require.True(t, out.SoftDriftSticky)
	require.Equal(t, []int64{2, 1}, out.OrderedIDs)

	// Strong sticky (previous_response_id) does NOT soft drift.
	outStrong := eng.RankCandidates(ctx, RankInput{
		ModelCode:       "deepseek-r1",
		StickyAccountID: 1,
		IsStrongSticky:  true,
		QoSEnforced:     true,
		Candidates:      cands,
		Now:             now,
	})
	require.False(t, outStrong.SoftDriftSticky)
	require.Equal(t, int64(1), outStrong.OrderedIDs[0])

	// InFallback path selects ONLY fallback account 3, unless SensitiveHardFilter=true (3 is external -> empty).
	outFB := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", InFallback: true, Candidates: cands, Now: now})
	require.Equal(t, []int64{3}, outFB.OrderedIDs)

	outFBSens := eng.RankCandidates(ctx, RankInput{
		ModelCode:           "deepseek-r1",
		InFallback:          true,
		SensitiveHardFilter: true,
		StickyAccountID:     3,
		Candidates:          cands,
		Now:                 now,
	})
	require.True(t, outFBSens.CancelCrossRegionSticky)
	require.Empty(t, outFBSens.OrderedIDs)

	// RequiredDataLevel=3 excludes account 1 (MaxDataLevel=2).
	outLevel := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", RequiredDataLevel: 3, Candidates: cands, Now: now})
	require.Equal(t, []int64{2}, outLevel.OrderedIDs)

	// Cross-model fallback target lookup.
	require.Equal(t, []string{"qwen3-32b"}, eng.ResolveFallbackModels("deepseek-r1", 1))

	// TTFT P99 slow-response avoidance & overflow:
	// 1. Primary account 1 slow (3 consecutive > 400ms), primary account 2 healthy (10 baseline @ 100ms) -> exclude 1, pick primary 2.
	for i := 0; i < 3; i++ {
		require.NoError(t, hs.RecordSync(ctx, 1, true, 600, 10))
	}
	for i := 0; i < 10; i++ {
		require.NoError(t, hs.RecordSync(ctx, 2, true, 100, 10))
	}
	outAvoid := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", Candidates: cands, Now: now})
	require.False(t, outAvoid.TTFTP99Overflow)
	require.Equal(t, []int64{2}, outAvoid.OrderedIDs)

	// 2. Both primary accounts exceed (account 1 uses explicit 400ms, account 2 uses
	// dynamic max(1.5x, +500ms) = 600ms with 3 consecutive @ 700ms) -> overflows to
	// same-model fallback pool [3] regardless of region, and keeps slow primaries [1,2] in RescueIDs.
	for i := 0; i < 3; i++ {
		require.NoError(t, hs.RecordSync(ctx, 2, true, 700, 10))
	}
	outP99 := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", Candidates: cands, Now: now})
	require.True(t, outP99.TTFTP99Overflow)
	require.Equal(t, []int64{3}, outP99.OrderedIDs)
	require.ElementsMatch(t, []int64{1, 2}, outP99.RescueIDs)

	// 3. When external primary exists and internal primary is fine, both are treated uniformly
	// as primary sources (no implicit region hiding).
	snap.Providers[4] = ProviderAttr{AccountID: 4, Region: RegionExternal}
	snap.Models["deepseek-r1"].PrimaryAccountIDs[4] = struct{}{}
	require.NoError(t, hs.RecordSync(ctx, 4, true, 120, 10))
	withExtPri := append(append([]Candidate(nil), cands...), Candidate{AccountID: 4, Priority: 1, Concurrency: 10, LoadRate: 0})
	outMixed := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", Candidates: withExtPri, Now: now})
	require.False(t, outMixed.TTFTP99Overflow)
	require.Equal(t, []int64{4}, outMixed.OrderedIDs)

	// 4. Internal isolation absolute priority: SensitiveHardFilter=true prevents overflowing
	// to external fallback account 3, leaving OrderedIDs empty and slow internal primaries in RescueIDs.
	outP99Sens := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", SensitiveHardFilter: true, Candidates: withExtPri, Now: now})
	require.True(t, outP99Sens.TTFTP99Overflow)
	require.Empty(t, outP99Sens.OrderedIDs)
	require.ElementsMatch(t, []int64{1, 2}, outP99Sens.RescueIDs)

	// 5. If an internal fallback source (account 5) is configured, SensitiveHardFilter overflows
	// ONLY to internal fallback 5 and still excludes external fallback 3.
	snap.Providers[5] = ProviderAttr{AccountID: 5, Region: RegionInternal}
	snap.Models["deepseek-r1"].FallbackAccountOrder = []int64{3, 5}
	withIntFB := append(withExtPri, Candidate{AccountID: 5, Priority: 1, Concurrency: 10})
	outP99IntFB := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", SensitiveHardFilter: true, Candidates: withIntFB, Now: now})
	require.True(t, outP99IntFB.TTFTP99Overflow)
	require.Equal(t, []int64{5}, outP99IntFB.OrderedIDs)
	require.ElementsMatch(t, []int64{1, 2}, outP99IntFB.RescueIDs)

	// 6. Without any fallback sources, all-slow primaries keep OrderedIDs empty and RescueIDs=[1,2].
	snap.Models["deepseek-r1"].FallbackAccountOrder = nil
	outNoFB := eng.RankCandidates(ctx, RankInput{ModelCode: "deepseek-r1", Candidates: cands[:2], Now: now})
	require.True(t, outNoFB.TTFTP99Overflow)
	require.Empty(t, outNoFB.OrderedIDs)
	require.ElementsMatch(t, []int64{1, 2}, outNoFB.RescueIDs)
}

func TestEngine_AllowStickyAndReleaseProbesAndFallbackFlag(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{ID: 1, Code: "def", SelectionMode: ModeDefault, ModelFallbackEnabled: true, Enabled: true, IsDefault: true}
	snap.Policies[2] = &Policy{ID: 2, Code: "nofb", SelectionMode: ModeDefault, ModelFallbackEnabled: false, SensitiveHardFilter: true, Enabled: true}
	snap.Policies[3] = &Policy{
		ID:                 3,
		Code:               "vip-hard",
		SelectionMode:      ModeDefault,
		VIPFastTierEnabled: true,
		StrategyParams:     StrategyParams{VIPFastTierAction: VIPActionHardFilter},
		Enabled:            true,
	}
	snap.Policies[4] = &Policy{
		ID:                     4,
		Code:                   "p99",
		SelectionMode:          ModeDefault,
		TTFTP99FallbackEnabled: true,
		Enabled:                true,
	}
	snap.Providers[1] = ProviderAttr{AccountID: 1, Region: RegionInternal, PerformanceTier: TierNormal, MaxDataLevel: 2, TTFTP99ThresholdMs: 400}
	snap.Providers[2] = ProviderAttr{AccountID: 2, Region: RegionInternal, PerformanceTier: TierFast, MaxDataLevel: 4}
	snap.Providers[3] = ProviderAttr{AccountID: 3, Region: RegionExternal, PerformanceTier: TierFast, MaxDataLevel: 4}
	snap.Models["deepseek-r1"] = &ModelRoutingView{
		ModelID:              10,
		Code:                 "deepseek-r1",
		PrimaryAccountIDs:    map[int64]struct{}{1: {}, 2: {}},
		FallbackAccountOrder: []int64{3},
	}
	svc.ReplaceSnapshotForTest(snap)

	// Primary allowed normally, denied when InFallback=true.
	ok, clear := eng.AllowSticky("deepseek-r1", 1, 2, false, false, false, 0)
	require.True(t, ok)
	require.False(t, clear)
	ok, clear = eng.AllowSticky("deepseek-r1", 1, 2, true, false, false, 0)
	require.False(t, ok)
	require.False(t, clear)

	// Fallback-only account denied on normal traffic (no clear), allowed in fallback.
	ok, clear = eng.AllowSticky("deepseek-r1", 1, 3, false, false, false, 0)
	require.False(t, ok)
	require.False(t, clear)
	ok, clear = eng.AllowSticky("deepseek-r1", 1, 3, true, false, false, 0)
	require.True(t, ok)
	require.False(t, clear)

	// SensitiveHardFilter (direct or via policy 2) rejects external region AND requests clearBinding.
	ok, clear = eng.AllowSticky("deepseek-r1", 2, 3, true, false, false, 0)
	require.False(t, ok)
	require.True(t, clear)

	// Data level ceiling.
	ok, clear = eng.AllowSticky("deepseek-r1", 1, 1, false, false, false, 3)
	require.False(t, ok)
	require.False(t, clear)

	// VIP hard_filter rejects normal-tier sticky account for VIP request without clearing binding.
	ok, clear = eng.AllowSticky("deepseek-r1", 3, 1, false, true, false, 0)
	require.False(t, ok)
	require.False(t, clear)
	ok, clear = eng.AllowSticky("deepseek-r1", 3, 2, false, true, false, 0)
	require.True(t, ok)
	require.False(t, clear)

	// TTFT P99 exceeded primary (3 consecutive > 400ms) yields sticky without clearing binding so RankCandidates can reroute/overflow.
	for i := 0; i < 3; i++ {
		require.NoError(t, hs.RecordSync(context.Background(), 1, true, 900, 10))
	}
	ok, clear = eng.AllowSticky("deepseek-r1", 4, 1, false, false, false, 0)
	require.False(t, ok)
	require.False(t, clear)

	require.True(t, eng.ModelFallbackEnabled(1))
	require.False(t, eng.ModelFallbackEnabled(2))

	// ReleaseProbes unlocks claimed half-open leases.
	now := time.Now()
	require.True(t, eng.Probes().TryClaim(11, now))
	require.False(t, eng.Probes().TryClaim(11, now))
	eng.ReleaseProbes([]int64{11})
	require.True(t, eng.Probes().TryClaim(11, now))
}

func TestEngine_LatencyModeNoSampleDoesNotMonopolizeAndSingleFlightStaleProbe(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	now := time.Now()
	ctx := context.Background()

	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{ID: 1, Code: "ttft", SelectionMode: ModeTTFT, Enabled: true, IsDefault: true}
	snap.Policies[2] = &Policy{ID: 2, Code: "tpot", SelectionMode: ModeTPOT, Enabled: true}
	svc.ReplaceSnapshotForTest(snap)

	cands := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, LoadRate: 10},
		{AccountID: 2, Priority: 1, Concurrency: 10, LoadRate: 10},
	}

	// Account 1 has measured TTFT/TPOT; Account 2 was recently called (non-streaming / 1-token output -> ttft=0, tpot=0).
	require.NoError(t, hs.RecordSync(ctx, 1, true, 120, 15))
	require.NoError(t, hs.RecordSync(ctx, 2, true, 0, 0))

	// Recently active account 2 without TTFT/TPOT must NOT be promoted ahead of measured account 1.
	outTTFT := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: cands, Now: now})
	require.Equal(t, []int64{1, 2}, outTTFT.OrderedIDs)
	require.Empty(t, outTTFT.ProbeClaimedIDs)

	outTPOT := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 2, Candidates: cands, Now: now})
	require.Equal(t, []int64{1, 2}, outTPOT.OrderedIDs)
	require.Empty(t, outTPOT.ProbeClaimedIDs)

	// Truly unobserved/cold account 3 gets at most ONE single-flight probe at a time.
	candsWithCold := append(append([]Candidate(nil), cands...), Candidate{AccountID: 3, Priority: 1, Concurrency: 10, LoadRate: 0})
	first := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: candsWithCold, Now: now})
	require.Equal(t, int64(3), first.OrderedIDs[0], "first request claims single-flight probe for cold account 3")
	require.Equal(t, []int64{3}, first.ProbeClaimedIDs)

	// Concurrent second request while probe lease is still held must route to measured account 1 first.
	second := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: candsWithCold, Now: now})
	require.Equal(t, int64(1), second.OrderedIDs[0], "second concurrent request must not stampede cold account 3")
	require.Empty(t, second.ProbeClaimedIDs)

	// After releasing the probe lease, a subsequent request may probe account 3 again.
	eng.ReleaseProbes(first.ProbeClaimedIDs)
	third := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: candsWithCold, Now: now})
	require.Equal(t, int64(3), third.OrderedIDs[0])
	require.Equal(t, []int64{3}, third.ProbeClaimedIDs)
}

func TestEngine_ModeTTFT_EqualLatencyBreaksTiesRandomly(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	now := time.Now()
	ctx := context.Background()

	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{ID: 1, Code: "ttft", SelectionMode: ModeTTFT, Enabled: true, IsDefault: true}
	svc.ReplaceSnapshotForTest(snap)

	for _, id := range []int64{1, 2, 3} {
		require.NoError(t, hs.RecordSync(ctx, id, true, 100, 20))
	}
	cands := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, LoadRate: 0},
		{AccountID: 2, Priority: 1, Concurrency: 10, LoadRate: 0},
		{AccountID: 3, Priority: 1, Concurrency: 10, LoadRate: 0},
	}

	counts := map[int64]int{}
	for i := 0; i < 60; i++ {
		out := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: cands, Now: now})
		require.Len(t, out.OrderedIDs, 3)
		counts[out.OrderedIDs[0]]++
	}
	require.Greater(t, counts[1], 0, "account 1 should receive first choices")
	require.Greater(t, counts[2], 0, "account 2 should receive first choices under random tie-break")
	require.Greater(t, counts[3], 0, "account 3 should receive first choices under random tie-break")
}
