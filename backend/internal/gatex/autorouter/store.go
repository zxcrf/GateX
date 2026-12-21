package autorouter

import (
	"container/list"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// State is the per-session auto-router state.
type State struct {
	ModelCode          string
	Tier               Tier
	ToolErrorStreak    int
	EscalatedAt        time.Time
	MinDwellUntil      time.Time
	EscalatedTurnsLeft int
	UpdatedAt          time.Time
}

// SessionStore persists per-session state.
type SessionStore interface {
	Load(ctx context.Context, key string) (State, bool)
	Save(ctx context.Context, key string, st State, ttl time.Duration)
}

// NewRedisStore returns a SessionStore backed by Redis with an in-process
// bounded LRU fallback.
//
// Load reads Redis with cfg.RedisTimeout; on any error or timeout it fails
// open to the in-process LRU. A healthy Redis miss is authoritative and drops
// the memory copy. Save always writes the memory copy and writes Redis
// best-effort. Keys are used as given (SessionKey already embeds the default
// prefix); cfg.KeyPrefix is prepended only when the key does not already start
// with it.
func NewRedisStore(rdb *redis.Client, cfg SessionConfig) SessionStore {
	return newRedisStore(rdb, cfg)
}

type memEntry struct {
	key       string
	state     State
	expiresAt time.Time
}

type redisStore struct {
	rdb *redis.Client
	cfg SessionConfig

	mu    sync.Mutex
	ll    *list.List
	items map[string]*list.Element
}

func newRedisStore(rdb *redis.Client, cfg SessionConfig) *redisStore {
	if cfg.TTL <= 0 {
		cfg.TTL = 30 * time.Minute
	}
	if cfg.RedisTimeout <= 0 {
		cfg.RedisTimeout = 15 * time.Millisecond
	}
	if cfg.MemoryEntries < 1 {
		cfg.MemoryEntries = 4096
	}
	if cfg.KeyPrefix == "" {
		cfg.KeyPrefix = "gatex:ar:sess:"
	}
	return &redisStore{
		rdb:   rdb,
		cfg:   cfg,
		ll:    list.New(),
		items: make(map[string]*list.Element),
	}
}

func (s *redisStore) fullKey(key string) string {
	if s.cfg.KeyPrefix == "" || strings.HasPrefix(key, s.cfg.KeyPrefix) {
		return key
	}
	return s.cfg.KeyPrefix + key
}

func (s *redisStore) Load(ctx context.Context, key string) (State, bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	full := s.fullKey(key)
	if s.rdb != nil {
		rctx, cancel := context.WithTimeout(ctx, s.cfg.RedisTimeout)
		raw, err := s.rdb.Get(rctx, full).Bytes()
		cancel()
		switch err {
		case nil:
			var st State
			if json.Unmarshal(raw, &st) == nil {
				s.memPut(full, st, s.cfg.TTL)
				return st, true
			}
			// Corrupt value: fall through to the memory copy.
		case redis.Nil:
			// A healthy Redis miss is authoritative.
			s.memDelete(full)
			return State{}, false
		default:
			// Redis error or timeout: fail open to memory.
		}
	}
	return s.memGet(full)
}

func (s *redisStore) Save(ctx context.Context, key string, st State, ttl time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ttl <= 0 {
		ttl = s.cfg.TTL
	}
	full := s.fullKey(key)
	s.memPut(full, st, ttl)
	if s.rdb == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, s.cfg.RedisTimeout)
	defer cancel()
	_ = s.rdb.Set(rctx, full, raw, ttl).Err()
}

func (s *redisStore) memPut(key string, st State, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	expiresAt := time.Now().Add(ttl)
	if el, ok := s.items[key]; ok {
		e, ok := el.Value.(*memEntry)
		if !ok {
			return
		}
		e.state = st
		e.expiresAt = expiresAt
		s.ll.MoveToFront(el)
		return
	}
	el := s.ll.PushFront(&memEntry{key: key, state: st, expiresAt: expiresAt})
	s.items[key] = el
	for s.ll.Len() > s.cfg.MemoryEntries {
		back := s.ll.Back()
		if back == nil {
			break
		}
		s.ll.Remove(back)
		if entry, ok := back.Value.(*memEntry); ok {
			delete(s.items, entry.key)
		}
	}
}

func (s *redisStore) memGet(key string) (State, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.items[key]
	if !ok {
		return State{}, false
	}
	e, ok := el.Value.(*memEntry)
	if !ok {
		return State{}, false
	}
	if !e.expiresAt.IsZero() && time.Now().After(e.expiresAt) {
		s.ll.Remove(el)
		delete(s.items, key)
		return State{}, false
	}
	s.ll.MoveToFront(el)
	return e.state, true
}

func (s *redisStore) memDelete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		s.ll.Remove(el)
		delete(s.items, key)
	}
}
