//go:build unit

package qos

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAllocateSlots_ZeroToThousandConservation(t *testing.T) {
	specs := []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 80, MaxWaitSeconds: 3, OverflowMode: OverflowFallback, State: StateActive},
		{QueueID: 2, Priority: 2, MinPct: 30, MaxPct: 60, MaxWaitSeconds: 20, OverflowMode: OverflowRetryPool, State: StateActive},
		{QueueID: 3, Priority: 3, MinPct: 27, MaxPct: 70, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, IsDefault: true, State: StateActive},
		{QueueID: 4, Priority: 4, MinPct: 3, MaxPct: 20, MaxWaitSeconds: 30, OverflowMode: OverflowFailFast, State: StateActive},
	}

	z := AllocateSlots(0, specs)
	for _, sp := range specs {
		require.Equal(t, 0, z[sp.QueueID].MinSlots)
		require.Equal(t, 0, z[sp.QueueID].MaxSlots)
	}

	for cm := 1; cm <= 1000; cm++ {
		got := AllocateSlots(cm, specs)
		sumMin := 0
		for _, sp := range specs {
			a := got[sp.QueueID]
			require.GreaterOrEqual(t, a.MinSlots, 0, "cm=%d q=%d", cm, sp.QueueID)
			require.GreaterOrEqual(t, a.MaxSlots, a.MinSlots, "cm=%d q=%d", cm, sp.QueueID)
			require.LessOrEqual(t, a.MaxSlots, cm, "cm=%d q=%d", cm, sp.QueueID)
			if sp.MaxPct > 0 {
				require.GreaterOrEqual(t, a.MaxSlots, 1, "cm=%d q=%d min-1 max protection", cm, sp.QueueID)
			}
			sumMin += a.MinSlots
		}
		require.Equal(t, cm, sumMin, "cm=%d exact sum conservation", cm)
	}
}

func TestAllocateSlots_SmallCapacityAndDraining(t *testing.T) {
	specs := []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 25, MaxPct: 50, MaxWaitSeconds: 3, State: StateActive},
		{QueueID: 2, Priority: 2, MinPct: 25, MaxPct: 50, MaxWaitSeconds: 10, State: StateActive},
		{QueueID: 3, Priority: 3, MinPct: 25, MaxPct: 60, MaxWaitSeconds: 10, IsDefault: true, State: StateActive},
		{QueueID: 4, Priority: 4, MinPct: 25, MaxPct: 20, MaxWaitSeconds: 30, State: StateActive},
		{QueueID: 9, Priority: 2, MinPct: 10, MaxPct: 20, MaxWaitSeconds: 15, State: StateDraining},
	}

	// cm=2: P1 and P2 get +1 each in Step 2; default gets 0 (non-negative conservation).
	got := AllocateSlots(2, specs)
	require.Equal(t, 1, got[1].MinSlots)
	require.Equal(t, 1, got[2].MinSlots)
	require.Equal(t, 0, got[3].MinSlots)
	require.Equal(t, 0, got[4].MinSlots)
	require.GreaterOrEqual(t, got[4].MaxSlots, 1) // min-1 max protection even when floor(2*0.2)=0

	// Draining queue keeps min_slots=0 and at least 1 max_slots.
	require.Equal(t, 0, got[9].MinSlots)
	require.Equal(t, StateDraining, got[9].State)
	require.Equal(t, 1, got[9].MaxSlots)
}

func TestAllocateSlots_HardReserveSoftenedWhenConsumingAllCapacity(t *testing.T) {
	specs := []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 80, MaxWaitSeconds: 3, HardReserve: true, State: StateActive},
		{QueueID: 2, Priority: 2, MinPct: 30, MaxPct: 60, MaxWaitSeconds: 20, HardReserve: false, State: StateActive},
		{QueueID: 3, Priority: 3, MinPct: 10, MaxPct: 30, MaxWaitSeconds: 30, HardReserve: false, State: StateActive},
		{QueueID: 4, Priority: 4, MinPct: 20, MaxPct: 100, MaxWaitSeconds: 10, HardReserve: false, IsDefault: true, State: StateActive},
	}

	// Normal capacity (cm=20) and mild degradation (cm=2): hard reserve stays strictly enabled.
	for _, cm := range []int{20, 5, 2} {
		got := AllocateSlots(cm, specs)
		require.True(t, got[1].HardReserve, "cm=%d must preserve strict hard_reserve", cm)
		require.Less(t, got[1].MinSlots, cm)
	}

	// Extreme degradation (cm=1): queue 1 takes the only slot (1 >= cm), so hard_reserve is softened.
	got1 := AllocateSlots(1, specs)
	require.Equal(t, 1, got1[1].MinSlots)
	require.Equal(t, 0, got1[4].MinSlots)
	require.False(t, got1[1].HardReserve, "cm=1 must soften hard_reserve so other queues are not starved")
}

func TestVirtualDeadlineAndWaitDepth(t *testing.T) {
	require.Equal(t, int64(1000), VirtualDeadlineMs(1000, 3, true))
	require.Equal(t, int64(1000), VirtualDeadlineMs(1000, 30, true))

	require.Equal(t, int64(2500), VirtualDeadlineMs(1000, 3, false))   // +1.5s
	require.Equal(t, int64(6000), VirtualDeadlineMs(1000, 10, false))  // +5s
	require.Equal(t, int64(11000), VirtualDeadlineMs(1000, 30, false)) // capped at +10s

	require.Equal(t, 0, ComputeWaitDepth(0, WaitDepthModePct, 50))
	require.Equal(t, 5, ComputeWaitDepth(10, WaitDepthModePct, 50))
	require.Equal(t, 6, ComputeWaitDepth(11, WaitDepthModePct, 50))
	require.Equal(t, 20, ComputeWaitDepth(40, WaitDepthModePct, 50))
	require.Equal(t, 12, ComputeWaitDepth(40, WaitDepthModeFixed, 12))
}

func TestSnapshot_ResolveEffectiveContextAndFallbackModes(t *testing.T) {
	snap := newEmptySnapshot()
	snap.GlobalMode = ModeShadow

	defPol := int64(1)
	fastPol := int64(2)
	keyPol := int64(3)
	pkmOverride := 4

	qDef := &Queue{ID: 1, Code: "default", Priority: 3, MaxWaitSeconds: 10, MinPct: 60, MaxPct: 70, PerKeyMax: 0, RoutingPolicyID: &defPol, Enabled: true, IsDefault: true}
	qRT := &Queue{ID: 2, Code: "realtime", Priority: 1, MaxWaitSeconds: 3, MinPct: 40, MaxPct: 80, PerKeyMax: 8, RoutingPolicyID: &fastPol, Enabled: true}
	qDisabled := &Queue{ID: 3, Code: "disabled", Priority: 2, MaxWaitSeconds: 10, MinPct: 0, MaxPct: 50, RoutingPolicyID: &fastPol, Enabled: false}
	snap.Queues[1] = qDef
	snap.Queues[2] = qRT
	snap.Queues[3] = qDisabled
	snap.EnabledQueues = []*Queue{qRT, qDef}
	snap.DefaultQueueID = 1

	snap.NativeToGatexUser[100] = 500
	snap.NativeToGatexUser[101] = 501
	snap.UserVIPs[500] = true

	snap.KeyBindings[10] = APIKeyBindingSnapshot{QueueID: &qRT.ID}
	snap.KeyBindings[11] = APIKeyBindingSnapshot{QueueID: &qDisabled.ID, IsVIP: true, PerKeyMaxOverride: &pkmOverride, RoutingPolicyID: &keyPol}

	snap.Models["deepseek-r1"] = &ModelSnapshot{ID: 1, Code: "deepseek-r1", QoSMode: ModeEnforce}
	snap.Models["qwen3"] = &ModelSnapshot{ID: 2, Code: "qwen3", QoSMode: ModeInherit}

	require.Equal(t, ModeEnforce, snap.EffectiveMode("DeepSeek-R1"))
	require.Equal(t, ModeShadow, snap.EffectiveMode("qwen3"))
	require.Equal(t, ModeShadow, snap.EffectiveMode("unknown-model"))

	// Unbound key of VIP user -> default queue, user VIP, default policy
	ctx1 := snap.ResolveEffectiveContext(100, 999, 99)
	require.Equal(t, int64(1), ctx1.QueueID)
	require.True(t, ctx1.IsVIP)
	require.Equal(t, int64(1), ctx1.RoutingPolicyID)
	require.Equal(t, 0, ctx1.PerKeyMax)

	// Key bound to realtime queue -> realtime queue, queue policy, queue per_key_max
	ctx2 := snap.ResolveEffectiveContext(101, 10, 99)
	require.Equal(t, int64(2), ctx2.QueueID)
	require.False(t, ctx2.IsVIP)
	require.Equal(t, int64(2), ctx2.RoutingPolicyID)
	require.Equal(t, 8, ctx2.PerKeyMax)

	// Key bound to disabled queue -> falls back to default queue, keeps key VIP & key overrides
	ctx3 := snap.ResolveEffectiveContext(101, 11, 99)
	require.Equal(t, int64(1), ctx3.QueueID)
	require.True(t, ctx3.IsVIP)
	require.Equal(t, int64(3), ctx3.RoutingPolicyID)
	require.Equal(t, 4, ctx3.PerKeyMax)

	_ = time.Now()
}
