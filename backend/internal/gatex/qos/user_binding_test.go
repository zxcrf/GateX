//go:build unit

package qos

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSnapshot_UserBindingPrecedence(t *testing.T) {
	snap := newEmptySnapshot()
	snap.GlobalMode = ModeEnforce

	defPol := int64(1)
	userPol := int64(2)
	keyPol := int64(3)
	pkmOverride := 7

	qDef := &Queue{ID: 1, Code: "default", Priority: 3, MinPct: 20, MaxPct: 100, PerKeyMax: 2, PerUserMax: 4, BillingMultiplier: 1.0, RoutingPolicyID: &defPol, Enabled: true, IsDefault: true}
	qUser := &Queue{ID: 2, Code: "realtime", Priority: 1, MinPct: 50, MaxPct: 80, PerKeyMax: 5, PerUserMax: 10, BillingMultiplier: 1.5, RoutingPolicyID: &userPol, Enabled: true}
	qKey := &Queue{ID: 3, Code: "batch", Priority: 4, MinPct: 30, MaxPct: 60, PerKeyMax: 3, PerUserMax: 6, BillingMultiplier: 0.5, RoutingPolicyID: &keyPol, Enabled: true}
	qDisabled := &Queue{ID: 4, Code: "disabled", Priority: 2, MinPct: 0, MaxPct: 40, PerKeyMax: 9, PerUserMax: 9, BillingMultiplier: 1.5, Enabled: false}

	snap.Queues[1] = qDef
	snap.Queues[2] = qUser
	snap.Queues[3] = qKey
	snap.Queues[4] = qDisabled
	snap.EnabledQueues = []*Queue{qUser, qDef, qKey}
	snap.DefaultQueueID = 1

	snap.NativeToGatexUser[100] = 500 // bound to enabled qUser
	snap.NativeToGatexUser[101] = 501 // bound to disabled qDisabled
	snap.NativeToGatexUser[102] = 502 // unbound

	snap.UserBindings[500] = qUser.ID
	snap.UserBindings[501] = qDisabled.ID

	// Explicit key binding overrides user binding.
	snap.KeyBindings[10] = APIKeyBindingSnapshot{QueueID: &qKey.ID}
	// Disabled explicit key binding falls through to enabled user binding, keeping key's own overrides.
	snap.KeyBindings[11] = APIKeyBindingSnapshot{QueueID: &qDisabled.ID, PerKeyMaxOverride: &pkmOverride, RoutingPolicyID: &keyPol}

	// 1. User binding inherited when API key has no explicit binding.
	ctxInherit := snap.ResolveEffectiveContext(100, 999, 99)
	require.Equal(t, qUser.ID, ctxInherit.QueueID)
	require.Equal(t, qUser.Code, ctxInherit.QueueCode)
	require.Equal(t, 1.5, ctxInherit.BillingMultiplier)
	require.Equal(t, userPol, ctxInherit.RoutingPolicyID)
	require.Equal(t, 5, ctxInherit.PerKeyMax)
	require.Equal(t, 10, ctxInherit.PerUserMax)

	// 2. Explicit enabled API key binding wins over user binding.
	ctxKey := snap.ResolveEffectiveContext(100, 10, 99)
	require.Equal(t, qKey.ID, ctxKey.QueueID)
	require.Equal(t, 0.5, ctxKey.BillingMultiplier)
	require.Equal(t, keyPol, ctxKey.RoutingPolicyID)
	require.Equal(t, 3, ctxKey.PerKeyMax)

	// 3. Disabled key binding falls through to enabled user binding.
	ctxFallthrough := snap.ResolveEffectiveContext(100, 11, 99)
	require.Equal(t, qUser.ID, ctxFallthrough.QueueID)
	require.Equal(t, 1.5, ctxFallthrough.BillingMultiplier)
	require.Equal(t, 7, ctxFallthrough.PerKeyMax)
	require.Equal(t, keyPol, ctxFallthrough.RoutingPolicyID)

	// 4. Disabled user binding falls back to built-in default queue.
	ctxDisabledUser := snap.ResolveEffectiveContext(101, 999, 99)
	require.Equal(t, qDef.ID, ctxDisabledUser.QueueID)
	require.Equal(t, 1.0, ctxDisabledUser.BillingMultiplier)
	require.Equal(t, defPol, ctxDisabledUser.RoutingPolicyID)

	// 5. Neither key nor user bound -> built-in default queue.
	ctxDefault := snap.ResolveEffectiveContext(102, 999, 99)
	require.Equal(t, qDef.ID, ctxDefault.QueueID)
}
