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
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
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
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 2, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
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

func TestHardening_PerKeyWaitCapAndReleaseWakeup(t *testing.T) {
	svc, _, _ := newTestQoSRedis(t, Options{WakeupPollInterval: 20 * time.Millisecond})
	queues := []*Queue{
		{ID: 1, Code: "limited", Name: "limited", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, PerKeyMax: 2, Enabled: true, IsDefault: true},
	}
	snap := makeTestSnapshot(ModeEnforce, queues, "key-m", 100, false)
	snap.KeyBindings[99] = APIKeyBindingSnapshot{QueueID: &queues[0].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Acquire 2 active per-key slots (saturates per_key_max=2).
	h1, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 1, APIKeyID: 99, ModelCode: "key-m"})
	require.NoError(t, err)
	h2, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 2, APIKeyID: 99, ModelCode: "key-m"})
	require.NoError(t, err)

	// Fill local per-key wait cap (min=16 when 2*per_key_max < 16).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var waiterWG sync.WaitGroup
	var wokenAdmit atomic.Int64
	for i := 0; i < 16; i++ {
		waiterWG.Add(1)
		go func(idx int) {
			defer waiterWG.Done()
			r, aerr := svc.Admit(ctx, AdmitRequest{NativeUserID: int64(10 + idx), APIKeyID: 99, ModelCode: "key-m"})
			if aerr == nil {
				wokenAdmit.Add(1)
				if r.Release != nil {
					r.Release()
				}
			}
		}(i)
	}
	require.Eventually(t, func() bool {
		svc.wakeup.mu.Lock()
		n := len(svc.wakeup.keyWaiters[99])
		svc.wakeup.mu.Unlock()
		return n == 16
	}, 2*time.Second, 5*time.Millisecond)

	// 17th waiter rejects fast with ErrKindQueueFull (no 5s spin-polling stall).
	t0 := time.Now()
	_, errCap := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 999, APIKeyID: 99, ModelCode: "key-m"})
	require.Less(t, time.Since(t0), 100*time.Millisecond)
	var ae *AdmitError
	require.True(t, errors.As(errCap, &ae))
	require.Equal(t, ErrKindQueueFull, ae.Kind)

	// Releasing h1 and h2 wakes queued waiters quickly.
	h1.Release()
	h2.Release()
	require.Eventually(t, func() bool {
		return wokenAdmit.Load() >= 2
	}, 300*time.Millisecond, 5*time.Millisecond)
	cancel()
	waiterWG.Wait()
}

func TestHardening_MetricsBatch76ModelsAndCacheCoalescing(t *testing.T) {
	now := time.Unix(1_750_000_000, 0)
	svc, _, _ := newTestQoSRedis(t, Options{
		MetricsCacheTTL: 1 * time.Second,
		Now:             func() time.Time { return now },
	})
	queues := []*Queue{
		{ID: 1, Code: "default", Name: "default", Priority: 3, MaxWaitSeconds: 5, OverflowMode: OverflowFailFast, MinPct: 100, MaxPct: 100, Enabled: true, IsDefault: true},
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
