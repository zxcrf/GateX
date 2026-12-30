//go:build unit

package pauseprobe

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeClock is the worker's injectable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// fakeDB holds the accounts (Source and Accounts) and the catalog.
type fakeDB struct {
	mu       sync.Mutex
	accounts map[int64]*service.Account
	catalog  map[int64][]Candidate
}

func (f *fakeDB) PausedAccountIDs(_ context.Context, _ time.Time, _ int) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []int64
	for id := range f.accounts {
		ids = append(ids, id)
	}
	return ids, nil
}

func (f *fakeDB) CatalogModels(_ context.Context, id int64) ([]Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Candidate(nil), f.catalog[id]...), nil
}

func (f *fakeDB) GetByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*service.Account
	for _, id := range ids {
		if a, ok := f.accounts[id]; ok {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (f *fakeDB) edit(id int64, fn func(a *service.Account)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.accounts[id])
}

// fakeClearer ends the pauses in fakeDB, as the service clears do (only while
// the row still holds the observed value), and records each call.
type fakeClearer struct {
	db    *fakeDB
	clock *fakeClock
	mu    sync.Mutex
	calls []string
}

func (c *fakeClearer) record(s string) { c.mu.Lock(); c.calls = append(c.calls, s); c.mu.Unlock() }
func (c *fakeClearer) Calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.calls...)
}

func (c *fakeClearer) GatexClearOverload(_ context.Context, id int64, until time.Time) (bool, error) {
	c.record(fmt.Sprintf("overload:%d", id))
	done := false
	c.db.edit(id, func(a *service.Account) {
		if a.OverloadUntil != nil && a.OverloadUntil.Equal(until) {
			now := c.clock.Now()
			a.OverloadUntil, done = &now, true
		}
	})
	return done, nil
}

func (c *fakeClearer) GatexClearTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) (bool, error) {
	c.record(fmt.Sprintf("temp:%d", id))
	done := false
	c.db.edit(id, func(a *service.Account) {
		if a.TempUnschedulableUntil != nil && a.TempUnschedulableUntil.Equal(until) && a.TempUnschedulableReason == reason {
			a.TempUnschedulableUntil, a.TempUnschedulableReason, done = nil, "", true
		}
	})
	return done, nil
}

func (c *fakeClearer) GatexClearFallbackRateLimit(_ context.Context, id int64, reset time.Time) (bool, error) {
	c.record(fmt.Sprintf("ratelimit:%d", id))
	done := false
	c.db.edit(id, func(a *service.Account) {
		if a.RateLimitResetAt != nil && a.RateLimitResetAt.Equal(reset) {
			now := c.clock.Now()
			a.RateLimitResetAt, done = &now, true
		}
	})
	return done, nil
}

func (c *fakeClearer) GatexClearModelRateLimit(_ context.Context, id int64, scope string, _ time.Time) (bool, error) {
	c.record(fmt.Sprintf("model:%d:%s", id, scope))
	c.db.edit(id, func(a *service.Account) {
		limits, _ := a.Extra["model_rate_limits"].(map[string]any)
		cp := map[string]any{}
		for k, v := range limits {
			if k != scope {
				cp[k] = v
			}
		}
		a.Extra = map[string]any{"model_rate_limits": cp}
	})
	return true, nil
}

// fakeTester answers the probes: ok decides each verdict; gate, when set,
// holds every probe until it is closed.
type fakeTester struct {
	mu    sync.Mutex
	ok    func(id int64) bool
	gate  chan struct{}
	calls []string
	live  int
	peak  int
}

func (t *fakeTester) RunTestBackground(ctx context.Context, id int64, model string) (*service.ScheduledTestResult, error) {
	t.mu.Lock()
	t.calls = append(t.calls, fmt.Sprintf("%d:%s", id, model))
	t.live++
	if t.live > t.peak {
		t.peak = t.live
	}
	gate, ok := t.gate, t.ok
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.live--; t.mu.Unlock() }()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if ok == nil || ok(id) {
		return &service.ScheduledTestResult{Status: "success", LatencyMs: 12}, nil
	}
	return &service.ScheduledTestResult{Status: "failed", ErrorMessage: "API returned 529: overloaded_error", LatencyMs: 9}, nil
}

func (t *fakeTester) Calls() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.calls...)
}

type rig struct {
	clock   *fakeClock
	db      *fakeDB
	clearer *fakeClearer
	tester  *fakeTester
	store   *Store
	rdb     *redis.Client
	base    time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	// The Redis notes take their TTL from the real clock: start from it.
	base := time.Now().Truncate(time.Second)
	clock := &fakeClock{t: base}
	db := &fakeDB{accounts: map[int64]*service.Account{}, catalog: map[int64][]Candidate{}}
	return &rig{clock: clock, db: db, clearer: &fakeClearer{db: db, clock: clock}, tester: &fakeTester{},
		store: NewStore(rdb), rdb: rdb, base: base}
}

func (r *rig) worker() *Worker {
	return New(Deps{Source: r.db, Accounts: r.db, Tester: r.tester, Clearer: r.clearer, Store: r.store, Now: r.clock.Now})
}

// tick runs one scan at base+d and waits for the probes it started.
func (r *rig) tick(t *testing.T, w *Worker, d time.Duration) {
	t.Helper()
	r.clock.Set(r.base.Add(d))
	w.Tick(context.Background())
	w.Wait()
}

func (r *rig) add(a *service.Account, models ...Candidate) {
	r.db.mu.Lock()
	defer r.db.mu.Unlock()
	if a.Extra == nil {
		a.Extra = map[string]any{}
	}
	if a.Credentials == nil {
		a.Credentials = map[string]any{}
	}
	r.db.accounts[a.ID] = a
	r.db.catalog[a.ID] = models
}

func (r *rig) status(t *testing.T, id int64) Status {
	t.Helper()
	st, err := r.store.Status(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func active(id int64) *service.Account {
	return &service.Account{ID: id, Platform: service.PlatformAnthropic, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true}
}

var sonnet = Candidate{Requested: "claude-sonnet", Upstream: "claude-sonnet-up"}

func TestWorkerProbesAfter30sAndClearsOnSuccess(t *testing.T) {
	r := newRig(t)
	a := active(1)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	w := r.worker()

	r.tick(t, w, 0) // first seen now
	if st := r.status(t, 1); st.NextAt == nil || !st.NextAt.Equal(r.base.Add(FirstProbeAfter)) || st.LastAt != nil {
		t.Fatalf("status after first sight = %+v, want next at +30s", st)
	}
	r.tick(t, w, 29*time.Second)
	if n := len(r.tester.Calls()); n != 0 {
		t.Fatalf("probed %d times before 30s", n)
	}
	r.tick(t, w, 30*time.Second)
	if got := r.tester.Calls(); len(got) != 1 || got[0] != "1:claude-sonnet-up" {
		t.Fatalf("probes %v, want one with the catalog's upstream model", got)
	}
	if got := r.clearer.Calls(); len(got) != 1 || got[0] != "overload:1" {
		t.Fatalf("clears %v", got)
	}
	st := r.status(t, 1)
	if st.LastAt == nil || !st.LastOK || st.NextAt != nil || st.LastModel != "claude-sonnet-up" || len(st.Cleared) != 1 {
		t.Fatalf("status %+v", st)
	}
	r.tick(t, w, 70*time.Second)
	if n := len(r.tester.Calls()); n != 1 {
		t.Fatalf("probed %d times after the pause ended", n)
	}
}

func TestWorkerFailureKeepsPauseAndRetriesAfter30s(t *testing.T) {
	r := newRig(t)
	r.tester.ok = func(int64) bool { return false }
	a := active(2)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	w := r.worker()

	r.tick(t, w, 0)
	r.tick(t, w, 30*time.Second)
	r.tick(t, w, 45*time.Second)
	r.tick(t, w, 59*time.Second)
	if n := len(r.tester.Calls()); n != 1 {
		t.Fatalf("probes = %d before the retry, want 1", n)
	}
	st := r.status(t, 2)
	if st.LastOK || st.LastReason != "API returned 529: overloaded_error" || st.NextAt == nil || !st.NextAt.Equal(r.base.Add(60*time.Second)) {
		t.Fatalf("status %+v, want a failure and next at +60s", st)
	}
	r.tick(t, w, 60*time.Second)
	if n := len(r.tester.Calls()); n != 2 {
		t.Fatalf("probes = %d at +60s, want 2", n)
	}
	if got := r.clearer.Calls(); len(got) != 0 {
		t.Fatalf("a failed probe cleared %v", got)
	}
	r.db.mu.Lock()
	got := *r.db.accounts[2].OverloadUntil
	r.db.mu.Unlock()
	if !got.Equal(until) {
		t.Fatalf("overload_until %v, want it untouched at %v", got, until)
	}
}

// Every probeable kind is probed 30 s after it began (from the row's start, or
// from the first scan that saw it), and a success ends that pause alone.
func TestWorkerProbesEachKindAt30sAndClearsOnlyIt(t *testing.T) {
	rule := func(r *rig, scope string, keyword string, index int) string {
		return stateReason(t, service.TempUnschedState{UntilUnix: r.base.Add(10 * time.Minute).Unix(), TriggeredAtUnix: r.base.Unix(),
			StatusCode: 503, MatchedKeyword: keyword, RuleIndex: index, Scope: scope})
	}
	cases := []struct {
		name  string
		edit  func(r *rig, a *service.Account)
		clear string
	}{
		{"529 overload", func(r *rig, a *service.Account) {
			until := r.base.Add(10 * time.Minute)
			a.OverloadUntil = &until
		}, "overload:9"},
		{"temp-unsched rule", func(r *rig, a *service.Account) {
			until := r.base.Add(10 * time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = &until, rule(r, service.TempUnschedScopeAccount, "overloaded", 0)
		}, "temp:9"},
		{"stream timeout", func(r *rig, a *service.Account) {
			until := r.base.Add(5 * time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = &until, rule(r, "", "stream_timeout", -1)
		}, "temp:9"},
		{"health breaker", func(r *rig, a *service.Account) {
			until := r.base.Add(5 * time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = &until, rule(r, "", "openai_apikey_health_breaker", -1)
		}, "temp:9"},
		{"transport error", func(r *rig, a *service.Account) {
			until := r.base.Add(10 * time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = &until, "upstream transport error (proxy/network): dial tcp: i/o timeout"
		}, "temp:9"},
		{"429 without reset time", func(r *rig, a *service.Account) {
			since, reset := r.base, r.base.Add(5*time.Minute)
			a.RateLimitedAt, a.RateLimitResetAt = &since, &reset
			r.store.NoteFallback429(context.Background(), a.ID, reset)
		}, "ratelimit:9"},
		{"model-scoped rule", func(r *rig, a *service.Account) {
			a.Extra = map[string]any{"model_rate_limits": map[string]any{
				"claude-sonnet": modelLimitSince(r.base, r.base.Add(10*time.Minute), rule(r, service.TempUnschedScopeModel, "overloaded", 0)),
			}}
		}, "model:9:claude-sonnet"},
		{"Bedrock throttling", func(r *rig, a *service.Account) {
			a.Extra = map[string]any{"model_rate_limits": map[string]any{
				"claude-sonnet-up": modelLimitSince(r.base, r.base.Add(10*time.Minute), "bedrock_throttling"),
			}}
		}, "model:9:claude-sonnet-up"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			a := active(9)
			a.Extra = map[string]any{}
			tc.edit(r, a)
			r.add(a, sonnet)
			w := r.worker()

			r.tick(t, w, 0)
			r.tick(t, w, 29*time.Second)
			if n := len(r.tester.Calls()); n != 0 {
				t.Fatalf("probed %d times before 30s", n)
			}
			r.tick(t, w, 30*time.Second)
			if n := len(r.tester.Calls()); n != 1 {
				t.Fatalf("probes at 30s = %d, want 1", n)
			}
			if got := r.clearer.Calls(); len(got) != 1 || got[0] != tc.clear {
				t.Fatalf("clears %v, want [%s] alone", got, tc.clear)
			}
		})
	}
}

// The kinds that are never probed: an error, a manual pause, an upstream
// window, the account quota used up, and a probeable pause mixed with one that
// is not.
func TestWorkerNeverProbesTheFiveKinds(t *testing.T) {
	cases := []struct {
		name string
		edit func(r *rig, a *service.Account)
	}{
		{"status error", func(r *rig, a *service.Account) { a.Status = service.StatusError }},
		{"manual pause", func(r *rig, a *service.Account) { a.Schedulable = false }},
		{"upstream rate-limit window", func(r *rig, a *service.Account) {
			since, reset := r.base, r.base.Add(3*time.Hour)
			a.RateLimitedAt, a.RateLimitResetAt = &since, &reset
		}},
		{"account quota used up", func(r *rig, a *service.Account) {
			a.Extra = map[string]any{"quota_limit": 10.0, "quota_used": 10.0}
		}},
		{"mixed with a non-probeable pause", func(r *rig, a *service.Account) {
			until := r.base.Add(30 * time.Minute)
			a.TempUnschedulableUntil, a.TempUnschedulableReason = &until, "grok free usage exhausted"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			a := active(10)
			overload := r.base.Add(10 * time.Minute) // a probeable pause on top of each
			a.OverloadUntil = &overload
			tc.edit(r, a)
			r.add(a, sonnet)
			w := r.worker()
			for _, d := range []time.Duration{0, 30 * time.Second, 60 * time.Second, 5 * time.Minute} {
				r.tick(t, w, d)
			}
			if got := r.tester.Calls(); len(got) != 0 {
				t.Fatalf("probed %v", got)
			}
			if got := r.clearer.Calls(); len(got) != 0 {
				t.Fatalf("cleared %v", got)
			}
		})
	}
}

// Run scans when a probe falls due, not on the next ScanInterval after it: Tick
// names the next due probe of the accounts it left, and a finished probe names
// its account's next one.
func TestWorkerScansWhenAProbeFallsDue(t *testing.T) {
	r := newRig(t)
	r.tester.ok = func(int64) bool { return false }
	a := active(4)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	w := r.worker()
	ctx := context.Background()

	r.clock.Set(r.base)
	if due := w.Tick(ctx); !due.Equal(r.base.Add(FirstProbeAfter)) {
		t.Fatalf("first scan: due %v, want +30s", due)
	}
	r.clock.Set(r.base.Add(FirstProbeAfter))
	if due := w.Tick(ctx); !due.IsZero() {
		t.Fatalf("scan that starts the probe: due %v, want none", due)
	}
	w.Wait()
	select {
	case due := <-w.wake:
		if want := r.base.Add(FirstProbeAfter + RetryAfter); !due.Equal(want) {
			t.Fatalf("the failed probe asks for a scan at %v, want %v", due, want)
		}
	default:
		t.Fatal("the failed probe asked for no scan at its retry")
	}

	now := r.base
	for _, c := range []struct{ due, want time.Time }{
		{time.Time{}, now.Add(ScanInterval)},
		{now.Add(2 * time.Second), now.Add(2 * time.Second)},
		{now.Add(ScanInterval + time.Second), now.Add(ScanInterval)},
		{now.Add(-time.Second), now.Add(-time.Second)}, // overdue: at once
	} {
		if got := nextScan(now, c.due); !got.Equal(c.want) {
			t.Fatalf("nextScan(due %v) = %v, want %v", c.due.Sub(now), got.Sub(now), c.want.Sub(now))
		}
	}
}

func TestWorkerNeverProbesUpstreamWindowsOrGrok(t *testing.T) {
	r := newRig(t)
	limited := active(3)
	reset, since := r.base.Add(3*time.Hour), r.base.Add(-time.Minute)
	limited.RateLimitedAt, limited.RateLimitResetAt = &since, &reset // no fallback note: an upstream window
	r.add(limited, sonnet)
	grok := active(4)
	grok.Platform = service.PlatformGrok
	until := r.base.Add(10 * time.Minute)
	grok.OverloadUntil = &until
	r.add(grok, sonnet)
	w := r.worker()
	for _, d := range []time.Duration{0, 30 * time.Second, 5 * time.Minute} {
		r.tick(t, w, d)
	}
	if got := r.tester.Calls(); len(got) != 0 {
		t.Fatalf("probed %v", got)
	}
	if st := r.status(t, 3); st.LastAt != nil || st.NextAt != nil {
		t.Fatalf("status %+v for a never-probed account", st)
	}
}

func TestWorkerFallback429IsProbedFromTheRowsStart(t *testing.T) {
	r := newRig(t)
	a := active(5)
	since, reset := r.base.Add(-25*time.Second), r.base.Add(5*time.Minute).Add(123456*time.Microsecond)
	a.RateLimitedAt, a.RateLimitResetAt = &since, &reset
	r.add(a, sonnet)
	r.store.NoteFallback429(context.Background(), 5, reset.Add(-456*time.Microsecond)) // the row keeps microseconds
	w := r.worker()
	r.tick(t, w, 0)
	if n := len(r.tester.Calls()); n != 0 {
		t.Fatal("probed before 30s from rate_limited_at")
	}
	r.tick(t, w, 5*time.Second) // 30s after rate_limited_at
	if got := r.clearer.Calls(); len(got) != 1 || got[0] != "ratelimit:5" {
		t.Fatalf("clears %v, want the fallback rate limit", got)
	}
}

func TestWorkerLockMakesOneProbeAcrossReplicas(t *testing.T) {
	r := newRig(t)
	r.tester.gate = make(chan struct{})
	a := active(6)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	replicas := []*Worker{r.worker(), r.worker(), r.worker()}
	r.tick(t, replicas[0], 0)
	r.clock.Set(r.base.Add(31 * time.Second))
	for _, w := range replicas {
		w.Tick(context.Background())
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(r.tester.Calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // let the other replicas reach the lock
	close(r.tester.gate)
	for _, w := range replicas {
		w.Wait()
	}
	if got := r.tester.Calls(); len(got) != 1 {
		t.Fatalf("probes %v across three replicas, want one", got)
	}
	for _, w := range replicas { // the shared status holds the others off
		r.tick(t, w, 40*time.Second)
	}
	if n := len(r.tester.Calls()); n != 1 {
		t.Fatalf("probes = %d, want 1", n)
	}
}

// afterAccountRead runs then once, right after the first GetByIDs returns: what
// another replica does between a scan's account read and its status read.
type afterAccountRead struct {
	Accounts
	once sync.Once
	then func()
}

func (h *afterAccountRead) GetByIDs(ctx context.Context, ids []int64) ([]*service.Account, error) {
	out, err := h.Accounts.GetByIDs(ctx, ids)
	h.once.Do(h.then)
	return out, err
}

// A scan that read the account before another replica's probe cleared its
// pause, and the status after that probe wrote it, must not plan a next probe
// for the account the probe recovered (issue #50).
func TestWorkerScanDoesNotPutBackAPauseAProbeCleared(t *testing.T) {
	r := newRig(t)
	a := active(9)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	x := r.worker()
	r.tick(t, x, 0) // first seen

	r.clock.Set(r.base.Add(FirstProbeAfter))
	z := New(Deps{Source: r.db, Tester: r.tester, Clearer: r.clearer, Store: r.store, Now: r.clock.Now,
		Accounts: &afterAccountRead{Accounts: r.db, then: func() {
			x.Tick(context.Background()) // x probes and clears the pause
			x.Wait()
		}}})
	z.Tick(context.Background())
	z.Wait()

	if got := r.clearer.Calls(); len(got) != 1 || got[0] != "overload:9" {
		t.Fatalf("clears %v, want x's one", got)
	}
	st := r.status(t, 9)
	if st.LastAt == nil || !st.LastOK || len(st.Cleared) != 1 {
		t.Fatalf("status %+v, want x's successful probe", st)
	}
	if st.NextAt != nil || st.Until != nil {
		t.Fatalf("status plans a next probe at %v (pause until %v) for the recovered account", st.NextAt, st.Until)
	}
}

func TestWorkerRunsAtMostMaxConcurrent(t *testing.T) {
	r := newRig(t)
	r.tester.gate = make(chan struct{})
	until := r.base.Add(10 * time.Minute)
	for id := int64(10); id < 16; id++ {
		a := active(id)
		a.OverloadUntil = &until
		r.add(a, sonnet)
	}
	w := r.worker()
	r.tick(t, w, 0)
	r.clock.Set(r.base.Add(30 * time.Second))
	w.Tick(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for len(r.tester.Calls()) < MaxConcurrent && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := len(r.tester.Calls()); n != MaxConcurrent {
		t.Fatalf("started %d probes, want %d", n, MaxConcurrent)
	}
	close(r.tester.gate)
	w.Wait()
	r.tick(t, w, 35*time.Second) // the two left are due at the next scan
	if n := len(r.tester.Calls()); n != 6 {
		t.Fatalf("probes = %d after the next scan, want 6", n)
	}
	if r.tester.peak > MaxConcurrent {
		t.Fatalf("peak %d probes at once", r.tester.peak)
	}
}

func TestWorkerModelChoice(t *testing.T) {
	t.Run("mapping when the catalog has none", func(t *testing.T) {
		r := newRig(t)
		a := active(20)
		until := r.base.Add(10 * time.Minute)
		a.OverloadUntil = &until
		a.Credentials = map[string]any{"model_mapping": map[string]any{"claude-*": "x", "my-model": "up-model"}}
		r.add(a)
		w := r.worker()
		r.tick(t, w, 0)
		r.tick(t, w, 30*time.Second)
		// A Claude API key: the test maps the model; up-model maps to itself.
		if got := r.tester.Calls(); len(got) != 1 || got[0] != "20:up-model" {
			t.Fatalf("probes %v", got)
		}
	})
	t.Run("no model: no probe, the status says why", func(t *testing.T) {
		r := newRig(t)
		a := active(21)
		until := r.base.Add(10 * time.Minute)
		a.OverloadUntil = &until
		r.add(a)
		w := r.worker()
		r.tick(t, w, 0)
		r.tick(t, w, 30*time.Second)
		if got := r.tester.Calls(); len(got) != 0 {
			t.Fatalf("probes %v (never the platform default)", got)
		}
		st := r.status(t, 21)
		if st.LastOK || st.LastReason != "no_model" || st.NextAt == nil || !st.NextAt.Equal(r.base.Add(60*time.Second)) {
			t.Fatalf("status %+v", st)
		}
	})
	t.Run("a model under an upstream window is not used", func(t *testing.T) {
		r := newRig(t)
		a := active(22)
		until := r.base.Add(10 * time.Minute)
		a.OverloadUntil = &until
		a.Extra = map[string]any{"model_rate_limits": map[string]any{
			"claude-sonnet-up": modelLimitSince(r.base.Add(-time.Minute), r.base.Add(2*time.Hour), ""),
		}}
		r.add(a, sonnet, Candidate{Requested: "claude-haiku", Upstream: "claude-haiku-up"})
		w := r.worker()
		r.tick(t, w, 0)
		r.tick(t, w, 30*time.Second)
		if got := r.tester.Calls(); len(got) != 1 || got[0] != "22:claude-haiku-up" {
			t.Fatalf("probes %v", got)
		}
	})
}

func TestWorkerModelPauseClearsOnlyThatModel(t *testing.T) {
	r := newRig(t)
	a := active(30)
	since := r.base.Add(-time.Minute)
	a.Extra = map[string]any{"model_rate_limits": map[string]any{
		"claude-sonnet-up": modelLimitSince(since, r.base.Add(5*time.Minute), "bedrock_throttling"),
		"claude-haiku-up":  modelLimitSince(since, r.base.Add(5*time.Minute), "bedrock_throttling"),
	}}
	r.add(a, sonnet)
	w := r.worker()
	r.tick(t, w, 0) // rate_limited_at is a minute ago: due now
	if got := r.tester.Calls(); len(got) != 1 || got[0] != "30:claude-sonnet-up" {
		t.Fatalf("probes %v", got)
	}
	if got := r.clearer.Calls(); len(got) != 1 || got[0] != "model:30:claude-sonnet-up" {
		t.Fatalf("clears %v, want only the probed model", got)
	}
	// claude-haiku-up has no model to probe it with: reported, not probed.
	st := r.status(t, 30)
	if !st.LastOK || st.NextAt == nil {
		t.Fatalf("status %+v, want a success and a next probe for the other model", st)
	}
}

func TestWorkerSkipsAPauseWrittenDuringTheProbe(t *testing.T) {
	r := newRig(t)
	a := active(40)
	until := r.base.Add(10 * time.Minute)
	a.OverloadUntil = &until
	r.add(a, sonnet)
	r.tester.ok = func(id int64) bool {
		later := r.base.Add(20 * time.Minute) // a new 529 while the probe ran
		r.db.edit(id, func(a *service.Account) { a.OverloadUntil = &later })
		return true
	}
	w := r.worker()
	r.tick(t, w, 0)
	r.tick(t, w, 30*time.Second)
	r.db.mu.Lock()
	got := *r.db.accounts[40].OverloadUntil
	r.db.mu.Unlock()
	if !got.Equal(r.base.Add(20 * time.Minute)) {
		t.Fatalf("overload_until %v: the newer pause must stay", got)
	}
	if st := r.status(t, 40); len(st.Cleared) != 0 {
		t.Fatalf("status %+v claims a clear", st)
	}
}

func TestStatusView(t *testing.T) {
	now := time.Now()
	next, until := now.Add(10*time.Second), now.Add(time.Minute)
	if v := (Status{NextAt: &next, Until: &until}).View(now); v.NextAt == nil {
		t.Fatal("a planned probe was dropped")
	}
	past := now.Add(-time.Second)
	if v := (Status{NextAt: &next, Until: &past}).View(now); v.NextAt != nil {
		t.Fatal("a probe after its pause ended is still shown")
	}
	stale := now.Add(-staleAfter - time.Second)
	if v := (Status{NextAt: &stale, Until: &until}).View(now); v.NextAt != nil {
		t.Fatal("an overdue probe is still shown")
	}
}

func TestStoreFirstSeenIsShared(t *testing.T) {
	r := newRig(t)
	p := Pause{Kind: KindOverload, Until: r.base.Add(time.Minute)}
	first, err := r.store.FirstSeen(context.Background(), 1, p, r.base)
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.store.FirstSeen(context.Background(), 1, p, r.base.Add(10*time.Second))
	if err != nil || !again.Equal(first) {
		t.Fatalf("first seen %v then %v (%v)", first, again, err)
	}
	p.Until = r.base.Add(2 * time.Minute) // another pause
	other, _ := r.store.FirstSeen(context.Background(), 1, p, r.base.Add(10*time.Second))
	if !other.Equal(r.base.Add(10 * time.Second)) {
		t.Fatalf("a new pause kept the old first sight: %v", other)
	}
}

func TestStoreLock(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	tok, ok, err := r.store.Lock(ctx, 9, time.Minute)
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	if _, ok, _ := r.store.Lock(ctx, 9, time.Minute); ok {
		t.Fatal("the lock was taken twice")
	}
	r.store.Unlock(ctx, 9, "not-the-token")
	if _, ok, _ := r.store.Lock(ctx, 9, time.Minute); ok {
		t.Fatal("a wrong token released the lock")
	}
	r.store.Unlock(ctx, 9, tok)
	if _, ok, _ := r.store.Lock(ctx, 9, time.Minute); !ok {
		t.Fatal("the lock was not released")
	}
}

func TestWorkerProbesOpenAI403CooldownAfter30s(t *testing.T) {
	r := newRig(t)
	a := active(50)
	a.Platform = service.PlatformOpenAI
	until := r.base.Add(5 * time.Minute)
	reason := service.GatexOpenAI403CooldownReasonPrefix + "1/3): Access forbidden (403): temporary edge rejection"
	a.TempUnschedulableUntil = &until
	a.TempUnschedulableReason = reason
	r.add(a, Candidate{Requested: "deepseek-v4.1-flash-1214", Upstream: "deepseek-v4.1-flash-1214"})

	// First probe fails: pause must remain intact.
	r.tester.ok = func(int64) bool { return false }
	w := r.worker()
	r.tick(t, w, 0) // records FirstSeen
	if got := r.tester.Calls(); len(got) != 0 {
		t.Fatalf("probed too early: %v", got)
	}
	r.tick(t, w, FirstProbeAfter)
	if got := r.tester.Calls(); len(got) != 1 || got[0] != "50:deepseek-v4.1-flash-1214" {
		t.Fatalf("probes after 30s = %v", got)
	}
	if got := r.clearer.Calls(); len(got) != 0 {
		t.Fatalf("failed probe must not clear pause: %v", got)
	}
	r.db.mu.Lock()
	stillUntil := r.db.accounts[50].TempUnschedulableUntil
	r.db.mu.Unlock()
	if stillUntil == nil || !stillUntil.Equal(until) {
		t.Fatalf("failed probe altered pause deadline: %v, want %v", stillUntil, until)
	}

	// Next probe after RetryAfter succeeds: pause is cleared.
	r.tester.ok = func(int64) bool { return true }
	r.tick(t, w, FirstProbeAfter+RetryAfter)
	if got := r.tester.Calls(); len(got) != 2 {
		t.Fatalf("expected second probe, got %v", got)
	}
	if got := r.clearer.Calls(); len(got) != 1 || got[0] != "temp:50" {
		t.Fatalf("clears = %v, want [temp:50]", got)
	}
	r.db.mu.Lock()
	clearedUntil := r.db.accounts[50].TempUnschedulableUntil
	r.db.mu.Unlock()
	if clearedUntil != nil {
		t.Fatalf("pause was not cleared on success: %v", clearedUntil)
	}
}
