package service

// GATEX-HOOK: the GateX pause probe (internal/gatex/pauseprobe). It probes an
// account paused for a transient upstream failure 30 s into the pause and, when
// the probe succeeds, ends exactly the pause it disproved here. Upstream's own
// ways out do not fit: ClearRateLimit ends the overload and every rate limit
// together, RateLimitService.ClearTempUnschedulable and RecoverAccountState
// also drop every model rate limit and the error. The probe also needs to tell
// the 429 fallback (a 429 without a reset time, apply429FallbackRateLimit) from
// an upstream rate-limit window, which the account row does not record:
// noteGatexFallback429 tells it.

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"
)

// GatexFallback429Note is told of every account-level rate limit the 429
// fallback wrote: the account and the reset it asked for (SetRateLimited only
// ever extends, so the row may keep a later reset of another kind).
type GatexFallback429Note func(ctx context.Context, accountID int64, resetAt time.Time)

var gatexFallback429Note atomic.Pointer[GatexFallback429Note]

// SetGatexFallback429Note installs the note once at startup (nil uninstalls).
func SetGatexFallback429Note(fn GatexFallback429Note) {
	if fn == nil {
		gatexFallback429Note.Store(nil)
		return
	}
	gatexFallback429Note.Store(&fn)
}

func noteGatexFallback429(ctx context.Context, accountID int64, resetAt time.Time) {
	if p := gatexFallback429Note.Load(); p != nil && accountID > 0 {
		(*p)(ctx, accountID, resetAt)
	}
}

// ErrGatexPauseClearUnavailable: the service has no account repository (or,
// for a rate limit, one without the compare-and-set).
var ErrGatexPauseClearUnavailable = errors.New("gatex pause clear: no account repository")

func (s *RateLimitService) gatexReadAccount(ctx context.Context, id int64) (*Account, error) {
	if s == nil || s.accountRepo == nil {
		return nil, ErrGatexPauseClearUnavailable
	}
	return s.accountRepo.GetByID(ctx, id)
}

// Each clear below reads the account again and ends its pause only while the
// row still carries the pause the probe was run against (the value observed
// before the probe): a pause written while the probe ran, a longer one or one
// of another kind, stays. The write goes through the repository, which queues
// the scheduler outbox event and refreshes the scheduler snapshot; then this
// instance's in-memory scheduling block is dropped (the other instances drop
// theirs once the persisted pause is gone). They report whether a pause ended.

// GatexClearOverload ends the overload (529) pause: overload_until becomes now
// (SetOverloaded), the rate-limit fields are not touched.
func (s *RateLimitService) GatexClearOverload(ctx context.Context, id int64, observedUntil time.Time) (bool, error) {
	a, err := s.gatexReadAccount(ctx, id)
	if err != nil {
		return false, err
	}
	now := time.Now()
	if a.OverloadUntil == nil || !a.OverloadUntil.Equal(observedUntil) || !now.Before(*a.OverloadUntil) {
		return false, nil
	}
	if err := s.accountRepo.SetOverloaded(ctx, id, now); err != nil {
		return false, err
	}
	s.notifyAccountSchedulingBlockCleared(id)
	return true, nil
}

// GatexClearTempUnschedulable ends the account-level temporary pause (its
// until and its reason must be the observed ones) and its Redis state; the
// model rate limits are not touched.
func (s *RateLimitService) GatexClearTempUnschedulable(ctx context.Context, id int64, observedUntil time.Time, observedReason string) (bool, error) {
	a, err := s.gatexReadAccount(ctx, id)
	if err != nil {
		return false, err
	}
	if a.TempUnschedulableUntil == nil || !a.TempUnschedulableUntil.Equal(observedUntil) || a.TempUnschedulableReason != observedReason || !time.Now().Before(*a.TempUnschedulableUntil) {
		return false, nil
	}
	if err := s.accountRepo.ClearTempUnschedulable(ctx, id); err != nil {
		return false, err
	}
	if s.tempUnschedCache != nil {
		_ = s.tempUnschedCache.DeleteTempUnsched(ctx, id)
	}
	if strings.HasPrefix(observedReason, GatexOpenAI403CooldownReasonPrefix) {
		s.ResetOpenAI403Counter(ctx, id)
	}
	s.notifyAccountSchedulingBlockCleared(id)
	return true, nil
}

// GatexClearFallbackRateLimit ends an account-level rate limit the 429
// fallback wrote: the reset becomes now through SetRateLimitedIfUnchanged, a
// compare-and-set on the row version and both rate-limit fields, so a rate
// limit written in between is never ended. The overload is not touched.
func (s *RateLimitService) GatexClearFallbackRateLimit(ctx context.Context, id int64, observedResetAt time.Time) (bool, error) {
	a, err := s.gatexReadAccount(ctx, id)
	if err != nil {
		return false, err
	}
	now := time.Now()
	if a.RateLimitResetAt == nil || !a.RateLimitResetAt.Equal(observedResetAt) || !now.Before(*a.RateLimitResetAt) {
		return false, nil
	}
	// The concrete repository's compare-and-set, as the Ollama Cloud probe uses it.
	setter, ok := s.accountRepo.(ollamaCloudUsageRateLimitSetterIfGeneration)
	if !ok {
		return false, ErrGatexPauseClearUnavailable
	}
	ok, err = setter.SetRateLimitedIfUnchanged(ctx, id, a.UpdatedAt, a.RateLimitedAt, a.RateLimitResetAt, now)
	if err != nil || !ok {
		return false, err
	}
	s.notifyAccountSchedulingBlockCleared(id)
	return true, nil
}

// GatexClearModelRateLimit ends one model's rate limit (extra.model_rate_limits
// [scope], its reset the observed one); the account's other limits stay.
func (s *RateLimitService) GatexClearModelRateLimit(ctx context.Context, id int64, scope string, observedResetAt time.Time) (bool, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return false, nil
	}
	a, err := s.gatexReadAccount(ctx, id)
	if err != nil {
		return false, err
	}
	limits, _ := a.Extra[modelRateLimitsKey].(map[string]any)
	entry, _ := limits[scope].(map[string]any)
	raw, _ := entry["rate_limit_reset_at"].(string)
	reset, perr := time.Parse(time.RFC3339, raw)
	if perr != nil || !reset.Equal(observedResetAt) || !time.Now().Before(reset) {
		return false, nil
	}
	if err := s.accountRepo.ClearModelRateLimit(ctx, id, scope); err != nil {
		return false, err
	}
	s.notifyAccountSchedulingBlockCleared(id)
	return true, nil
}
