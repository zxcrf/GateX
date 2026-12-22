//go:build unit

package qos

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newPhase2M2Node(t *testing.T, addr string, opt Options) *Service {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = rdb.Close() })
	svc := New(nil, rdb, opt)
	svc.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	})
	return svc
}

func makePhase2M2Snapshot(mode string, queues []*Queue, models ...*ModelSnapshot) *Snapshot {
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
	for _, ms := range models {
		c := canonicalModelKeyPart(ms.Code)
		ms.Code = c
		if ms.Overrides == nil {
			ms.Overrides = make(map[int64]OverrideQuota)
		}
		snap.Models[c] = ms
		snap.ModelsByID[ms.ID] = ms
	}
	return snap
}

func TestPhase2M2_ClusterDailyStatsFlushMergeAndTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, shanghaiTZ)
	nowFn := func() time.Time { return now }

	opt := Options{
		Now:                nowFn,
		MetricsCacheTTL:    -1,
		StatsFlushInterval: time.Hour, // drive flushes deterministically
	}
	node1 := newPhase2M2Node(t, mr.Addr(), opt)
	node2 := newPhase2M2Node(t, mr.Addr(), opt)

	q1 := &Queue{ID: 1, Code: "realtime", Name: "realtime", Priority: 1, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true}
	snap := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1}, &ModelSnapshot{
		ID: 1, Code: "gpt-5", Status: "published",
		PrimarySources: []ModelPrimarySourceState{{AccountID: 1, AccountName: "p1", Status: "active", Schedulable: true, Concurrency: 10}},
	})
	require.NoError(t, node1.ReplaceSnapshotForTest(ctx, snap))
	require.NoError(t, node2.ReplaceSnapshotForTest(ctx, snap))
	// node1's initial capacity evaluation 0 -> 10 already records 1 cm_change.
	baseCMChanges := node1.metrics.cmChanges("gpt-5")

	// Record traffic on node1 and node2.
	c1 := node1.metrics.counter("gpt-5", 1)
	c1.incAdmitted()
	c1.incEnqueued()
	c1.incOverflow()
	c1.incTimeoutRejected()
	c1.incRejected()
	c1.observeWait(200)
	c1.observeWait(400)
	node1.metrics.recordCMChange("gpt-5")

	c2 := node2.metrics.counter("gpt-5", 1)
	c2.incAdmitted()
	c2.incAdmitted()
	c2.incEnqueued()
	c2.incBusyRejected()
	c2.incRejected()
	c2.observeWait(2000)
	c2.observeWait(8000)

	// Flush node1 only; node2 still has unflushed pending deltas.
	node1.FlushStats(ctx)

	expectedKey := statsKey("gpt-5", "20261220")
	require.Equal(t, "qos:stats:{gpt-5}:20261220", expectedKey)
	require.True(t, strings.Contains(expectedKey, "{gpt-5}"), "only model code in braces for Redis Cluster")
	require.True(t, mr.Exists(expectedKey))
	ttl := mr.TTL(expectedKey)
	require.Greater(t, ttl, 6*24*time.Hour)
	require.LessOrEqual(t, ttl, 7*24*time.Hour)

	// Node1 reads cluster_daily (flushed node1); Node2 reads cluster_daily (flushed node1 + pending node2).
	m1 := node1.Metrics(ctx)
	require.Equal(t, "cluster_daily", m1.StatsScope)
	require.Equal(t, "2026-12-20", m1.StatsDate)
	require.Equal(t, int64(1), m1.Models[0].Queues[0].AdmittedTotal)
	require.Equal(t, baseCMChanges+1, m1.Models[0].CMChangesTotal)

	m2Before := node2.Metrics(ctx)
	require.Equal(t, "cluster_daily", m2Before.StatsScope)
	require.Equal(t, int64(3), m2Before.Models[0].Queues[0].AdmittedTotal)
	require.Equal(t, int64(2), m2Before.Models[0].Queues[0].EnqueuedTotal)
	require.Equal(t, int64(1), m2Before.Models[0].Queues[0].OverflowTotal)
	require.Equal(t, int64(1), m2Before.Models[0].Queues[0].TimeoutRejectedTotal)
	require.Equal(t, int64(1), m2Before.Models[0].Queues[0].BusyRejectedTotal)
	require.Equal(t, int64(2), m2Before.Models[0].Queues[0].RejectedTotal)

	// Flush node2 -> zero double-count! Both nodes agree on exact cluster totals and merged P50/P95.
	node2.FlushStats(ctx)
	for _, n := range []*Service{node1, node2} {
		m := n.Metrics(ctx)
		qm := m.Models[0].Queues[0]
		require.Equal(t, "cluster_daily", m.StatsScope)
		require.Equal(t, "2026-12-20", m.StatsDate)
		require.Equal(t, int64(3), qm.AdmittedTotal)
		require.Equal(t, int64(2), qm.EnqueuedTotal)
		require.Equal(t, int64(1), qm.OverflowTotal)
		require.Equal(t, int64(1), qm.TimeoutRejectedTotal)
		require.Equal(t, int64(1), qm.BusyRejectedTotal)
		require.Equal(t, int64(2), qm.RejectedTotal)
		require.Equal(t, baseCMChanges+1, m.Models[0].CMChangesTotal)
		// 4 wait samples across buckets: 200ms (<=500), 400ms (<=500), 2000ms (<=3000), 8000ms (<=10000).
		// P50 lands in <=500ms, P95 lands in <=10000ms.
		require.Greater(t, qm.WaitP50Ms, int64(0))
		require.LessOrEqual(t, qm.WaitP50Ms, int64(500))
		require.Greater(t, qm.WaitP95Ms, int64(3000))
		require.LessOrEqual(t, qm.WaitP95Ms, int64(10000))
		require.LessOrEqual(t, qm.WaitP50Ms, qm.WaitP95Ms)
	}

	// Asia/Shanghai day rollover isolates next day.
	now = now.Add(24 * time.Hour)
	mNext := node1.Metrics(ctx)
	require.Equal(t, "cluster_daily", mNext.StatsScope)
	require.Equal(t, "2026-12-21", mNext.StatsDate)
	require.Equal(t, int64(0), mNext.Models[0].Queues[0].AdmittedTotal)
	require.Equal(t, int64(0), mNext.Models[0].CMChangesTotal)
}

func TestPhase2M2_StatsRedisOutageFallsBackWithoutBacklog(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, shanghaiTZ)

	svc := newPhase2M2Node(t, mr.Addr(), Options{
		Now:                func() time.Time { return now },
		MetricsCacheTTL:    -1,
		StatsFlushInterval: time.Hour,
	})
	q1 := &Queue{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true}
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, makePhase2M2Snapshot(ModeEnforce, []*Queue{q1}, &ModelSnapshot{
		ID: 1, Code: "m1", Status: "published",
		PrimarySources: []ModelPrimarySourceState{{AccountID: 1, AccountName: "p1", Status: "active", Schedulable: true, Concurrency: 5}},
	})))

	mr.Close()

	ctr := svc.metrics.counter("m1", 1)
	ctr.incAdmitted()
	ctr.incAdmitted()

	// Flush fails silently (rate-limited warn) and MUST drop failed deltas (no backlog).
	svc.FlushStats(ctx)
	require.Equal(t, int64(0), svc.metrics.peekPending("m1", 1).admitted)

	// Metrics falls back cleanly to node_local showing local cumulative total.
	m := svc.Metrics(ctx)
	require.Equal(t, "node_local", m.StatsScope)
	require.Equal(t, "2026-12-20", m.StatsDate)
	require.Equal(t, int64(2), m.Models[0].Queues[0].AdmittedTotal)
}

func TestPhase2M2_SharedProviderOversubscriptionAndOtherCM(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	svc := newPhase2M2Node(t, mr.Addr(), Options{MetricsCacheTTL: -1, StatsFlushInterval: time.Hour})

	q1 := &Queue{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true}
	shared := ModelPrimarySourceState{AccountID: 10, AccountName: "openai-shared", Status: "active", Schedulable: true, Concurrency: 20, Region: "external", PerformanceTier: "normal"}
	solo := ModelPrimarySourceState{AccountID: 11, AccountName: "solo-node", Status: "active", Schedulable: true, Concurrency: 8, Region: "internal", PerformanceTier: "fast"}

	// Case 1: exact fit 10 + 10 = 20 -> 0 warnings, SharedOtherCM = 10.
	snapFit := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1},
		&ModelSnapshot{ID: 1, Code: "m-a", Status: "published", CappedCM: 10, PrimarySources: []ModelPrimarySourceState{shared}},
		&ModelSnapshot{ID: 2, Code: "m-b", Status: "published", CappedCM: 10, PrimarySources: []ModelPrimarySourceState{shared}},
		&ModelSnapshot{ID: 3, Code: "m-solo", Status: "published", CappedCM: 0, PrimarySources: []ModelPrimarySourceState{solo}},
	)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapFit))
	mFit := svc.Metrics(ctx)
	require.Empty(t, mFit.SharedProviderWarnings)
	dA, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, dA.SharedProviderWarnings)
	require.Equal(t, 10, dA.PrimarySources[0].SharedOtherCM)
	require.Equal(t, []string{"m-b"}, dA.PrimarySources[0].SharedModelCodes)
	require.Equal(t, "external", dA.PrimarySources[0].Region)
	require.Equal(t, "normal", dA.PrimarySources[0].PerformanceTier)

	// Case 2: oversubscribed 15 + 10 = 25 > 20 (advance past 30s expansion debounce) -> warning on both m-a, m-b, and MetricsSnapshot.
	snapOver := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1},
		&ModelSnapshot{ID: 1, Code: "m-a", Status: "published", CappedCM: 15, PrimarySources: []ModelPrimarySourceState{shared}},
		&ModelSnapshot{ID: 2, Code: "m-b", Status: "published", CappedCM: 10, PrimarySources: []ModelPrimarySourceState{shared}},
		&ModelSnapshot{ID: 3, Code: "m-solo", Status: "published", CappedCM: 0, PrimarySources: []ModelPrimarySourceState{solo}},
	)
	now := time.Now().UTC()
	mr.SetTime(now)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapOver))
	mr.SetTime(now.Add(31 * time.Second))
	svc.reconcileCapacities(ctx)
	mOver := svc.Metrics(ctx)
	require.Len(t, mOver.SharedProviderWarnings, 1)
	require.Equal(t, int64(10), mOver.SharedProviderWarnings[0].AccountID)
	require.Equal(t, 20, mOver.SharedProviderWarnings[0].ProviderConcurrency)
	require.Equal(t, 25, mOver.SharedProviderWarnings[0].SumEffectiveCM)
	dOverA, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.Len(t, dOverA.SharedProviderWarnings, 1)
	dSolo, err := svc.GetModelCapacityDetail(ctx, 3)
	require.NoError(t, err)
	require.Empty(t, dSolo.SharedProviderWarnings)

	// Case 3: passthrough model + finite shared provider -> warning.
	unlimited := ModelPrimarySourceState{AccountID: 12, AccountName: "unlim", Status: "active", Schedulable: true, Concurrency: 0}
	snapPT := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1},
		&ModelSnapshot{ID: 1, Code: "m-pt", Status: "published", CappedCM: 0, PrimarySources: []ModelPrimarySourceState{shared, unlimited}},
		&ModelSnapshot{ID: 2, Code: "m-b", Status: "published", CappedCM: 5, PrimarySources: []ModelPrimarySourceState{shared}},
	)
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapPT))
	mPT := svc.Metrics(ctx)
	require.Len(t, mPT.SharedProviderWarnings, 1)
	require.True(t, mPT.SharedProviderWarnings[0].HasUnlimitedModel)
}

func TestPhase2M2_MixedHardIsolationWarnings(t *testing.T) {
	mr := miniredis.RunT(t)
	ctx := context.Background()
	svc := newPhase2M2Node(t, mr.Addr(), Options{MetricsCacheTTL: -1, StatsFlushInterval: time.Hour})

	polID := int64(5)
	q1 := &Queue{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, RoutingPolicyID: &polID, Enabled: true, IsDefault: true}

	mixed := &ModelSnapshot{
		ID: 1, Code: "m-mixed", Status: "published",
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 1, AccountName: "int-fast", Status: "active", Schedulable: true, Concurrency: 5, Region: "internal", PerformanceTier: "fast"},
			{AccountID: 2, AccountName: "ext-norm", Status: "active", Schedulable: true, Concurrency: 5, Region: "external", PerformanceTier: "normal"},
		},
	}
	homo := &ModelSnapshot{
		ID: 2, Code: "m-homo", Status: "published",
		PrimarySources: []ModelPrimarySourceState{
			{AccountID: 3, AccountName: "int-a", Status: "active", Schedulable: true, Concurrency: 5, Region: "internal", PerformanceTier: "fast"},
		},
	}

	snapWarn := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1}, mixed, homo)
	snapWarn.RoutingPolicies = map[int64]RoutingPolicySummary{
		polID: {ID: polID, Code: "strict", Name: "严格隔离", SensitiveHardFilter: true, VIPFastTierEnabled: true, VIPFastTierAction: "hard_filter", IsDefault: true},
	}
	snapWarn.DefaultRoutingPolicyID = polID
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapWarn))

	dMixed, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.Len(t, dMixed.IsolationWarnings, 2)
	kinds := []string{dMixed.IsolationWarnings[0].Kind, dMixed.IsolationWarnings[1].Kind}
	require.ElementsMatch(t, []string{"region_hard_filter", "vip_hard_filter"}, kinds)

	dHomo, err := svc.GetModelCapacityDetail(ctx, 2)
	require.NoError(t, err)
	require.Empty(t, dHomo.IsolationWarnings)

	// Switching policy to prefer_only & sensitive off -> 0 warnings.
	snapOK := makePhase2M2Snapshot(ModeEnforce, []*Queue{q1}, mixed, homo)
	snapOK.RoutingPolicies = map[int64]RoutingPolicySummary{
		polID: {ID: polID, Code: "soft", Name: "软优选", SensitiveHardFilter: false, VIPFastTierEnabled: true, VIPFastTierAction: "prefer_only", IsDefault: true},
	}
	snapOK.DefaultRoutingPolicyID = polID
	require.NoError(t, svc.ReplaceSnapshotForTest(ctx, snapOK))
	dMixedOK, err := svc.GetModelCapacityDetail(ctx, 1)
	require.NoError(t, err)
	require.Empty(t, dMixedOK.IsolationWarnings)
}
