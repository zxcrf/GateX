package guard

// Field-level "known clean" cache.
//
// A multi-turn conversation resends the system prompt and the whole history on
// every turn, so the guard would re-scan the same bytes O(N^2) times over a
// session. The cache keys a field by the hash of its text plus the snapshot and
// policy versions it was graded against, and a hit skips the engine entirely.
//
// Two tiers, because the two costs are different. L1 is a sharded in-process map
// and answers in nanoseconds; L2 is Redis and survives a restart and is shared
// by every replica. A field is only worth a Redis round trip once it is large
// enough that the round trip is cheaper than grading it, which is what the two
// byte thresholds express.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// defaultFieldCacheMinL1Bytes is the size below which a field is not worth
	// caching at all: hashing it costs about as much as grading it.
	defaultFieldCacheMinL1Bytes = 512
	// defaultFieldCacheMinL2Bytes is the size below which a field is not worth
	// a Redis round trip. L1 still holds it.
	defaultFieldCacheMinL2Bytes = 2048
	// defaultFieldCacheL1MaxEntries bounds the process memory the cache may
	// hold. It is split evenly across the shards.
	defaultFieldCacheL1MaxEntries = 50_000
	// defaultFieldCacheTTL is how long a clean verdict stays valid. It is a
	// backstop, not the invalidation mechanism: a rule change bumps the
	// snapshot version, which changes the key.
	defaultFieldCacheTTL = 20 * time.Minute
	// defaultFieldCacheL2ReadTimeout bounds the MGET. The cache is an
	// optimisation, so a slow Redis must degrade to a miss rather than add
	// latency to the request.
	defaultFieldCacheL2ReadTimeout = 10 * time.Millisecond
	// defaultFieldCacheL2WriteTimeout bounds one write batch. Writes are off
	// the request path, so this may be far more generous than the read.
	defaultFieldCacheL2WriteTimeout = 200 * time.Millisecond
)

const (
	// fieldCacheShards is the number of L1 shards. A power of two so the shard
	// index is a mask, and large enough that the per-shard lock is rarely
	// contended on a busy gateway.
	fieldCacheShards = 64
	// fieldCacheWriteQueueSize bounds the pending L2 writes. A full queue drops
	// the write and counts it: the field was still graded, so a lost cache
	// entry costs a future re-scan, never a missed verdict.
	fieldCacheWriteQueueSize = 4096
	// fieldCacheWriteBatchSize is how many keys one pipeline carries.
	fieldCacheWriteBatchSize = 256
	// fieldCacheWriteFlushInterval bounds how long a write waits for a batch.
	fieldCacheWriteFlushInterval = 50 * time.Millisecond
	// fieldCacheSweepInterval is how often expired L1 entries are reclaimed.
	// Reads already treat an expired entry as a miss, so this only bounds the
	// memory a shard holds.
	fieldCacheSweepInterval = time.Minute
	// fieldCacheRedisPrefix namespaces the keys in a shared Redis.
	fieldCacheRedisPrefix = "gatex:guard:clean"
	// fieldCacheRedisValue is the only value a clean key ever holds. The key's
	// existence is the fact; the value is a marker for MGET, which returns nil
	// for a missing key.
	fieldCacheRedisValue = "1"
)

// FieldCacheOptions configures the cache. The zero value is usable: the
// defaults above are applied, and a nil Redis disables L2 entirely.
type FieldCacheOptions struct {
	MinL1Bytes     int           // default 512
	MinL2Bytes     int           // default 2048
	L1MaxEntries   int           // default 50_000
	CacheTTL       time.Duration // default 20m
	L2ReadTimeout  time.Duration // default 10ms
	L2WriteTimeout time.Duration // default 200ms
	Redis          *redis.Client
	Logger         *slog.Logger
}

// FieldCacheStats is a snapshot of the counters. They are cumulative since
// construction.
type FieldCacheStats struct {
	L1Hits      int64
	L2Hits      int64
	Misses      int64
	RedisErrors int64
}

// fieldKey identifies one graded text.
//
// A struct rather than a string: the request path builds one per field, and
// concatenating versions and a hex digest into a string would allocate on every
// field of every request. The hash is the array form, so the map key stays
// comparable and allocation-free.
type fieldKey struct {
	SnapVer   int64
	PolicyVer int64
	Hash      [32]byte
}

// redisKey renders the L2 key. The versions are part of the key, so a snapshot
// or policy change invalidates the whole tier without a delete sweep.
func (k fieldKey) redisKey() string {
	return fieldCacheRedisPrefix +
		":s" + strconv.FormatInt(k.SnapVer, 10) +
		":p" + strconv.FormatInt(k.PolicyVer, 10) +
		":" + hex.EncodeToString(k.Hash[:])
}

// fieldCacheShard is one slice of the L1 map. The mutex guards entries only.
type fieldCacheShard struct {
	mu      sync.Mutex
	entries map[fieldKey]time.Time // value is the expiry
	limit   int
}

// FieldCache caches "this text was graded clean under these versions".
type FieldCache struct {
	minL1Bytes     int
	minL2Bytes     int
	ttl            time.Duration
	l2ReadTimeout  time.Duration
	l2WriteTimeout time.Duration
	redis          *redis.Client
	log            *slog.Logger

	shards [fieldCacheShards]fieldCacheShard

	l1Hits      atomic.Int64
	l2Hits      atomic.Int64
	misses      atomic.Int64
	redisErrors atomic.Int64
	// writeDropped counts L2 writes discarded because the queue was full. It is
	// not part of FieldCacheStats: it measures the cache's own backpressure,
	// not the request path's hit rate.
	writeDropped atomic.Int64

	writeCh chan fieldKey

	// mu guards the lifecycle fields only, so CheckClean and MarkClean never
	// wait for Start or Stop.
	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// NewFieldCache builds a cache that is not running yet. Start launches the
// sweep and the L2 writer.
func NewFieldCache(opts FieldCacheOptions) *FieldCache {
	if opts.MinL1Bytes <= 0 {
		opts.MinL1Bytes = defaultFieldCacheMinL1Bytes
	}
	if opts.MinL2Bytes <= 0 {
		opts.MinL2Bytes = defaultFieldCacheMinL2Bytes
	}
	// A L2 threshold below the L1 threshold would ask Redis about fields L1
	// never stores, so the L2 tier would never be backfilled. Clamp instead of
	// trusting the caller.
	if opts.MinL2Bytes < opts.MinL1Bytes {
		opts.MinL2Bytes = opts.MinL1Bytes
	}
	if opts.L1MaxEntries <= 0 {
		opts.L1MaxEntries = defaultFieldCacheL1MaxEntries
	}
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = defaultFieldCacheTTL
	}
	if opts.L2ReadTimeout <= 0 {
		opts.L2ReadTimeout = defaultFieldCacheL2ReadTimeout
	}
	if opts.L2WriteTimeout <= 0 {
		opts.L2WriteTimeout = defaultFieldCacheL2WriteTimeout
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}

	perShard := opts.L1MaxEntries / fieldCacheShards
	if perShard < 1 {
		perShard = 1
	}

	c := &FieldCache{
		minL1Bytes:     opts.MinL1Bytes,
		minL2Bytes:     opts.MinL2Bytes,
		ttl:            opts.CacheTTL,
		l2ReadTimeout:  opts.L2ReadTimeout,
		l2WriteTimeout: opts.L2WriteTimeout,
		redis:          opts.Redis,
		log:            opts.Logger,
		writeCh:        make(chan fieldKey, fieldCacheWriteQueueSize),
	}
	for i := range c.shards {
		c.shards[i].entries = make(map[fieldKey]time.Time)
		c.shards[i].limit = perShard
	}
	return c
}

// Start launches the sweep goroutine and, when Redis is configured, the L2
// writer. It is idempotent.
//
// The goroutines deliberately do not inherit ctx: they are derived from
// context.Background() and live until Stop, the way Runtime.Start detaches its
// poll loops. The composition root passes the wiring context, which is
// cancelled as soon as wiring returns; a cache that followed it would stop
// sweeping before the first request. ctx is kept for the callers that pass one.
func (c *FieldCache) Start(ctx context.Context) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	bg, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	done := make(chan struct{})
	c.done = done
	c.mu.Unlock()

	go func() {
		defer close(done)
		c.loop(bg)
	}()
}

// Stop ends the goroutines and flushes the pending L2 writes. It is idempotent
// and safe on a cache that was never started.
func (c *FieldCache) Stop() {
	c.mu.Lock()
	if !c.started {
		c.mu.Unlock()
		return
	}
	c.started = false
	cancel, done := c.cancel, c.done
	c.cancel, c.done = nil, nil
	c.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Stats returns the cumulative counters.
func (c *FieldCache) Stats() FieldCacheStats {
	return FieldCacheStats{
		L1Hits:      c.l1Hits.Load(),
		L2Hits:      c.l2Hits.Load(),
		Misses:      c.misses.Load(),
		RedisErrors: c.redisErrors.Load(),
	}
}

// CheckClean reports, per text, whether the cache already knows it is clean.
//
// The result is index-aligned with texts. A false entry means "not known clean"
// and the caller must grade the field; it never means "dirty". Fields below
// MinL1Bytes are always false and are not counted anywhere: they are not cache
// traffic, they are simply too small to be worth caching.
func (c *FieldCache) CheckClean(ctx context.Context, snapVer, policyVer int64, texts []string) []bool {
	out := make([]bool, len(texts))
	if len(texts) == 0 {
		return out
	}
	now := time.Now()

	// keys[i] is only meaningful when hashed[i] is set, which keeps the hash
	// computation off the small fields.
	keys := make([]fieldKey, len(texts))
	hashed := make([]bool, len(texts))

	// The L2 candidates are deduplicated: a conversation that repeats a system
	// prompt twice must not ask Redis about it twice.
	var l2Keys []fieldKey
	l2Index := make(map[fieldKey][]int)

	for i, text := range texts {
		if len(text) < c.minL1Bytes {
			continue
		}
		key := newFieldKey(snapVer, policyVer, text)
		keys[i] = key
		hashed[i] = true
		if c.l1Get(key, now) {
			out[i] = true
			c.l1Hits.Add(1)
			continue
		}
		if len(text) >= c.minL2Bytes && c.redis != nil {
			if _, seen := l2Index[key]; !seen {
				l2Keys = append(l2Keys, key)
			}
			l2Index[key] = append(l2Index[key], i)
		}
	}

	if len(l2Keys) > 0 {
		values, err := c.l2MGet(ctx, l2Keys)
		if err != nil {
			// A cache that cannot answer is a cache miss, not a failure: the
			// caller grades the fields and the request proceeds.
			c.redisErrors.Add(1)
			c.log.Warn("gatex: guard field cache redis read failed",
				"error", err, "keys", len(l2Keys))
		} else {
			for j, key := range l2Keys {
				if values[j] != fieldCacheRedisValue {
					continue
				}
				// Backfill L1 so the next turn of the same conversation is a
				// local hit.
				c.l1Set(key, now)
				for _, i := range l2Index[key] {
					out[i] = true
					c.l2Hits.Add(1)
				}
			}
		}
	}

	for i := range texts {
		if hashed[i] && !out[i] {
			c.misses.Add(1)
		}
	}
	return out
}

// MarkClean records that the given texts were graded clean under these
// versions. L1 is written synchronously; L2 is queued.
func (c *FieldCache) MarkClean(snapVer, policyVer int64, texts []string) {
	if len(texts) == 0 {
		return
	}
	now := time.Now()
	for _, text := range texts {
		if len(text) < c.minL1Bytes {
			continue
		}
		key := newFieldKey(snapVer, policyVer, text)
		c.l1Set(key, now)
		if len(text) >= c.minL2Bytes && c.redis != nil {
			c.enqueueWrite(key)
		}
	}
}

// newFieldKey hashes one text under the versions it was graded against.
func newFieldKey(snapVer, policyVer int64, text string) fieldKey {
	return fieldKey{
		SnapVer:   snapVer,
		PolicyVer: policyVer,
		Hash:      sha256.Sum256([]byte(text)),
	}
}

// shardFor picks the shard. The digest is already uniform, so one byte of it is
// enough to spread the keys.
func (c *FieldCache) shardFor(key fieldKey) *fieldCacheShard {
	return &c.shards[int(key.Hash[0])&(fieldCacheShards-1)]
}

// l1Get reports whether key is present and unexpired. An expired entry is
// removed on the way out, so a hot key that keeps being asked about does not
// wait for the sweep.
func (c *FieldCache) l1Get(key fieldKey, now time.Time) bool {
	shard := c.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	expiry, ok := shard.entries[key]
	if !ok {
		return false
	}
	if !expiry.After(now) {
		delete(shard.entries, key)
		return false
	}
	return true
}

// l1Set stores key with a fresh expiry. A full shard is emptied rather than
// evicted one entry at a time: the cache holds only "clean" verdicts, so losing
// them costs a re-scan, and a real LRU would need a list and a lock per access
// on the hot path for no correctness gain.
func (c *FieldCache) l1Set(key fieldKey, now time.Time) {
	shard := c.shardFor(key)
	shard.mu.Lock()
	defer shard.mu.Unlock()
	if _, ok := shard.entries[key]; !ok && len(shard.entries) >= shard.limit {
		shard.entries = make(map[fieldKey]time.Time, shard.limit)
	}
	shard.entries[key] = now.Add(c.ttl)
}

// l2MGet asks Redis about every key in one round trip.
func (c *FieldCache) l2MGet(ctx context.Context, keys []fieldKey) ([]string, error) {
	names := make([]string, len(keys))
	for i, key := range keys {
		names[i] = key.redisKey()
	}
	readCtx, cancel := context.WithTimeout(ctx, c.l2ReadTimeout)
	defer cancel()
	raw, err := c.redis.MGet(readCtx, names...).Result()
	if err != nil {
		return nil, err
	}
	// MGET returns nil for a missing key and a string for a present one; the
	// caller compares against the marker, so nil and "" both read as a miss.
	values := make([]string, len(raw))
	for i, value := range raw {
		if s, ok := value.(string); ok {
			values[i] = s
		}
	}
	return values, nil
}

// enqueueWrite hands one key to the writer without ever blocking the request
// path. A full queue drops the write and counts it.
func (c *FieldCache) enqueueWrite(key fieldKey) {
	select {
	case c.writeCh <- key:
	default:
		c.writeDropped.Add(1)
	}
}

// loop owns both background goroutines' work: the sweep and the L2 writer. One
// goroutine keeps the batch private, so the write path needs no lock.
func (c *FieldCache) loop(ctx context.Context) {
	sweep := time.NewTicker(fieldCacheSweepInterval)
	defer sweep.Stop()
	flush := time.NewTicker(fieldCacheWriteFlushInterval)
	defer flush.Stop()

	batch := make([]fieldKey, 0, fieldCacheWriteBatchSize)
	for {
		select {
		case <-ctx.Done():
			// The pending writes are already-graded verdicts; losing them only
			// costs a future re-scan, but a shutdown is not a reason to throw
			// them away. The context is detached from the cancelled one and
			// bounded instead.
			c.drainWrites(batch)
			return
		case now := <-sweep.C:
			c.sweep(now)
		case key := <-c.writeCh:
			batch = append(batch, key)
			if len(batch) >= fieldCacheWriteBatchSize {
				c.l2Set(batch)
				batch = batch[:0]
			}
		case <-flush.C:
			if len(batch) > 0 {
				c.l2Set(batch)
				batch = batch[:0]
			}
		}
	}
}

// drainWrites empties the queue into batch and writes it, in batches.
func (c *FieldCache) drainWrites(batch []fieldKey) {
	for {
		select {
		case key := <-c.writeCh:
			batch = append(batch, key)
			if len(batch) >= fieldCacheWriteBatchSize {
				c.l2Set(batch)
				batch = batch[:0]
			}
		default:
			if len(batch) > 0 {
				c.l2Set(batch)
			}
			return
		}
	}
}

// l2Set writes one batch in a single pipeline. The parent context is detached
// from any request: these writes outlive the request that produced them.
func (c *FieldCache) l2Set(keys []fieldKey) {
	if c.redis == nil || len(keys) == 0 {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), c.l2WriteTimeout)
	defer cancel()
	pipe := c.redis.Pipeline()
	for _, key := range keys {
		pipe.Set(writeCtx, key.redisKey(), fieldCacheRedisValue, c.ttl)
	}
	if _, err := pipe.Exec(writeCtx); err != nil {
		c.redisErrors.Add(1)
		c.log.Warn("gatex: guard field cache redis write failed",
			"error", err, "keys", len(keys))
	}
}

// sweep drops the expired entries of every shard.
func (c *FieldCache) sweep(now time.Time) {
	for i := range c.shards {
		shard := &c.shards[i]
		shard.mu.Lock()
		for key, expiry := range shard.entries {
			if !expiry.After(now) {
				delete(shard.entries, key)
			}
		}
		shard.mu.Unlock()
	}
}
