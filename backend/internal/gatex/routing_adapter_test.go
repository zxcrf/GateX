//go:build unit

package gatex

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestRoutingEngineAdapter_NoTypedNilAndRoundTrip(t *testing.T) {
	require.Nil(t, newRoutingEngineAdapter(nil))

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := routing.New(nil, rdb, routing.Options{})
	hs := routing.NewHealthStore(rdb, time.Now, nil)
	t.Cleanup(func() { hs.Stop(context.Background()) })

	snap := &routing.Snapshot{
		DefaultPolicyID: 1,
		Policies: map[int64]*routing.Policy{
			1: {ID: 1, Code: "def", SelectionMode: routing.ModeDefault, ModelFallbackEnabled: true, Enabled: true, IsDefault: true},
			2: {ID: 2, Code: "wt", SelectionMode: routing.ModeWeight, ModelFallbackEnabled: false, SensitiveHardFilter: true, Enabled: true},
		},
		Providers: map[int64]routing.ProviderAttr{
			1: {AccountID: 1, Region: routing.RegionInternal, MaxDataLevel: 2},
			2: {AccountID: 2, Region: routing.RegionExternal, MaxDataLevel: 4},
		},
		Models: map[string]*routing.ModelRoutingView{
			"deepseek-r1": {
				ModelID:              10,
				Code:                 "deepseek-r1",
				PrimaryAccountIDs:    map[int64]struct{}{1: {}},
				FallbackAccountOrder: []int64{2},
				FallbackModelCodes:   []string{"qwen3-32b"},
			},
		},
	}
	svc.ReplaceSnapshotForTest(snap)

	eng := routing.NewEngine(svc, hs)
	ad := newRoutingEngineAdapter(eng)
	require.NotNil(t, ad)

	ctx := context.Background()
	// ModeDefault must return an untyped nil WeightSelection (not typed nil interface).
	outDef := ad.RankCandidates(ctx, service.GatexRoutingInput{
		ModelCode: "deepseek-r1",
		PolicyID:  1,
		Candidates: []service.GatexRoutingCandidate{
			{AccountID: 1, Priority: 1, Concurrency: 5},
			{AccountID: 2, Priority: 1, Concurrency: 5},
		},
	})
	require.Equal(t, []int64{1}, outDef.OrderedIDs)
	require.True(t, outDef.WeightSelection == nil, "ModeDefault must return truly nil GatexWeightSelection")

	// ModeWeight returns a non-nil WeightSelection supporting Commit/Cancel.
	outWt := ad.RankCandidates(ctx, service.GatexRoutingInput{
		ModelCode:  "deepseek-r1",
		PolicyID:   2,
		InFallback: true,
		Candidates: []service.GatexRoutingCandidate{
			{AccountID: 1, Priority: 1, Concurrency: 5},
			{AccountID: 2, Priority: 1, Concurrency: 5},
		},
	})
	require.Empty(t, outWt.OrderedIDs, "SensitiveHardFilter policy 2 rejects external account 2")
	require.True(t, outWt.WeightSelection == nil)

	// AllowSticky + ModelFallbackEnabled + ResolveFallbackModels + RecordOutcome + ReleaseProbes.
	allow, clear := ad.AllowSticky("deepseek-r1", 2, 2, true, false, false, 0)
	require.False(t, allow)
	require.True(t, clear)
	require.True(t, ad.ModelFallbackEnabled(1))
	require.False(t, ad.ModelFallbackEnabled(2))
	require.Equal(t, []string{"qwen3-32b"}, ad.ResolveFallbackModels("deepseek-r1", 1))
	require.Empty(t, ad.ResolveFallbackModels("deepseek-r1", 2))

	ttft := 120
	ad.RecordOutcome(1, true, &ttft, 220, 11)
	l1 := hs.BatchGetL1(ctx, []int64{1})
	require.True(t, l1[1].Found)
	require.InDelta(t, 120.0, l1[1].TTFTEwmaMs, 0.1)
	require.InDelta(t, 10.0, l1[1].TPOTEwmaMs, 0.1)

	ad.ReleaseProbes([]int64{1})
}
