//go:build unit

package autorouter

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func newTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return mr, rdb
}

func TestRedisStoreRoundTrip(t *testing.T) {
	_, rdb := newTestRedis(t)
	store := NewRedisStore(rdb, DefaultConfig().Session)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	st := State{
		ModelCode:       "bal-1",
		Tier:            TierBalanced,
		ToolErrorStreak: 2,
		EscalatedAt:     now,
		MinDwellUntil:   now.Add(time.Minute),
		UpdatedAt:       now,
	}
	store.Save(ctx, "gatex:ar:sess:1:abc", st, time.Minute)
	got, ok := store.Load(ctx, "gatex:ar:sess:1:abc")
	require.True(t, ok)
	require.Equal(t, st, got)
}

func TestRedisStoreTTL(t *testing.T) {
	mr, rdb := newTestRedis(t)
	store := NewRedisStore(rdb, DefaultConfig().Session)
	ctx := context.Background()
	store.Save(ctx, "k", State{ModelCode: "m", Tier: TierEco}, 50*time.Millisecond)
	mr.FastForward(100 * time.Millisecond)
	_, ok := store.Load(ctx, "k")
	require.False(t, ok)
}

func TestRedisStoreFailOpenToMemory(t *testing.T) {
	mr, rdb := newTestRedis(t)
	store := NewRedisStore(rdb, DefaultConfig().Session)
	ctx := context.Background()
	st := State{ModelCode: "m", Tier: TierBalanced}
	store.Save(ctx, "k", st, time.Minute)
	mr.Close()

	got, ok := store.Load(ctx, "k")
	require.True(t, ok)
	require.Equal(t, st, got)

	// Save while Redis is down still writes memory.
	st2 := State{ModelCode: "m2", Tier: TierQuality}
	store.Save(ctx, "k2", st2, time.Minute)
	got, ok = store.Load(ctx, "k2")
	require.True(t, ok)
	require.Equal(t, st2, got)
}

func TestRedisStoreBoundedMemory(t *testing.T) {
	cfg := DefaultConfig().Session
	cfg.MemoryEntries = 2
	store := NewRedisStore(nil, cfg)
	ctx := context.Background()
	store.Save(ctx, "k1", State{ModelCode: "1"}, time.Minute)
	store.Save(ctx, "k2", State{ModelCode: "2"}, time.Minute)
	store.Save(ctx, "k3", State{ModelCode: "3"}, time.Minute)

	_, ok := store.Load(ctx, "k1")
	require.False(t, ok, "oldest entry evicted")
	got, ok := store.Load(ctx, "k2")
	require.True(t, ok)
	require.Equal(t, "2", got.ModelCode)
	got, ok = store.Load(ctx, "k3")
	require.True(t, ok)
	require.Equal(t, "3", got.ModelCode)
}

func TestRedisStoreMemoryTTL(t *testing.T) {
	store := NewRedisStore(nil, DefaultConfig().Session)
	ctx := context.Background()
	store.Save(ctx, "k", State{ModelCode: "m"}, 20*time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	_, ok := store.Load(ctx, "k")
	require.False(t, ok)
}

func TestRedisStoreKeyPrefix(t *testing.T) {
	mr, rdb := newTestRedis(t)
	cfg := DefaultConfig().Session
	cfg.KeyPrefix = "custom:"
	store := NewRedisStore(rdb, cfg)
	ctx := context.Background()
	store.Save(ctx, "gatex:ar:sess:1:abc", State{ModelCode: "m"}, time.Minute)
	require.True(t, mr.Exists("custom:gatex:ar:sess:1:abc"))
	got, ok := store.Load(ctx, "gatex:ar:sess:1:abc")
	require.True(t, ok)
	require.Equal(t, "m", got.ModelCode)
}

func TestRedisStoreDefaultPrefixNotDoubled(t *testing.T) {
	mr, rdb := newTestRedis(t)
	store := NewRedisStore(rdb, DefaultConfig().Session)
	ctx := context.Background()
	store.Save(ctx, "gatex:ar:sess:1:abc", State{ModelCode: "m"}, time.Minute)
	require.True(t, mr.Exists("gatex:ar:sess:1:abc"))
	require.False(t, mr.Exists("gatex:ar:sess:gatex:ar:sess:1:abc"))
}

func TestRedisStoreNilClient(t *testing.T) {
	store := NewRedisStore(nil, DefaultConfig().Session)
	ctx := context.Background()
	store.Save(ctx, "k", State{ModelCode: "m"}, time.Minute)
	got, ok := store.Load(ctx, "k")
	require.True(t, ok)
	require.Equal(t, "m", got.ModelCode)
}
