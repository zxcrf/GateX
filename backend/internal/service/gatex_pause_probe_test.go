//go:build unit

package service

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"
)

// gatexProbeRepo is the account repository the GateX pause clears use; every
// other method panics (nil embedded interface).
type gatexProbeRepo struct {
	AccountRepository
	mu      sync.Mutex
	acc     *Account
	calls   []string
	casOK   bool
	limited []time.Time
}

func (r *gatexProbeRepo) record(s string) { r.calls = append(r.calls, s) }

func (r *gatexProbeRepo) GetByID(_ context.Context, _ int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *r.acc
	return &cp, nil
}

func (r *gatexProbeRepo) SetOverloaded(_ context.Context, _ int64, until time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record("SetOverloaded")
	r.acc.OverloadUntil = &until
	return nil
}

func (r *gatexProbeRepo) ClearTempUnschedulable(_ context.Context, _ int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record("ClearTempUnschedulable")
	r.acc.TempUnschedulableUntil, r.acc.TempUnschedulableReason = nil, ""
	return nil
}

func (r *gatexProbeRepo) ClearModelRateLimit(_ context.Context, _ int64, scope string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record("ClearModelRateLimit:" + scope)
	return nil
}

func (r *gatexProbeRepo) SetRateLimitedIfUnchanged(_ context.Context, _ int64, updatedAt time.Time, limitedAt, resetAt *time.Time, newReset time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.record("SetRateLimitedIfUnchanged")
	if !r.casOK || !updatedAt.Equal(r.acc.UpdatedAt) || resetAt == nil || !resetAt.Equal(*r.acc.RateLimitResetAt) {
		return false, nil
	}
	r.acc.RateLimitResetAt = &newReset
	return true, nil
}

func (r *gatexProbeRepo) SetRateLimited(_ context.Context, _ int64, resetAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.limited = append(r.limited, resetAt)
	return nil
}

func (r *gatexProbeRepo) UpdateSessionWindow(context.Context, int64, *time.Time, *time.Time, string) error {
	return nil
}

type gatexProbeBlocker struct{ cleared []int64 }

func (b *gatexProbeBlocker) BlockAccountScheduling(*Account, time.Time, string) {}
func (b *gatexProbeBlocker) ClearAccountSchedulingBlock(id int64)               { b.cleared = append(b.cleared, id) }

type gatexProbeTempCache struct {
	TempUnschedCache
	deleted []int64
}

func (c *gatexProbeTempCache) DeleteTempUnsched(_ context.Context, id int64) error {
	c.deleted = append(c.deleted, id)
	return nil
}

func gatexProbeRig(acc *Account) (*RateLimitService, *gatexProbeRepo, *gatexProbeBlocker, *gatexProbeTempCache) {
	repo := &gatexProbeRepo{acc: acc, casOK: true}
	cache := &gatexProbeTempCache{}
	svc := NewRateLimitService(repo, nil, nil, nil, cache)
	blocker := &gatexProbeBlocker{}
	svc.SetAccountRuntimeBlocker(blocker)
	return svc, repo, blocker, cache
}

func TestGatexClearOverload(t *testing.T) {
	until := time.Now().Add(5 * time.Minute)
	reset := time.Now().Add(time.Hour)
	svc, repo, blocker, _ := gatexProbeRig(&Account{ID: 1, OverloadUntil: &until, RateLimitResetAt: &reset})
	ctx := context.Background()

	if ok, err := svc.GatexClearOverload(ctx, 1, until.Add(time.Second)); ok || err != nil || len(repo.calls) != 0 {
		t.Fatalf("another overload was ended: %v %v %v", ok, err, repo.calls)
	}
	ok, err := svc.GatexClearOverload(ctx, 1, until)
	if !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if repo.acc.OverloadUntil.After(time.Now()) || !repo.acc.RateLimitResetAt.Equal(reset) {
		t.Fatalf("overload %v, rate limit %v: only the overload may end", repo.acc.OverloadUntil, repo.acc.RateLimitResetAt)
	}
	if len(blocker.cleared) != 1 || blocker.cleared[0] != 1 {
		t.Fatalf("runtime block cleared %v", blocker.cleared)
	}
}

func TestGatexClearTempUnschedulable(t *testing.T) {
	until := time.Now().Add(5 * time.Minute)
	reason := `{"until_unix":1,"rule_index":0}`
	limits := map[string]any{"m": map[string]any{"rate_limit_reset_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
	svc, repo, blocker, cache := gatexProbeRig(&Account{ID: 2, TempUnschedulableUntil: &until, TempUnschedulableReason: reason,
		Extra: map[string]any{modelRateLimitsKey: limits}})
	ctx := context.Background()

	if ok, _ := svc.GatexClearTempUnschedulable(ctx, 2, until, "another reason"); ok {
		t.Fatal("a pause with another reason was ended")
	}
	if ok, err := svc.GatexClearTempUnschedulable(ctx, 2, until, reason); !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if len(repo.calls) != 1 || repo.calls[0] != "ClearTempUnschedulable" {
		t.Fatalf("repository calls %v: the model rate limits must stay", repo.calls)
	}
	if len(cache.deleted) != 1 || len(blocker.cleared) != 1 {
		t.Fatalf("cache %v, blocker %v", cache.deleted, blocker.cleared)
	}
}

func TestGatexClearFallbackRateLimit(t *testing.T) {
	since, reset := time.Now().Add(-time.Minute), time.Now().Add(5*time.Minute)
	over := time.Now().Add(5 * time.Minute)
	acc := &Account{ID: 3, UpdatedAt: time.Now().Add(-time.Minute), RateLimitedAt: &since, RateLimitResetAt: &reset, OverloadUntil: &over}
	svc, repo, blocker, _ := gatexProbeRig(acc)
	ctx := context.Background()

	if ok, _ := svc.GatexClearFallbackRateLimit(ctx, 3, reset.Add(time.Hour)); ok {
		t.Fatal("a later rate limit was ended")
	}
	repo.casOK = false // a write landed between the read and the set
	if ok, err := svc.GatexClearFallbackRateLimit(ctx, 3, reset); ok || err != nil {
		t.Fatalf("the compare-and-set lost, yet: %v %v", ok, err)
	}
	if len(blocker.cleared) != 0 {
		t.Fatal("the runtime block was cleared without a clear")
	}
	repo.casOK = true
	if ok, err := svc.GatexClearFallbackRateLimit(ctx, 3, reset); !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if repo.acc.RateLimitResetAt.After(time.Now()) || !repo.acc.OverloadUntil.Equal(over) {
		t.Fatalf("reset %v, overload %v: only the rate limit may end", repo.acc.RateLimitResetAt, repo.acc.OverloadUntil)
	}
	if len(blocker.cleared) != 1 {
		t.Fatalf("runtime block cleared %v", blocker.cleared)
	}
}

func TestGatexClearModelRateLimit(t *testing.T) {
	reset := time.Now().Add(5 * time.Minute).UTC().Truncate(time.Second)
	limits := map[string]any{
		"a": map[string]any{"rate_limit_reset_at": reset.Format(time.RFC3339)},
		"b": map[string]any{"rate_limit_reset_at": reset.Format(time.RFC3339)},
	}
	svc, repo, blocker, _ := gatexProbeRig(&Account{ID: 4, Extra: map[string]any{modelRateLimitsKey: limits}})
	ctx := context.Background()

	if ok, _ := svc.GatexClearModelRateLimit(ctx, 4, "a", reset.Add(time.Minute)); ok {
		t.Fatal("another limit of the model was ended")
	}
	if ok, _ := svc.GatexClearModelRateLimit(ctx, 4, "missing", reset); ok {
		t.Fatal("a model without a limit was cleared")
	}
	if ok, err := svc.GatexClearModelRateLimit(ctx, 4, "a", reset); !ok || err != nil {
		t.Fatalf("clear: %v %v", ok, err)
	}
	if len(repo.calls) != 1 || repo.calls[0] != "ClearModelRateLimit:a" || len(blocker.cleared) != 1 {
		t.Fatalf("calls %v, blocker %v", repo.calls, blocker.cleared)
	}
}

func TestGatexFallback429NoteOnlyForTheFallback(t *testing.T) {
	var mu sync.Mutex
	var notes []time.Time
	SetGatexFallback429Note(func(_ context.Context, _ int64, resetAt time.Time) {
		mu.Lock()
		notes = append(notes, resetAt)
		mu.Unlock()
	})
	t.Cleanup(func() { SetGatexFallback429Note(nil) })
	ctx := context.Background()

	// An Anthropic 429 without a reset time: the fallback, noted.
	svc, repo, _, _ := gatexProbeRig(&Account{ID: 5, Platform: PlatformAnthropic, Type: AccountTypeAPIKey})
	svc.handle429(ctx, repo.acc, http.Header{}, nil)
	if len(repo.limited) != 1 || len(notes) != 1 || !notes[0].Equal(repo.limited[0]) {
		t.Fatalf("set %v, noted %v: the fallback's reset must be noted", repo.limited, notes)
	}

	// A 429 with the upstream's reset time: a window, not noted.
	svc, repo, _, _ = gatexProbeRig(&Account{ID: 6, Platform: PlatformAnthropic, Type: AccountTypeAPIKey})
	h := http.Header{}
	h.Set("anthropic-ratelimit-unified-reset", strconv.FormatInt(time.Now().Add(3*time.Hour).Unix(), 10))
	svc.handle429(ctx, repo.acc, h, nil)
	if len(repo.limited) != 1 || len(notes) != 1 {
		t.Fatalf("set %v, noted %v: an upstream window must not be noted", repo.limited, notes)
	}
}
