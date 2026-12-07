//go:build unit

package guard

// The field cache's L2 read timeout only works if the Redis client honours
// context deadlines. Upstream's shared client leaves ContextTimeoutEnabled off,
// so NewService clones it. These tests pin that wiring: without it a slow Redis
// would stall the request path for the client's own read timeout.

import (
	"context"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestNewServiceClonesRedisForCacheDeadlines(t *testing.T) {
	shared := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
	defer shared.Close()
	require.False(t, shared.Options().ContextTimeoutEnabled, "the shared client is the one that needs cloning")

	svc := NewService(nil, nil, nil, RuntimeOptions{Redis: shared})
	require.NotNil(t, svc.fc)
	require.NotNil(t, svc.fc.redis)
	require.NotSame(t, shared, svc.fc.redis, "the cache must not share the deadline-blind client")
	require.True(t, svc.fc.redis.Options().ContextTimeoutEnabled)
	require.NotNil(t, svc.ownCacheRedis)
	svc.Stop(context.Background())
}

func TestNewServiceKeepsDeadlineAwareRedis(t *testing.T) {
	aware := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", ContextTimeoutEnabled: true})
	defer aware.Close()

	svc := NewService(nil, nil, nil, RuntimeOptions{Redis: aware})
	require.Same(t, aware, svc.fc.redis, "a client that already honours deadlines is reused")
	require.Nil(t, svc.ownCacheRedis)
	svc.Stop(context.Background())
}

func TestNewServiceWithoutRedisHasNoL2(t *testing.T) {
	svc := NewService(nil, nil, nil, RuntimeOptions{})
	require.NotNil(t, svc.fc)
	require.Nil(t, svc.fc.redis)
	require.Nil(t, svc.ownCacheRedis)
	svc.Stop(context.Background())
}
