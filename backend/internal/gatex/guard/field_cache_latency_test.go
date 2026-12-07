//go:build unit

package guard

// Latency and timeout-degradation tests for the L2 (Redis) tier of the field
// cache.
//
// L1 answers in nanoseconds, so its benchmark settles the question. L2 is a
// network round trip, and the whole claim of the tier is that the round trip is
// still far cheaper than re-grading 200 KiB of repeated history. These tests pin
// that claim at three latencies: an in-process Redis (miniredis, ~0 RTT), a
// simulated 2 ms RTT, and a simulated 15 ms RTT that L2ReadTimeout must cut off
// instead of paying.
//
// The latency is injected by wrapping the net.Conn the Redis client dials, so
// the code under test is the production path: no fake client, no stub, no
// interface seam added for the test.

import (
	"context"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// fullScanBaseline is the measured cost of the uncached 200 KiB request path
// (BenchmarkGuardRequest200KiB: extract the body, then grade every field). The
// cache is only worth its complexity if it removes most of this.
const fullScanBaseline = 9450 * time.Microsecond

// slowConn injects a fixed read latency into a Redis connection and honours the
// read deadline the client sets from the command context.
//
// The delay is applied per Read, which is the right unit: one Redis reply is one
// Read for the small MGET this cache issues, so the delay is the round trip.
type slowConn struct {
	net.Conn
	delay time.Duration

	mu           sync.Mutex
	readDeadline time.Time
}

// SetReadDeadline records the deadline for Read and forwards it, so the
// underlying socket still times out if Read is never reached.
func (c *slowConn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	return c.Conn.SetReadDeadline(t)
}

// Read sleeps for the injected delay, but never past the read deadline: a
// deadline that expires mid-delay surfaces as os.ErrDeadlineExceeded, which is
// what a real slow Redis looks like to the client.
func (c *slowConn) Read(b []byte) (int, error) {
	c.mu.Lock()
	deadline := c.readDeadline
	c.mu.Unlock()

	wait := c.delay
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, os.ErrDeadlineExceeded
		}
		if remaining < wait {
			wait = remaining
		}
	}
	if wait > 0 {
		time.Sleep(wait)
	}
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return 0, os.ErrDeadlineExceeded
	}
	return c.Conn.Read(b)
}

// slowDialer returns a Dialer that wraps every connection in a slowConn.
func slowDialer(delay time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		conn, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &slowConn{Conn: conn, delay: delay}, nil
	}
}

// newSlowRedis starts an in-process Redis and returns a client whose reads are
// delayed by delay.
//
// ctxTimeout mirrors ratelimit.New's choice for its counters: go-redis leaves
// ContextTimeoutEnabled off by default, and with it off the command context
// never reaches the socket deadline, so a deadline cannot cut a blocked read
// short. The latency tests keep it off to stay faithful to the shared client the
// gateway wires; the timeout test turns it on, because that is the precondition
// L2ReadTimeout needs.
func newSlowRedis(tb testing.TB, delay time.Duration, ctxTimeout bool) *redis.Client {
	tb.Helper()
	mr := miniredis.RunT(tb)
	rdb := redis.NewClient(&redis.Options{
		Addr: mr.Addr(),
		// A cache must never retry its way into the request's latency budget.
		MaxRetries:            -1,
		Dialer:                slowDialer(delay),
		ContextTimeoutEnabled: ctxTimeout,
	})
	tb.Cleanup(func() { _ = rdb.Close() })
	return rdb
}

// measureRTT reports the round trip the client actually sees, so the report can
// separate the injected latency from the in-process Redis floor.
func measureRTT(tb testing.TB, rdb *redis.Client) time.Duration {
	tb.Helper()
	ctx := context.Background()
	require.NoError(tb, rdb.Ping(ctx).Err()) // warm the connection

	const n = 20
	start := time.Now()
	for i := 0; i < n; i++ {
		require.NoError(tb, rdb.Ping(ctx).Err())
	}
	return time.Since(start) / n
}

// benchRequestTexts extracts the fields of the 200 KiB benchmark request.
func benchRequestTexts(tb testing.TB) []string {
	tb.Helper()
	ex, ok := ExtractRequest("/v1/chat/completions", benchChatBody200KiB())
	if !ok {
		tb.Fatalf("extract failed")
	}
	texts := make([]string, len(ex.Fields))
	for i, f := range ex.Fields {
		texts[i] = f.Text
	}
	return texts
}

// warmL2 writes the keys straight to Redis, synchronously, so the test does not
// race the cache's own background writer.
func warmL2(tb testing.TB, rdb *redis.Client, texts []string) {
	tb.Helper()
	seeder := NewFieldCache(FieldCacheOptions{Redis: rdb})
	keys := make([]fieldKey, 0, len(texts))
	for _, text := range texts {
		keys = append(keys, newFieldKey(1, 1, text))
	}
	seeder.l2Set(keys)
	require.Zero(tb, seeder.Stats().RedisErrors)
}

// measureCheckClean times CheckClean on a fresh cache, so L1 is empty and every
// field is answered by Redis, and returns the median of n samples.
//
// A single sample is too noisy to assert on: the injected latency is a
// time.Sleep, whose overshoot on a loaded machine can exceed the whole margin
// the budget leaves. The median is the number a caller would actually see.
func measureCheckClean(tb testing.TB, rdb *redis.Client, texts []string, n int) time.Duration {
	tb.Helper()
	ctx := context.Background()

	// Warm the read path with a field Redis does not know, so the samples do not
	// include the connection handshake. A miss backfills nothing.
	warm := NewFieldCache(FieldCacheOptions{Redis: rdb})
	require.False(tb, warm.CheckClean(ctx, 1, 1, []string{strings.Repeat("w", 4096)})[0])

	samples := make([]time.Duration, n)
	for i := range samples {
		fc := NewFieldCache(FieldCacheOptions{Redis: rdb})
		start := time.Now()
		clean := fc.CheckClean(ctx, 1, 1, texts)
		samples[i] = time.Since(start)

		for j, ok := range clean {
			require.True(tb, ok, "field %d should be an L2 hit", j)
		}
		stats := fc.Stats()
		require.Equal(tb, int64(len(texts)), stats.L2Hits)
		require.Zero(tb, stats.L1Hits)
		require.Zero(tb, stats.RedisErrors)
	}
	sort.Slice(samples, func(a, b int) bool { return samples[a] < samples[b] })
	return samples[n/2]
}

// TestFieldCacheL2HitLatency measures the L2 hit against an in-process Redis:
// L1 is empty, so every field of the 200 KiB request is answered by one MGET.
func TestFieldCacheL2HitLatency(t *testing.T) {
	rdb := newSlowRedis(t, 0, false)
	texts := benchRequestTexts(t)
	warmL2(t, rdb, texts)

	rtt := measureRTT(t, rdb)
	elapsed := measureCheckClean(t, rdb, texts, 5)

	budget := fullScanBaseline * 20 / 100
	t.Logf("L2 hit (miniredis, rtt=%v): %v for %d fields; full scan %v; budget %v; drop %.1f%%",
		rtt, elapsed, len(texts), fullScanBaseline, budget,
		dropPercent(elapsed))
	require.Less(t, elapsed, budget,
		"an L2 hit must cost less than 20%% of the full scan")
}

// TestFieldCacheL2Latency2ms repeats the measurement with a simulated 2 ms
// round trip, the latency of a Redis on the same rack.
func TestFieldCacheL2Latency2ms(t *testing.T) {
	const injected = 2 * time.Millisecond

	rdb := newSlowRedis(t, injected, false)
	texts := benchRequestTexts(t)
	warmL2(t, rdb, texts)

	rtt := measureRTT(t, rdb)
	elapsed := measureCheckClean(t, rdb, texts, 5)

	budget := fullScanBaseline * 30 / 100
	t.Logf("L2 hit (injected=%v, measured rtt=%v): %v for %d fields; full scan %v; budget %v; drop %.1f%%",
		injected, rtt, elapsed, len(texts), fullScanBaseline, budget,
		dropPercent(elapsed))
	require.Less(t, elapsed, budget,
		"an L2 hit at 2 ms RTT must cost less than 30%% of the full scan")
}

// TestFieldCacheL2ReadTimeout is the degradation contract: a Redis slower than
// L2ReadTimeout must cost the timeout, not the round trip, and must read as a
// miss rather than an error.
func TestFieldCacheL2ReadTimeout(t *testing.T) {
	const (
		injected  = 15 * time.Millisecond
		readLimit = 10 * time.Millisecond
	)

	rdb := newSlowRedis(t, injected, true)
	ctx := context.Background()

	// Establish the connection first: the handshake is not what this measures.
	require.NoError(t, rdb.Ping(ctx).Err())

	fc := NewFieldCache(FieldCacheOptions{
		Redis:         rdb,
		L2ReadTimeout: readLimit,
	})
	texts := benchRequestTexts(t)

	start := time.Now()
	clean := fc.CheckClean(ctx, 1, 1, texts)
	elapsed := time.Since(start)

	// The whole point: the request pays the 10 ms budget, not the 15 ms round
	// trip, and certainly not a hang.
	require.Less(t, elapsed, injected,
		"the read timeout must cut the round trip short")
	for i, ok := range clean {
		require.False(t, ok, "field %d must degrade to a miss", i)
	}

	stats := fc.Stats()
	require.Equal(t, int64(1), stats.RedisErrors, "one failed MGET is one error")
	require.Equal(t, int64(len(texts)), stats.Misses)
	require.Zero(t, stats.L2Hits)
	require.Zero(t, stats.L1Hits)

	t.Logf("L2 read timeout (injected=%v, limit=%v): returned in %v, redisErrors=%d, misses=%d",
		injected, readLimit, elapsed, stats.RedisErrors, stats.Misses)
}

// TestFieldCacheL2ReadTimeoutNeedsContextDeadline pins the precondition the test
// above depends on, because it is not obvious from field_cache.go: L2ReadTimeout
// is a context deadline, and go-redis only forwards a context deadline to the
// socket when ContextTimeoutEnabled is set. With the default client the same
// 15 ms round trip is paid in full and L2ReadTimeout is decorative.
func TestFieldCacheL2ReadTimeoutNeedsContextDeadline(t *testing.T) {
	const (
		injected  = 15 * time.Millisecond
		readLimit = 10 * time.Millisecond
	)

	rdb := newSlowRedis(t, injected, false) // default options: ContextTimeoutEnabled off
	ctx := context.Background()
	require.NoError(t, rdb.Ping(ctx).Err())

	fc := NewFieldCache(FieldCacheOptions{
		Redis:         rdb,
		L2ReadTimeout: readLimit,
	})
	texts := benchRequestTexts(t)

	start := time.Now()
	clean := fc.CheckClean(ctx, 1, 1, texts)
	elapsed := time.Since(start)

	// The round trip is paid in full: the 10 ms budget did not bound the read.
	require.GreaterOrEqual(t, elapsed, injected,
		"without ContextTimeoutEnabled the deadline cannot cut the read short")
	for i, ok := range clean {
		require.False(t, ok, "field %d is still a miss", i)
	}

	t.Logf("L2 read timeout without ContextTimeoutEnabled (injected=%v, limit=%v): returned in %v, redisErrors=%d",
		injected, readLimit, elapsed, fc.Stats().RedisErrors)
}

// dropPercent renders elapsed as a reduction against the full scan.
func dropPercent(elapsed time.Duration) float64 {
	return 100 * (1 - float64(elapsed)/float64(fullScanBaseline))
}

// BenchmarkGuardRequest200KiBL2Hit measures the same request as
// BenchmarkGuardRequest200KiBL1Hit, but with an empty L1: every history field is
// answered by one Redis MGET and only the new 2 KiB turn is scanned.
func BenchmarkGuardRequest200KiBL2Hit(b *testing.B) {
	svc := benchCNPackService()
	body := benchChatBody200KiB()
	rdb := newSlowRedis(b, 0, false)

	ex, ok := ExtractRequest("/v1/chat/completions", body)
	if !ok {
		b.Fatalf("extract failed")
	}
	// ExtractRequest walks the messages backwards, so Fields[0] is the newest
	// turn and the system prompt is last. Every field but the newest is already
	// known clean in Redis; the newest one still has to be scanned.
	history := make([]string, 0, len(ex.Fields))
	for _, f := range ex.Fields[1:] {
		history = append(history, f.Text)
	}
	warmL2(b, rdb, history)
	b.Logf("fields=%d, warmed in L2=%d, scanned=%d (%d bytes)",
		len(ex.Fields), len(history), 1, len(ex.Fields[0].Text))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// A fresh cache per iteration keeps L1 empty, so every history field is
		// answered by Redis rather than by the local tier.
		fc := NewFieldCache(FieldCacheOptions{Redis: rdb})
		benchCachedRequest(b, svc, fc, body)
	}
}
