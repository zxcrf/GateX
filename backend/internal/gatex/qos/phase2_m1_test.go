//go:build unit

package qos

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

var phase2Legacy8PartRegexp = regexp.MustCompile(`^(\d+):(\d+):(\d+):(\d+):([^:]+):(\d+):(\d+):([^:]+)$`)

func strPtr(s string) *string { return &s }
func intPtr(v int) *int       { return &v }

func TestPhase2M1_ComputeWaitDepthAndAllocateSlots(t *testing.T) {
	require.Equal(t, 0, ComputeWaitDepth(10, WaitDepthModePct, 0))
	require.Equal(t, 1, ComputeWaitDepth(1, WaitDepthModePct, 1))
	require.Equal(t, 1, ComputeWaitDepth(1, WaitDepthModePct, 50))
	require.Equal(t, 5, ComputeWaitDepth(10, WaitDepthModePct, 50))
	require.Equal(t, 6, ComputeWaitDepth(11, WaitDepthModePct, 50))
	require.Equal(t, 50, ComputeWaitDepth(10, WaitDepthModePct, 500))
	require.Equal(t, 0, ComputeWaitDepth(0, WaitDepthModePct, 50))
	require.Equal(t, 0, ComputeWaitDepth(10, WaitDepthModeFixed, 0))
	require.Equal(t, 20, ComputeWaitDepth(10, WaitDepthModeFixed, 20))
	require.Equal(t, 20, ComputeWaitDepth(0, WaitDepthModeFixed, 20))
	// Empty mode defaults to ("pct", 50).
	require.Equal(t, 5, ComputeWaitDepth(10, "", 0))
	require.Equal(t, 6, ComputeWaitDepth(11, "", 0))

	// AllocateSlots forces WaitDepth=0 when OverflowMode == OverflowFailFast.
	alloc := AllocateSlots(10, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 25, State: StateActive},
		{QueueID: 2, Priority: 3, MinPct: 60, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, WaitDepthMode: WaitDepthModePct, WaitDepthValue: 50, IsDefault: true, State: StateActive},
	})
	require.Equal(t, 0, alloc[1].WaitDepth)
	require.Equal(t, 5, alloc[2].WaitDepth)

	// Zero capacity keeps WaitDepth=0 for pct, and 0 for fail_fast.
	allocZero := AllocateSlots(0, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 100, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, WaitDepthMode: WaitDepthModePct, WaitDepthValue: 50, IsDefault: true, State: StateActive},
	})
	require.Equal(t, 0, allocZero[1].WaitDepth)
}

func TestPhase2M1_CustomWaitDepthAndZeroDepthFallback(t *testing.T) {
	ctx := context.Background()
	svc, _, rdb := newTestQoSRedis(t, Options{WakeupPollInterval: 15 * time.Millisecond})

	// 1. fixed=2 on retry_pool allows 2 waiters and rejects the 3rd with ErrKindQueueFull.
	qFixed := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100,
		WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 2, Enabled: true, IsDefault: true,
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qFixed}, "m-fixed", 1, false)))
	hold, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-fixed", NonBlocking: true})
	require.NoError(t, err)
	defer hold.Release()

	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done1 := make(chan error, 1)
	done2 := make(chan error, 1)
	go func() {
		r, aerr := svc.Admit(waitCtx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-fixed"})
		if aerr == nil && r.Release != nil {
			r.Release()
		}
		done1 <- aerr
	}()
	go func() {
		r, aerr := svc.Admit(waitCtx, AdmitRequest{NativeUserID: 3, APIKeyID: 3, ModelCode: "m-fixed"})
		if aerr == nil && r.Release != nil {
			r.Release()
		}
		done2 <- aerr
	}()
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(ctx, queueWaitKey("m-fixed", 1)).Result()
		return n == 2
	}, time.Second, 5*time.Millisecond)

	_, errFull := svc.Admit(ctx, AdmitRequest{NativeUserID: 4, APIKeyID: 4, ModelCode: "m-fixed"})
	var ae *AdmitError
	require.ErrorAs(t, errFull, &ae)
	require.Equal(t, ErrKindQueueFull, ae.Kind)
	cancel()
	<-done1
	<-done2

	// 2. pct=0 on retry_pool rejects immediately with ErrKindQueueFull.
	qZeroRetry := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100,
		WaitDepthMode: WaitDepthModePct, WaitDepthValue: 0, Enabled: true, IsDefault: true,
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qZeroRetry}, "m-zretry", 1, false)))
	h2, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-zretry", NonBlocking: true})
	require.NoError(t, err)
	defer h2.Release()

	t0 := time.Now()
	_, errZ := svc.Admit(ctx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-zretry"})
	require.Less(t, time.Since(t0), 150*time.Millisecond)
	require.ErrorAs(t, errZ, &ae)
	require.Equal(t, ErrKindQueueFull, ae.Kind)

	// 3. pct=0 on fallback immediately returns ActionOverflowFallback with ~0ms wait.
	qZeroFB := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowFallback, MinPct: 100, MaxPct: 100,
		WaitDepthMode: WaitDepthModePct, WaitDepthValue: 0, Enabled: true, IsDefault: true,
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qZeroFB}, "m-zfb", 1, false)))
	h3, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-zfb", NonBlocking: true})
	require.NoError(t, err)
	defer h3.Release()

	t1 := time.Now()
	fbRes, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-zfb"})
	require.NoError(t, err)
	require.Less(t, time.Since(t1), 150*time.Millisecond)
	require.Equal(t, ActionOverflowFallback, fbRes.Action)
	fbRes.Release()
}

func TestPhase2M1_FailFastHotSwitchZeroCapShadowAndRollingCompat(t *testing.T) {
	ctx := context.Background()
	svc, _, rdb := newTestQoSRedis(t, Options{WakeupPollInterval: 15 * time.Millisecond, MetricsCacheTTL: -1})

	qFF := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100,
		WaitDepthMode: WaitDepthModePct, WaitDepthValue: 50, Enabled: true, IsDefault: true,
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qFF}, "m-ff", 1, false)))

	// Verify rolling-upgrade compat: q:1 is strictly 8-part, wd:1 is stored separately.
	rawQ1, err := rdb.HGet(ctx, metaKey("m-ff"), "q:1").Result()
	require.NoError(t, err)
	require.Regexp(t, phase2Legacy8PartRegexp, rawQ1)
	rawWD1, err := rdb.HGet(ctx, metaKey("m-ff"), "wd:1").Result()
	require.NoError(t, err)
	require.Equal(t, "0", rawWD1)

	// 1. Free slot admits; full slot rejects immediately (<100ms) with ErrKindFailFast and no wait entry.
	h1, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-ff"})
	require.NoError(t, err)

	t0 := time.Now()
	_, errFF := svc.Admit(ctx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-ff"})
	require.Less(t, time.Since(t0), 100*time.Millisecond)
	var ae *AdmitError
	require.ErrorAs(t, errFF, &ae)
	require.Equal(t, ErrKindFailFast, ae.Kind)
	wCard, _ := rdb.ZCard(ctx, queueWaitKey("m-ff", 1)).Result()
	require.Equal(t, int64(0), wCard)

	// Shadow mode on full fail_fast increments shadowWouldBlock with path shadow_fail_fast.
	snapShadow := makeTestSnapshot(ModeShadow, []*Queue{qFF}, "m-ff", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapShadow))
	sRes, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 3, APIKeyID: 3, ModelCode: "m-ff"})
	require.NoError(t, err)
	require.Equal(t, ActionLegacy, sRes.Action)
	require.Equal(t, "shadow_fail_fast", sRes.Diag.Path)
	mShadow := svc.Metrics(ctx)
	require.Equal(t, int64(1), mShadow.Models[0].Queues[0].ShadowWouldBlock)

	h1.Release()

	// 2. fail_fast + zero capacity still returns ErrKindNoCapacity (503).
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qFF}, "m-zero", 0, false)))
	_, errZero := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-zero"})
	require.ErrorAs(t, errZero, &ae)
	require.Equal(t, ErrKindNoCapacity, ae.Kind)

	// 3. Runtime hot-switch: retry_pool -> R1 queues -> switch to fail_fast -> new R2 fails fast, R1 drains!
	qRetry := *qFF
	qRetry.OverflowMode = OverflowRetryPool
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{&qRetry}, "m-hot", 1, false)))
	hHot, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-hot", NonBlocking: true})
	require.NoError(t, err)

	r1Done := make(chan error, 1)
	go func() {
		r, aerr := svc.Admit(ctx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-hot"})
		if aerr == nil && r.Release != nil {
			r.Release()
		}
		r1Done <- aerr
	}()
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(ctx, queueWaitKey("m-hot", 1)).Result()
		return n == 1
	}, time.Second, 5*time.Millisecond)

	// Hot-switch queue to fail_fast while R1 is already queued.
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qFF}, "m-hot", 1, false)))

	// New arrival R2 immediately fails fast.
	_, errR2 := svc.Admit(ctx, AdmitRequest{NativeUserID: 3, APIKeyID: 3, ModelCode: "m-hot"})
	require.ErrorAs(t, errR2, &ae)
	require.Equal(t, ErrKindFailFast, ae.Kind)

	// Release holder -> R1 drains cleanly and is admitted.
	hHot.Release()
	select {
	case aerr := <-r1Done:
		require.NoError(t, aerr)
	case <-time.After(time.Second):
		t.Fatal("already-queued waiter R1 must drain cleanly after hot-switch to fail_fast")
	}

	// 4. Rolling upgrade fallback: delete wd:1 on retry_pool and verify ceil(maxSlots*50/100) still works.
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{&qRetry}, "m-legacy", 1, false)))
	require.NoError(t, rdb.HDel(ctx, metaKey("m-legacy"), "wd:1").Err())
	hLeg, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-legacy", NonBlocking: true})
	require.NoError(t, err)
	defer hLeg.Release()

	legCtx, legCancel := context.WithCancel(ctx)
	legDone := make(chan error, 1)
	go func() {
		r, aerr := svc.Admit(legCtx, AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "m-legacy"})
		if aerr == nil && r.Release != nil {
			r.Release()
		}
		legDone <- aerr
	}()
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(ctx, queueWaitKey("m-legacy", 1)).Result()
		return n == 1
	}, time.Second, 5*time.Millisecond)
	// Fallback ceil(1*50/100) == 1, so a 2nd waiter rejects with ErrKindQueueFull.
	_, errLegFull := svc.Admit(ctx, AdmitRequest{NativeUserID: 3, APIKeyID: 3, ModelCode: "m-legacy"})
	require.ErrorAs(t, errLegFull, &ae)
	require.Equal(t, ErrKindQueueFull, ae.Kind)
	legCancel()
	<-legDone

	// 5. Shadow mode on retry_pool with wait_depth=0 returns shadow_queue_full.
	qZeroRetry := qRetry
	qZeroRetry.WaitDepthMode = WaitDepthModeFixed
	qZeroRetry.WaitDepthValue = 0
	snapShadowZero := makeTestSnapshot(ModeShadow, []*Queue{&qZeroRetry}, "m-sz", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapShadowZero))
	// Seed 1 inflight entry so pool is full.
	nowMs := time.Now().UnixMilli()
	require.NoError(t, rdb.ZAdd(ctx, inflightKey("m-sz"), redis.Z{Score: float64(nowMs + 10_000), Member: "1:seed"}).Err())
	require.NoError(t, rdb.ZAdd(ctx, queueInflightKey("m-sz", 1), redis.Z{Score: float64(nowMs + 10_000), Member: "seed"}).Err())
	sZeroRes, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "m-sz"})
	require.NoError(t, err)
	require.Equal(t, "shadow_queue_full", sZeroRes.Diag.Path)
}

func TestPhase2M1_ModelOverrideWaitDepthInheritanceAndDetailPreview(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestQoSRedis(t)

	q1 := &Queue{
		ID: 1, Code: "realtime", Name: "realtime", Priority: 1, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 40, MaxPct: 100,
		WaitDepthMode: WaitDepthModePct, WaitDepthValue: 50, PerUserMax: 4, Enabled: true,
	}
	q2 := &Queue{
		ID: 2, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 60, MaxPct: 100,
		WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 12, PerUserMax: 8, Enabled: true, IsDefault: true,
	}
	snap := makeTestSnapshot(ModeEnforce, []*Queue{q1, q2}, "m-ov", 10, false)
	ms := snap.Models["m-ov"]
	ms.QoSOverrideEnabled = true
	// q1 has explicit nullable override = nil/nil -> must inherit global pct 50% (5 slots).
	ms.Overrides[1] = OverrideQuota{MinPct: 50, MaxPct: 100}
	// q2 explicitly overrides wait depth to fixed 3.
	ms.Overrides[2] = OverrideQuota{MinPct: 50, MaxPct: 100, WaitDepthMode: strPtr(WaitDepthModeFixed), WaitDepthValue: intPtr(3)}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap))

	detail, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.Len(t, detail.Allocations, 2)

	a1 := detail.Allocations[0]
	require.Equal(t, int64(1), a1.QueueID)
	require.Nil(t, a1.WaitDepthMode)
	require.Nil(t, a1.WaitDepthValue)
	require.Equal(t, WaitDepthModePct, a1.GlobalWaitDepthMode)
	require.Equal(t, 50, a1.GlobalWaitDepthValue)
	require.Equal(t, WaitDepthModePct, a1.EffectiveWaitDepthMode)
	require.Equal(t, 50, a1.EffectiveWaitDepthValue)
	require.Equal(t, 5, a1.EffectiveWaitDepth)
	require.Equal(t, 4, a1.PerUserMax)

	a2 := detail.Allocations[1]
	require.Equal(t, int64(2), a2.QueueID)
	require.NotNil(t, a2.WaitDepthMode)
	require.Equal(t, WaitDepthModeFixed, *a2.WaitDepthMode)
	require.NotNil(t, a2.WaitDepthValue)
	require.Equal(t, 3, *a2.WaitDepthValue)
	require.Equal(t, WaitDepthModeFixed, a2.GlobalWaitDepthMode)
	require.Equal(t, 12, a2.GlobalWaitDepthValue)
	require.Equal(t, WaitDepthModeFixed, a2.EffectiveWaitDepthMode)
	require.Equal(t, 3, a2.EffectiveWaitDepthValue)
	require.Equal(t, 3, a2.EffectiveWaitDepth)
	require.Equal(t, 8, a2.PerUserMax)
}

func TestPhase2M1_Issue2PerUserMaxL1RollbackIntersectionDyedAndHeartbeat(t *testing.T) {
	ctx := context.Background()
	svc, _, rdb := newTestQoSRedis(t, Options{
		LeaseTTL:          1 * time.Second,
		HeartbeatInterval: 40 * time.Millisecond,
		AdmitTimeout:      200 * time.Millisecond,
	})

	q1 := &Queue{
		ID: 1, Code: "q1", Name: "q1", Priority: 1, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100,
		PerKeyMax: 5, PerUserMax: 2, Enabled: true,
	}
	q2 := &Queue{
		ID: 2, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100,
		PerKeyMax: 0, PerUserMax: 1, Enabled: true, IsDefault: true,
	}
	snap := makeTestSnapshot(ModeEnforce, []*Queue{q1, q2}, "m-u", 20, false)
	// Native user 10 (team A) and native user 20 (team B) share gatex_user_id 500.
	snap.NativeToGatexUser[10] = 500
	snap.NativeToGatexUser[20] = 500
	// Key 1001 and 1002 in q1; key 1003 in q1 with per_key_max_override = 10.
	snap.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &q1.ID}
	snap.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &q1.ID}
	snap.KeyBindings[1003] = APIKeyBindingSnapshot{QueueID: &q1.ID, PerKeyMaxOverride: intPtr(10)}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap))

	// 1. Cross-team same natural person (gatex_user_id=500) shares per_user_max=2 in q1.
	r1, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 10, APIKeyID: 1001, ModelCode: "m-u"})
	require.NoError(t, err)
	r2, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 20, APIKeyID: 1002, ModelCode: "m-u"})
	require.NoError(t, err)

	// 2. Key 1003 has per_key_max_override=10, but intersection with per_user_max=2 MUST reject!
	//    AND Key 1003's pre-acquired api_key lease MUST be rolled back immediately!
	t0 := time.Now()
	_, errUser := svc.Admit(ctx, AdmitRequest{NativeUserID: 10, APIKeyID: 1003, ModelCode: "m-u"})
	require.Less(t, time.Since(t0), 100*time.Millisecond)
	var ae *AdmitError
	require.True(t, errors.As(errUser, &ae))
	require.Equal(t, ErrKindUserLimitExceeded, ae.Kind)
	c1003, err := rdb.ZCard(ctx, apiKeySlotKey(1003)).Result()
	require.NoError(t, err)
	require.Equal(t, int64(0), c1003, "api_key lease must be rolled back immediately on user limit rejection")

	// Shadow mode also detects per_user_max exceedance.
	snapSh := makeTestSnapshot(ModeShadow, []*Queue{q1, q2}, "m-u", 20, false)
	snapSh.NativeToGatexUser = snap.NativeToGatexUser
	snapSh.KeyBindings = snap.KeyBindings
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapSh))
	shRes, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 10, APIKeyID: 1003, ModelCode: "m-u"})
	require.NoError(t, err)
	require.Equal(t, "shadow_user_would_block", shRes.Diag.Path)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap))

	// 3. Queue-scoped isolation: same user saturated q1 (2/2) can still run in q2 (0/1).
	rQ2, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 10, APIKeyID: 2001, ModelCode: "m-u"})
	require.NoError(t, err)

	// 4. Dyed queue migration: move key 1001 from q1 -> q2 while r1 is inflight; releasing r1 deducts from q1's user key, not q2's!
	snapMoved := makeTestSnapshot(ModeEnforce, []*Queue{q1, q2}, "m-u", 20, false)
	snapMoved.NativeToGatexUser = snap.NativeToGatexUser
	snapMoved.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &q2.ID}
	snapMoved.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &q1.ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapMoved))

	r1.Release()
	uQ1After, _ := rdb.ZCard(ctx, userQueueSlotKey(500, 10, 1)).Result()
	uQ2After, _ := rdb.ZCard(ctx, userQueueSlotKey(500, 10, 2)).Result()
	require.Equal(t, int64(1), uQ1After, "only r1 should be removed from q1 dyed user key")
	require.Equal(t, int64(1), uQ2After, "q2 dyed user key must remain untouched")
	r2.Release()
	rQ2.Release()

	// 5. Fallback to native_user_id when unmapped in NativeToGatexUser.
	rNat, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 777, APIKeyID: 3001, ModelCode: "m-u"})
	require.NoError(t, err)
	cNat, _ := rdb.ZCard(ctx, userQueueSlotKey(0, 777, 2)).Result()
	require.Equal(t, int64(1), cNat)
	_, errNat := svc.Admit(ctx, AdmitRequest{NativeUserID: 777, APIKeyID: 3002, ModelCode: "m-u"})
	require.ErrorAs(t, errNat, &ae)
	require.Equal(t, ErrKindUserLimitExceeded, ae.Kind)
	rNat.Release()

	// 6. Non-blocking per_key_max rejection returns ErrKindKeyLimitExceeded immediately.
	qKey := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100,
		PerKeyMax: 1, PerUserMax: 0, Enabled: true, IsDefault: true,
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makeTestSnapshot(ModeEnforce, []*Queue{qKey}, "m-k", 10, false)))
	rk1, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 4001, ModelCode: "m-k"})
	require.NoError(t, err)
	tk := time.Now()
	_, errKey := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 4001, ModelCode: "m-k"})
	require.Less(t, time.Since(tk), 100*time.Millisecond)
	require.ErrorAs(t, errKey, &ae)
	require.Equal(t, ErrKindKeyLimitExceeded, ae.Kind)
	rk1.Release()

	// 7. Heartbeat renews user lease past initial score timestamp.
	svcHB, _, rdbHB := newTestQoSRedis(t, Options{
		LeaseTTL:          1 * time.Second,
		HeartbeatInterval: 35 * time.Millisecond,
		AdmitTimeout:      200 * time.Millisecond,
	})
	qHB := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5,
		OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100,
		PerKeyMax: 0, PerUserMax: 1, Enabled: true, IsDefault: true,
	}
	snapHB := makeTestSnapshot(ModeEnforce, []*Queue{qHB}, "m-hb", 5, false)
	snapHB.NativeToGatexUser[88] = 880
	require.NoError(t, svcHB.ReplaceSnapshotForTest(ctx, snapHB))
	rhb, err := svcHB.Admit(ctx, AdmitRequest{NativeUserID: 88, APIKeyID: 5001, ModelCode: "m-hb"})
	require.NoError(t, err)
	userKey := userQueueSlotKey(880, 88, 1)
	zBefore, err := rdbHB.ZRangeWithScores(ctx, userKey, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, zBefore, 1)
	// Wait > 1s so Redis Unix second advances and heartbeat renews score upward.
	time.Sleep(1100 * time.Millisecond)
	zAfter, err := rdbHB.ZRangeWithScores(ctx, userKey, 0, -1).Result()
	require.NoError(t, err)
	require.Len(t, zAfter, 1)
	require.Greater(t, zAfter[0].Score, zBefore[0].Score, "lease heartbeat must renew user slot timestamp")
	rhb.Release()
}
