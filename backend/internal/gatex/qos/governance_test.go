//go:build unit

package qos

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveEffectiveDetailAndGovernanceFilters(t *testing.T) {
	qid := int64(2)
	koverride := 7
	rpid := int64(9)

	snap := newEmptySnapshot()
	snap.GlobalMode = ModeEnforce
	snap.DefaultQueueID = 1
	snap.DefaultRoutingPolicyID = 8
	snap.Queues[1] = &Queue{ID: 1, Code: "default", Name: "默认队列", Priority: 3, IsDefault: true, Enabled: true, PerKeyMax: 4, PerUserMax: 0, MinPct: 40, MaxPct: 100, OverflowMode: OverflowRetryPool}
	snap.Queues[2] = &Queue{ID: 2, Code: "realtime", Name: "实时队列", Priority: 1, Enabled: true, PerKeyMax: 12, PerUserMax: 24, MinPct: 30, MaxPct: 70, HardReserve: true, OverflowMode: OverflowFailFast, RoutingPolicyID: &rpid}
	snap.RoutingPolicies[8] = RoutingPolicySummary{ID: 8, Code: "def", Name: "全局默认路由"}
	snap.RoutingPolicies[9] = RoutingPolicySummary{ID: 9, Code: "rt", Name: "实时低延迟路由"}
	snap.NativeToGatexUser[101] = 11
	snap.NativeToGatexUser[102] = 12
	snap.UserVIPs[11] = true
	snap.UserBindings[11] = 2
	snap.KeyBindings[501] = APIKeyBindingSnapshot{QueueID: &qid, IsVIP: true, PerKeyMaxOverride: &koverride}
	snap.KeyBindings[502] = APIKeyBindingSnapshot{IsVIP: false}

	// Default fallback (user 12, unbound key).
	dDefault := snap.ResolveEffectiveDetail(102, 0, 999)
	require.True(t, dDefault.Enabled)
	require.Equal(t, "default", dDefault.QueueSource)
	require.Equal(t, "默认队列", dDefault.QueueName)
	require.Equal(t, 0, dDefault.PerUserMax)
	require.Equal(t, 4, dDefault.PerKeyMax)
	require.False(t, dDefault.IsVIP)
	require.Equal(t, "none", dDefault.VIPSource)
	require.Equal(t, "全局默认路由", dDefault.RoutingPolicyName)

	// User binding + inherited VIP.
	dUser := snap.ResolveEffectiveDetail(101, 0, 502)
	require.Equal(t, "user_binding", dUser.QueueSource)
	require.Equal(t, "实时队列", dUser.QueueName)
	require.Equal(t, 24, dUser.PerUserMax)
	require.Equal(t, 12, dUser.PerKeyMax)
	require.False(t, dUser.PerKeyOverridden)
	require.True(t, dUser.IsVIP)
	require.Equal(t, "user", dUser.VIPSource)
	require.Equal(t, "实时低延迟路由", dUser.RoutingPolicyName)

	// Key binding + key VIP + per_key_max override.
	dKey := snap.ResolveEffectiveDetail(102, 12, 501)
	require.Equal(t, "key_binding", dKey.QueueSource)
	require.Equal(t, "key", dKey.VIPSource)
	require.True(t, dKey.IsVIP)
	require.True(t, dKey.PerKeyOverridden)
	require.Equal(t, 7, dKey.PerKeyMax)
	require.True(t, dKey.HardReserve)
	require.Equal(t, 30, dKey.MinPct)

	// Governance filters.
	vipKeys, vipUsers := snap.GovernanceKeyFilter("vip")
	require.ElementsMatch(t, []int64{501}, vipKeys)
	require.ElementsMatch(t, []int64{11}, vipUsers)
	qKeys, qUsers := snap.GovernanceKeyFilter("key_queue")
	require.ElementsMatch(t, []int64{501}, qKeys)
	require.Empty(t, qUsers)
	require.ElementsMatch(t, []int64{11}, snap.VIPGatexUserIDs())

	// GlobalMode off.
	snap.GlobalMode = ModeOff
	dOff := snap.ResolveEffectiveDetail(101, 0, 501)
	require.False(t, dOff.Enabled)
	require.Equal(t, ModeOff, dOff.GlobalMode)
}
