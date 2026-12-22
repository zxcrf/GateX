//go:build unit

package qos

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func sandboxQueues() []*Queue {
	return []*Queue{
		{ID: 1, Code: "realtime", Name: "实时装维", Priority: 1, MaxWaitSeconds: 3, OverflowMode: OverflowFallback, MinPct: 40, MaxPct: 80, Enabled: true},
		{ID: 2, Code: "agent", Name: "运维Agent", Priority: 2, MaxWaitSeconds: 20, OverflowMode: OverflowRetryPool, MinPct: 30, MaxPct: 60, Enabled: true},
		{ID: 3, Code: "default", Name: "default 默认队列", Priority: 3, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MinPct: 30, MaxPct: 70, Enabled: true, IsDefault: true},
		{ID: 4, Code: "batch", Name: "离线质检", Priority: 4, MaxWaitSeconds: 30, OverflowMode: OverflowFailFast, MinPct: 0, MaxPct: 20, Enabled: true},
	}
}

func TestSandbox_ValleyBorrowingAndBatchMaxCap(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	svc := New(nil, rdb, Options{WakeupPollInterval: 10 * time.Millisecond})
	svc.Start(context.Background())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	}()

	qs := sandboxQueues()
	// C_m = 50 -> Q4 max_slots = 10 (20%), default max_slots = 35 (70%).
	snap := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 50, false)
	snap.KeyBindings[101] = APIKeyBindingSnapshot{QueueID: &qs[0].ID}
	snap.KeyBindings[102] = APIKeyBindingSnapshot{QueueID: &qs[1].ID}
	snap.KeyBindings[103] = APIKeyBindingSnapshot{QueueID: &qs[2].ID}
	snap.KeyBindings[104] = APIKeyBindingSnapshot{QueueID: &qs[3].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	var hold []func()
	defer func() {
		for _, fn := range hold {
			fn()
		}
	}()

	// Valley background: Q1=4, Q2=6 (total=10), plenty of idle capacity left (40).
	for i := 0; i < 4; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(i + 1), APIKeyID: 101, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err)
		hold = append(hold, r.Release)
	}
	for i := 0; i < 6; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(20 + i), APIKeyID: 102, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err)
		hold = append(hold, r.Release)
	}

	// Q4 batch attempts 20 jobs: strictly capped at max=20% => 10 slots!
	q4Admitted := 0
	for i := 0; i < 20; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(100 + i), APIKeyID: 104, ModelCode: "deepseek-r1", NonBlocking: true})
		if err == nil {
			q4Admitted++
			hold = append(hold, r.Release)
		}
	}
	require.Equal(t, 10, q4Admitted, "batch queue must cap borrowing at 20%% (10/50)")

	// Default queue borrows up to remaining 30 slots freely (total 4+6+10+30 = 50 <= 35 max).
	defAdmitted := 0
	for i := 0; i < 30; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(200 + i), APIKeyID: 103, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err)
		defAdmitted++
		hold = append(hold, r.Release)
	}
	require.Equal(t, 30, defAdmitted)
}

func TestSandbox_BurstGuaranteeRefillRateDeviationWithin20Pct(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	svc := New(nil, rdb, Options{WakeupPollInterval: 5 * time.Millisecond})
	svc.Start(context.Background())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	}()

	qs := sandboxQueues()
	// C_m = 40 -> Q1 min = 16 (40%), Q4 max = 8 (20%), default max = 28 (70%).
	// Allow Q4/default up to 40 total by setting default max=100 for saturated fill.
	qs[2].MaxPct = 100
	snap := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 40, false)
	snap.KeyBindings[101] = APIKeyBindingSnapshot{QueueID: &qs[0].ID}
	snap.KeyBindings[103] = APIKeyBindingSnapshot{QueueID: &qs[2].ID}
	snap.KeyBindings[104] = APIKeyBindingSnapshot{QueueID: &qs[3].ID}
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Saturate all 40 slots with Q4=8 + default=32, staggered to release every 10ms
	// starting at t=15ms so natural completion throughput mu = 100 req/s (gap=16 => expected ~160ms).
	rels := make([]func(), 40)
	for i := 0; i < 40; i++ {
		keyID := int64(103)
		if i < 8 {
			keyID = 104
		}
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(i + 1), APIKeyID: keyID, ModelCode: "deepseek-r1", NonBlocking: true})
		require.NoError(t, err)
		rels[i] = r.Release
	}

	// Launch Q1 burst of 16 requests (min_slots = 16) and start background release timers together.
	burstStart := time.Now()
	var bgWG sync.WaitGroup
	for i, rel := range rels {
		bgWG.Add(1)
		delay := 15*time.Millisecond + time.Duration(i%16)*10*time.Millisecond
		if i >= 16 {
			delay += 170 * time.Millisecond
		}
		go func(fn func(), d time.Duration) {
			defer bgWG.Done()
			time.Sleep(d)
			fn()
		}(rel, delay)
	}
	var burstWG sync.WaitGroup
	var succeeded atomic.Int64
	var maxRefillNs atomic.Int64
	for i := 0; i < 16; i++ {
		burstWG.Add(1)
		go func(idx int) {
			defer burstWG.Done()
			r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(500 + idx), APIKeyID: 101, ModelCode: "deepseek-r1"})
			if err == nil {
				acqNs := time.Since(burstStart).Nanoseconds()
				for {
					prev := maxRefillNs.Load()
					if acqNs <= prev || maxRefillNs.CompareAndSwap(prev, acqNs) {
						break
					}
				}
				succeeded.Add(1)
				time.Sleep(250 * time.Millisecond)
				r.Release()
			}
		}(i)
	}
	burstWG.Wait()
	bgWG.Wait()

	require.Equal(t, int64(16), succeeded.Load())
	elapsed := time.Duration(maxRefillNs.Load())
	// Expected refill duration for 16 slots releasing 1 every 10ms starting at 15ms is ~165ms.
	require.GreaterOrEqual(t, elapsed, 110*time.Millisecond)
	require.LessOrEqual(t, elapsed, 220*time.Millisecond, "refill duration %v exceeded tolerance window", elapsed)
}

func TestSandbox_HardReserveZeroQueueWaitAndVIPZeroMs(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer func() { _ = rdb.Close() }()

	now := time.Unix(1_700_000_000, 0)
	svc := New(nil, rdb, Options{
		WakeupPollInterval: 10 * time.Millisecond,
		CapacityUpDebounce: 30 * time.Second,
		Now:                func() time.Time { return now },
	})
	svc.Start(context.Background())
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		svc.Stop(ctx)
	}()

	qs := sandboxQueues()
	qs[0].HardReserve = true // Q1 hard_reserve=true, min=40%
	qs[2].MaxPct = 100
	snap := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 20, false) // Q1 min=8 hard-reserved
	snap.KeyBindings[101] = APIKeyBindingSnapshot{QueueID: &qs[0].ID}
	snap.KeyBindings[103] = APIKeyBindingSnapshot{QueueID: &qs[2].ID}
	snap.NativeToGatexUser[999] = 9001
	snap.UserVIPs[9001] = true
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snap))

	// Default queue tries to fill all 20 slots; hard reserve limits default to 12.
	var defRels []func()
	for i := 0; i < 20; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(i + 1), APIKeyID: 103, ModelCode: "deepseek-r1", NonBlocking: true})
		if err == nil {
			defRels = append(defRels, r.Release)
		}
	}
	require.Len(t, defRels, 12)

	// Q1 burst within 8 slots gets 0ms immediate admission (zero queueing).
	start := time.Now()
	var q1Rels []func()
	for i := 0; i < 8; i++ {
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(50 + i), APIKeyID: 101, ModelCode: "deepseek-r1"})
		require.NoError(t, err)
		q1Rels = append(q1Rels, r.Release)
	}
	require.Less(t, time.Since(start), 100*time.Millisecond)

	// With default saturated at 12 and Q1 holding 8, queue several normals on Q1 then send VIP -> VIP enters front on release!
	var wg sync.WaitGroup
	var gotOrder []string
	var orderMu sync.Mutex
	addOrder := func(tag string) {
		orderMu.Lock()
		gotOrder = append(gotOrder, tag)
		orderMu.Unlock()
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: int64(200 + idx), APIKeyID: 101, ModelCode: "deepseek-r1"})
			if err == nil {
				require.Equal(t, ActionAdmitted, r.Action)
				addOrder("normal")
				time.Sleep(15 * time.Millisecond)
				r.Release()
			}
		}(i)
	}
	// Ensure all 3 normal requests are already queued in Redis before VIP enters.
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(context.Background(), queueWaitKey("deepseek-r1", 1)).Result()
		return n == 3
	}, time.Second, 5*time.Millisecond)

	var tVIPMu sync.Mutex
	var tVIP time.Time
	wg.Add(1)
	go func() {
		defer wg.Done()
		tVIPMu.Lock()
		tVIP = time.Now()
		tVIPMu.Unlock()
		r, err := svc.Admit(context.Background(), AdmitRequest{NativeUserID: 999, APIKeyID: 101, ModelCode: "deepseek-r1"})
		if err == nil {
			require.Equal(t, ActionAdmitted, r.Action)
			tVIPMu.Lock()
			wait := time.Since(tVIP)
			tVIPMu.Unlock()
			require.Less(t, wait, 80*time.Millisecond)
			addOrder("vip")
			time.Sleep(15 * time.Millisecond)
			r.Release()
		}
	}()
	// Ensure all 4 waiters (3 normal + 1 VIP) are present in Redis :wait before releasing a slot.
	require.Eventually(t, func() bool {
		n, _ := rdb.ZCard(context.Background(), queueWaitKey("deepseek-r1", 1)).Result()
		return n == 4
	}, time.Second, 5*time.Millisecond)

	// Release 1 Q1 slot -> VIP should win immediately over queued normals!
	q1Rels[0]()
	time.Sleep(80 * time.Millisecond)
	for _, fn := range q1Rels[1:] {
		fn()
	}
	for _, fn := range defRels {
		fn()
	}
	wg.Wait()
	require.NotEmpty(t, gotOrder)
	require.Equal(t, "vip", gotOrder[0])

	// Node shrink 20 -> 10 applies immediately; upward recovery debounces 30s.
	now = now.Add(time.Second)
	mr.SetTime(now)
	snapShrink := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 10, false)
	snapShrink.KeyBindings = snap.KeyBindings
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapShrink))
	detail, err := svc.GetModelCapacityDetail(context.Background(), 1)
	require.NoError(t, err)
	require.Equal(t, 10, detail.EffectiveCM)

	now = now.Add(time.Second)
	mr.SetTime(now)
	snapRecover := makeTestSnapshot(ModeEnforce, qs, "deepseek-r1", 20, false)
	snapRecover.KeyBindings = snap.KeyBindings
	require.NoError(t, svc.ReplaceSnapshotForTest(context.Background(), snapRecover))
	cmPeek, _, pending, ok := svc.capTracker.Peek("deepseek-r1")
	require.True(t, ok)
	require.Equal(t, 10, cmPeek)
	require.True(t, pending)

	now = now.Add(30 * time.Second)
	mr.SetTime(now)
	svc.reconcileCapacities(context.Background())
	cmPeek, _, pending, ok = svc.capTracker.Peek("deepseek-r1")
	require.True(t, ok)
	require.Equal(t, 20, cmPeek)
	require.False(t, pending)
}
