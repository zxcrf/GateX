//go:build unit

package guard

// Internal tests for the field-level clean cache. They live in package guard
// because the shard layout, the key format and the thresholds are unexported,
// and because the eviction and expiry behaviour is only observable from inside.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// newFieldCacheRedis starts an in-process Redis and returns a client for it.
func newFieldCacheRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
		// A cache must never retry its way into the request's latency budget.
		MaxRetries: -1,
	})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

// TestFieldCacheThresholds pins the two byte thresholds: a field below
// MinL1Bytes is not cached at all, one between the thresholds is L1-only, and
// one above MinL2Bytes reaches Redis.
func TestFieldCacheThresholds(t *testing.T) {
	mr, rdb := newFieldCacheRedis(t)
	ctx := context.Background()

	c := NewFieldCache(FieldCacheOptions{Redis: rdb})
	c.Start(ctx)
	t.Cleanup(c.Stop)

	small := strings.Repeat("s", defaultFieldCacheMinL1Bytes-1) // 511 B
	medium := strings.Repeat("m", 1024)                         // L1 only
	large := strings.Repeat("l", 4096)                          // L1 + L2
	texts := []string{small, medium, large}

	// Nothing is known clean yet. The small field is not cache traffic, so it
	// is not counted as a miss either.
	require.Equal(t, []bool{false, false, false}, c.CheckClean(ctx, 1, 1, texts))
	require.Equal(t, FieldCacheStats{Misses: 2}, c.Stats())

	c.MarkClean(1, 1, texts)
	require.Equal(t, []bool{false, true, true}, c.CheckClean(ctx, 1, 1, texts))
	require.Equal(t, FieldCacheStats{L1Hits: 2, Misses: 2}, c.Stats())

	// Only the large field is worth a Redis key.
	c.Stop()
	keys := mr.Keys()
	require.Len(t, keys, 1)
	require.Equal(t, "1", mustGet(t, mr, keys[0]))
	require.Contains(t, keys[0], ":s1:p1:")
	require.Equal(t, newFieldKey(1, 1, large).redisKey(), keys[0])
}

func mustGet(t *testing.T, mr *miniredis.Miniredis, key string) string {
	t.Helper()
	value, err := mr.Get(key)
	require.NoError(t, err)
	return value
}

// TestFieldCacheL2SurvivesRestart is the point of the second tier: a verdict
// written by one process is a hit for the next one, and the hit backfills L1.
func TestFieldCacheL2SurvivesRestart(t *testing.T) {
	_, rdb := newFieldCacheRedis(t)
	ctx := context.Background()
	large := strings.Repeat("l", 4096)

	first := NewFieldCache(FieldCacheOptions{Redis: rdb})
	first.Start(ctx)
	first.MarkClean(1, 1, []string{large})
	// Stop drains the write queue, so the key is in Redis when it returns.
	first.Stop()

	second := NewFieldCache(FieldCacheOptions{Redis: rdb})
	second.Start(ctx)
	t.Cleanup(second.Stop)

	require.Equal(t, []bool{true}, second.CheckClean(ctx, 1, 1, []string{large}))
	require.Equal(t, FieldCacheStats{L2Hits: 1}, second.Stats())

	// The L2 hit backfilled L1, so the next turn of the same conversation is a
	// local hit and costs no round trip.
	require.Equal(t, []bool{true}, second.CheckClean(ctx, 1, 1, []string{large}))
	require.Equal(t, FieldCacheStats{L1Hits: 1, L2Hits: 1}, second.Stats())
}

// TestFieldCacheVersionInvalidation covers the invalidation mechanism: the
// versions are part of the key, so a bump makes the same text a miss without
// deleting anything.
func TestFieldCacheVersionInvalidation(t *testing.T) {
	ctx := context.Background()
	c := NewFieldCache(FieldCacheOptions{})
	text := strings.Repeat("v", 1024)

	c.MarkClean(7, 3, []string{text})
	require.Equal(t, []bool{true}, c.CheckClean(ctx, 7, 3, []string{text}))
	require.Equal(t, []bool{false}, c.CheckClean(ctx, 8, 3, []string{text}), "snapshot bump")
	require.Equal(t, []bool{false}, c.CheckClean(ctx, 7, 4, []string{text}), "policy bump")
	require.Equal(t, []bool{true}, c.CheckClean(ctx, 7, 3, []string{text}), "the old key is still valid")
}

// TestFieldCacheNilRedisSkipsL2 pins the degraded mode: no Redis is not an
// error, it is a cache with one tier.
func TestFieldCacheNilRedisSkipsL2(t *testing.T) {
	ctx := context.Background()
	c := NewFieldCache(FieldCacheOptions{})
	c.Start(ctx)
	t.Cleanup(c.Stop)

	large := strings.Repeat("n", 4096)
	c.MarkClean(1, 1, []string{large})
	require.Equal(t, []bool{true}, c.CheckClean(ctx, 1, 1, []string{large}))
	require.Equal(t, FieldCacheStats{L1Hits: 1}, c.Stats())
}

// TestFieldCacheRedisReadErrorDegrades makes every Redis command fail and
// checks that the read path turns into a miss instead of an error, quickly.
func TestFieldCacheRedisReadErrorDegrades(t *testing.T) {
	mr, rdb := newFieldCacheRedis(t)
	mr.SetError("LOADING Redis is loading the dataset in memory")
	ctx := context.Background()

	c := NewFieldCache(FieldCacheOptions{Redis: rdb})
	c.Start(ctx)
	t.Cleanup(c.Stop)

	large := strings.Repeat("e", 4096)
	start := time.Now()
	require.Equal(t, []bool{false}, c.CheckClean(ctx, 1, 1, []string{large}))
	elapsed := time.Since(start)

	// A broken cache must not become a latency source: the caller grades the
	// field and the request proceeds.
	require.Less(t, elapsed, time.Second)
	stats := c.Stats()
	require.Equal(t, int64(1), stats.RedisErrors)
	require.Equal(t, int64(1), stats.Misses)
	require.Zero(t, stats.L2Hits)
}

// TestFieldCacheRedisWriteErrorCounts covers the other half: a failed pipeline
// is counted, not retried and not fatal.
func TestFieldCacheRedisWriteErrorCounts(t *testing.T) {
	mr, rdb := newFieldCacheRedis(t)
	mr.SetError("MASTERDOWN Link with MASTER is down")

	c := NewFieldCache(FieldCacheOptions{Redis: rdb})
	c.Start(context.Background())
	c.MarkClean(1, 1, []string{strings.Repeat("w", 4096)})
	// Stop flushes the pending batch, which is where the error surfaces.
	c.Stop()

	require.Equal(t, int64(1), c.Stats().RedisErrors)
}

// TestFieldCacheDeduplicatesL2Lookups checks that a conversation repeating the
// same large field asks Redis about it once and marks every occurrence.
func TestFieldCacheDeduplicatesL2Lookups(t *testing.T) {
	_, rdb := newFieldCacheRedis(t)
	ctx := context.Background()
	large := strings.Repeat("d", 4096)
	require.NoError(t, rdb.Set(ctx, newFieldKey(1, 1, large).redisKey(), fieldCacheRedisValue, time.Minute).Err())

	c := NewFieldCache(FieldCacheOptions{Redis: rdb})
	require.Equal(t, []bool{true, true}, c.CheckClean(ctx, 1, 1, []string{large, large}))
	require.Equal(t, FieldCacheStats{L2Hits: 2}, c.Stats())
}

// TestFieldCacheL1Expiry checks that an expired entry reads as a miss even
// before the sweep has reclaimed it.
func TestFieldCacheL1Expiry(t *testing.T) {
	ctx := context.Background()
	c := NewFieldCache(FieldCacheOptions{CacheTTL: 20 * time.Millisecond})
	text := strings.Repeat("t", 1024)

	c.MarkClean(1, 1, []string{text})
	require.Equal(t, []bool{true}, c.CheckClean(ctx, 1, 1, []string{text}))

	time.Sleep(40 * time.Millisecond)
	require.Equal(t, []bool{false}, c.CheckClean(ctx, 1, 1, []string{text}))
}

// TestFieldCacheL1ShardEviction pins the eviction rule: a full shard is
// emptied, not evicted one entry at a time.
func TestFieldCacheL1ShardEviction(t *testing.T) {
	// 64 shards and a budget of 64 entries gives each shard room for one.
	c := NewFieldCache(FieldCacheOptions{L1MaxEntries: fieldCacheShards})
	now := time.Now()

	// The shard index is the first hash byte, so two keys that differ by the
	// shard count land in the same shard.
	key := func(first byte) fieldKey {
		var k fieldKey
		k.Hash[0] = first
		return k
	}
	a, b := key(0), key(fieldCacheShards)
	require.Same(t, c.shardFor(a), c.shardFor(b))

	c.l1Set(a, now)
	require.True(t, c.l1Get(a, now))

	c.l1Set(b, now)
	require.False(t, c.l1Get(a, now), "the shard was emptied")
	require.True(t, c.l1Get(b, now))
}

// TestFieldCacheSweepDropsExpired checks the periodic reclaim directly, so the
// test does not have to wait a minute for the ticker.
func TestFieldCacheSweepDropsExpired(t *testing.T) {
	c := NewFieldCache(FieldCacheOptions{CacheTTL: 10 * time.Millisecond})
	now := time.Now()
	key := newFieldKey(1, 1, strings.Repeat("x", 1024))

	c.l1Set(key, now)
	shard := c.shardFor(key)
	shard.mu.Lock()
	require.Len(t, shard.entries, 1)
	shard.mu.Unlock()

	c.sweep(now.Add(time.Minute))

	shard.mu.Lock()
	require.Empty(t, shard.entries)
	shard.mu.Unlock()
}

// TestFieldCacheStartStopIdempotent guards the lifecycle: the composition root
// may wire the cache from more than one place.
func TestFieldCacheStartStopIdempotent(t *testing.T) {
	_, rdb := newFieldCacheRedis(t)
	c := NewFieldCache(FieldCacheOptions{Redis: rdb})
	ctx := context.Background()

	c.Start(ctx)
	c.Start(ctx)
	c.Stop()
	c.Stop()

	// A stopped cache still answers from L1: Stop ends the goroutines, it does
	// not invalidate the verdicts.
	text := strings.Repeat("i", 1024)
	c.MarkClean(1, 1, []string{text})
	require.Equal(t, []bool{true}, c.CheckClean(ctx, 1, 1, []string{text}))
}

// TestFieldCacheRedisKeyFormat pins the key layout Lane 2 and the operators
// read in Redis.
func TestFieldCacheRedisKeyFormat(t *testing.T) {
	key := newFieldKey(12, 34, "hello")
	require.Equal(t,
		"gatex:guard:clean:s12:p34:"+
			"2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
		key.redisKey())
}
