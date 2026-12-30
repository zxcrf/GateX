package httpapi

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// dashboardCacheTTL is how long a dashboard answer is reused, as upstream's
	// dashboard snapshot cache does.
	dashboardCacheTTL = 30 * time.Second
	// dashboardCacheMax bounds the entries; the cache is dropped when it is
	// full of live ones.
	dashboardCacheMax = 256
)

type dashboardEntry struct {
	value   any
	expires time.Time
}

// dashboardCache is a small in-process TTL cache with single-flight loading:
// concurrent identical requests share one query. Only successes are kept.
// The zero value is ready to use.
type dashboardCache struct {
	mu    sync.Mutex
	items map[string]dashboardEntry
	sf    singleflight.Group
	// epoch is bumped by invalidatePrefix: a load that began before the bump
	// read rows that changed meanwhile, and must not store them (a stale
	// answer would then live for the rest of its TTL).
	epoch uint64
}

// get returns the cached value of key or loads it; hit says it came from the
// cache.
func (c *dashboardCache) get(key string, load func() (any, error)) (v any, hit bool, err error) {
	return c.getTTL(key, dashboardCacheTTL, load)
}

// getTTL is get with a caller-chosen lifetime (the operations report's answers
// only change when an hour rolls up, so they live longer than a dashboard read).
func (c *dashboardCache) getTTL(key string, ttl time.Duration, load func() (any, error)) (v any, hit bool, err error) {
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.items[key]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return e.value, true, nil
	}
	// The flight is keyed by the epoch as well: a load that began before an
	// invalidation is not the load a caller after it wants, so the latter must
	// not join it and be handed rows that changed meanwhile.
	epoch := c.epoch
	c.mu.Unlock()
	v, err, _ = c.sf.Do(fmt.Sprintf("%d\x00%s", epoch, key), func() (any, error) {
		val, err := load()
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.epoch != epoch {
			return val, nil
		}
		if c.items == nil {
			c.items = map[string]dashboardEntry{}
		}
		if len(c.items) >= dashboardCacheMax {
			for k, e := range c.items {
				if !time.Now().Before(e.expires) {
					delete(c.items, k)
				}
			}
			if len(c.items) >= dashboardCacheMax {
				clear(c.items)
			}
		}
		c.items[key] = dashboardEntry{value: val, expires: time.Now().Add(ttl)}
		return val, nil
	})
	return v, false, err
}

// invalidatePrefix drops every cached answer whose key begins with prefix: the
// rows they show changed elsewhere (a key's application name), so they are stale
// before their TTL runs out.
func (c *dashboardCache) invalidatePrefix(prefix string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	for key := range c.items {
		if strings.HasPrefix(key, prefix) {
			delete(c.items, key)
		}
	}
}
