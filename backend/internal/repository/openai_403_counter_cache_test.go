//go:build unit

package repository

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func newTestOpenAI403CounterCache(t *testing.T) (*miniredis.Miniredis, *openAI403CounterCache) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	c, ok := NewOpenAI403CounterCache(rdb).(*openAI403CounterCache)
	require.True(t, ok)
	return mr, c
}

func TestOpenAI403CooldownGate_ConcurrentFoldToOneStrike(t *testing.T) {
	_, cache := newTestOpenAI403CounterCache(t)
	ctx := context.Background()
	const accountID int64 = 42
	const workers = 20

	var acquiredCount atomic.Int64
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, err := cache.TryAcquireOpenAI403CooldownGate(ctx, accountID, 5*time.Minute)
			if err != nil {
				errCh <- fmt.Errorf("acquire gate: %w", err)
				return
			}
			if ok {
				acquiredCount.Add(1)
				count, err := cache.IncrementOpenAI403Count(ctx, accountID, 180)
				if err != nil {
					errCh <- fmt.Errorf("increment count: %w", err)
					return
				}
				if count != 1 {
					errCh <- fmt.Errorf("expected count 1, got %d", count)
				}
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		require.NoError(t, err)
	}

	require.Equal(t, int64(1), acquiredCount.Load())
	val, err := cache.rdb.Get(ctx, fmt.Sprintf("%s%d", openAI403CounterPrefix, accountID)).Result()
	require.NoError(t, err)
	require.Equal(t, "1", val)
	exists, err := cache.rdb.Exists(ctx, fmt.Sprintf("%s%d", openAI403CooldownPrefix, accountID)).Result()
	require.NoError(t, err)
	require.Equal(t, int64(1), exists)
}

func TestOpenAI403CooldownGate_ThreeCyclesAndReset(t *testing.T) {
	mr, cache := newTestOpenAI403CounterCache(t)
	ctx := context.Background()
	const accountID int64 = 77

	var _ service.OpenAI403CooldownGate = cache

	for expected := int64(1); expected <= 3; expected++ {
		ok, err := cache.TryAcquireOpenAI403CooldownGate(ctx, accountID, 5*time.Minute)
		require.NoError(t, err)
		require.True(t, ok, "cycle %d should acquire cooldown gate", expected)

		count, err := cache.IncrementOpenAI403Count(ctx, accountID, 180)
		require.NoError(t, err)
		require.Equal(t, expected, count)

		// Another 403 inside the same cooldown window must be deduplicated.
		okAgain, err := cache.TryAcquireOpenAI403CooldownGate(ctx, accountID, 5*time.Minute)
		require.NoError(t, err)
		require.False(t, okAgain)

		if expected < 3 {
			mr.FastForward(5 * time.Minute)
		}
	}

	// Reset must delete both the counter key and the cooldown gate key.
	require.NoError(t, cache.ResetOpenAI403Count(ctx, accountID))
	require.False(t, mr.Exists(fmt.Sprintf("%s%d", openAI403CounterPrefix, accountID)))
	require.False(t, mr.Exists(fmt.Sprintf("%s%d", openAI403CooldownPrefix, accountID)))

	ok, err := cache.TryAcquireOpenAI403CooldownGate(ctx, accountID, 5*time.Minute)
	require.NoError(t, err)
	require.True(t, ok)

	count, err := cache.IncrementOpenAI403Count(ctx, accountID, 180)
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
}

func TestOpenAI403CooldownGate_SubSecondTTLClampedToOneSecond(t *testing.T) {
	mr, cache := newTestOpenAI403CounterCache(t)
	ctx := context.Background()
	const accountID int64 = 99

	ok, err := cache.TryAcquireOpenAI403CooldownGate(ctx, accountID, 100*time.Millisecond)
	require.NoError(t, err)
	require.True(t, ok)

	key := fmt.Sprintf("%s%d", openAI403CooldownPrefix, accountID)
	require.Equal(t, time.Second, mr.TTL(key))
}
