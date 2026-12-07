//go:build unit

package routing

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWeightCreditTracker_ProportionalConvergence(t *testing.T) {
	tracker := NewWeightCreditTracker()
	key := WeightCreditKey{GroupID: 1, ModelCode: "deepseek-r1", Tier: 1}
	members := []WeightMember{
		{AccountID: 1, Weight: 3},
		{AccountID: 2, Weight: 1},
	}
	counts := map[int64]int{}
	now := time.Now()
	for i := 0; i < 400; i++ {
		res := tracker.Reserve(key, members, 0, DefaultAffinityTolerance, now)
		require.NotNil(t, res)
		picked := res.Order[0]
		counts[picked]++
		tracker.Settle(res, picked)
	}
	require.Equal(t, 300, counts[1])
	require.Equal(t, 100, counts[2])
}

func TestWeightCreditTracker_StickyToleranceAndEscape(t *testing.T) {
	tracker := NewWeightCreditTracker()
	key := WeightCreditKey{GroupID: 1, ModelCode: "qwen", Tier: 1}
	members := []WeightMember{
		{AccountID: 1, Weight: 1},
		{AccountID: 2, Weight: 1},
	}
	now := time.Now()
	escaped := false
	for i := 0; i < 20; i++ {
		res := tracker.Reserve(key, members, 1, 3, now)
		require.NotNil(t, res)
		if res.EscapedID == 1 {
			escaped = true
			tracker.Settle(res, res.Order[0])
			break
		}
		require.Equal(t, int64(1), res.Order[0])
		tracker.Settle(res, 1)
	}
	require.True(t, escaped, "sticky account must escape once it exceeds affinity tolerance")
}

func TestWeightCreditTracker_SettleFallbackAndCancel(t *testing.T) {
	tracker := NewWeightCreditTracker()
	key := WeightCreditKey{GroupID: 1, ModelCode: "gpt", Tier: 1}
	members := []WeightMember{
		{AccountID: 1, Weight: 2},
		{AccountID: 2, Weight: 1},
	}
	now := time.Now()
	res := tracker.Reserve(key, members, 0, 10, now)
	require.Equal(t, int64(1), res.Order[0])
	// Cancel (selected 0) rolls back completely so credits return to 0.
	tracker.Settle(res, 0)
	state := tracker.states[key]
	require.InDelta(t, 0.0, state.credits[1], 1e-9)
	require.InDelta(t, 0.0, state.credits[2], 1e-9)

	// Re-reserve and settle onto account 2 instead of charged account 1.
	res2 := tracker.Reserve(key, members, 0, 10, now)
	tracker.Settle(res2, 2)
	require.InDelta(t, 2.0, state.credits[1], 1e-9)
	require.InDelta(t, -2.0, state.credits[2], 1e-9)
}

func TestWeightCreditTracker_ConcurrentRaceFree(t *testing.T) {
	tracker := NewWeightCreditTracker()
	key := WeightCreditKey{GroupID: 2, ModelCode: "claude", Tier: 1}
	members := []WeightMember{
		{AccountID: 1, Weight: 2},
		{AccountID: 2, Weight: 3},
		{AccountID: 3, Weight: 5},
	}
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				res := tracker.Reserve(key, members, 0, 10, time.Now())
				tracker.Settle(res, res.Order[0])
			}
		}()
	}
	wg.Wait()
}
