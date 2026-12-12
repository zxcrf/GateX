package service

// GATEX-HOOK: GateX bounds every automatic scheduling pause of an upstream
// account, or of one of its models, to AutoPauseMaxDuration from the moment it
// is triggered.
//
// An automatic pause is one the system writes on its own and that ends by
// itself when its deadline passes: a 429 or a quota window, a 529 overload, a
// 401/403 cooldown, a 404 model not found, a network failure, a custom
// temp-unschedulable rule hit, a provider-specific cooldown. Whatever the
// cause asks for (an upstream Retry-After or quota reset hours away, a
// configured cooldown of 30 minutes), the pause lasts AutoPauseMaxDuration at
// most; when it ends the account is tried again, and a failure then pauses it
// again, again for AutoPauseMaxDuration at most.
//
// One rule, applied by every writer of a pause (accounts.rate_limit_reset_at,
// overload_until, temp_unschedulable_until, extra.model_rate_limits, the
// OpenAI runtime block and the other in-process blocks):
//
//   - the deadline is capped: CapAutoPauseUntil;
//   - a running pause is never moved later by another automatic write
//     (AutoPauseMayReplace): failures that arrive while it runs (concurrent
//     requests, in-flight requests answering late) do not chain pauses into
//     one longer than AutoPauseMaxDuration. A write that ends a pause (a
//     deadline not after now) is always allowed. The one compare-and-set
//     writer that knows when the running pause started (the Ollama usage
//     probe) may let it run on until 5 minutes after that start, no later
//     (BoundRunningAutoPause).
//
// Not automatic pauses, and left as they are: an administrator's manual pause
// or disable, status error, the administrator-configured account quota and
// account scheduling thresholds, member/key limits, subscription quotas and
// QoS queueing. The few writers among them that go through the same
// repository setters mark their context with WithAutoPauseExempt.
//
// The repository applies the rule as the last line of defence, so a pause
// written by code that forgot it is still bounded; the writers apply it too,
// so their logs, Redis state and in-process blocks carry the deadline that is
// stored.

import (
	"context"
	"time"
)

// AutoPauseMaxDuration is the longest a single automatic pause lasts, counted
// from when it was triggered.
const AutoPauseMaxDuration = 5 * time.Minute

type autoPauseExemptKey struct{}

// WithAutoPauseExempt marks ctx: the pause written with it is not an automatic
// pause (an administrator-configured threshold), so the cap and the
// no-extension rule do not apply to it and the setters keep upstream's
// semantics.
func WithAutoPauseExempt(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, autoPauseExemptKey{}, true)
}

// AutoPauseExempt reports whether ctx was marked by WithAutoPauseExempt.
func AutoPauseExempt(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	exempt, _ := ctx.Value(autoPauseExemptKey{}).(bool)
	return exempt
}

// CapAutoPauseUntil returns until, but no later than now+AutoPauseMaxDuration.
// A zero until stays zero. Capping a value already capped at an earlier now
// never changes it.
func CapAutoPauseUntil(now, until time.Time) time.Time {
	if until.IsZero() {
		return until
	}
	if limit := now.Add(AutoPauseMaxDuration); until.After(limit) {
		return limit
	}
	return until
}

// CapAutoPauseDuration returns d, but no longer than AutoPauseMaxDuration.
func CapAutoPauseDuration(d time.Duration) time.Duration {
	if d > AutoPauseMaxDuration {
		return AutoPauseMaxDuration
	}
	return d
}

// CapAutoPauseUntilCtx is CapAutoPauseUntil unless ctx is exempt.
func CapAutoPauseUntilCtx(ctx context.Context, now, until time.Time) time.Time {
	if AutoPauseExempt(ctx) {
		return until
	}
	return CapAutoPauseUntil(now, until)
}

// AutoPauseMayReplace reports whether an automatic write may replace the pause
// ending at current with one ending at next: only when no pause is running at
// now (current nil, zero or not after now), or when next ends the pause (not
// after now).
func AutoPauseMayReplace(now time.Time, current *time.Time, next time.Time) bool {
	if current == nil || current.IsZero() || !current.After(now) {
		return true
	}
	return !next.After(now)
}

// BoundRunningAutoPause bounds next for a compare-and-set write that observed
// the pause ending at current and starting at start (the Ollama usage probe's
// write-back). A pause that has ended, or a write that does not extend it, is
// returned unchanged. A running pause may run on only until 5 minutes after it
// started, so the whole pause still lasts at most AutoPauseMaxDuration; with
// no known start it is not extended at all.
func BoundRunningAutoPause(now time.Time, start, current *time.Time, next time.Time) time.Time {
	if current == nil || current.IsZero() || !current.After(now) || !next.After(*current) {
		return next
	}
	bound := *current
	if start != nil && !start.IsZero() {
		if limit := start.Add(AutoPauseMaxDuration); limit.After(bound) {
			bound = limit
		}
	}
	if next.After(bound) {
		return bound
	}
	return next
}
