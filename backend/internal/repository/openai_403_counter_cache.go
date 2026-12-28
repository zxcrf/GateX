package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const openAI403CounterPrefix = "openai_403_count:account:"
const openAI403CooldownPrefix = "openai_403_cooldown:account:"

var openAI403CounterIncrScript = redis.NewScript(`
	local key = KEYS[1]
	local ttl = tonumber(ARGV[1])

	local count = redis.call('INCR', key)
	if count == 1 then
		redis.call('EXPIRE', key, ttl)
	end

	return count
`)

type openAI403CounterCache struct {
	rdb *redis.Client
}

var _ service.OpenAI403CooldownGate = (*openAI403CounterCache)(nil)

func NewOpenAI403CounterCache(rdb *redis.Client) service.OpenAI403CounterCache {
	return &openAI403CounterCache{rdb: rdb}
}

// TryAcquireOpenAI403CooldownGate opens a single-key cooldown dedup window so
// concurrent 403s within the same window count as one strike. // GATEX-HOOK: gatex_403_policy.go
func (c *openAI403CounterCache) TryAcquireOpenAI403CooldownGate(ctx context.Context, accountID int64, ttl time.Duration) (bool, error) {
	if ttl < time.Second {
		ttl = time.Second
	}
	key := fmt.Sprintf("%s%d", openAI403CooldownPrefix, accountID)
	return c.rdb.SetNX(ctx, key, "1", ttl).Result()
}

func (c *openAI403CounterCache) IncrementOpenAI403Count(ctx context.Context, accountID int64, windowMinutes int) (int64, error) {
	key := fmt.Sprintf("%s%d", openAI403CounterPrefix, accountID)

	ttlSeconds := windowMinutes * 60
	if ttlSeconds < 60 {
		ttlSeconds = 60
	}

	result, err := openAI403CounterIncrScript.Run(ctx, c.rdb, []string{key}, ttlSeconds).Int64()
	if err != nil {
		return 0, fmt.Errorf("increment openai 403 count: %w", err)
	}
	return result, nil
}

func (c *openAI403CounterCache) ResetOpenAI403Count(ctx context.Context, accountID int64) error {
	countKey := fmt.Sprintf("%s%d", openAI403CounterPrefix, accountID)
	cooldownKey := fmt.Sprintf("%s%d", openAI403CooldownPrefix, accountID)
	countErr := c.rdb.Del(ctx, countKey).Err()
	cooldownErr := c.rdb.Del(ctx, cooldownKey).Err() // GATEX-HOOK: gatex_403_policy.go
	if countErr != nil {
		return countErr
	}
	return cooldownErr
}
