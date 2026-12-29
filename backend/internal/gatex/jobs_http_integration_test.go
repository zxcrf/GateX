//go:build integration

package gatex_test

// End-to-end HTTP operation surface of the platform job queue
// (/api/v1/gatex/admin/jobs, Slice 3A / #141): observation, manual control,
// queue pausing and the failed-job retry path, including oldest-first chain
// recovery.
//
// The queue runs in insert-only mode (WorkerEnabled=false): the business
// schedules of Slice 3B register their own workers, and a worker would consume
// the windows this test dispatches before their states can be observed. The
// test's own schedule row is inserted directly, the way SyncDefaults writes one.

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
)

func jobsHTTPEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, envOpts{opt: gatex.Options{Jobs: jobs.Options{
		Enabled:            true,
		WorkerEnabled:      false,
		PollOnly:           true,
		DispatcherInterval: time.Hour,
		FetchPollInterval:  time.Hour,
		CompletedRetention: time.Hour,
		DiscardedRetention: time.Hour,
		CancelledRetention: time.Hour,
	}}})
}

type jobsScheduleView struct {
	ID                   string  `json:"id"`
	Kind                 string  `json:"kind"`
	Queue                string  `json:"queue"`
	ScheduleType         string  `json:"schedule_type"`
	IntervalSeconds      int64   `json:"interval_seconds"`
	Cron                 string  `json:"cron"`
	Timezone             string  `json:"timezone"`
	CatchupPolicy        string  `json:"catchup_policy"`
	MisfireGraceSeconds  int64   `json:"misfire_grace_seconds"`
	MaxCatchupWindows    int     `json:"max_catchup_windows"`
	MaxCatchupAgeSeconds int64   `json:"max_catchup_age_seconds"`
	TimeoutSeconds       int64   `json:"timeout_seconds"`
	Enabled              bool    `json:"enabled"`
	ConfigOverridden     bool    `json:"config_overridden"`
	NextRunAt            string  `json:"next_run_at"`
	LagSeconds           int64   `json:"lag_seconds"`
	LastCompletedWindow  *string `json:"last_completed_window"`
	LastStatus           string  `json:"last_status"`
	LastError            string  `json:"last_error"`
	LastWarning          string  `json:"last_warning"`
}

type jobsQueueView struct {
	Name        string           `json:"name"`
	MaxWorkers  int              `json:"max_workers"`
	Paused      bool             `json:"paused"`
	PausedAt    *string          `json:"paused_at"`
	StateCounts map[string]int64 `json:"state_counts"`
}

type jobsItemView struct {
	ID          int64    `json:"id"`
	Kind        string   `json:"kind"`
	Queue       string   `json:"queue"`
	State       string   `json:"state"`
	Attempt     int      `json:"attempt"`
	MaxAttempts int      `json:"max_attempts"`
	ScheduledAt string   `json:"scheduled_at"`
	FinalizedAt *string  `json:"finalized_at"`
	Errors      []string `json:"errors"`
	Tags        []string `json:"tags"`
	Unique      bool     `json:"unique"`
}

type jobsPageView struct {
	Items      []jobsItemView `json:"items"`
	NextCursor string         `json:"next_cursor"`
}

// scheduleOf fetches one schedule out of GET /admin/jobs/schedules.
func scheduleOf(t *testing.T, e *env, jwt, id string) jobsScheduleView {
	t.Helper()
	r := e.do("GET", base+"/admin/jobs/schedules", jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var list []jobsScheduleView
	r.into(t, &list)
	for _, s := range list {
		if s.ID == id {
			return s
		}
	}
	require.FailNow(t, "schedule not listed", "%s in %s", id, r.raw)
	return jobsScheduleView{}
}

func itemsOf(t *testing.T, e *env, jwt, query string) jobsPageView {
	t.Helper()
	r := e.do("GET", base+"/admin/jobs/items?"+query, jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var page jobsPageView
	r.into(t, &page)
	return page
}

func TestJobsHTTPOperationSurface(t *testing.T) {
	e := jobsHTTPEnv(t)
	require.True(t, e.module.Jobs.Enabled())
	adm := e.admin()

	// ---- a team administrator and a member are refused exactly like every
	// neighbouring /admin route (the platform-admin guard runs first).
	team := e.createTeam(adm, adm.teamID, "jobsops")
	ta := e.createMember(adm, team, "jobs-ops-ta@example.com", "team_admin")
	mem := e.createMember(adm, team, "jobs-ops-member@example.com", "team_member")
	taSession, memSession := e.firstLogin(ta), e.firstLogin(mem)
	near := e.do("GET", base+"/admin/users", taSession.jwt, nil)
	require.Equal(t, 403, near.Status, near.raw)
	calls := []struct {
		method, path string
		body         any
	}{
		{"GET", "/admin/jobs/queues", nil},
		{"GET", "/admin/jobs/items", nil},
		{"GET", "/admin/jobs/schedules", nil},
		{"POST", "/admin/jobs/queues/default/pause", nil},
		{"POST", "/admin/jobs/queues/default/resume", nil},
		{"POST", "/admin/jobs/items/1/retry", nil},
		{"POST", "/admin/jobs/items/1/cancel", nil},
		{"POST", "/admin/jobs/schedules/jobsops.tick/trigger", nil},
		{"POST", "/admin/jobs/schedules/jobsops.tick/backfill", map[string]any{"start": "2026-01-01T00:00:00Z", "end": "2026-01-01T01:00:00Z"}},
		{"PUT", "/admin/jobs/schedules/jobsops.tick", map[string]any{"enabled": false}},
		{"POST", "/admin/jobs/schedules/jobsops.tick/retry-blocked", nil},
	}
	for name, s := range map[string]*session{"team admin": taSession, "member": memSession} {
		for _, call := range calls {
			got := e.do(call.method, base+call.path, s.jwt, call.body)
			require.Equal(t, near.Status, got.Status, "%s %s as %s: %s", call.method, call.path, name, got.raw)
			require.Equal(t, near.Reason, got.Reason, "%s %s as %s", call.method, call.path, name)
		}
	}
	require.Equal(t, 401, e.do("GET", base+"/admin/jobs/queues", "", nil).Status)
	require.Equal(t, 401, e.do("GET", base+"/admin/jobs/queues", adm.gxs, nil).Status, "a GateX session is not an admin credential")

	// ---- a registered schedule row (what SyncDefaults writes in production)
	start := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Hour)
	_, err := e.db.Exec(`INSERT INTO gatex_job_schedules
		(id, kind, queue, schedule_type, interval_seconds, catchup_policy, next_run_at)
		VALUES ($1,'jobsops_tick','default','interval',3600,'oldest_first',$2)`,
		"jobsops.tick", start.Add(2*time.Hour))
	require.NoError(t, err)

	view := scheduleOf(t, e, adm.jwt, "jobsops.tick")
	require.Equal(t, "interval", view.ScheduleType)
	require.Equal(t, int64(3600), view.IntervalSeconds)
	require.Equal(t, "oldest_first", view.CatchupPolicy)
	require.Equal(t, "default", view.Queue)
	require.True(t, view.Enabled)
	require.False(t, view.ConfigOverridden)
	require.Equal(t, "idle", view.LastStatus)
	require.Nil(t, view.LastCompletedWindow)
	require.GreaterOrEqual(t, view.LagSeconds, int64(0))

	// ---- manual backfill: two interval windows, replayed oldest first
	r := e.do("POST", base+"/admin/jobs/schedules/jobsops.tick/backfill", adm.jwt, map[string]any{
		"start": start.Format(time.RFC3339), "end": start.Add(2 * time.Hour).Format(time.RFC3339),
	})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, float64(2), r.field(t, "inserted"), r.raw)

	// A replayed range with an un-replayable bound is the caller's mistake.
	r = e.do("POST", base+"/admin/jobs/schedules/jobsops.tick/backfill", adm.jwt, map[string]any{
		"start": start.Add(2 * time.Hour).Format(time.RFC3339), "end": start.Format(time.RFC3339),
	})
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason)
	r = e.do("POST", base+"/admin/jobs/schedules/jobsops.tick/backfill", adm.jwt, map[string]any{
		"start": start.Format(time.RFC3339), "end": start.Add(time.Hour).Format(time.RFC3339), "order": "alternating",
	})
	require.Equal(t, 400, r.Status, r.raw)
	r = e.do("POST", base+"/admin/jobs/schedules/ghost.schedule/backfill", adm.jwt, map[string]any{
		"start": start.Format(time.RFC3339), "end": start.Add(time.Hour).Format(time.RFC3339),
	})
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_JOB_SCHEDULE_NOT_FOUND", r.Reason)

	// ---- observation: the replayed windows are visible, tagged with the
	// schedule's own tag, and filterable
	page := itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&state=available")
	require.Len(t, page.Items, 2, "%+v", page)
	require.Equal(t, jobs.KindScheduleWindow, page.Items[0].Kind)
	require.Equal(t, jobs.QueueCatchup, page.Items[0].Queue, "a replayed window goes to the catch-up bulkhead")
	require.Equal(t, int64(0), int64(page.Items[0].Attempt))
	require.Positive(t, page.Items[0].MaxAttempts)
	require.NotEmpty(t, page.Items[0].ScheduledAt)
	require.Nil(t, page.Items[0].FinalizedAt)
	require.Empty(t, page.Items[0].Errors)
	require.Contains(t, page.Items[0].Tags, jobs.ScheduleTag("jobsops.tick"))
	require.True(t, page.Items[0].Unique)
	require.Empty(t, page.NextCursor, "two rows are less than one page")

	filtered := itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&kind="+jobs.KindScheduleWindow+"&queue=catchup&state=available")
	require.Len(t, filtered.Items, 2)
	require.Empty(t, itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&queue=default").Items)
	require.Empty(t, itemsOf(t, e, adm.jwt, "schedule=another.schedule").Items)

	r = e.do("GET", base+"/admin/jobs/items?state=not-a-state", adm.jwt, nil)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason)
	r = e.do("GET", base+"/admin/jobs/items?cursor=not-a-cursor", adm.jwt, nil)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason)

	// Paging: a one-row page hands out a cursor; the last page does not.
	first := itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&limit=1")
	require.Len(t, first.Items, 1)
	require.NotEmpty(t, first.NextCursor)
	second := itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&limit=1&cursor="+first.NextCursor)
	require.Len(t, second.Items, 1)
	require.NotEqual(t, first.Items[0].ID, second.Items[0].ID)

	// ---- a cancelled replay window is not a schedule advance: it neither blocks an
	// oldest-first chain nor moves a watermark (#178). A naturally dispatched window
	// still blocks; jobs.TestOldestFirstCancelBeforeItRunsBlocksThenRetryResumes
	// covers that one, which needs a worker-enabled service to dispatch it.
	cancelledID := page.Items[0].ID
	r = e.do("POST", fmt.Sprintf("%s/admin/jobs/items/%d/cancel", base, cancelledID), adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "cancelled"))

	cancelled := itemsOf(t, e, adm.jwt, "schedule=jobsops.tick&state=cancelled")
	require.Len(t, cancelled.Items, 1)
	require.Equal(t, cancelledID, cancelled.Items[0].ID)
	require.NotNil(t, cancelled.Items[0].FinalizedAt)
	require.NotEqual(t, "blocked", scheduleOf(t, e, adm.jwt, "jobsops.tick").LastStatus,
		"cancelling a backfilled window must not block the live chain")

	r = e.do("POST", fmt.Sprintf("%s/admin/jobs/items/%d/retry", base, cancelledID), adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "retried"))
	require.NotEqual(t, "blocked", scheduleOf(t, e, adm.jwt, "jobsops.tick").LastStatus)

	// ---- the schedule-level recovery action retries a cancelled window (and, for a
	// naturally blocked chain, clears the block in the same call)
	otherID := page.Items[1].ID
	r = e.do("POST", fmt.Sprintf("%s/admin/jobs/items/%d/cancel", base, otherID), adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotEqual(t, "blocked", scheduleOf(t, e, adm.jwt, "jobsops.tick").LastStatus)

	r = e.do("POST", base+"/admin/jobs/schedules/jobsops.tick/retry-blocked", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, float64(otherID), r.field(t, "job_id"), r.raw)
	require.Equal(t, "jobsops.tick", r.field(t, "schedule_id"))
	require.NotEqual(t, "blocked", scheduleOf(t, e, adm.jwt, "jobsops.tick").LastStatus)

	// ---- manual trigger: one more window, watermarks untouched
	before := scheduleOf(t, e, adm.jwt, "jobsops.tick")
	r = e.do("POST", base+"/admin/jobs/schedules/jobsops.tick/trigger", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, float64(1), r.field(t, "inserted"))
	after := scheduleOf(t, e, adm.jwt, "jobsops.tick")
	require.Equal(t, before.NextRunAt, after.NextRunAt, "a manual trigger never moves next_run_at")
	require.Equal(t, before.LastCompletedWindow, after.LastCompletedWindow)
	require.Len(t, itemsOf(t, e, adm.jwt, "schedule=jobsops.tick").Items, 3)

	// ---- an unknown job is a 404, not a 500
	r = e.do("POST", base+"/admin/jobs/items/999999/retry", adm.jwt, nil)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_JOB_NOT_FOUND", r.Reason)
	r = e.do("POST", base+"/admin/jobs/items/999999/cancel", adm.jwt, nil)
	require.Equal(t, 404, r.Status, r.raw)

	// ---- operator overrides: enable/disable, cadence switch and parameters
	r = e.do("PUT", base+"/admin/jobs/schedules/jobsops.tick", adm.jwt, map[string]any{"enabled": false})
	require.Equal(t, 200, r.Status, r.raw)
	var updated jobsScheduleView
	r.into(t, &updated)
	require.False(t, updated.Enabled)
	require.True(t, updated.ConfigOverridden, "an override stops deployment defaults refreshing the row")
	require.False(t, scheduleOf(t, e, adm.jwt, "jobsops.tick").Enabled)

	r = e.do("PUT", base+"/admin/jobs/schedules/jobsops.tick", adm.jwt, map[string]any{
		"enabled": true, "cron": "0 3 * * *", "timezone": "Asia/Shanghai",
		"catchup_policy": "newest_first", "misfire_grace_seconds": 90,
		"max_catchup_windows": 12, "timeout_seconds": 120,
	})
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &updated)
	require.True(t, updated.Enabled)
	require.Equal(t, "cron", updated.ScheduleType)
	require.Zero(t, updated.IntervalSeconds, "the cron override clears the interval")
	require.Equal(t, "0 3 * * *", updated.Cron)
	require.Equal(t, "Asia/Shanghai", updated.Timezone)
	require.Equal(t, "newest_first", updated.CatchupPolicy)
	require.Equal(t, int64(90), updated.MisfireGraceSeconds)
	require.Equal(t, 12, updated.MaxCatchupWindows)
	require.Equal(t, int64(120), updated.TimeoutSeconds)

	for name, body := range map[string]any{
		"invalid cron":     map[string]any{"cron": "not a cron"},
		"unknown timezone": map[string]any{"timezone": "Mars/Olympus"},
		"empty timezone":   map[string]any{"timezone": ""},
		"unknown queue":    map[string]any{"queue": "bulkhead-nobody-works"},
		"unknown policy":   map[string]any{"catchup_policy": "someday"},
		"both cadences":    map[string]any{"cron": "0 3 * * *", "every_seconds": 60},
		"short timeout":    map[string]any{"timeout_seconds": 0},
		"local timezone":   map[string]any{"timezone": "Local"},
		// PostgreSQL INTEGER columns: above math.MaxInt32 seconds the value would
		// overflow time.Duration or hit the database out of range (a 500).
		"huge timeout":         map[string]any{"timeout_seconds": 2147483648},
		"huge grace":           map[string]any{"misfire_grace_seconds": 2147483648},
		"huge period":          map[string]any{"every_seconds": 9223372037},
		"huge catchup windows": map[string]any{"max_catchup_windows": 2147483648},
		"empty update object":  map[string]any{},
	} {
		r = e.do("PUT", base+"/admin/jobs/schedules/jobsops.tick", adm.jwt, body)
		require.Equal(t, 400, r.Status, "%s: %s", name, r.raw)
		require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason, name)
	}
	r = e.do("PUT", base+"/admin/jobs/schedules/jobsops.tick", adm.jwt, nil)
	require.Equal(t, 400, r.Status, "an empty body must be refused: "+r.raw)
	require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason)
	// None of the refused updates may have flipped config_overridden on top of
	// the one legitimate override above; the row keeps the values that were
	// actually accepted.
	require.Equal(t, "0 3 * * *", scheduleOf(t, e, adm.jwt, "jobsops.tick").Cron)

	r = e.do("PUT", base+"/admin/jobs/schedules/ghost.schedule", adm.jwt, map[string]any{"enabled": false})
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_JOB_SCHEDULE_NOT_FOUND", r.Reason)
	r = e.do("POST", base+"/admin/jobs/schedules/ghost.schedule/retry-blocked", adm.jwt, nil)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_JOB_SCHEDULE_NOT_FOUND", r.Reason, "an unknown schedule is a 404 here too, not a 409")

	// ---- queues: bulkheads with pause state and per-state counts
	// This test runs insert-only, so no client ever created the river_queue rows.
	// Pausing before they exist is a 503 (the bulkhead has not started), and the
	// rows are then seeded the way a started client would create them.
	r = e.do("POST", base+"/admin/jobs/queues/maintenance/pause", adm.jwt, nil)
	require.Equal(t, 503, r.Status, r.raw)
	require.Equal(t, "GATEX_UNAVAILABLE", r.Reason)

	_, err = e.db.Exec(`INSERT INTO river_queue (name) VALUES ('default'), ('maintenance'), ('catchup') ON CONFLICT DO NOTHING`)
	require.NoError(t, err)

	r = e.do("GET", base+"/admin/jobs/queues", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var queues []jobsQueueView
	r.into(t, &queues)
	require.Len(t, queues, 3, r.raw)
	byName := map[string]jobsQueueView{}
	for _, q := range queues {
		byName[q.Name] = q
	}
	require.Contains(t, byName, jobs.QueueDefault)
	require.Contains(t, byName, jobs.QueueMaintenance)
	require.Contains(t, byName, jobs.QueueCatchup)
	require.False(t, byName[jobs.QueueMaintenance].Paused)
	require.Nil(t, byName[jobs.QueueMaintenance].PausedAt)
	require.Positive(t, byName[jobs.QueueDefault].StateCounts["available"])

	r = e.do("POST", base+"/admin/jobs/queues/maintenance/pause", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "paused"))
	r = e.do("GET", base+"/admin/jobs/queues", adm.jwt, nil)
	r.into(t, &queues)
	for _, q := range queues {
		if q.Name == jobs.QueueMaintenance {
			require.True(t, q.Paused)
			require.NotNil(t, q.PausedAt, "a paused queue reports when it was paused")
		}
	}

	r = e.do("POST", base+"/admin/jobs/queues/maintenance/resume", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, false, r.field(t, "paused"))
	r = e.do("POST", base+"/admin/jobs/queues/nope/pause", adm.jwt, nil)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason)
}

// A job queue that is wired but switched off answers 503 on every operation
// (the routes exist; the subsystem does not run).
func TestJobsHTTPDisabledAnswers503(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	for _, path := range []string{"/admin/jobs/queues", "/admin/jobs/items", "/admin/jobs/schedules"} {
		r := e.do("GET", base+path, adm.jwt, nil)
		require.Equal(t, 503, r.Status, path+": "+r.raw)
		require.Equal(t, "GATEX_UNAVAILABLE", r.Reason, path)
	}
	r := e.do("POST", base+"/admin/jobs/queues/default/pause", adm.jwt, nil)
	require.Equal(t, 503, r.Status, r.raw)
}
