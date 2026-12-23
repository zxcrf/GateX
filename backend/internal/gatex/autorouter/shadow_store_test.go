//go:build unit

package autorouter

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRedisShadowStoreClusterShared(t *testing.T) {
	_, rdb := newTestRedis(t)
	opt := RedisShadowOptions{FlushEvery: 5 * time.Millisecond, BatchSize: 1}
	a := NewRedisShadowStore(rdb, opt)
	b := NewRedisShadowStore(rdb, opt)
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
	})

	for i := 0; i < 3; i++ {
		a.Record(ShadowSample{Profile: "auto", RequestID: fmt.Sprintf("a%d", i)})
	}
	for i := 0; i < 2; i++ {
		b.Record(ShadowSample{Profile: "auto", RequestID: fmt.Sprintf("b%d", i)})
	}

	require.Eventually(t, func() bool {
		return a.Stats("", 20).Summary.Total == 5 && b.Stats("", 20).Summary.Total == 5
	}, 2*time.Second, 10*time.Millisecond)

	sa := a.Stats("", 20)
	sb := b.Stats("", 20)
	require.Equal(t, ShadowScopeCluster, sa.Scope)
	require.Equal(t, ShadowScopeCluster, sb.Scope)
	require.Equal(t, 5, sa.Summary.Total)
	require.Equal(t, 5, sb.Summary.Total)
}

func TestRedisShadowStoreResetSync(t *testing.T) {
	_, rdb := newTestRedis(t)
	opt := RedisShadowOptions{FlushEvery: 5 * time.Millisecond, BatchSize: 1}
	a := NewRedisShadowStore(rdb, opt)
	b := NewRedisShadowStore(rdb, opt)
	t.Cleanup(func() {
		_ = a.Close()
		_ = b.Close()
	})

	a.Record(ShadowSample{Profile: "auto", RequestID: "1"})
	a.Record(ShadowSample{Profile: "auto", RequestID: "2"})
	a.Record(ShadowSample{Profile: "auto:p", RequestID: "3"})
	require.Eventually(t, func() bool {
		return a.Stats("", 20).Summary.Total == 3
	}, 2*time.Second, 10*time.Millisecond)

	b.Reset("")
	require.Equal(t, 0, a.Stats("", 20).Summary.Total)

	a.Record(ShadowSample{Profile: "auto", RequestID: "4"})
	a.Record(ShadowSample{Profile: "auto:p", RequestID: "5"})
	require.Eventually(t, func() bool {
		return a.Stats("", 20).Summary.Total == 2
	}, 2*time.Second, 10*time.Millisecond)

	a.Reset("auto")
	require.Equal(t, 1, a.Stats("", 20).Summary.Total)
	require.Equal(t, 1, b.Stats("", 20).Summary.Total)
	require.Equal(t, "auto:p", a.Stats("", 20).Profiles[0].Profile)
}

func TestRedisShadowStoreNilRedisFallsBackToMemory(t *testing.T) {
	store := NewRedisShadowStore(nil, RedisShadowOptions{})
	require.Equal(t, ShadowScope, store.Stats("", 20).Scope)

	store.Record(ShadowSample{Profile: "auto", RequestID: "1"})
	require.Equal(t, 1, store.Stats("", 20).Summary.Total)
	require.NoError(t, store.Close())
}

// The shared aggregate Hash keeps the true total even after the sample list
// reaches its capacity.
func TestRedisShadowStoreAggregateHashKeepsTotal(t *testing.T) {
	_, rdb := newTestRedis(t)
	store := NewRedisShadowStore(rdb, RedisShadowOptions{
		FlushEvery: 5 * time.Millisecond,
		BatchSize:  1,
		Capacity:   3,
	})
	t.Cleanup(func() { _ = store.Close() })

	for i := 0; i < 5; i++ {
		store.Record(ShadowSample{Profile: "auto", RequestID: fmt.Sprintf("r%d", i), Tier: string(TierEco)})
	}
	require.Eventually(t, func() bool {
		return store.Stats("", 20).Summary.Total == 5
	}, 2*time.Second, 10*time.Millisecond)

	stats := store.Stats("", 20)
	require.Equal(t, 5, stats.Summary.Total)
	require.Equal(t, 3, stats.Summary.Buffered)
	require.Equal(t, 5, stats.Summary.TierCounts[string(TierEco)])
	require.Len(t, stats.Recent, 3)
}

func TestRedisShadowStoreQueueFullDropsWithoutBlocking(t *testing.T) {
	_, rdb := newTestRedis(t)
	store := newRedisShadowStore(rdb, RedisShadowOptions{
		QueueSize:  1,
		BatchSize:  1,
		FlushEvery: time.Millisecond,
	})
	t.Cleanup(func() { _ = store.Close() })

	start := time.Now()
	for i := 0; i < 5000; i++ {
		store.Record(ShadowSample{Profile: "auto", RequestID: fmt.Sprintf("r%d", i)})
	}
	require.Less(t, time.Since(start), time.Second)
	require.Greater(t, store.Dropped(), int64(0))
}

func TestRedisShadowStoreCloseIdempotent(t *testing.T) {
	_, rdb := newTestRedis(t)
	store := newRedisShadowStore(rdb, RedisShadowOptions{
		FlushEvery: 5 * time.Millisecond,
		BatchSize:  1,
	})
	store.Record(ShadowSample{Profile: "auto", RequestID: "1"})
	require.NoError(t, store.Close())
	require.NoError(t, store.Close())
}

func TestRedisShadowStoreReadFailureFallsBackToSnapshot(t *testing.T) {
	mr, rdb := newTestRedis(t)
	store := newRedisShadowStore(rdb, RedisShadowOptions{
		FlushEvery: 5 * time.Millisecond,
		BatchSize:  1,
	})
	t.Cleanup(func() { _ = store.Close() })

	store.Record(ShadowSample{Profile: "auto", RequestID: "1"})
	store.Record(ShadowSample{Profile: "auto", RequestID: "2"})
	require.Eventually(t, func() bool {
		return store.Stats("", 20).Summary.Total == 2
	}, 2*time.Second, 10*time.Millisecond)

	before := store.Stats("", 20)
	require.Equal(t, 2, before.Summary.Total)

	mr.Close()

	after := store.Stats("", 20)
	require.Equal(t, ShadowScopeCluster, after.Scope)
	require.Equal(t, before.Summary.Total, after.Summary.Total)
}

func TestRedisShadowStoreConcurrentResetDoesNotLoseOtherProfiles(t *testing.T) {
	_, rdb := newTestRedis(t)
	opt := RedisShadowOptions{FlushEvery: 5 * time.Millisecond, BatchSize: 5, Capacity: 500}
	writer := newRedisShadowStore(rdb, opt)
	resetter := newRedisShadowStore(rdb, opt)
	t.Cleanup(func() {
		_ = writer.Close()
		_ = resetter.Close()
	})

	const keepCount = 120
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < keepCount; i++ {
			writer.Record(ShadowSample{Profile: "auto:keep", RequestID: fmt.Sprintf("k%d", i), Tier: string(TierEco)})
			writer.Record(ShadowSample{Profile: "auto:drop", RequestID: fmt.Sprintf("d%d", i), Tier: string(TierBalanced)})
			time.Sleep(time.Millisecond)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 15; i++ {
			resetter.Reset("auto:drop")
			time.Sleep(3 * time.Millisecond)
		}
	}()
	wg.Wait()

	require.Eventually(t, func() bool {
		return resetter.Stats("auto:keep", 20).Summary.Total == keepCount
	}, 3*time.Second, 10*time.Millisecond)
	require.Equal(t, 0, int(writer.Dropped()))
	keepStats := resetter.Stats("auto:keep", 20)
	require.Equal(t, keepCount, keepStats.Summary.Total)
	require.Equal(t, keepCount, keepStats.Summary.Buffered)
	require.Equal(t, keepCount, keepStats.Summary.TierCounts[string(TierEco)])
}
