package repository

// GATEX-HOOK: the repository side of the GateX bound on automatic pauses
// (service/gatex_auto_pause.go). The pause setters of accountRepository call
// autoPauseDeadline (lines marked GATEX-HOOK): it caps the deadline at
// service.AutoPauseMaxDuration and says whether the write must leave a
// running pause alone. A context marked service.WithAutoPauseExempt (an
// administrator-configured threshold) keeps upstream's semantics.

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// autoPauseDeadline returns the deadline to store for an automatic pause
// asked to end at until, and guard: true when the write starts a pause (the
// deadline is after now), which an automatic write may do only while no pause
// of the same kind is running (service.AutoPauseMayReplace). A write that ends
// a pause, and an exempt write, are not guarded.
func autoPauseDeadline(ctx context.Context, now, until time.Time) (time.Time, bool) {
	if service.AutoPauseExempt(ctx) {
		return until, false
	}
	until = service.CapAutoPauseUntil(now, until)
	return until, until.After(now)
}

// modelPauseRunningSQL is true while extra.model_rate_limits[scope] holds a
// deadline after now (scope and now are the placeholders given). A malformed
// entry is not running, as service.Account reads it.
func modelPauseRunningSQL(scope, now string) string {
	entry := "extra->'model_rate_limits'->" + scope
	return `COALESCE(CASE WHEN jsonb_typeof(` + entry + `) = 'object'
			AND (` + entry + `->>'rate_limit_reset_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T'
		THEN (` + entry + `->>'rate_limit_reset_at')::timestamptz > ` + now + ` END, FALSE)`
}

func logAutoPauseKept(kind string, id int64, scope string, requested time.Time) {
	logger.LegacyPrintf("repository.account", "[AutoPause] running %s pause kept, not extended: account=%d scope=%q requested_until=%s",
		kind, id, scope, requested.UTC().Format(time.RFC3339))
}
