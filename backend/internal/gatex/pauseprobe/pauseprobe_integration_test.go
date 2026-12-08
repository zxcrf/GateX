//go:build integration

package pauseprobe_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

// fakeAnthropic is the upstream: per API key a status (200 answers a short
// SSE stream) and the times of the requests it received.
type fakeAnthropic struct {
	mu     sync.Mutex
	status map[string]int
	hits   map[string][]time.Time
}

func (f *fakeAnthropic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("x-api-key")
	f.mu.Lock()
	f.hits[key] = append(f.hits[key], time.Now())
	code := f.status[key]
	f.mu.Unlock()
	if code != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = fmt.Fprint(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n")
	_, _ = fmt.Fprint(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
}

func (f *fakeAnthropic) Hits(key string) []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Time(nil), f.hits[key]...)
}

func startRedis(t *testing.T) *redis.Client {
	t.Helper()
	ctx := context.Background()
	c, err := tcredis.Run(ctx, "redis:8.4-alpine")
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	host, err := c.Host(ctx)
	require.NoError(t, err)
	port, err := c.MappedPort(ctx, "6379/tcp")
	require.NoError(t, err)
	rdb := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("%s:%d", host, port.Int())})
	t.Cleanup(func() { _ = rdb.Close() })
	require.NoError(t, rdb.Ping(ctx).Err())
	return rdb
}

// TestPauseProbeEndToEnd runs three replicas of the worker, with its real
// timing, against PostgreSQL, Redis, upstream's account test and a fake
// Anthropic upstream:
//
//	A: a 529, then the upstream is fine        → the pause ends 30–40 s in
//	B: a 529, and the upstream keeps answering 529 → probed every 30 s,
//	   overload_until never moves
//	C: a 429 with the upstream's reset (a window) → never probed
//
// The probes write no usage and no error log.
func TestPauseProbeEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("runs ~75 s of real time")
	}
	db := testharness.New(t)
	rdb := startRedis(t)
	ctx := context.Background()

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db.DB)))
	t.Cleanup(func() { _ = client.Close() })
	accounts := repository.NewAccountRepository(client, db.DB, repository.NewSchedulerCache(rdb))
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	rateLimit := service.NewRateLimitService(accounts, nil, cfg, nil, repository.NewTempUnschedCache(rdb))
	tester := service.NewAccountTestService(accounts, nil, nil, nil, nil, repository.NewHTTPUpstream(cfg), cfg, nil)

	up := &fakeAnthropic{status: map[string]int{"key-a": 200, "key-b": 529, "key-c": 200}, hits: map[string][]time.Time{}}
	srv := httptest.NewServer(up)
	t.Cleanup(srv.Close)

	create := func(name, key string, mapping map[string]any) *service.Account {
		a := &service.Account{Name: name, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": key, "base_url": srv.URL}, Extra: map[string]any{},
			Concurrency: 2, Status: service.StatusActive, Schedulable: true}
		if mapping != nil {
			a.Credentials["model_mapping"] = mapping
		}
		require.NoError(t, accounts.Create(ctx, a))
		return a
	}
	a := create("probe-a", "key-a", nil)
	b := create("probe-b", "key-b", map[string]any{"claude-probe-b": "claude-probe-b"})
	c := create("probe-c", "key-c", map[string]any{"claude-probe-c": "claude-probe-c"})

	// A serves a published catalog model: the probe asks for its upstream model.
	var mid, vid int64
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_models (code, platform) VALUES ('probe-sonnet', 'anthropic') RETURNING id`).Scan(&mid))
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_model_versions (model_id, version_no) VALUES ($1, 1) RETURNING id`, mid).Scan(&vid))
	_, err := db.Exec(`INSERT INTO gatex_model_sources (version_id, account_id, upstream_model) VALUES ($1, $2, 'claude-probe-a')`, vid, a.ID)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE gatex_model_versions SET frozen_at = NOW() WHERE id = $1`, vid)
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE gatex_models SET status = 'published', published_version_id = $2 WHERE id = $1`, mid, vid)
	require.NoError(t, err)

	store := pauseprobe.NewStore(rdb)
	service.SetGatexFallback429Note(store.NoteFallback429)
	t.Cleanup(func() { service.SetGatexFallback429Note(nil) })

	// The pauses, written by upstream's own handlers.
	body529 := []byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	rateLimit.HandleUpstreamError(ctx, a, 529, http.Header{}, body529)
	rateLimit.HandleUpstreamError(ctx, b, 529, http.Header{}, body529)
	window := http.Header{}
	window.Set("anthropic-ratelimit-unified-reset", strconv.FormatInt(time.Now().Add(2*time.Hour).Unix(), 10))
	rateLimit.HandleUpstreamError(ctx, c, http.StatusTooManyRequests, window, []byte(`{"type":"error","error":{"type":"rate_limit_error"}}`))
	pausedAt := time.Now()

	read := func(id int64) *service.Account {
		acc, err := accounts.GetByID(ctx, id)
		require.NoError(t, err)
		return acc
	}
	origB, origC := read(b.ID), read(c.ID)
	require.NotNil(t, read(a.ID).OverloadUntil)
	require.NotNil(t, origB.OverloadUntil)
	require.NotNil(t, origC.RateLimitResetAt)

	runCtx, stop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		w := pauseprobe.New(pauseprobe.Deps{Source: pauseprobe.SQLSource{DB: db.DB}, Accounts: accounts,
			Tester: tester, Clearer: rateLimit, Store: pauseprobe.NewStore(rdb)})
		wg.Add(1)
		go func() { defer wg.Done(); w.Run(runCtx) }()
	}
	t.Cleanup(func() { stop(); wg.Wait() })

	// A: recovered 30–40 s after its pause began.
	var recovered time.Duration
	for deadline := pausedAt.Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if acc := read(a.ID); acc.OverloadUntil != nil && !time.Now().Before(*acc.OverloadUntil) {
			recovered = time.Since(pausedAt)
			break
		}
	}
	require.NotZero(t, recovered, "account A was not recovered within 45 s")
	t.Logf("A recovered %.1f s after the 529", recovered.Seconds())
	require.GreaterOrEqual(t, recovered, pauseprobe.FirstProbeAfter)
	require.LessOrEqual(t, recovered, 40*time.Second)
	require.Len(t, up.Hits("key-a"), 1, "one probe for A across three replicas")
	// The worker ends the pause first and writes the probe's status after it, so
	// the status may land a moment after the row shows A recovered.
	var stA pauseprobe.Status
	require.Eventually(t, func() bool {
		st, err := store.Status(ctx, a.ID)
		stA = st
		return err == nil && st.LastAt != nil
	}, 5*time.Second, 20*time.Millisecond, "A's probe status is recorded")
	require.True(t, stA.LastOK)
	require.Equal(t, "claude-probe-a", stA.LastModel)
	require.Nil(t, stA.NextAt)

	// Wait past B's second probe (due 30 s after the first).
	time.Sleep(time.Until(pausedAt.Add(72 * time.Second)))
	stop()
	wg.Wait()

	hitsB := up.Hits("key-b")
	t.Logf("B probed at %v", offsets(hitsB, pausedAt))
	require.GreaterOrEqual(t, len(hitsB), 2, "B is retried after a failed probe")
	for i := 1; i < len(hitsB); i++ {
		gap := hitsB[i].Sub(hitsB[i-1])
		require.GreaterOrEqual(t, gap, pauseprobe.RetryAfter, "B probed again within 30 s")
		// On time, not on the next scan after it.
		require.Less(t, gap, pauseprobe.RetryAfter+2*time.Second, "B's retry came late")
	}
	nowB := read(b.ID)
	require.True(t, nowB.OverloadUntil.Equal(*origB.OverloadUntil), "B's overload_until moved: %v → %v", origB.OverloadUntil, nowB.OverloadUntil)
	require.Equal(t, service.StatusActive, nowB.Status)
	require.True(t, nowB.Schedulable)
	stB, err := store.Status(ctx, b.ID)
	require.NoError(t, err)
	require.False(t, stB.LastOK)
	require.Contains(t, stB.LastReason, "529")
	require.NotNil(t, stB.NextAt)

	require.Empty(t, up.Hits("key-c"), "an upstream rate-limit window was probed")
	require.True(t, read(c.ID).RateLimitResetAt.Equal(*origC.RateLimitResetAt))
	stC, err := store.Status(ctx, c.ID)
	require.NoError(t, err)
	require.Nil(t, stC.LastAt)

	// Probe traffic is not usage: nothing billed, counted or logged as an error.
	for _, table := range []string{"usage_logs", "ops_error_logs"} {
		var n int
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
		require.Zero(t, n, table)
	}
}

func offsets(ts []time.Time, from time.Time) []string {
	out := make([]string, len(ts))
	for i, t := range ts {
		out[i] = fmt.Sprintf("+%.1fs", t.Sub(from).Seconds())
	}
	return out
}
