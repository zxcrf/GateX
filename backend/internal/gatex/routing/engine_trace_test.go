//go:build unit

package routing

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEngine_CollectTrace_FourModesAndFilters(t *testing.T) {
	svc, hs, eng, _ := newTestRoutingFixture(t)
	now := time.Now()

	snap := newEmptySnapshot()
	snap.DefaultPolicyID = 1
	snap.Policies[1] = &Policy{ID: 1, Code: "def", SelectionMode: ModeDefault, VIPFastTierEnabled: true, ModelFallbackEnabled: true, Enabled: true, IsDefault: true}
	snap.Policies[2] = &Policy{ID: 2, Code: "ttft", SelectionMode: ModeTTFT, Enabled: true}
	snap.Policies[3] = &Policy{ID: 3, Code: "tpot", SelectionMode: ModeTPOT, Enabled: true}
	snap.Policies[4] = &Policy{ID: 4, Code: "weight", SelectionMode: ModeWeight, Enabled: true}
	snap.Providers[1] = ProviderAttr{AccountID: 1, Region: RegionInternal, PerformanceTier: TierNormal}
	snap.Providers[2] = ProviderAttr{AccountID: 2, Region: RegionExternal, PerformanceTier: TierFast}
	snap.Providers[3] = ProviderAttr{AccountID: 3, Region: RegionInternal, PerformanceTier: TierFast}
	snap.Models["m1"] = &ModelRoutingView{
		ModelID:              1,
		Code:                 "m1",
		PrimaryAccountIDs:    map[int64]struct{}{1: {}, 2: {}, 3: {}},
		FallbackAccountOrder: []int64{4},
	}
	svc.ReplaceSnapshotForTest(snap)

	ctx := context.Background()
	require.NoError(t, hs.RecordSync(ctx, 1, true, 120, 12))
	require.NoError(t, hs.RecordSync(ctx, 3, true, 240, 28))

	cands := []Candidate{
		{AccountID: 1, Priority: 1, Concurrency: 10, LoadFactor: 1, InUse: 5, LoadRate: 50},
		{AccountID: 2, Priority: 1, Concurrency: 10, LoadFactor: 2, InUse: 2, LoadRate: 20},
		{AccountID: 3, Priority: 1, Concurrency: 10, LoadFactor: 3, InUse: 4, LoadRate: 40},
		{AccountID: 4, Priority: 2, Concurrency: 10, LoadFactor: 1, InUse: 0, LoadRate: 0},
	}

	// CollectTrace=false must not allocate Trace.
	noTrace := eng.RankCandidates(ctx, RankInput{ModelCode: "m1", PolicyID: 1, Candidates: cands, Now: now})
	require.Nil(t, noTrace.Trace)

	// 1. ModeDefault with sensitive hard filter + VIP fast tier prefer_only + fallback role isolation.
	defOut := eng.RankCandidates(ctx, RankInput{
		ModelCode:           "m1",
		PolicyID:            1,
		IsVIP:               true,
		SensitiveHardFilter: true,
		Candidates:          cands,
		Now:                 now,
		CollectTrace:        true,
	})
	require.NotNil(t, defOut.Trace)
	require.Equal(t, "ModeDefault", defOut.Trace.Mode)
	require.Contains(t, defOut.Trace.Formula, "LoadRate")
	require.Len(t, defOut.Trace.Pipeline, 5)
	require.True(t, defOut.Trace.Pipeline[0].Hit)
	require.True(t, defOut.Trace.Pipeline[2].Hit)
	require.True(t, defOut.Trace.Pipeline[4].Final)
	require.Equal(t, []int64{3, 1}, defOut.OrderedIDs)
	require.Equal(t, "selected", defOut.Trace.Candidates[0].Status)
	require.Equal(t, int64(3), defOut.Trace.Candidates[0].AccountID)
	require.Len(t, defOut.Trace.Candidates, 4)

	// 2. ModeWeight captures SWRR Credit snapshot.
	wOut := eng.RankCandidates(ctx, RankInput{
		ModelCode:    "m1",
		PolicyID:     4,
		Candidates:   cands[:3],
		Now:          now,
		CollectTrace: true,
	})
	require.NotNil(t, wOut.Trace)
	require.Equal(t, "ModeWeight", wOut.Trace.Mode)
	require.Contains(t, wOut.Trace.Formula, "SWRR Credit")
	require.Contains(t, wOut.Trace.Candidates[0].Metric1, "credit")
	if wOut.WeightSelection != nil {
		wOut.WeightSelection.Cancel()
	}

	// 3. ModeTTFT captures TTFT EWMA and Band.
	ttftOut := eng.RankCandidates(ctx, RankInput{
		ModelCode:    "m1",
		PolicyID:     2,
		Candidates:   []Candidate{cands[0], cands[2]},
		Now:          now,
		CollectTrace: true,
	})
	require.NotNil(t, ttftOut.Trace)
	require.Equal(t, "ModeTTFT", ttftOut.Trace.Mode)
	require.Contains(t, ttftOut.Trace.Candidates[0].Metric1, "Band")

	// 4. ModeTPOT captures TPOT EWMA and Band.
	tpotOut := eng.RankCandidates(ctx, RankInput{
		ModelCode:    "m1",
		PolicyID:     3,
		Candidates:   []Candidate{cands[0], cands[2]},
		Now:          now,
		CollectTrace: true,
	})
	require.NotNil(t, tpotOut.Trace)
	require.Equal(t, "ModeTPOT", tpotOut.Trace.Mode)
	require.Contains(t, tpotOut.Trace.Candidates[0].Metric1, "Band")

	// 5. Fallback mode records FallbackOrder.
	fbOut := eng.RankCandidates(ctx, RankInput{
		ModelCode:    "m1",
		PolicyID:     1,
		InFallback:   true,
		Candidates:   cands,
		Now:          now,
		CollectTrace: true,
	})
	require.NotNil(t, fbOut.Trace)
	require.Equal(t, "FallbackOrder", fbOut.Trace.Mode)
	require.Equal(t, []int64{4}, fbOut.OrderedIDs)
}

func TestEngine_CollectTrace_CapsCandidatesAt20(t *testing.T) {
	_, _, eng, _ := newTestRoutingFixture(t)
	cands := make([]Candidate, 30)
	for i := range cands {
		cands[i] = Candidate{AccountID: int64(i + 1), Priority: 1, Concurrency: 10, LoadRate: i}
	}
	out := eng.RankCandidates(context.Background(), RankInput{
		ModelCode:    "m1",
		Candidates:   cands,
		Now:          time.Now(),
		CollectTrace: true,
	})
	require.NotNil(t, out.Trace)
	require.Equal(t, 30, out.Trace.CandidateCount)
	require.Len(t, out.Trace.Candidates, maxTraceCandidates)
}
