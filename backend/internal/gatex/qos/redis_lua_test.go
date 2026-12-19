//go:build unit

package qos

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newTestQoSRedis(t *testing.T, opt ...Options) (*Service, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	var o Options
	if len(opt) > 0 {
		o = opt[0]
	}
	if o.WakeupPollInterval <= 0 {
		o.WakeupPollInterval = 15 * time.Millisecond
	}
	if o.AdmitTimeout <= 0 {
		o.AdmitTimeout = 200 * time.Millisecond
	}
	if o.LeaseTTL <= 0 {
		o.LeaseTTL = 30 * time.Second
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = 5 * time.Second
	}
	svc := New(nil, rdb, o)
	svc.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	})
	return svc, mr, rdb
}

func makeTestSnapshot(mode string, queues []*Queue, modelCode string, cm int, passthrough bool) *Snapshot {
	snap := newEmptySnapshot()
	snap.GlobalMode = mode
	for _, q := range queues {
		snap.Queues[q.ID] = q
		if q.Enabled {
			snap.EnabledQueues = append(snap.EnabledQueues, q)
			if q.IsDefault {
				snap.DefaultQueueID = q.ID
			}
		}
	}
	var srcConc int
	if passthrough {
		srcConc = 0
	} else {
		srcConc = cm
	}
	var sources []ModelPrimarySourceState
	if cm > 0 || passthrough {
		sources = []ModelPrimarySourceState{{
			AccountID:   1,
			AccountName: "p1",
			Status:      "active",
			Schedulable: true,
			Concurrency: srcConc,
		}}
	}
	snap.Models[canonicalModelKeyPart(modelCode)] = &ModelSnapshot{
		ID:             1,
		Code:           canonicalModelKeyPart(modelCode),
		QoSMode:        ModeInherit,
		PrimarySources: sources,
		Overrides:      make(map[int64]OverrideQuota),
	}
	snap.ModelsByID[1] = snap.Models[canonicalModelKeyPart(modelCode)]
	return snap
}

func TestRedisLua_200GoroutinesZeroOversell(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t, Options{AdmitTimeout: 2 * time.Second, WakeupPollInterval: 10 * time.Millisecond})
	queues := []*Queue{
		{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 100, Enabled: true},
		{ID: 2, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 100, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 10, false)
	snap.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	snap.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &queues[1].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	var inFlight atomic.Int64
	var maxObserved atomic.Int64
	var admitted atomic.Int64

	var wg sync.WaitGroup
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			keyID := int64(1002)
			if idx%2 == 0 {
				keyID = 1001
			}
			res, err := svc.Admit(context.Background(), AdmitRequest{
				NativeUserID: int64(idx + 1),
				APIKeyID:     keyID,
				ModelCode:    "deepseek-r1",
			})
			if err != nil {
				return
			}
			admitted.Add(1)
			cur := inFlight.Add(1)
			for {
				prev := maxObserved.Load()
				if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			inFlight.Add(-1)
			res.Release()
		}(i)
	}
	wg.Wait()

	require.Greater(t, admitted.Load(), int64(50))
	require.LessOrEqual(t, maxObserved.Load(), int64(10))

	tot, err := rdb.ZCard(context.Background(), inflightKey("deepseek-r1")).Result()
	require.NoError(t, err)
	require.Equal(t, int64(0), tot)
}

func TestRedisLua_AntiStealDuringWakeupGap(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true},
		{ID: 2, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 2, false)
	snap.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	snap.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &queues[1].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Hold 1 slot so 1 capacity remains free (simulating a release before waiter wakes).
	r1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 1002, ModelCode: "deepseek-r1"})
	require.NoError(t, err)
	defer r1.Release()

	// Seed a P1 waiter into q1:wait directly so we test Lua's anti-steal barrier cleanly.
	nowMs := time.Now().UnixMilli()
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("deepseek-r1", 1), redis.Z{Score: float64(nowMs), Member: "waiter-1"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("deepseek-r1"), "waiter-1", nowMs+10_000).Err())

	// Non-blocking P3 request must NOT steal the remaining free slot when Q1 has an eligible waiter.
	_, err = svc.Admit(context.Background(), AdmitRequest{
		NativeUserID: 2,
		APIKeyID:     1002,
		ModelCode:    "deepseek-r1",
		NonBlocking:  true,
	})
	require.Error(t, err)

	// Waiter-1 itself acquires when polled via mode=0.
	st, dq, err := svc.runAdmitLua(context.Background(), "deepseek-r1", 1, "waiter-1", 0, 7000, 0)
	require.NoError(t, err)
	require.Equal(t, "admitted", st)
	require.Equal(t, int64(1), dq)
}

func TestRedisLua_Tier1UnderGuaranteedAndTier2Priority(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 40, MaxPct: 100, Enabled: true},
		{ID: 2, Code: "agent", Priority: 2, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 30, MaxPct: 100, Enabled: true},
		{ID: 3, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 30, MaxPct: 100, Enabled: true, IsDefault: true},
	}
	// C_m = 10 -> Q1 min=4, Q2 min=3, Q3(default) min=3.
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 10, false)
	snap.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	snap.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &queues[1].ID}
	snap.KeyBindings[1003] = APIKeyBindingSnapshot{QueueID: &queues[2].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Put Q1 already AT its guarantee (4 inflight -> 100%), Q2=0 (0%), Q3=0 (0%). Total uTotal=4 < 10.
	var rels []func()
	for i := 0; i < 4; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(i + 1), APIKeyID: 1001, ModelCode: "deepseek-r1"})
		require.NoError(t, err)
		rels = append(rels, r.Release)
	}
	defer func() {
		for _, fn := range rels {
			fn()
		}
	}()

	// Seed Q3 (P3, under-guaranteed 0/3=0%) waiter.
	nowMs := time.Now().UnixMilli()
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("deepseek-r1", 3), redis.Z{Score: float64(nowMs), Member: "q3-w"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("deepseek-r1"), "q3-w", nowMs+10_000).Err())

	// Even though Q1 is P1, Q1 is satisfied (4/4) while Q3 is under-guaranteed (0/3): Tier 1 blocks Q1!
	_, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 99, APIKeyID: 1001, ModelCode: "deepseek-r1", NonBlocking: true})
	require.Error(t, err)

	// Put Q2 and Q4 in competition under Tier 2 (no under-guaranteed queues waiting):
	// Set C_m=8 -> Q1 min=3, Q2 min=2, Q3(def) min=3, Q4(bat) min=0 max=50% (max=4).
	require.NoError(t, rdb.ZRem(context.Background(), queueWaitKey("deepseek-r1", 3), "q3-w").Err())
	q4 := &Queue{ID: 4, Code: "batch", Priority: 4, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, MinPct: 0, MaxPct: 50, Enabled: true}
	q1T := &Queue{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 37, MaxPct: 100, Enabled: true}
	q2T := &Queue{ID: 2, Code: "agent", Priority: 2, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 25, MaxPct: 100, Enabled: true}
	q3T := &Queue{ID: 3, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 38, MaxPct: 100, Enabled: true, IsDefault: true}
	snapT2 := makeTestSnapshot(ModeEnforce, []*Queue{q1T, q2T, q3T, q4}, "deepseek-r1", 8, false)
	snapT2.KeyBindings = map[int64]APIKeyBindingSnapshot{
		1001: {QueueID: &q1T.ID},
		1002: {QueueID: &q2T.ID},
		1003: {QueueID: &q3T.ID},
		1004: {QueueID: &q4.ID},
	}
	// Clear prior slots and occupy 7/8 so all mins are met (Q1=4>=3? Wait Q1 already holds 4!
	// With Q2=2, Q3=1? Wait: if C_m=6: Q1 min=2, Q2 min=1, Q3(def) min=3. Actually start fresh on a clean model "model-t2"!)
	_ = snapT2

	snapM2 := makeTestSnapshot(ModeEnforce, []*Queue{q1T, q2T, q3T, q4}, "model-t2", 7, false)
	snapM2.KeyBindings = snapT2.KeyBindings
	// At C_m=7: Q1 min=2, Q2 min=1, Q3 min=4? No Q3 38%->2 + remainder 2? Wait:
	// floor(7*0.37)=2, floor(7*0.25)=1, floor(7*0.38)=2 => R=2 -> Q3(def) gets 4.
	// Hold Q2=2 (>=min 1), Q4=1 (>=min 0), Q1=2 (min 2), total=5 -> Q3 min=2? Wait:
	// To test pure Tier 2 without Tier 1 interference, use 4 queues where default min=0? No default covers remainder!
	// Wait: if Q1 min=25%, Q2 min=25%, Q3(def) min=50%, Q4 min=0% max=100%, and C_m=4 -> min: Q1=1, Q2=1, Q3=2, Q4=0.
	// Suppose Q1=1, Q2=1, Q3=2 occupy 4 slots, NO! At C_m=6: Q1=1, Q2=1, Q3=4? No Q1(25%)=1,Q2(25%)=1,Q3(50%)=3 -> R=1 -> def gets 4? No floor(6*0.25)=1, floor(6*0.25)=1, floor(6*0.50)=3 => sum=5 => def=4 -> 1+1+4=6, max C_m=6.
	// Oh! Why would ALL mins sum to C_m? Because sum(min_slots) == C_m! Wait: any queue with u > min borrows from a queue whose u < min IF total == C_m, UNLESS a queue has ZERO demand and total < C_m!
	// If Q1 (min=1) has u=1, Q2 (min=1) has u=1, Q3 (min=2) has u=2, total=4 == C_m. If Q3 has 0 waiters and Q1=0, C_m=4 with Q3(u=0) -> wait Q3 isn't waiting!
	// So when Q1=1, Q2=1, Q3=2 -> all waiting queues Q2 (satisfied u2=1>=1) & Q4 (satisfied u4=0>=0): total inflight = Q1(1)+Q2(1)+Q3(2) would be full, UNLESS we raise C_m=5 with min=(20,20,60,0):
	// Wait: floor(5*0.2)=1, floor(5*0.2)=1, floor(5*0.6)=3 => sum min = 5, Q1=1, Q2=1, Q3=2? Still Q3 under if Q3 has waiter, NOT if Q3 is NOT waiting!
	// Exactly! Tier 1 only checks WAITING queues that are under-guaranteed!
	// So put Q1=1, Q2=1, Q3=2 (uTotal=4 < C_m=5: Q3 has 0 waiters -> NOT an under-guaranteed WAITER!).
	// Seed P4 waiter in Q4:wait. Now P2 arrives in Q2 -> P2 (priority 2) beats P4 (priority 4) in Tier 2!
	_ = snapM2
	q1C := &Queue{ID: 11, Code: "q1", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 20, MaxPct: 100, Enabled: true}
	q2C := &Queue{ID: 12, Code: "q2", Priority: 2, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 20, MaxPct: 100, Enabled: true}
	q3C := &Queue{ID: 13, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 60, MaxPct: 100, Enabled: true, IsDefault: true}
	q4C := &Queue{ID: 14, Code: "q4", Priority: 4, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, MinPct: 0, MaxPct: 100, Enabled: true}
	snapT2Clean := makeTestSnapshot(ModeEnforce, []*Queue{q1C, q2C, q3C, q4C}, "model-t2", 5, false)
	snapT2Clean.KeyBindings = map[int64]APIKeyBindingSnapshot{
		2001: {QueueID: &q1C.ID},
		2002: {QueueID: &q2C.ID},
		2003: {QueueID: &q3C.ID},
		2004: {QueueID: &q4C.ID},
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapT2Clean))

	rQ1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 2001, ModelCode: "model-t2"})
	require.NoError(t, err)
	defer rQ1.Release()
	rQ2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 2002, ModelCode: "model-t2"})
	require.NoError(t, err)
	defer rQ2.Release()
	rQ3a, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 3, APIKeyID: 2003, ModelCode: "model-t2"})
	require.NoError(t, err)
	defer rQ3a.Release()
	rQ3b, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 4, APIKeyID: 2003, ModelCode: "model-t2"})
	require.NoError(t, err)
	defer rQ3b.Release()
	// Now uTotal=4 < 5; Q2 has 1/1 (satisfied), Q4 has 0/0 (satisfied), no under-guaranteed queue is waiting!
	// Seed P2 waiter in q2:wait (waitScore=now+1000) and confirm P4 is blocked by P2 in Tier 2.
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("model-t2", 12), redis.Z{Score: float64(nowMs + 1000), Member: "q2-waiter"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("model-t2"), "q2-waiter", nowMs+10_000).Err())

	_, err = svc.Admit(context.Background(), AdmitRequest{NativeUserID: 5, APIKeyID: 2004, ModelCode: "model-t2", NonBlocking: true})
	require.Error(t, err, "Tier 2 must block P4 when higher-priority P2 has an eligible waiter")
	require.NoError(t, rdb.ZRem(context.Background(), queueWaitKey("model-t2", 12), "q2-waiter").Err())

	// Reverse test: with P4 waiter waiting, P2 arrives and steals ahead of P4!
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("model-t2", 14), redis.Z{Score: float64(nowMs), Member: "q4-waiter"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("model-t2"), "q4-waiter", nowMs+10_000).Err())
	rP2Win, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 6, APIKeyID: 2002, ModelCode: "model-t2", NonBlocking: true})
	require.NoError(t, err, "Tier 2 P2 must precede P4 waiter")
	rP2Win.Release()
}

func TestRedisLua_Tier2PriorityAndTier3VIPJumpAndAging(t *testing.T) {
	svc, _, _ := newTestQoSRedis(t)
	// Single queue C_m=1 with maxWait=2s -> normal T_age = 1s (fixed wait depth 4 so VIP and normal can both queue).
	queues := []*Queue{
		{ID: 1, Code: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 4, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 1, false)
	snap.NativeToGatexUser[200] = 2000
	snap.UserVIPs[2000] = true
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	holder, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "deepseek-r1"})
	require.NoError(t, err)

	var order []string
	var orderMu sync.Mutex
	record := func(s string) {
		orderMu.Lock()
		order = append(order, s)
		orderMu.Unlock()
	}

	// Normal #1 enters first (waitScore = t0 + 1000ms).
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "deepseek-r1"})
		if err == nil {
			record("normal-1")
			r.Release()
		}
	}()
	time.Sleep(40 * time.Millisecond)

	// VIP arrives 40ms later (waitScore = t0 + 40ms < t0 + 1000ms): MUST jump ahead of normal-1.
	wg.Add(1)
	go func() {
		defer wg.Done()
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 200, APIKeyID: 3, ModelCode: "deepseek-r1"})
		if err == nil {
			record("vip-early")
			time.Sleep(20 * time.Millisecond)
			r.Release()
		}
	}()
	time.Sleep(40 * time.Millisecond)

	holder.Release()
	wg.Wait()

	require.Equal(t, []string{"vip-early", "normal-1"}, order)

	// Test lockless T_age aging: normal waiter ages past 1s, so late VIP arriving AFTER 1.1s
	// has score t0+1100 > t0+1000 and must line up AFTER aged normal!
	order = nil
	holder2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 1, ModelCode: "deepseek-r1"})
	require.NoError(t, err)

	// Bump wait seconds to 4s -> T_age = 2s vs wait=4s, wait even better keep 4s (T_age=2s)
	queues[0].MaxWaitSeconds = 4
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	var wg2 sync.WaitGroup
	wg2.Add(1)
	go func() {
		defer wg2.Done()
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 2, ModelCode: "deepseek-r1"})
		if err == nil {
			record("normal-aged")
			time.Sleep(20 * time.Millisecond)
			r.Release()
		}
	}()
	time.Sleep(2100 * time.Millisecond) // past 2s T_age!

	wg2.Add(1)
	go func() {
		defer wg2.Done()
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 200, APIKeyID: 3, ModelCode: "deepseek-r1"})
		if err == nil {
			record("vip-late")
			r.Release()
		}
	}()
	time.Sleep(40 * time.Millisecond)

	holder2.Release()
	wg2.Wait()

	require.Equal(t, []string{"normal-aged", "vip-late"}, order)
}

func TestRedisLua_HardReserveGuardsIdleGuarantee(t *testing.T) {
	svc, _, _ := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 2, OverflowMode: OverflowFailFast, MinPct: 40, MaxPct: 80, HardReserve: true, Enabled: true},
		{ID: 2, Code: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowFailFast, MinPct: 60, MaxPct: 100, Enabled: true, IsDefault: true},
	}
	// cm=10 -> Q1 min=4 (hard-reserved), Q2 min=6 max=10.
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 10, false)
	snap.KeyBindings[1001] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	snap.KeyBindings[1002] = APIKeyBindingSnapshot{QueueID: &queues[1].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Q2 tries to acquire 7 slots while Q1 is idle: hard reserve caps Q2 at 6!
	var q2Rels []func()
	for i := 0; i < 6; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 1002, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err, "q2 slot %d should pass", i)
		q2Rels = append(q2Rels, r.Release)
	}
	defer func() {
		for _, fn := range q2Rels {
			fn()
		}
	}()

	// 7th Q2 request is blocked by Q1's 4 hard-reserved slots (uTotal=6 + 1 + 4 = 11 > 10).
	_, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 1002, ModelCode: "deepseek-r1", NonBlocking: true})
	require.Error(t, err)

	// Meanwhile Q1 gets all 4 of its hard-reserved slots with zero queueing!
	for i := 0; i < 4; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 1001, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err, "q1 hard reserve slot %d", i)
		defer r.Release()
	}
}

func TestRedisLua_PerKeyMaxTwoLevelIsolation(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, PerKeyMax: 2, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 10, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	r1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 55, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)
	r2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 55, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)

	// 3rd request from same runaway key 55 is rejected without consuming model slot!
	_, err = svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 55, ModelCode: "deepseek-r1", NonBlocking: true})
	require.Error(t, err)

	// Sibling key 56 in the exact same queue succeeds cleanly!
	r3, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 56, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)

	// Reverse release cleans up both concurrency:api_key:* and qos:{m}:inflight.
	r1.Release()
	r2.Release()
	r3.Release()

	c55, err := rdb.ZCard(context.Background(), apiKeySlotKey(55)).Result()
	require.NoError(t, err)
	require.Equal(t, int64(0), c55)
	mTot, err := rdb.ZCard(context.Background(), inflightKey("deepseek-r1")).Result()
	require.NoError(t, err)
	require.Equal(t, int64(0), mTot)
}

func TestRedisLua_OrphanWaitExpEviction(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Inject a crashed pod's orphan head into :wait whose wait_exp is in the past!
	pastMs := time.Now().Add(-5 * time.Second).UnixMilli()
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("deepseek-r1", 1), redis.Z{Score: 1, Member: "crashed-pod-req"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("deepseek-r1"), "crashed-pod-req", pastMs).Err())

	// Next live arrival atomically evicts the expired orphan head and admits immediately!
	r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)
	defer r.Release()

	wCard, _ := rdb.ZCard(context.Background(), queueWaitKey("deepseek-r1", 1)).Result()
	require.Equal(t, int64(0), wCard)
}

func TestRedisLua_DyedSnapshotLiveKeyMigrationAndDrainingQueue(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t)
	qOld := &Queue{ID: 10, Code: "old", Priority: 2, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true}
	qNew := &Queue{ID: 20, Code: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true, IsDefault: true}

	snap1 := makeTestSnapshot(ModeEnforce, []*Queue{qOld, qNew}, "deepseek-r1", 4, false)
	snap1.KeyBindings[777] = APIKeyBindingSnapshot{QueueID: &qOld.ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap1))

	// In-flight request admits under oldQueueID=10.
	inFlightOld, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 777, ModelCode: "deepseek-r1"})
	require.NoError(t, err)
	require.Equal(t, int64(10), inFlightOld.QueueID)

	// Migrate key 777 to queue 20 AND disable old queue 10 while inflightOld is active
	// (also seed an active waiter in qOld so syncMeta keeps qOld as 'draining').
	nowMs := time.Now().UnixMilli()
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("deepseek-r1", 10), redis.Z{Score: float64(nowMs), Member: "old-waiter"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("deepseek-r1"), "old-waiter", nowMs+10_000).Err())

	qOldDisabled := *qOld
	qOldDisabled.Enabled = false
	qNewFull := *qNew
	qNewFull.MinPct = 100
	snap2 := makeTestSnapshot(ModeEnforce, []*Queue{&qOldDisabled, &qNewFull}, "deepseek-r1", 4, false)
	snap2.KeyBindings[777] = APIKeyBindingSnapshot{QueueID: &qNewFull.ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap2))

	// Verify Redis meta preserved q:10 in state=draining with min_slots=0!
	rawQ10, err := rdb.HGet(context.Background(), metaKey("deepseek-r1"), "q:10").Result()
	require.NoError(t, err)
	require.Contains(t, rawQ10, ":draining")

	// Draining waiter old-waiter can still be admitted by Lua (mode=0), then released cleanly!
	st, dq, err := svc.runAdmitLua(context.Background(), "deepseek-r1", 10, "old-waiter", 0, 7000, 0)
	require.NoError(t, err)
	require.Equal(t, "admitted", st)
	require.Equal(t, int64(10), dq)
	require.NoError(t, releaseSlotScript.Run(context.Background(), svc.hot,
		[]string{inflightKey("deepseek-r1"), queueInflightKey("deepseek-r1", 10)}, "10:old-waiter", "old-waiter").Err())

	// New request for key 777 runs in new queue 20 cleanly.
	inFlightNew, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 777, ModelCode: "deepseek-r1"})
	require.NoError(t, err)
	require.Equal(t, int64(20), inFlightNew.QueueID)

	// Releasing old request deducts ONLY from old queue 10, never corrupting queue 20.
	inFlightOld.Release()
	c10, _ := rdb.ZCard(context.Background(), queueInflightKey("deepseek-r1", 10)).Result()
	c20, _ := rdb.ZCard(context.Background(), queueInflightKey("deepseek-r1", 20)).Result()
	require.Equal(t, int64(0), c10)
	require.Equal(t, int64(1), c20)

	inFlightNew.Release()
	// Re-sync now that q:10 has 0 inflight & 0 wait: syncMeta prunes q:10 from meta.
	_, err = svc.SyncModelMeta(context.Background(), "deepseek-r1")
	require.NoError(t, err)
	existsQ10, _ := rdb.HExists(context.Background(), metaKey("deepseek-r1"), "q:10").Result()
	require.False(t, existsQ10)
}

func TestRedisLua_PassthroughToQueueingAndShadowAndFailOpen(t *testing.T) {
	svc, mr, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
	}

	// 1. Passthrough mode STILL tracks inflight in Redis!
	snapPT := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 0, true)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapPT))

	r1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)
	r2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 11, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)
	cnt, _ := rdb.ZCard(context.Background(), inflightKey("deepseek-r1")).Result()
	require.Equal(t, int64(2), cnt)

	// Unlimited source drops offline -> capacity immediately drops to finite C_m=2!
	snapFinite := makeTestSnapshot(ModeEnforce, queues, "deepseek-r1", 2, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapFinite))

	// Because passthrough accounted both active requests, a 3rd arrival is blocked immediately (0 oversell)!
	_, err = svc.Admit(context.Background(), AdmitRequest{NativeUserID: 3, APIKeyID: 12, ModelCode: "deepseek-r1", NonBlocking: true})
	require.Error(t, err)
	r1.Release()
	r2.Release()

	// 2. Shadow mode runs read-only Lua, does not block and leaves Redis empty.
	snapShadow := makeTestSnapshot(ModeShadow, queues, "deepseek-r1", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapShadow))
	sRes, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "deepseek-r1"})
	require.NoError(t, err)
	require.Equal(t, ActionLegacy, sRes.Action)
	cntAfterShadow, _ := rdb.ZCard(context.Background(), inflightKey("deepseek-r1")).Result()
	require.Equal(t, int64(0), cntAfterShadow)
	m := svc.Metrics(context.Background())
	require.Equal(t, int64(1), m.Models[0].Queues[0].ShadowTotal)

	// 3. Redis down -> 200ms Fail-Open lets traffic through cleanly.
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapFinite))
	svc.wakeup.Stop(context.Background())
	mr.Close()
	foRes, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "deepseek-r1", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, ActionAdmitted, foRes.Action)
	foRes.Release()
}

func TestRedisLua_ZeroCapacityOverflowAndSwitchModelSlot(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc, _, rdb := newTestQoSRedis(t, Options{
		CapacityUpDebounce: 30 * time.Second,
		Now:                func() time.Time { return now },
	})
	qFallback := &Queue{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 3, OverflowMode: OverflowFallback, MinPct: 50, MaxPct: 100, Enabled: true}
	qDef := &Queue{ID: 2, Code: "default", Priority: 3, MaxWaitSeconds: 3, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true, IsDefault: true}

	snap := makeTestSnapshot(ModeEnforce, []*Queue{qFallback, qDef}, "model-a", 0, false)
	// Also add model-b with capacity=2
	snap.Models["model-b"] = &ModelSnapshot{
		ID:             2,
		Code:           "model-b",
		QoSMode:        ModeInherit,
		PrimarySources: []ModelPrimarySourceState{{AccountID: 2, Status: "active", Schedulable: true, Concurrency: 2}},
		Overrides:      make(map[int64]OverrideQuota),
	}
	snap.ModelsByID[2] = snap.Models["model-b"]
	snap.KeyBindings[50] = APIKeyBindingSnapshot{QueueID: &qFallback.ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Zero capacity on model-a + fallback + non-sensitive -> ActionOverflowFallback
	ovRes, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 50, ModelCode: "model-a"})
	require.NoError(t, err)
	require.Equal(t, ActionOverflowFallback, ovRes.Action)
	ovRes.Release()

	// Zero capacity + SensitiveHardFilter -> hard reject 503 (never overflow external fallback!)
	_, err = svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 50, ModelCode: "model-a", SensitiveHardFilter: true})
	var aerr *AdmitError
	require.True(t, errors.As(err, &aerr))
	require.Equal(t, ErrKindNoCapacity, aerr.Kind)

	// SwitchModelSlot: restore capacity=2 and advance injected clock past 30s upward debounce.
	now = now.Add(time.Second)
	snap.Models["model-a"].PrimarySources = []ModelPrimarySourceState{{AccountID: 1, Status: "active", Schedulable: true, Concurrency: 2}}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))
	now = now.Add(31 * time.Second)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	rA, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 50, ModelCode: "model-a"})
	require.NoError(t, err)
	require.Equal(t, ActionAdmitted, rA.Action)
	cA, _ := rdb.ZCard(context.Background(), inflightKey("model-a")).Result()
	require.Equal(t, int64(1), cA)

	rB, err := svc.SwitchModelSlot(context.Background(), AdmitRequest{
		NativeUserID: 1,
		APIKeyID:     50,
		ModelCode:    "model-b",
	}, rA.Release, func(_ context.Context, target string) error {
		// By the time allowCheck runs, model-a MUST already have 0 inflight!
		curA, _ := rdb.ZCard(context.Background(), inflightKey("model-a")).Result()
		require.Equal(t, int64(0), curA)
		require.Equal(t, "model-b", target)
		return nil
	})
	require.NoError(t, err)
	cB, _ := rdb.ZCard(context.Background(), inflightKey("model-b")).Result()
	require.Equal(t, int64(1), cB)
	rB.Release()

	_ = strconv.Itoa(1)
}

func TestRedisLua_RejectionBreakdownCounters(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	svc, _, _ := newTestQoSRedis(t, Options{
		WakeupPollInterval: 15 * time.Millisecond,
		MetricsCacheTTL:    -1,
		Now:                func() time.Time { return now },
	})
	qFB := &Queue{ID: 1, Code: "realtime", Priority: 1, MaxWaitSeconds: 1, OverflowMode: OverflowFallback, MinPct: 50, MaxPct: 100, Enabled: true}
	qDef := &Queue{ID: 2, Code: "default", Priority: 3, MaxWaitSeconds: 1, OverflowMode: OverflowRetryPool, MinPct: 50, MaxPct: 100, Enabled: true, IsDefault: true}

	snap := makeTestSnapshot(ModeEnforce, []*Queue{qFB, qDef}, "model-full", 1, false)
	snap.Models["model-zero"] = &ModelSnapshot{
		ID:        2,
		Code:      "model-zero",
		QoSMode:   ModeInherit,
		Overrides: make(map[int64]OverrideQuota),
	}
	snap.ModelsByID[2] = snap.Models["model-zero"]
	snap.KeyBindings[20] = APIKeyBindingSnapshot{QueueID: &qFB.ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	ctx := context.Background()

	// 1. zero_capacity reject -> NoCapacityRejectedTotal == 1.
	_, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "model-zero"})
	var aerr *AdmitError
	require.ErrorAs(t, err, &aerr)
	require.Equal(t, ErrKindNoCapacity, aerr.Kind)

	// Occupy the single slot on model-full using qDef.
	holder, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "model-full"})
	require.NoError(t, err)
	defer holder.Release()

	// 2. NonBlocking SwitchModelSlot onto full model-full -> BusyRejectedTotal == 1, TimeoutTotal == 0.
	_, err = svc.SwitchModelSlot(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 11, ModelCode: "model-full"}, nil, nil)
	require.ErrorAs(t, err, &aerr)
	require.Equal(t, ErrKindQueueTimeout, aerr.Kind)

	// 3. Blocking timeout on OverflowRetryPool queue -> TimeoutTotal == 1, TimeoutRejectedTotal == 1.
	_, err = svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 12, ModelCode: "model-full"})
	require.ErrorAs(t, err, &aerr)
	require.Equal(t, ErrKindQueueTimeout, aerr.Kind)

	// 4. Blocking timeout on OverflowFallback queue -> ActionOverflowFallback (OverflowTotal == 1, TimeoutRejectedTotal == 0).
	fbRes, err := svc.Admit(ctx, AdmitRequest{NativeUserID: 1, APIKeyID: 20, ModelCode: "model-full"})
	require.NoError(t, err)
	require.Equal(t, ActionOverflowFallback, fbRes.Action)
	fbRes.Release()

	met := svc.Metrics(ctx)
	byModel := make(map[string]map[string]QueueMetrics, len(met.Models))
	for _, m := range met.Models {
		qm := make(map[string]QueueMetrics, len(m.Queues))
		for _, q := range m.Queues {
			require.Equal(t,
				q.TimeoutRejectedTotal+q.QueueFullTotal+q.BusyRejectedTotal+q.NoCapacityRejectedTotal,
				q.RejectedTotal,
				"rejected_total invariant failed for model=%s queue=%s", m.ModelCode, q.QueueCode,
			)
			qm[q.QueueCode] = q
		}
		byModel[m.ModelCode] = qm
	}

	zDef := byModel["model-zero"]["default"]
	require.Equal(t, int64(1), zDef.NoCapacityRejectedTotal)
	require.Equal(t, int64(1), zDef.RejectedTotal)

	fDef := byModel["model-full"]["default"]
	require.Equal(t, int64(1), fDef.BusyRejectedTotal)
	require.Equal(t, int64(1), fDef.TimeoutTotal)
	require.Equal(t, int64(1), fDef.TimeoutRejectedTotal)
	require.Equal(t, int64(0), fDef.QueueFullTotal)
	require.Equal(t, int64(0), fDef.NoCapacityRejectedTotal)
	require.Equal(t, int64(2), fDef.RejectedTotal)

	fFB := byModel["model-full"]["realtime"]
	require.Equal(t, int64(1), fFB.TimeoutTotal)
	require.Equal(t, int64(1), fFB.OverflowTotal)
	require.Equal(t, int64(0), fFB.TimeoutRejectedTotal)
	require.Equal(t, int64(0), fFB.RejectedTotal)
}

// runAdmitLua is runAdmitLuaEx reduced to the status and the dyed queue, for the tests.
func (s *Service) runAdmitLua(ctx context.Context, model string, targetQID int64, reqID string, ageDelayMs, waitExpOffsetMs int64, mode int) (status string, dyedQID int64, err error) {
	res, err := s.runAdmitLuaEx(ctx, model, targetQID, reqID, ageDelayMs, waitExpOffsetMs, mode)
	if err != nil {
		return "", 0, err
	}
	return res.status, res.dyedQID, nil
}
