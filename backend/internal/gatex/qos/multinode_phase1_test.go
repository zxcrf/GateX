//go:build unit

package qos

import (
	"context"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

var legacy8PartMetaRegexp = regexp.MustCompile(`^(\d+):(\d+):(\d+):(\d+):([^:]+):(\d+):(\d+):([^:]+)$`)

func newTestQoSNode(t *testing.T, rdb *redis.Client, opt ...Options) *Service {
	t.Helper()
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
	if o.CapacityUpDebounce <= 0 {
		o.CapacityUpDebounce = 30 * time.Second
	}
	svc := New(nil, rdb, o)
	svc.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	})
	return svc
}

func makePhase1Queues(q1Min, q2Min int, q1Hard bool) []*Queue {
	return []*Queue{
		{ID: 1, Code: "realtime", Name: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: q1Min, MaxPct: 100, HardReserve: q1Hard, Enabled: true},
		{ID: 2, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: q2Min, MaxPct: 100, Enabled: true, IsDefault: true},
	}
}

func TestPhase1_MultiNodeCapacityDebounceAndRollingRestart(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	node1 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second, Now: func() time.Time { return t0 }})
	node2 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second, Now: func() time.Time { return t0 }})

	// Attach sqlmock to node3 only for TeamSummary key listing (no schema/loadSnapshot calls).
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	keyCols := []string{"id", "name", "masked_key", "status", "queue_id", "queue_code", "queue_name", "priority", "is_default", "is_vip", "per_key_max", "per_user_max"}
	mock.ExpectQuery("FROM api_keys").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(keyCols))
	mock.ExpectQuery("FROM api_keys").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows(keyCols))

	qs := makePhase1Queues(40, 60, false)
	// t0: Node 1 initializes rawCM = 100 -> eff_cm=100, cm=100.
	snap100 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 100, false)
	snap100.CfgVer = 1
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap100))

	effCM, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "eff_cm").Result()
	require.NoError(t, err)
	require.Equal(t, "100", effCM)
	cm, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cm").Result()
	require.NoError(t, err)
	require.Equal(t, "100", cm)

	// t0+1s: Node 1 sees shrink rawCM=60 -> immediate drop to 60.
	mr.SetTime(t0.Add(1 * time.Second))
	snap60 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 60, false)
	snap60.CfgVer = 1
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap60))
	cm, err = rdb.HGet(ctx, metaKey("deepseek-r1"), "cm").Result()
	require.NoError(t, err)
	require.Equal(t, "60", cm)

	// t0+2s: Node 2 sees recovery rawCM=100 -> enters 30s debounce (eff_cm=60, pending=true).
	mr.SetTime(t0.Add(2 * time.Second))
	require.NoError(t, node2.ReplaceSnapshotForTest(ctx, snap100))

	// t0+15s: Rolling restart — brand-new empty-memory Node 3 joins and syncs rawCM=100.
	mr.SetTime(t0.Add(15 * time.Second))
	node3 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second})
	require.NoError(t, node3.ReplaceSnapshotForTest(ctx, snap100))

	// Dedicated node sharing Redis with sqlmock DB to verify TeamSummary without triggering Reload in GetModelCapacityDetail.
	node3Team := New(db, rdb, Options{CapacityUpDebounce: 30 * time.Second, WakeupPollInterval: 15 * time.Millisecond, AdmitTimeout: 200 * time.Millisecond})
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		node3Team.Stop(c)
	})
	require.NoError(t, node3Team.ReplaceSnapshotForTest(ctx, snap100))

	// All 3 nodes must report EffectiveCM=60 and DebouncePending=true.
	for idx, n := range []*Service{node1, node2, node3} {
		m := n.Metrics(ctx)
		require.Len(t, m.Models, 1, "node %d metrics", idx+1)
		require.Equal(t, 60, m.Models[0].EffectiveCM, "node %d effective_cm", idx+1)
		require.True(t, m.Models[0].DebouncePending, "node %d debounce_pending", idx+1)
		detail, derr := n.GetModelCapacityDetail(ctx, 1)
		require.NoError(t, derr)
		require.Equal(t, 60, detail.EffectiveCM, "node %d detail effective_cm", idx+1)
	}
	teamSum, err := node3Team.TeamSummary(ctx, 7)
	require.NoError(t, err)
	require.Len(t, teamSum.Models, 1)
	require.Equal(t, 60, teamSum.Models[0].EffectiveCM)

	// t0+32s (30s after t0+2s start): Node 3 reconciles -> eff_cm=100, cm=100, pending=false across all nodes.
	mr.SetTime(t0.Add(32 * time.Second))
	node3.reconcileCapacities(ctx)

	for idx, n := range []*Service{node1, node2, node3} {
		m := n.Metrics(ctx)
		require.Len(t, m.Models, 1)
		require.Equal(t, 100, m.Models[0].EffectiveCM, "node %d effective_cm after debounce", idx+1)
		require.False(t, m.Models[0].DebouncePending, "node %d pending after debounce", idx+1)
		detail, derr := n.GetModelCapacityDetail(ctx, 1)
		require.NoError(t, derr)
		require.Equal(t, 100, detail.EffectiveCM)
	}
	teamSum, err = node3Team.TeamSummary(ctx, 7)
	require.NoError(t, err)
	require.Equal(t, 100, teamSum.Models[0].EffectiveCM)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPhase1_SyncMetaDualVersionCAS_RejectsStaleCapEpoch(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	ev1, err := runEvaluateCapacity(ctx, rdb, "deepseek-r1", 100, false, 30*time.Second, 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), ev1.capEpoch)

	// Another node shrinks to 40, advancing cap_epoch to 2 and writing cm=40.
	ev2, err := runEvaluateCapacity(ctx, rdb, "deepseek-r1", 40, false, 30*time.Second, 0)
	require.NoError(t, err)
	require.Greater(t, ev2.capEpoch, ev1.capEpoch)

	slots40 := AllocateSlots(40, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, State: StateActive},
		{QueueID: 2, Priority: 3, MinPct: 60, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, IsDefault: true, State: StateActive},
	})
	res2, err := runSyncMeta(ctx, rdb, "deepseek-r1", 40, false, 2, ev2.capEpoch, 1, slots40)
	require.NoError(t, err)
	require.False(t, res2.staleEpoch)
	require.False(t, res2.staleCfg)

	// Delayed stale writer carrying ev1.capEpoch and cm=100 MUST be rejected.
	slots100 := AllocateSlots(100, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, State: StateActive},
		{QueueID: 2, Priority: 3, MinPct: 60, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, IsDefault: true, State: StateActive},
	})
	staleRes, err := runSyncMeta(ctx, rdb, "deepseek-r1", 100, false, 3, ev1.capEpoch, 1, slots100)
	require.NoError(t, err)
	require.True(t, staleRes.staleEpoch)

	cm, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cm").Result()
	require.NoError(t, err)
	require.Equal(t, "40", cm)
}

func TestPhase1_SyncMetaDualVersionCAS_RejectsStaleCfgVerAndTriggersReload(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	mr.SetTime(time.Unix(1_700_000_000, 0).UTC())

	nodeA := newTestQoSNode(t, rdb)
	nodeB := newTestQoSNode(t, rdb)

	// Node B holds newer cfg_ver=11 (q1=60%, q2=40%), same capacity 100.
	snapNew := makeTestSnapshot(ModeEnforce, makePhase1Queues(60, 40, false), "deepseek-r1", 100, false)
	snapNew.CfgVer = 11
	require.NoError(t, nodeB.ReplaceSnapshotForTest(ctx, snapNew))

	rawQ1AfterB, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "q:1").Result()
	require.NoError(t, err)
	require.Contains(t, rawQ1AfterB, "1:60:100:")
	cfgVerStored, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cfg_ver").Result()
	require.NoError(t, err)
	require.Equal(t, "11", cfgVerStored)

	// Node A holds stale cfg_ver=10 (q1=40%, q2=60%), same capacity 100 -> rejected and triggers async Reload.
	snapOld := makeTestSnapshot(ModeEnforce, makePhase1Queues(40, 60, false), "deepseek-r1", 100, false)
	snapOld.CfgVer = 10
	require.NoError(t, nodeA.ReplaceSnapshotForTest(ctx, snapOld))

	rawQ1AfterA, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "q:1").Result()
	require.NoError(t, err)
	require.Equal(t, rawQ1AfterB, rawQ1AfterA, "stale cfg_ver must not overwrite newer queue quota")
	cfgVerStored, err = rdb.HGet(ctx, metaKey("deepseek-r1"), "cfg_ver").Result()
	require.NoError(t, err)
	require.Equal(t, "11", cfgVerStored)
	require.GreaterOrEqual(t, nodeA.staleCfgReloads.Load(), int64(1), "stale cfg_ver rejection must trigger async Reload")

	// Directly assert syncMetaScript's own stale_cfg CAS guard at matching cap_epoch.
	capEpochStr, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cap_epoch").Result()
	require.NoError(t, err)
	var capEpoch int64
	for _, ch := range capEpochStr {
		capEpoch = capEpoch*10 + int64(ch-'0')
	}
	slotsOld := AllocateSlots(100, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, State: StateActive},
		{QueueID: 2, Priority: 3, MinPct: 60, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, IsDefault: true, State: StateActive},
	})
	directRes, err := runSyncMeta(ctx, rdb, "deepseek-r1", 100, false, 99, capEpoch, 10, slotsOld)
	require.NoError(t, err)
	require.True(t, directRes.staleCfg)
	require.Equal(t, int64(11), directRes.storedCfgVer)
	rawQ1AfterDirect, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "q:1").Result()
	require.NoError(t, err)
	require.Equal(t, rawQ1AfterB, rawQ1AfterDirect)
}

func TestPhase1_RollingUpgradeCompatibility_Legacy8PartMetaFormat(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	// Seed legacy pod metadata (no eff_cm / cap_epoch / cfg_ver).
	require.NoError(t, rdb.HSet(ctx, metaKey("deepseek-r1"),
		"cm", "60",
		"passthrough", "0",
		"ver", "1",
		"q:1", "1:24:60:5000:retry_pool:0:0:active",
		"q:2", "3:36:60:5000:retry_pool:0:0:active",
	).Err())
	require.NoError(t, rdb.SAdd(ctx, activeQueuesKey("deepseek-r1"), "1", "2").Err())

	node := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second})
	snap100 := makeTestSnapshot(ModeEnforce, makePhase1Queues(40, 60, false), "deepseek-r1", 100, false)
	snap100.CfgVer = 1
	require.NoError(t, node.ReplaceSnapshotForTest(ctx, snap100))

	// Must inherit legacy cm=60 and debounce upward move to 100.
	m := node.Metrics(ctx)
	require.Len(t, m.Models, 1)
	require.Equal(t, 60, m.Models[0].EffectiveCM)
	require.True(t, m.Models[0].DebouncePending)

	// After debounce completes, verify q:{qid} still strictly matches 8-part regex.
	mr.SetTime(t0.Add(31 * time.Second))
	node.reconcileCapacities(ctx)
	for _, field := range []string{"q:1", "q:2"} {
		val, err := rdb.HGet(ctx, metaKey("deepseek-r1"), field).Result()
		require.NoError(t, err)
		require.True(t, legacy8PartMetaRegexp.MatchString(val), "%s=%q must keep legacy 8-part format", field, val)
	}
}

func TestPhase1_Step1CrashBeforeStep2_SelfHealsOnNextReconcile(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	node := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second})
	snap100 := makeTestSnapshot(ModeEnforce, makePhase1Queues(40, 60, false), "deepseek-r1", 100, false)
	snap100.CfgVer = 1
	require.NoError(t, node.ReplaceSnapshotForTest(ctx, snap100))

	// Simulate crash after Step 1 only: eff_cm advances to 60 while cm remains 100.
	ev, err := runEvaluateCapacity(ctx, rdb, "deepseek-r1", 60, false, 30*time.Second, 1)
	require.NoError(t, err)
	require.Equal(t, 60, ev.EffectiveCM)
	require.True(t, ev.needMetaSync)
	cmBefore, _ := rdb.HGet(ctx, metaKey("deepseek-r1"), "cm").Result()
	require.Equal(t, "100", cmBefore)

	// Next reconcile sees rawCM=60 (changed=false), but needMetaSync=true self-heals Step 2.
	snap60 := makeTestSnapshot(ModeEnforce, makePhase1Queues(40, 60, false), "deepseek-r1", 60, false)
	snap60.CfgVer = 1
	node.snap.Store(snap60)
	node.reconcileCapacities(ctx)

	cmAfter, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cm").Result()
	require.NoError(t, err)
	require.Equal(t, "60", cmAfter)
}

func TestPhase1_HardReserveSofteningShownInMetricsAndCapacityDetail(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	svc := newTestQoSNode(t, rdb)
	qs := makePhase1Queues(40, 60, true)

	// cm=1: queue 1 takes the sole slot, so AllocateSlots softens HardReserve to false.
	snap1 := makeTestSnapshot(ModeEnforce, qs, "small-m", 1, false)
	snap1.CfgVer = 1
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap1))

	m1 := svc.Metrics(ctx)
	require.Len(t, m1.Models, 1)
	require.False(t, m1.Models[0].Queues[0].HardReserve, "cm=1 must expose softened effective hard_reserve=false")
	require.True(t, m1.Models[0].Queues[0].HardReserveConfigured, "cm=1 must preserve configured hard_reserve=true")
	d1, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.False(t, d1.Allocations[0].HardReserve)
	require.True(t, d1.Allocations[0].HardReserveConfigured)

	// cm=10: queue 1 has 4 < 10 slots, so HardReserve stays true.
	mr.SetTime(t0.Add(1 * time.Second))
	snap10 := makeTestSnapshot(ModeEnforce, qs, "small-m", 10, false)
	snap10.CfgVer = 2
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap10))
	mr.SetTime(t0.Add(32 * time.Second))
	svc.reconcileCapacities(ctx)

	m10 := svc.Metrics(ctx)
	require.Len(t, m10.Models, 1)
	require.True(t, m10.Models[0].Queues[0].HardReserve)
	require.True(t, m10.Models[0].Queues[0].HardReserveConfigured)
	d10, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.True(t, d10.Allocations[0].HardReserve)
	require.True(t, d10.Allocations[0].HardReserveConfigured)
}

func TestPhase1_LiveWaitingTotalAggregatesPublishedModels(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	svc := newTestQoSNode(t, rdb, Options{MetricsCacheTTL: 0})
	qs := makePhase1Queues(40, 60, false)
	snap := makeTestSnapshot(ModeEnforce, qs, "model-a", 10, false)
	snap.Models["model-b"] = &ModelSnapshot{
		ID:             2,
		Code:           "model-b",
		Status:         "published",
		QoSMode:        ModeInherit,
		PrimarySources: []ModelPrimarySourceState{{AccountID: 2, Status: "active", Schedulable: true, Concurrency: 10}},
		Overrides:      make(map[int64]OverrideQuota),
	}
	snap.ModelsByID[2] = snap.Models["model-b"]
	snap.Models["model-draft"] = &ModelSnapshot{
		ID:             3,
		Code:           "model-draft",
		Status:         "draft",
		QoSMode:        ModeInherit,
		PrimarySources: []ModelPrimarySourceState{{AccountID: 3, Status: "active", Schedulable: true, Concurrency: 10}},
		Overrides:      make(map[int64]OverrideQuota),
	}
	snap.ModelsByID[3] = snap.Models["model-draft"]
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snap))

	nowMs := time.Now().UnixMilli()
	// model-a: 2 live waiters + 1 expired ghost waiter
	require.NoError(t, rdb.ZAdd(ctx, queueWaitKey("model-a", 1),
		redis.Z{Score: float64(nowMs + 5000), Member: "a1"},
		redis.Z{Score: float64(nowMs + 5000), Member: "a2"},
		redis.Z{Score: float64(nowMs - 5000), Member: "a-ghost"},
	).Err())
	require.NoError(t, rdb.HSet(ctx, waitExpKey("model-a"),
		"a1", nowMs+5000,
		"a2", nowMs+5000,
		"a-ghost", nowMs-5000,
	).Err())
	// model-b: 3 live waiters across queue 1 and queue 2
	require.NoError(t, rdb.ZAdd(ctx, queueWaitKey("model-b", 1), redis.Z{Score: float64(nowMs + 5000), Member: "b1"}).Err())
	require.NoError(t, rdb.ZAdd(ctx, queueWaitKey("model-b", 2),
		redis.Z{Score: float64(nowMs + 5000), Member: "b2"},
		redis.Z{Score: float64(nowMs + 5000), Member: "b3"},
	).Err())
	require.NoError(t, rdb.HSet(ctx, waitExpKey("model-b"), "b1", nowMs+5000, "b2", nowMs+5000, "b3", nowMs+5000).Err())
	// draft model waiter must be ignored
	require.NoError(t, rdb.ZAdd(ctx, queueWaitKey("model-draft", 1), redis.Z{Score: float64(nowMs + 5000), Member: "d1"}).Err())

	total := svc.LiveWaitingTotal(ctx)
	require.Equal(t, int64(5), total)
	rem, _ := rdb.ZCard(ctx, queueWaitKey("model-a", 1)).Result()
	require.Equal(t, int64(2), rem, "expired ghost waiter must be swept")
}

func TestPhase1_ScheduleChangedCoalescesBurstAndPreventsStarvation(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	// 1. Burst of 50 concurrent calls within 30ms coalesces into exactly 1 callback and stays non-blocking.
	var calls atomic.Int64
	svc := newTestQoSNode(t, rdb, Options{ChangeDebounce: 60 * time.Millisecond})
	svc.onScheduledChange = func(context.Context) {
		calls.Add(1)
	}

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			svc.ScheduleChanged()
		}()
	}
	wg.Wait()
	require.Less(t, time.Since(start), 5*time.Millisecond, "ScheduleChanged must be non-blocking")

	time.Sleep(110 * time.Millisecond)
	require.Equal(t, int64(1), calls.Load(), "burst must coalesce into a single callback")

	// 2. Continuous storm every 15ms for 160ms must NOT starve (fixed window fires >= 2 times).
	calls.Store(0)
	stopStorm := time.Now().Add(160 * time.Millisecond)
	for time.Now().Before(stopStorm) {
		svc.ScheduleChanged()
		time.Sleep(15 * time.Millisecond)
	}
	time.Sleep(90 * time.Millisecond)
	require.GreaterOrEqual(t, calls.Load(), int64(2), "fixed-window debounce must not starve under continuous storm")

	// 3. Default callback increments Redis versionKey and publishes reload broadcast.
	sub := rdb.Subscribe(ctx, configReloadChannel)
	t.Cleanup(func() { _ = sub.Close() })
	_, err := sub.Receive(ctx)
	require.NoError(t, err)

	svcReal := newTestQoSNode(t, rdb, Options{ChangeDebounce: 30 * time.Millisecond})
	svcReal.ScheduleChanged()

	var v1 int64
	require.Eventually(t, func() bool {
		v, gerr := rdb.Get(ctx, versionKey).Result()
		if gerr != nil {
			return false
		}
		parsed, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || parsed <= 0 {
			return false
		}
		v1 = parsed
		return true
	}, time.Second, 10*time.Millisecond)

	select {
	case msg := <-sub.Channel():
		require.NotNil(t, msg)
	case <-time.After(time.Second):
		t.Fatal("expected config reload pubsub message after ScheduleChanged")
	}

	// Second bump increments sequentially by +1.
	svcReal.ScheduleChanged()
	require.Eventually(t, func() bool {
		v, gerr := rdb.Get(ctx, versionKey).Result()
		if gerr != nil {
			return false
		}
		parsed, perr := strconv.ParseInt(v, 10, 64)
		return perr == nil && parsed == v1+1
	}, time.Second, 10*time.Millisecond)
}

func TestPhase1_StaleNodeDoesNotResetPendingDebounceTimer(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	qs := makePhase1Queues(40, 60, false)
	node1 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second, Now: func() time.Time { return t0 }})
	node2 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second, Now: func() time.Time { return t0 }})
	node3 := newTestQoSNode(t, rdb, Options{CapacityUpDebounce: 30 * time.Second, Now: func() time.Time { return t0 }})

	// Init at 100 (CfgVer=1), shrink to 60 (CfgVer=2), recover to 100 (CfgVer=3).
	snap100v1 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 100, false)
	snap100v1.CfgVer = 1
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap100v1))

	mr.SetTime(t0.Add(1 * time.Second))
	snap60v2 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 60, false)
	snap60v2.CfgVer = 2
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap60v2))

	mr.SetTime(t0.Add(2 * time.Second))
	snap100v3 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 100, false)
	snap100v3.CfgVer = 3
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap100v3))

	p0, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "pending_at_ms").Result()
	require.NoError(t, err)
	require.NotEmpty(t, p0)

	// (a) Stale node2 holding CfgVer=2, rawCM=60 reconciles at +5s: rejected, timer untouched, reload triggered.
	mr.SetTime(t0.Add(7 * time.Second))
	node2.snap.Store(snap60v2)
	node2.reconcileCapacities(ctx)
	hp, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "has_pending").Result()
	require.NoError(t, err)
	require.Equal(t, "1", hp)
	pAfterStale, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "pending_at_ms").Result()
	require.NoError(t, err)
	require.Equal(t, p0, pAfterStale)
	require.GreaterOrEqual(t, node2.staleCfgReloads.Load(), int64(1))

	// (b) Same-CfgVer clock-skew sibling holding CfgVer=3, rawCM=60 reconciles at +6s: must not wipe timer.
	mr.SetTime(t0.Add(8 * time.Second))
	snap60v3 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 60, false)
	snap60v3.CfgVer = 3
	node3.snap.Store(snap60v3)
	node3.reconcileCapacities(ctx)
	hp, err = rdb.HGet(ctx, metaKey("deepseek-r1"), "has_pending").Result()
	require.NoError(t, err)
	require.Equal(t, "1", hp)
	pAfterSkew, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "pending_at_ms").Result()
	require.NoError(t, err)
	require.Equal(t, p0, pAfterSkew)

	// (c) Strictly newer failure CfgVer=4, rawCM=60 cancels pending immediately.
	mr.SetTime(t0.Add(9 * time.Second))
	snap60v4 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 60, false)
	snap60v4.CfgVer = 4
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap60v4))
	hp, err = rdb.HGet(ctx, metaKey("deepseek-r1"), "has_pending").Result()
	require.NoError(t, err)
	require.Equal(t, "0", hp)

	// (d) Re-enter pending with CfgVer=5, verify promotion completes at +30s with intact pending_at_ms.
	mr.SetTime(t0.Add(10 * time.Second))
	snap100v5 := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 100, false)
	snap100v5.CfgVer = 5
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap100v5))
	p5, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "pending_at_ms").Result()
	require.NoError(t, err)
	require.NotEmpty(t, p5)

	mr.SetTime(t0.Add(25 * time.Second))
	node2.snap.Store(snap100v5)
	node2.reconcileCapacities(ctx)
	p5Mid, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "pending_at_ms").Result()
	require.NoError(t, err)
	require.Equal(t, p5, p5Mid)

	mr.SetTime(t0.Add(40 * time.Second))
	node2.reconcileCapacities(ctx)
	effCM, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "eff_cm").Result()
	require.NoError(t, err)
	require.Equal(t, "100", effCM)
	hp, err = rdb.HGet(ctx, metaKey("deepseek-r1"), "has_pending").Result()
	require.NoError(t, err)
	require.Equal(t, "0", hp)
}

func TestPhase1_RedisFlushDBDoesNotDeadlockCfgVerOrStormReload(t *testing.T) {
	ctx := context.Background()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	t0 := time.Unix(1_700_000_000, 0).UTC()
	mr.SetTime(t0)

	// Seed versionKey via ensure script and install snapshot on node1.
	v0, err := runEnsureVersion(ctx, rdb, versionKey)
	require.NoError(t, err)
	require.Equal(t, t0.UnixMilli(), v0)

	qs := makePhase1Queues(40, 60, false)
	node1 := newTestQoSNode(t, rdb, Options{
		CapacityUpDebounce:     30 * time.Second,
		StaleCfgReloadCooldown: 2 * time.Second,
		Now:                    func() time.Time { return t0 },
	})
	snapOld := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 100, false)
	snapOld.CfgVer = v0
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snapOld))

	// Simulate Redis FLUSHDB while node1 stays alive with snapOld.CfgVer = v0.
	mr.FlushAll()
	mr.SetTime(t0.Add(5 * time.Second))
	node1.reconcileCapacities(ctx) // writes cap_cfg_ver = v0 into empty Redis.

	capCfgAfterFlush, err := rdb.HGet(ctx, metaKey("deepseek-r1"), "cap_cfg_ver").Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(v0, 10), capCfgAfterFlush)

	// Next Reload seeds versionKey from Redis TIME (> v0), so both scripts succeed cleanly.
	vHealed, err := runEnsureVersion(ctx, rdb, versionKey)
	require.NoError(t, err)
	require.Equal(t, t0.Add(5*time.Second).UnixMilli(), vHealed)
	require.Greater(t, vHealed, v0)

	ev, err := runEvaluateCapacity(ctx, rdb, "deepseek-r1", 80, false, 30*time.Second, vHealed)
	require.NoError(t, err)
	require.False(t, ev.staleCfg)
	require.Equal(t, 80, ev.EffectiveCM)

	slots80 := AllocateSlots(80, []SlotSpec{
		{QueueID: 1, Priority: 1, MinPct: 40, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, State: StateActive},
		{QueueID: 2, Priority: 3, MinPct: 60, MaxPct: 100, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, IsDefault: true, State: StateActive},
	})
	syncRes, err := runSyncMeta(ctx, rdb, "deepseek-r1", 80, false, 2, ev.capEpoch, vHealed, slots80)
	require.NoError(t, err)
	require.False(t, syncRes.staleCfg)
	require.False(t, syncRes.staleEpoch)

	// Simulate NTP backward jump: stored cap_cfg_ver > versionKey -> healVersionFloorIfBehind advances versionKey.
	futureVer := vHealed + 999_999
	require.NoError(t, rdb.HSet(ctx, metaKey("deepseek-r1"), "cap_cfg_ver", strconv.FormatInt(futureVer, 10)).Err())
	evStale, err := runEvaluateCapacity(ctx, rdb, "deepseek-r1", 80, false, 30*time.Second, vHealed)
	require.NoError(t, err)
	require.True(t, evStale.staleCfg)
	require.Equal(t, futureVer, evStale.storedCapCfgVer)

	node1.healVersionFloorIfBehind(ctx, evStale.storedCapCfgVer)
	gotVer, err := rdb.Get(ctx, versionKey).Result()
	require.NoError(t, err)
	require.Equal(t, strconv.FormatInt(futureVer+1, 10), gotVer)

	// Verify triggerAsyncReload cooldown prevents unbounded reload storms.
	var curNow atomic.Int64
	curNow.Store(t0.UnixNano())
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	nodeCD := newTestQoSNode(t, rdb, Options{
		StaleCfgReloadCooldown: 2 * time.Second,
		Now:                    func() time.Time { return time.Unix(0, curNow.Load()) },
	})
	nodeCD.st = newPGStore(db)
	nodeCD.lastAsyncReloadNs.Store(t0.UnixNano())
	for i := 0; i < 10; i++ {
		nodeCD.triggerAsyncReload()
	}
	require.Equal(t, int64(10), nodeCD.staleCfgReloads.Load())
	require.False(t, nodeCD.asyncReloadPending.Load(), "cooldown must suppress async reload spawn")
	time.Sleep(25 * time.Millisecond)
	// No unexpected SQL Begin calls during cooldown.
	require.NoError(t, mock.ExpectationsWereMet())

	// Once cooldown elapses, exactly one reload triggers.
	mock.ExpectBegin().WillReturnError(context.Canceled)
	curNow.Store(t0.Add(3 * time.Second).UnixNano())
	nodeCD.triggerAsyncReload()
	require.Eventually(t, func() bool {
		return mock.ExpectationsWereMet() == nil
	}, time.Second, 10*time.Millisecond)
}
