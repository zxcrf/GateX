//go:build unit

package qos

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestHardening_ParallelDeepQueueDrain(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t, Options{WakeupPollInterval: 20 * time.Millisecond})
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 64, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "high-qps", 64, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Saturate all 64 slots cleanly.
	holds := make([]func(), 64)
	for i := 0; i < 64; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{
			NativeUserID: int64(i + 1),
			APIKeyID:     10,
			ModelCode:    "high-qps",
			NonBlocking:  true,
		})
		require.NoError(t, err)
		holds[i] = r.Release
	}

	// Queue 40 waiters behind full pool.
	const waiters = 40
	var active atomic.Int64
	var peak atomic.Int64
	var succeeded atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, err := svc.Admit(context.Background(), AdmitRequest{
				NativeUserID: int64(200 + idx),
				APIKeyID:     11,
				ModelCode:    "high-qps",
			})
			if err != nil {
				return
			}
			cur := active.Add(1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(120 * time.Millisecond)
			active.Add(-1)
			r.Release()
			succeeded.Add(1)
		}(i)
	}

	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(context.Background(), queueWaitKey("high-qps", 1)).Result()
		return n == waiters
	}, 2*time.Second, 5*time.Millisecond)

	// Release all 64 slots concurrently and verify parallel admission drains fast with peak >> 1.
	t0 := time.Now()
	var relWG sync.WaitGroup
	for _, fn := range holds {
		relWG.Add(1)
		go func(release func()) {
			defer relWG.Done()
			release()
		}(fn)
	}
	relWG.Wait()
	wg.Wait()
	elapsed := time.Since(t0)

	require.Equal(t, int64(waiters), succeeded.Load())
	require.GreaterOrEqual(t, peak.Load(), int64(16), "expected parallel admission instead of 1-by-1 head serialization")
	require.Less(t, elapsed, 1200*time.Millisecond, "40 waiters sleeping 120ms (4.8s serial) should drain in parallel well under 1.2s")
}

func TestHardening_DeadHeadAutoEvictionAndLiveWaiterHeartbeat(t *testing.T) {
	svc, _, rdb := newTestQoSRedis(t, Options{
		WakeupPollInterval: 20 * time.Millisecond,
		WaitLivenessTTL:    150 * time.Millisecond,
		AdmitTimeout:       200 * time.Millisecond,
	})
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 4, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "jitter-m", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Hold the single slot.
	hold, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "jitter-m"})
	require.NoError(t, err)

	// Seed an abandoned rank-0 dead head expiring in 100ms without a live waiter renewing wait_exp.
	nowMs := time.Now().UnixMilli()
	require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("jitter-m", 1), redis.Z{Score: float64(nowMs - 1000), Member: "dead-head-req"}).Err())
	require.NoError(t, rdb.HSet(context.Background(), waitExpKey("jitter-m"), "dead-head-req", nowMs+100).Err())

	// Live waiter joins behind dead-head and stays waiting for 320ms (> 150ms WaitLivenessTTL)
	// so we simultaneously verify (a) dead-head expires quickly and (b) live waiter heartbeats wait_exp alive.
	done := make(chan error, 1)
	go func() {
		r, aerr := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 11, ModelCode: "jitter-m"})
		if aerr == nil && r.Release != nil {
			r.Release()
		}
		done <- aerr
	}()

	time.Sleep(320 * time.Millisecond)
	hold.Release()

	select {
	case aerr := <-done:
		require.NoError(t, aerr)
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("live waiter did not admit after dead-head expiration and slot release")
	}
}

func TestHardening_FailOpenSetsDegradedAndGhostWaitersSweepOnMetrics(t *testing.T) {
	svc, mr, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "ghost-m", 2, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Seed 5 expired ghost waiters in Redis and verify Metrics() sweeps them immediately.
	pastMs := time.Now().Add(-5 * time.Second).UnixMilli()
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("ghost-%d", i)
		require.NoError(t, rdb.ZAdd(context.Background(), queueWaitKey("ghost-m", 1), redis.Z{Score: float64(pastMs), Member: id}).Err())
		require.NoError(t, rdb.HSet(context.Background(), waitExpKey("ghost-m"), id, pastMs).Err())
	}
	metrics := svc.Metrics(context.Background())
	require.Len(t, metrics.Models, 1)
	require.Equal(t, int64(0), metrics.Models[0].WaitingTotal)
	remCard, _ := rdb.ZCard(context.Background(), queueWaitKey("ghost-m", 1)).Result()
	require.Equal(t, int64(0), remCard)

	// Redis down -> Fail-Open preserves ActionAdmitted with Degraded=true.
	svc.wakeup.Stop(context.Background())
	mr.Close()
	res, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "ghost-m", NonBlocking: true})
	require.NoError(t, err)
	require.Equal(t, ActionAdmitted, res.Action)
	require.True(t, res.Degraded)
	res.Release()
}

func TestHardening_PerKeyLimitRejectsImmediatelyWithoutLocalWait(t *testing.T) {
	svc, _, _ := newTestQoSRedis(t, Options{WakeupPollInterval: 20 * time.Millisecond})
	queues := []*Queue{
		{ID: 1, Code: "limited", Name: "limited", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, PerKeyMax: 2, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "key-m", 100, false)
	snap.KeyBindings[99] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Acquire 2 active per-key slots (saturates per_key_max=2).
	h1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 99, ModelCode: "key-m"})
	require.NoError(t, err)
	h2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 99, ModelCode: "key-m"})
	require.NoError(t, err)

	// 3rd request rejects immediately with ErrKindKeyLimitExceeded (no local L1 queueing).
	t0 := time.Now()
	_, errCap := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 999, APIKeyID: 99, ModelCode: "key-m"})
	require.Less(t, time.Since(t0), 100*time.Millisecond)
	var ae *AdmitError
	require.True(t, errors.As(errCap, &ae))
	require.Equal(t, ErrKindKeyLimitExceeded, ae.Kind)

	// Releasing h1 immediately frees capacity for the next request.
	h1.Release()
	h3, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 3, APIKeyID: 99, ModelCode: "key-m"})
	require.NoError(t, err)
	h3.Release()
	h2.Release()
}

func TestHardening_MetricsBatch76ModelsAndCacheCoalescing(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	svc, _, _ := newTestQoSRedis(t, Options{
		MetricsCacheTTL: 1 * time.Second,
		Now:             func() time.Time { return now },
	})
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool, MinPct: 100, MaxPct: 100, WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 64, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "m-00", 10, false)
	for i := 1; i < 76; i++ {
		code := fmt.Sprintf("m-%02d", i)
		snap.Models[code] = &ModelSnapshot{
			ID:             int64(i + 1),
			Code:           code,
			QoSMode:        ModeInherit,
			PrimarySources: []ModelPrimarySourceState{{AccountID: int64(i + 1), Status: "active", Schedulable: true, Concurrency: 10}},
			Overrides:      make(map[int64]OverrideQuota),
		}
		snap.ModelsByID[int64(i+1)] = snap.Models[code]
	}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	r1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "m-00"})
	require.NoError(t, err)
	defer r1.Release()

	// Concurrent Metrics() calls coalesce via 1s cache & single pipeline without error.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := svc.Metrics(context.Background())
			require.Len(t, m.Models, 76)
			require.Equal(t, int64(1), m.Models[0].InflightTotal)
		}()
	}
	wg.Wait()
}

func TestHardening_WakeupHubContextTimeoutSelfEchoSkipAndPeerDelivery(t *testing.T) {
	mr := miniredis.RunT(t)
	rdbSub := redis.NewClient(&redis.Options{
		Addr:                  mr.Addr(),
		ReadTimeout:           100 * time.Millisecond,
		ContextTimeoutEnabled: true,
	})
	defer func() { _ = rdbSub.Close() }()

	hub := newWakeupHub(rdbSub, "inst-self", nil, nil)
	hub.Start()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		hub.Stop(ctx)
	}()

	chSelfTest, unreg := hub.Register("echo-m", 1, time.Now().Add(time.Second).UnixMilli())
	defer unreg()

	// Stay idle longer than ReadTimeout (100ms) -> Pub/Sub stays connected without timing out.
	time.Sleep(250 * time.Millisecond)

	// Self-echo publish via Redis must be ignored locally.
	require.NoError(t, rdbSub.Publish(context.Background(), wakeupChannel("echo-m"), "inst-self:2").Err())
	select {
	case <-chSelfTest:
		t.Fatal("self-echo wakeup message must be ignored")
	case <-time.After(60 * time.Millisecond):
	}

	// Peer publish must wake local waiter cleanly even after > 2*ReadTimeout idle.
	require.NoError(t, rdbSub.Publish(context.Background(), wakeupChannel("echo-m"), "inst-peer:2").Err())
	select {
	case <-chSelfTest:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("expected peer wakeup after ReadTimeout idle period")
	}
}

func TestHardening_Level1FailOpenDegradedUncertainCleanupAndDetailGlobalMode(t *testing.T) {
	svc, mr, rdb := newTestQoSRedis(t)
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, PerKeyMax: 2, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "tail-m", 4, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	detail, err := svc.GetModelCapacityDetail(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, ModeEnforce, detail.GlobalMode)

	// Case 1: Level-1 acquireKeySlot fail-open propagates Degraded=true and cleans up uncertain key slot.
	nextReqID := svc.instanceID + ":" + strconv.FormatUint(svc.seq.Load()+1, 10)
	require.NoError(t, rdb.ZAdd(context.Background(), apiKeySlotKey(77), redis.Z{
		Score:  float64(time.Now().Add(30 * time.Second).Unix()),
		Member: nextReqID,
	}).Err())
	mr.SetError("simulated redis timeout")
	res1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 77, ModelCode: "tail-m"})
	mr.SetError("")
	require.NoError(t, err)
	require.Equal(t, ActionAdmitted, res1.Action)
	require.True(t, res1.Degraded)
	res1.Release()
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(context.Background(), apiKeySlotKey(77)).Result()
		return n == 0
	}, 2*time.Second, 20*time.Millisecond)

	// Case 2: Level-2 admitModel uncertain timeout fail-open schedules idempotent model-slot cleanup.
	nextReqID2 := svc.instanceID + ":" + strconv.FormatUint(svc.seq.Load()+1, 10)
	require.NoError(t, rdb.ZAdd(context.Background(), inflightKey("tail-m"), redis.Z{
		Score:  float64(time.Now().Add(30 * time.Second).UnixMilli()),
		Member: "1:" + nextReqID2,
	}).Err())
	require.NoError(t, rdb.ZAdd(context.Background(), queueInflightKey("tail-m", 1), redis.Z{
		Score:  float64(time.Now().Add(30 * time.Second).UnixMilli()),
		Member: nextReqID2,
	}).Err())
	mr.SetError("simulated redis timeout")
	res2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 0, ModelCode: "tail-m"})
	mr.SetError("")
	require.NoError(t, err)
	require.Equal(t, ActionAdmitted, res2.Action)
	require.True(t, res2.Degraded)
	res2.Release()
	require.Eventually(t, func() bool {
		n1, _ := rdb.ZCard(context.Background(), inflightKey("tail-m")).Result()
		n2, _ := rdb.ZCard(context.Background(), queueInflightKey("tail-m", 1)).Result()
		return n1 == 0 && n2 == 0
	}, 2*time.Second, 20*time.Millisecond)
}

func TestHardening_EvictedLiveWaiterSelfHealsWithOriginalSeniority(t *testing.T) {
	t.Run("zrem_and_hot_fail_fast_preserves_seniority", func(t *testing.T) {
		svc, _, rdb := newTestQoSRedis(t, Options{
			WakeupPollInterval: 20 * time.Millisecond,
			WaitLivenessTTL:    5 * time.Second,
			AdmitTimeout:       300 * time.Millisecond,
		})
		q := &Queue{
			ID: 1, Code: "default", Name: "default", Priority: 3,
			MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool,
			MinPct: 100, MaxPct: 100,
			WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 4,
			Enabled: true, IsDefault: true,
		}
		snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "heal-m", 1, false)
		require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

		hold, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "heal-m"})
		require.NoError(t, err)

		admitOrder := make(chan string, 2)
		releaseCh := make(chan string, 2)
		var wg sync.WaitGroup
		startWaiter := func(name string, uid int64) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				res, aerr := svc.Admit(context.Background(), AdmitRequest{
					NativeUserID: uid,
					APIKeyID:     uid,
					ModelCode:    "heal-m",
				})
				if aerr != nil {
					admitOrder <- name + ":err:" + aerr.Error()
					return
				}
				admitOrder <- name
				<-releaseCh
				res.Release()
			}()
		}

		// Start senior waiter W1 first, then junior waiter W2.
		startWaiter("W1", 201)
		require.Eventually(t, func() bool {
			n, _ := rdb.ZCard(context.Background(), queueWaitKey("heal-m", 1)).Result()
			return n == 1
		}, 2*time.Second, 5*time.Millisecond)
		w1Members, err := rdb.ZRange(context.Background(), queueWaitKey("heal-m", 1), 0, -1).Result()
		require.NoError(t, err)
		require.Len(t, w1Members, 1)
		w1Member := w1Members[0]

		time.Sleep(15 * time.Millisecond)
		startWaiter("W2", 202)
		require.Eventually(t, func() bool {
			n, _ := rdb.ZCard(context.Background(), queueWaitKey("heal-m", 1)).Result()
			return n == 2
		}, 2*time.Second, 5*time.Millisecond)

		// Evict W1 from waitKey + waitExpKey to simulate transient jitter expiry.
		require.NoError(t, rdb.ZRem(context.Background(), queueWaitKey("heal-m", 1), w1Member).Err())
		require.NoError(t, rdb.HDel(context.Background(), waitExpKey("heal-m"), w1Member).Err())

		// Hot-switch queue to OverflowFailFast while W1 & W2 are alive in wait loop.
		qFF := *q
		qFF.OverflowMode = OverflowFailFast
		snapFF := makeTestSnapshot(ModeEnforce, []*Queue{&qFF}, "heal-m", 1, false)
		require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapFF))

		// Wait until W1 re-attaches itself via mode=3 ahead of W2.
		require.Eventually(t, func() bool {
			rank, rerr := rdb.ZRank(context.Background(), queueWaitKey("heal-m", 1), w1Member).Result()
			return rerr == nil && rank == 0
		}, 2*time.Second, 10*time.Millisecond)

		// Release hold -> W1 must be admitted before W2.
		hold.Release()
		first := <-admitOrder
		require.Equal(t, "W1", first)

		releaseCh <- "done1"
		second := <-admitOrder
		require.Equal(t, "W2", second)

		releaseCh <- "done2"
		wg.Wait()

		inf, _ := rdb.ZCard(context.Background(), inflightKey("heal-m")).Result()
		waitN, _ := rdb.ZCard(context.Background(), queueWaitKey("heal-m", 1)).Result()
		require.Equal(t, int64(0), inf)
		require.Equal(t, int64(0), waitN)
	})

	t.Run("redis_flush_mid_wait_self_heals", func(t *testing.T) {
		svc, mr, rdb := newTestQoSRedis(t, Options{
			WakeupPollInterval: 20 * time.Millisecond,
			WaitLivenessTTL:    5 * time.Second,
			AdmitTimeout:       300 * time.Millisecond,
		})
		q := &Queue{
			ID: 1, Code: "default", Name: "default", Priority: 3,
			MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool,
			MinPct: 100, MaxPct: 100,
			WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 4,
			Enabled: true, IsDefault: true,
		}
		snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "flush-heal-m", 1, false)
		require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

		hold, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "flush-heal-m"})
		require.NoError(t, err)

		resCh := make(chan error, 1)
		go func() {
			res, aerr := svc.Admit(context.Background(), AdmitRequest{
				NativeUserID: 2,
				APIKeyID:     11,
				ModelCode:    "flush-heal-m",
			})
			if aerr == nil && res.Release != nil {
				res.Release()
			}
			resCh <- aerr
		}()

		require.Eventually(t, func() bool {
			n, _ := rdb.ZCard(context.Background(), queueWaitKey("flush-heal-m", 1)).Result()
			return n == 1
		}, 2*time.Second, 5*time.Millisecond)

		// Flush Redis completely mid-wait; waiter must sync meta, re-attach via mode=3, and admit cleanly.
		mr.FlushAll()
		hold.Release()

		select {
		case aerr := <-resCh:
			require.NoError(t, aerr)
		case <-time.After(3 * time.Second):
			t.Fatal("waiter did not recover after Redis FlushAll")
		}

		inf, _ := rdb.ZCard(context.Background(), inflightKey("flush-heal-m")).Result()
		waitN, _ := rdb.ZCard(context.Background(), queueWaitKey("flush-heal-m", 1)).Result()
		require.Equal(t, int64(0), inf)
		require.Equal(t, int64(0), waitN)
	})
}

func TestHardening_L1DegradedWithL2OverflowFallbackResetsMultiplier(t *testing.T) {
	svc, mr, _ := newTestQoSRedis(t)
	q := &Queue{
		ID: 1, Code: "vip-fb", Name: "vip-fb", Priority: 1,
		MaxWaitSeconds: 1, OverflowMode: OverflowFallback,
		MinPct: 100, MaxPct: 100, PerKeyMax: 2, PerUserMax: 2,
		BillingMultiplier: BillingMultiplierPremium,
		Enabled:           true, IsDefault: true,
	}
	snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "l1-fb-m", 0, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Fail only the first L1 script call via a temporary error before restoring Redis for L2 zero_capacity -> overflow_fallback.
	// Use a dedicated userSlotKey/APIKey failure by stopping Redis is all-or-nothing, so verify directly via admitModel with keyDegraded
	// using a miniredis error hook only on EVALSHA for acquireKeySlot? Instead, test via an admitted hook:
	// First confirm normal L2 overflow fallback keeps 1.5x, then simulate L1 degraded flag via a direct unit check of admitModel wrapper.
	normalRes, err := svc.Admit(context.Background(), AdmitRequest{
		NativeUserID: 1,
		APIKeyID:     10,
		ModelCode:    "l1-fb-m",
	})
	require.NoError(t, err)
	require.Equal(t, ActionOverflowFallback, normalRes.Action)
	require.False(t, normalRes.Degraded)
	require.Equal(t, BillingMultiplierPremium, normalRes.BillingMultiplier)
	normalRes.Release()

	// Induce L1 Redis error on acquireKeySlot, then immediately clear error so L2 runs normally on the 0-capacity model.
	// To do this deterministically, hook the first miniredis call that hits the api_key slot.
	origRDB := svc.hot
	_ = mr
	l1ErrDone := atomic.Bool{}
	hookCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// Poll is flaky; use svc.Admit with an already-canceled? No, use keySlot error via wrong type in Redis!
		<-hookCtx.Done()
	}()
	_ = l1ErrDone
	// Force WRONGTYPE exclusively on concurrency:api_key:99 so L1 acquireKeySlot fails open (degraded=true)
	// while L2 model Lua succeeds and returns ActionOverflowFallback on the 1.5x queue.
	require.NoError(t, origRDB.Set(context.Background(), apiKeySlotKey(99), "not-a-zset", 0).Err())
	degRes, err := svc.Admit(context.Background(), AdmitRequest{
		NativeUserID: 2,
		APIKeyID:     99,
		ModelCode:    "l1-fb-m",
	})
	require.NoError(t, err)
	require.Equal(t, ActionOverflowFallback, degRes.Action)
	require.True(t, degRes.Degraded)
	require.Equal(t, BillingMultiplierStandard, degRes.BillingMultiplier)
	require.Equal(t, BillingMultiplierStandard, degRes.Diag.BillingMultiplier)
	degRes.Release()
}

func TestHardening_WaitTimerZeroCapacityReturnsNoCapacityAndFallback(t *testing.T) {
	runCase := func(t *testing.T, allowZeroFB bool) (AdmitResult, error) {
		svc, _, rdb := newTestQoSRedis(t, Options{
			WakeupPollInterval: 5 * time.Second,
			WaitLivenessTTL:    5 * time.Second,
			AdmitTimeout:       300 * time.Millisecond,
		})
		q := &Queue{
			ID: 1, Code: "default", Name: "default", Priority: 3,
			MaxWaitSeconds: 1, OverflowMode: OverflowRetryPool,
			MinPct: 100, MaxPct: 100,
			WaitDepthMode: WaitDepthModeFixed, WaitDepthValue: 4,
			Enabled: true, IsDefault: true,
		}
		snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "wt-zc-m", 1, false)
		require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

		hold, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "wt-zc-m"})
		require.NoError(t, err)
		defer hold.Release()

		type outcome struct {
			res AdmitResult
			err error
		}
		ch := make(chan outcome, 1)
		go func() {
			r, aerr := svc.Admit(context.Background(), AdmitRequest{
				NativeUserID:              2,
				APIKeyID:                  11,
				ModelCode:                 "wt-zc-m",
				AllowZeroCapacityFallback: allowZeroFB,
			})
			ch <- outcome{res: r, err: aerr}
		}()

		require.Eventually(t, func() bool {
			n, _ := rdb.ZCard(context.Background(), queueWaitKey("wt-zc-m", 1)).Result()
			return n == 1
		}, 1*time.Second, 10*time.Millisecond)

		// Drop cm to 0 directly in Redis without publishing wakeup so waitTimer.C observes zero_capacity.
		require.NoError(t, rdb.HSet(context.Background(), metaKey("wt-zc-m"), "cm", "0").Err())

		out := <-ch
		return out.res, out.err
	}

	t.Run("returns_no_capacity", func(t *testing.T) {
		_, err := runCase(t, false)
		var aerr *AdmitError
		require.True(t, errors.As(err, &aerr))
		require.Equal(t, ErrKindNoCapacity, aerr.Kind)
		require.Equal(t, "rejected_zero_capacity", aerr.Diag.Path)
	})

	t.Run("allows_zero_capacity_fallback", func(t *testing.T) {
		res, err := runCase(t, true)
		require.NoError(t, err)
		require.Equal(t, ActionOverflowFallback, res.Action)
		require.Equal(t, "overflow_fallback", res.Diag.Path)
		res.Release()
	})
}

func TestHardening_NonBlockingFailFastReturnsErrKindFailFast(t *testing.T) {
	svc, _, _ := newTestQoSRedis(t)
	q := &Queue{
		ID: 1, Code: "ff", Name: "ff", Priority: 2,
		MaxWaitSeconds: 5, OverflowMode: OverflowFailFast,
		MinPct: 100, MaxPct: 100,
		Enabled: true, IsDefault: true,
	}
	snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "nb-ff-m", 1, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	hold, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "nb-ff-m"})
	require.NoError(t, err)
	defer hold.Release()

	// Direct NonBlocking Admit (WS path).
	_, err = svc.Admit(context.Background(), AdmitRequest{
		NativeUserID: 2,
		APIKeyID:     11,
		ModelCode:    "nb-ff-m",
		NonBlocking:  true,
	})
	var aerr *AdmitError
	require.True(t, errors.As(err, &aerr))
	require.Equal(t, ErrKindFailFast, aerr.Kind)
	require.Equal(t, "rejected_fail_fast", aerr.Diag.Path)

	// SwitchModelSlot (always NonBlocking).
	_, err = svc.SwitchModelSlot(context.Background(), AdmitRequest{
		NativeUserID: 3,
		APIKeyID:     12,
		ModelCode:    "nb-ff-m",
	}, nil, nil)
	aerr = nil
	require.True(t, errors.As(err, &aerr))
	require.Equal(t, ErrKindFailFast, aerr.Kind)
}

func TestHardening_RedisLiveCountsBatchUsesRedisTime(t *testing.T) {
	svc, mr, _ := newTestQoSRedis(t)
	future := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	mr.SetTime(future)

	q := &Queue{
		ID: 1, Code: "default", Name: "default", Priority: 3,
		MaxWaitSeconds: 5, OverflowMode: OverflowRetryPool,
		MinPct: 100, MaxPct: 100,
		Enabled: true, IsDefault: true,
	}
	snap := makeTestSnapshot(ModeEnforce, []*Queue{q}, "clock-m", 2, false)
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Admit writes lease expiration using Redis TIME (future + 30s).
	res, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 10, ModelCode: "clock-m"})
	require.NoError(t, err)
	defer res.Release()

	// Also verify a slot that expired according to Redis TIME (future - 10s), even though it is
	// still > local time.Now() (+1h59m50s), is NOT counted as live!
	pastAccordingToRedis := future.Add(-10 * time.Second).UnixMilli()
	require.NoError(t, svc.hot.ZAdd(context.Background(), inflightKey("clock-m"), redis.Z{
		Score:  float64(pastAccordingToRedis),
		Member: "1:expired-by-redis-clock",
	}).Err())
	require.NoError(t, svc.hot.ZAdd(context.Background(), queueInflightKey("clock-m", 1), redis.Z{
		Score:  float64(pastAccordingToRedis),
		Member: "expired-by-redis-clock",
	}).Err())

	counts := svc.RedisLiveCountsBatch(context.Background(), []string{"clock-m"}, []int64{1})
	require.Equal(t, int64(1), counts["clock-m"].totalInflight)
	require.Equal(t, int64(1), counts["clock-m"].byQ[1][0])
}
