//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// fakeJobs is the narrow operation surface with per-method error injection and
// the last call it received.
type fakeJobs struct {
	queues    []jobs.QueueInfo
	page      jobs.JobPage
	schedules []jobs.ScheduleInfo
	info      jobs.ScheduleInfo

	errQueues       error
	errJobs         error
	errSchedules    error
	errUpdate       error
	errTrigger      error
	errBackfill     error
	errRetry        error
	errRetryBlocked error
	errCancel       error
	errPause        error
	errResume       error

	lastFilter jobs.JobFilter
	lastUpdate jobs.ScheduleUpdate
	lastID     string
	lastStart  time.Time
	lastEnd    time.Time
	lastOrder  jobs.BackfillOrder
	lastQueue  string
}

func (f *fakeJobs) ListQueues(context.Context) ([]jobs.QueueInfo, error) {
	return f.queues, f.errQueues
}

func (f *fakeJobs) ListJobs(_ context.Context, filter jobs.JobFilter) (jobs.JobPage, error) {
	f.lastFilter = filter
	return f.page, f.errJobs
}

func (f *fakeJobs) ListSchedules(context.Context) ([]jobs.ScheduleInfo, error) {
	return f.schedules, f.errSchedules
}

func (f *fakeJobs) UpdateSchedule(_ context.Context, id string, upd jobs.ScheduleUpdate) (jobs.ScheduleInfo, error) {
	f.lastID, f.lastUpdate = id, upd
	return f.info, f.errUpdate
}

func (f *fakeJobs) TriggerNow(_ context.Context, id string) (int, error) {
	f.lastID = id
	return 1, f.errTrigger
}

func (f *fakeJobs) Backfill(_ context.Context, id string, start, end time.Time, order jobs.BackfillOrder) (int, error) {
	f.lastID, f.lastStart, f.lastEnd, f.lastOrder = id, start, end, order
	return 2, f.errBackfill
}

func (f *fakeJobs) RetryJob(context.Context, int64) error { return f.errRetry }

func (f *fakeJobs) RetryBlocked(context.Context, string) (int64, error) { return 7, f.errRetryBlocked }

func (f *fakeJobs) CancelJob(context.Context, int64) error { return f.errCancel }

func (f *fakeJobs) PauseQueue(_ context.Context, name string) error {
	f.lastQueue = name
	return f.errPause
}

func (f *fakeJobs) ResumeQueue(_ context.Context, name string) error {
	f.lastQueue = name
	return f.errResume
}

// jobsRouter mounts only the operation surface, without the rest of the API.
func jobsRouter(j Jobs) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := &API{d: Deps{Jobs: j}}
	api.registerJobs(r.Group(Prefix + "/admin"))
	return r
}

func jobsCall(t *testing.T, r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *strings.Reader
	switch b := body.(type) {
	case nil:
		rdr = strings.NewReader("")
	case string:
		rdr = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		require.NoError(t, err)
		rdr = strings.NewReader(string(raw))
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// jobsData decodes the envelope's data of a successful call.
func jobsData(t *testing.T, w *httptest.ResponseRecorder, dst any) {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	raw, err := json.Marshal(body.Data)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, dst), w.Body.String())
}

func jobsReason(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body response.Response
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Reason
}

func TestJobsErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		reason string
	}{
		{"unknown schedule", jobs.ErrUnknownSchedule, http.StatusNotFound, ReasonJobScheduleNotFound},
		{"wrapped unknown schedule", fmt.Errorf("%w: retention", jobs.ErrUnknownSchedule), http.StatusNotFound, ReasonJobScheduleNotFound},
		{"unknown job", jobs.ErrJobNotFound, http.StatusNotFound, ReasonJobNotFound},
		{"job not retryable", fmt.Errorf("%w: job 3 stayed running", jobs.ErrJobNotRetryable), http.StatusConflict, ReasonJobNotRetryable},
		{"disabled", jobs.ErrDisabled, http.StatusServiceUnavailable, ReasonUnavailable},
		{"not started", jobs.ErrNotStarted, http.StatusServiceUnavailable, ReasonUnavailable},
		{"invalid argument", fmt.Errorf("%w: decode job list cursor", jobs.ErrInvalidArgument), http.StatusBadRequest, ReasonInvalidRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := MapError(tc.err)
			require.True(t, m.Known)
			require.Equal(t, tc.status, m.Status)
			require.Equal(t, tc.reason, m.Reason)
		})
	}
}

func TestJobsRoutesNotMountedWithoutQueue(t *testing.T) {
	r := jobsRouter(nil)
	for _, path := range []string{"/queues", "/items", "/schedules"} {
		w := jobsCall(t, r, "GET", Prefix+"/admin/jobs"+path, nil)
		require.Equal(t, http.StatusNotFound, w.Code, path)
	}
}

func TestJobsListQueuesAndSchedules(t *testing.T) {
	pausedAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	completed := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC)
	f := &fakeJobs{
		queues: []jobs.QueueInfo{
			{Name: jobs.QueueDefault, MaxWorkers: 4, StateCounts: map[string]int64{"available": 2}},
			{Name: jobs.QueueMaintenance, MaxWorkers: 2, Paused: true, PausedAt: &pausedAt},
		},
		schedules: []jobs.ScheduleInfo{{
			ID: "reqlog.retention", Kind: "reqlog_retention", Queue: jobs.QueueMaintenance,
			ScheduleType: jobs.ScheduleCron, Cron: "0 3 * * *", Timezone: "Asia/Shanghai",
			Catchup: jobs.CatchupOldestFirst, MisfireGrace: 90 * time.Second, MaxCatchupWindows: 10,
			MaxCatchupAge: time.Hour, Timeout: 5 * time.Minute, Enabled: true, ConfigOverridden: true,
			NextRunAt: completed.Add(time.Hour), LastCompleted: &completed, LastStatus: "idle",
			LastWarning: "trimmed 2 windows", Lag: 125 * time.Second,
			WindowMode: jobs.WindowModeClosed, WindowDelay: 2 * time.Minute, MaxAttempts: 4,
			NextWindowStart: &completed,
		}},
	}
	r := jobsRouter(f)

	var queues []jobQueueDTO
	jobsData(t, jobsCall(t, r, "GET", Prefix+"/admin/jobs/queues", nil), &queues)
	require.Len(t, queues, 2)
	require.Equal(t, "default", queues[0].Name)
	require.Equal(t, int64(2), queues[0].StateCounts["available"])
	require.True(t, queues[1].Paused)
	require.NotNil(t, queues[1].PausedAt)
	require.Nil(t, queues[0].PausedAt)

	var schedules []jobScheduleDTO
	jobsData(t, jobsCall(t, r, "GET", Prefix+"/admin/jobs/schedules", nil), &schedules)
	require.Len(t, schedules, 1)
	s := schedules[0]
	require.Equal(t, "reqlog.retention", s.ID)
	require.Equal(t, "cron", s.ScheduleType)
	require.Equal(t, "oldest_first", s.CatchupPolicy)
	require.Equal(t, int64(90), s.MisfireGraceSeconds)
	require.Equal(t, int64(3600), s.MaxCatchupAgeSeconds)
	require.Equal(t, int64(125), s.LagSeconds)
	require.Equal(t, int64(300), s.TimeoutSeconds)
	require.True(t, s.ConfigOverridden)
	require.NotNil(t, s.LastCompletedWindow)
	require.Equal(t, "trimmed 2 windows", s.LastWarning)
	// Additive closed-mode columns (#178): an old console ignores them, a new one
	// reads the mode, the delay, the per-schedule budget and the anchor.
	require.Equal(t, "closed", s.WindowMode)
	require.Equal(t, int64(120), s.WindowDelaySeconds)
	require.Equal(t, 4, s.MaxAttempts)
	require.NotNil(t, s.NextWindowStart)
}

func TestJobsListItemsFilters(t *testing.T) {
	f := &fakeJobs{page: jobs.JobPage{
		Jobs: []jobs.JobInfo{{
			ID: 11, Kind: jobs.KindScheduleWindow, Queue: jobs.QueueCatchup, State: "discarded",
			Attempt: 3, MaxAttempts: 25, Errors: []string{"boom"}, Tags: []string{jobs.ScheduleTag("reqlog")},
			Unique: true,
		}},
		NextCursor: "cursor-2",
	}}
	r := jobsRouter(f)

	var page jobPageDTO
	jobsData(t, jobsCall(t, r, "GET",
		Prefix+"/admin/jobs/items?queue=default,maintenance&kind=gatex_schedule_window&state=discarded&tag=manual&schedule=reqlog&limit=1000&cursor=cursor-1",
		nil), &page)
	require.Equal(t, "cursor-2", page.NextCursor)
	require.Len(t, page.Items, 1)
	require.Equal(t, []string{"boom"}, page.Items[0].Errors)
	require.True(t, page.Items[0].Unique)
	require.Equal(t, int64(11), page.Items[0].ID)

	require.Equal(t, []string{"default", "maintenance"}, f.lastFilter.Queues)
	require.Equal(t, []string{jobs.KindScheduleWindow}, f.lastFilter.Kinds)
	require.Equal(t, []string{"discarded"}, f.lastFilter.States)
	require.Equal(t, []string{"manual", jobs.ScheduleTag("reqlog")}, f.lastFilter.Tags)
	require.Equal(t, "cursor-1", f.lastFilter.After)
	require.Equal(t, MaxPageSize, f.lastFilter.Limit, "limit is capped at MaxPageSize")

	// An unknown state, a non-numeric limit and zero are refused before the queue
	// is asked: they can only be caller mistakes.
	for _, q := range []string{"state=bogus", "limit=abc", "limit=0"} {
		w := jobsCall(t, r, "GET", Prefix+"/admin/jobs/items?"+q, nil)
		require.Equal(t, http.StatusBadRequest, w.Code, q)
		require.Equal(t, ReasonInvalidRequest, jobsReason(t, w), q)
	}

	// A cursor the queue cannot decode is a 400 through the shared mapper.
	f.errJobs = fmt.Errorf("%w: decode job list cursor", jobs.ErrInvalidArgument)
	w := jobsCall(t, r, "GET", Prefix+"/admin/jobs/items?cursor=not-a-cursor", nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, ReasonInvalidRequest, jobsReason(t, w))

	// A switched-off queue answers 503, not 404.
	f.errJobs = jobs.ErrNotStarted
	w = jobsCall(t, r, "GET", Prefix+"/admin/jobs/items", nil)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, ReasonUnavailable, jobsReason(t, w))
}

func TestJobsListItemsWindowAndErrorEntries(t *testing.T) {
	at := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	start := at.Add(-time.Hour)
	f := &fakeJobs{page: jobs.JobPage{Jobs: []jobs.JobInfo{{
		ID: 21, Kind: jobs.KindScheduleWindow, Queue: jobs.QueueCatchup, State: "discarded",
		Attempt: 1, MaxAttempts: 1, Errors: []string{"window boom"},
		AttemptErrors: []jobs.JobAttemptError{{Attempt: 1, At: at, Error: "window boom"}},
		Window: &jobs.ScheduleWindowSummary{
			ScheduleID: "reqlog.retention", JobKind: "reqlog_retention",
			Start: start, End: at, Manual: true,
		},
	}}}}
	r := jobsRouter(f)

	var page jobPageDTO
	w := jobsCall(t, r, "GET", Prefix+"/admin/jobs/items", nil)
	jobsData(t, w, &page)
	require.Len(t, page.Items, 1)
	item := page.Items[0]
	require.Equal(t, []string{"window boom"}, item.Errors, "the legacy field stays")
	require.Len(t, item.ErrorEntries, 1)
	require.Equal(t, 1, item.ErrorEntries[0].Attempt)
	require.True(t, at.Equal(item.ErrorEntries[0].At))
	require.Equal(t, "window boom", item.ErrorEntries[0].Error)
	require.NotNil(t, item.Window)
	require.Equal(t, "reqlog.retention", item.Window.ScheduleID)
	require.Equal(t, "reqlog_retention", item.Window.JobKind)
	require.True(t, start.Equal(item.Window.Start))
	require.True(t, at.Equal(item.Window.End))
	require.True(t, item.Window.Manual)
	require.Contains(t, w.Body.String(), `"window":{`)

	// A backfilled window says so, and a plain one omits the flag entirely, so the
	// #176 console contract keeps its original shape.
	f.page = jobs.JobPage{Jobs: []jobs.JobInfo{{
		ID: 23, Kind: jobs.KindScheduleWindow, Queue: jobs.QueueCatchup, State: "completed",
		Window: &jobs.ScheduleWindowSummary{ScheduleID: "reqlog.retention", Start: start, End: at, Backfill: true},
	}}}
	w = jobsCall(t, r, "GET", Prefix+"/admin/jobs/items", nil)
	var replayed jobPageDTO
	jobsData(t, w, &replayed)
	require.NotNil(t, replayed.Items[0].Window)
	require.True(t, replayed.Items[0].Window.Backfill)
	require.Contains(t, w.Body.String(), `"backfill":true`)

	f.page = jobs.JobPage{Jobs: []jobs.JobInfo{{
		ID: 24, Kind: jobs.KindScheduleWindow, Queue: jobs.QueueCatchup, State: "completed",
		Window: &jobs.ScheduleWindowSummary{ScheduleID: "reqlog.retention", Start: start, End: at},
	}}}
	w = jobsCall(t, r, "GET", Prefix+"/admin/jobs/items", nil)
	require.NotContains(t, w.Body.String(), "backfill")

	// A job of another kind omits window entirely and still serializes the two
	// list fields as [] rather than null.
	f.page = jobs.JobPage{Jobs: []jobs.JobInfo{{
		ID: 22, Kind: "test.ping", Queue: jobs.QueueDefault, State: "completed",
	}}}
	w = jobsCall(t, r, "GET", Prefix+"/admin/jobs/items", nil)
	var plain jobPageDTO
	jobsData(t, w, &plain)
	require.Len(t, plain.Items, 1)
	require.Nil(t, plain.Items[0].Window)
	require.NotNil(t, plain.Items[0].ErrorEntries)
	require.Empty(t, plain.Items[0].ErrorEntries)
	body := w.Body.String()
	require.NotContains(t, body, `"window"`)
	require.Contains(t, body, `"error_entries":[]`)
	require.Contains(t, body, `"errors":[]`)
}

func TestJobsUpdateSchedule(t *testing.T) {
	f := &fakeJobs{
		queues: []jobs.QueueInfo{{Name: jobs.QueueDefault}, {Name: jobs.QueueMaintenance}},
		info:   jobs.ScheduleInfo{ID: "reqlog.retention", Enabled: false, ConfigOverridden: true},
	}
	r := jobsRouter(f)
	path := Prefix + "/admin/jobs/schedules/reqlog.retention"

	// A full override: seconds become durations, the policy/enum string becomes a
	// typed policy, and the queue is checked against the bulkhead table.
	var got jobScheduleDTO
	jobsData(t, jobsCall(t, r, "PUT", path, gin.H{
		"enabled": false, "catchup_policy": "oldest_first", "misfire_grace_seconds": 90,
		"max_catchup_windows": 10, "max_catchup_age_seconds": 3600, "timeout_seconds": 120,
		"queue": "maintenance", "cron": "0 3 * * *", "timezone": "Asia/Shanghai",
		"window_mode": "closed", "window_delay_seconds": 300, "max_attempts": 4,
	}), &got)
	require.Equal(t, "reqlog.retention", f.lastID)
	require.NotNil(t, f.lastUpdate.Enabled)
	require.False(t, *f.lastUpdate.Enabled)
	require.Equal(t, jobs.CatchupOldestFirst, *f.lastUpdate.Catchup)
	require.Equal(t, 90*time.Second, *f.lastUpdate.MisfireGrace)
	require.Equal(t, 10, *f.lastUpdate.MaxCatchupWindows)
	require.Equal(t, time.Hour, *f.lastUpdate.MaxCatchupAge)
	require.Equal(t, 120*time.Second, *f.lastUpdate.Timeout)
	require.Equal(t, "maintenance", *f.lastUpdate.Queue)
	require.Equal(t, "0 3 * * *", *f.lastUpdate.Cron)
	require.Equal(t, "Asia/Shanghai", *f.lastUpdate.Timezone)
	require.Equal(t, jobs.WindowModeClosed, *f.lastUpdate.WindowMode)
	require.Equal(t, 300*time.Second, *f.lastUpdate.WindowDelay)
	require.Equal(t, 4, *f.lastUpdate.MaxAttempts)
	require.False(t, got.Enabled)
	require.True(t, got.ConfigOverridden, "every override flips config_overridden")

	// A closed-mode-only override is not an "empty" update: it must reach the store
	// instead of being refused as a no-op.
	jobsData(t, jobsCall(t, r, "PUT", path, gin.H{"window_mode": "forward"}), &got)
	require.Equal(t, jobs.WindowModeForward, *f.lastUpdate.WindowMode)
	require.Nil(t, f.lastUpdate.WindowDelay)
	require.Nil(t, f.lastUpdate.MaxAttempts)

	// Refused overrides never reach the store.
	before := f.lastUpdate
	refused := []struct {
		name string
		body any
	}{
		{"invalid cron", gin.H{"cron": "not a cron"}},
		{"empty timezone", gin.H{"timezone": ""}},
		{"unknown queue", gin.H{"queue": "bulkhead-nobody-works"}},
		{"both cadences", gin.H{"cron": "0 3 * * *", "every_seconds": 60}},
		{"sub-second period", gin.H{"every_seconds": 0}},
		{"negative grace", gin.H{"misfire_grace_seconds": -1}},
		{"zero catchup windows", gin.H{"max_catchup_windows": 0}},
		{"short timeout", gin.H{"timeout_seconds": 0}},
		{"unknown policy", gin.H{"catchup_policy": "sometimes"}},
		{"broken json", `{"enabled":`},
		{"unknown window mode", gin.H{"window_mode": "sliding"}},
		{"negative window delay", gin.H{"window_delay_seconds": -1}},
		{"huge window delay", gin.H{"window_delay_seconds": 2147483648}},
		{"negative max attempts", gin.H{"max_attempts": -1}},
		{"huge max attempts", gin.H{"max_attempts": 2147483648}},
		// Container-local timezone: never a stable schedule.
		{"local timezone", gin.H{"timezone": "Local"}},
		// PostgreSQL INTEGER columns: above math.MaxInt32 seconds the value would
		// overflow time.Duration or reach the database out of range (a 500).
		{"huge timeout", gin.H{"timeout_seconds": 2147483648}},
		{"huge grace", gin.H{"misfire_grace_seconds": 2147483648}},
		{"huge catchup age", gin.H{"max_catchup_age_seconds": 2147483648}},
		{"huge period", gin.H{"every_seconds": 9223372037}},
		{"huge catchup windows", gin.H{"max_catchup_windows": 2147483648}},
	}
	for _, tc := range refused {
		w := jobsCall(t, r, "PUT", path, tc.body)
		require.Equal(t, http.StatusBadRequest, w.Code, tc.name+": "+w.Body.String())
		require.Equal(t, ReasonInvalidRequest, jobsReason(t, w), tc.name)
	}
	require.Equal(t, before, f.lastUpdate, "a refused override must not reach the store")

	// A missing row is 404.
	f.errUpdate = fmt.Errorf("%w: ghost", jobs.ErrUnknownSchedule)
	w := jobsCall(t, r, "PUT", Prefix+"/admin/jobs/schedules/ghost", gin.H{"enabled": true})
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, ReasonJobScheduleNotFound, jobsReason(t, w))

	// The store re-validates: its refusal is also a 400 (not a 500).
	f.errUpdate = fmt.Errorf("%w: jobs: update names an unregistered queue x", jobs.ErrInvalidArgument)
	w = jobsCall(t, r, "PUT", path, gin.H{"enabled": true})
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, ReasonInvalidRequest, jobsReason(t, w))

	// An empty body or an all-nil body changes nothing, so it must not flip
	// config_overridden (which would freeze the row against the deployment
	// defaults forever).
	f.errUpdate = nil
	before = f.lastUpdate
	for name, body := range map[string]any{"empty body": nil, "empty object": gin.H{}} {
		w = jobsCall(t, r, "PUT", path, body)
		require.Equal(t, http.StatusBadRequest, w.Code, name+": "+w.Body.String())
		require.Equal(t, ReasonInvalidRequest, jobsReason(t, w), name)
	}
	require.Equal(t, before, f.lastUpdate, "an empty override must not reach the store")
}

func TestJobsBackfillAndTrigger(t *testing.T) {
	f := &fakeJobs{info: jobs.ScheduleInfo{ID: "reqlog.retention"}}
	r := jobsRouter(f)
	path := Prefix + "/admin/jobs/schedules/reqlog.retention"

	var out struct {
		ScheduleID string `json:"schedule_id"`
		Inserted   int    `json:"inserted"`
	}
	jobsData(t, jobsCall(t, r, "POST", path+"/trigger", nil), &out)
	require.Equal(t, "reqlog.retention", f.lastID)
	require.Equal(t, 1, out.Inserted)

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Hour)
	jobsData(t, jobsCall(t, r, "POST", path+"/backfill", gin.H{
		"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339),
	}), &out)
	require.Equal(t, 2, out.Inserted)
	require.True(t, start.Equal(f.lastStart))
	require.True(t, end.Equal(f.lastEnd))
	require.Equal(t, jobs.BackfillOldestFirst, f.lastOrder, "oldest_first is the default order")

	jobsData(t, jobsCall(t, r, "POST", path+"/backfill", gin.H{
		"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339), "order": "newest_first",
	}), &out)
	require.Equal(t, jobs.BackfillNewestFirst, f.lastOrder)

	refused := []struct{ name, body string }{
		{"bad order", `{"start":"2026-01-01T00:00:00Z","end":"2026-01-01T02:00:00Z","order":"alternating"}`},
		{"end before start", `{"start":"2026-01-01T02:00:00Z","end":"2026-01-01T00:00:00Z"}`},
		{"equal bounds", `{"start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00Z"}`},
		{"missing start", `{"end":"2026-01-01T02:00:00Z"}`},
		{"bad timestamp", `{"start":"yesterday","end":"2026-01-01T02:00:00Z"}`},
		{"broken json", `{"start":`},
	}
	for _, tc := range refused {
		w := jobsCall(t, r, "POST", path+"/backfill", tc.body)
		require.Equal(t, http.StatusBadRequest, w.Code, tc.name+": "+w.Body.String())
		require.Equal(t, ReasonInvalidRequest, jobsReason(t, w), tc.name)
	}

	// A range the queue refuses as un-replayable is still the caller's mistake.
	f.errBackfill = fmt.Errorf("%w: backfill range is too large", jobs.ErrInvalidArgument)
	w := jobsCall(t, r, "POST", path+"/backfill", gin.H{
		"start": start.Format(time.RFC3339), "end": end.Format(time.RFC3339),
	})
	require.Equal(t, http.StatusBadRequest, w.Code)

	// An unknown schedule is 404 on both paths.
	f.errTrigger = jobs.ErrUnknownSchedule
	w = jobsCall(t, r, "POST", path+"/trigger", nil)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, ReasonJobScheduleNotFound, jobsReason(t, w))
}

func TestJobsQueuePauseResume(t *testing.T) {
	f := &fakeJobs{queues: []jobs.QueueInfo{{Name: jobs.QueueDefault}, {Name: jobs.QueueMaintenance}}}
	r := jobsRouter(f)

	var out struct {
		Name   string `json:"name"`
		Paused bool   `json:"paused"`
	}
	jobsData(t, jobsCall(t, r, "POST", Prefix+"/admin/jobs/queues/maintenance/pause", nil), &out)
	require.Equal(t, "maintenance", f.lastQueue)
	require.True(t, out.Paused)

	jobsData(t, jobsCall(t, r, "POST", Prefix+"/admin/jobs/queues/maintenance/resume", nil), &out)
	require.Equal(t, "maintenance", f.lastQueue)
	require.False(t, out.Paused)

	// A bulkhead this deployment does not work is refused instead of writing a
	// river_queue row nobody reads.
	w := jobsCall(t, r, "POST", Prefix+"/admin/jobs/queues/nope/pause", nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, ReasonInvalidRequest, jobsReason(t, w))

	f.errPause = jobs.ErrDisabled
	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/queues/default/pause", nil)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Equal(t, ReasonUnavailable, jobsReason(t, w))
}

func TestJobsItemRetryCancelAndRetryBlocked(t *testing.T) {
	f := &fakeJobs{}
	r := jobsRouter(f)

	var retried struct {
		JobID   int64 `json:"job_id"`
		Retried bool  `json:"retried"`
	}
	jobsData(t, jobsCall(t, r, "POST", Prefix+"/admin/jobs/items/42/retry", nil), &retried)
	require.Equal(t, int64(42), retried.JobID)
	require.True(t, retried.Retried)

	var cancelled struct {
		JobID     int64 `json:"job_id"`
		Cancelled bool  `json:"cancelled"`
	}
	jobsData(t, jobsCall(t, r, "POST", Prefix+"/admin/jobs/items/42/cancel", nil), &cancelled)
	require.Equal(t, int64(42), cancelled.JobID)
	require.True(t, cancelled.Cancelled)

	// A malformed id and a job the queue cannot revive are both refused.
	w := jobsCall(t, r, "POST", Prefix+"/admin/jobs/items/abc/retry", nil)
	require.Equal(t, http.StatusBadRequest, w.Code)

	f.errRetry = fmt.Errorf("%w: job 42 is still running", jobs.ErrJobNotRetryable)
	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/items/42/retry", nil)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, ReasonJobNotRetryable, jobsReason(t, w))

	f.errRetry = fmt.Errorf("%w: job 42", jobs.ErrJobNotFound)
	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/items/42/retry", nil)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, ReasonJobNotFound, jobsReason(t, w))

	var blocked struct {
		ScheduleID string `json:"schedule_id"`
		JobID      int64  `json:"job_id"`
	}
	jobsData(t, jobsCall(t, r, "POST", Prefix+"/admin/jobs/schedules/reqlog/retry-blocked", nil), &blocked)
	require.Equal(t, "reqlog", blocked.ScheduleID)
	require.Equal(t, int64(7), blocked.JobID)

	f.errRetryBlocked = fmt.Errorf("%w: schedule reqlog has no discarded or cancelled window to retry", jobs.ErrJobNotRetryable)
	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/schedules/reqlog/retry-blocked", nil)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, ReasonJobNotRetryable, jobsReason(t, w))

	// An unknown schedule is 404 here too, exactly like trigger/backfill/update.
	f.errRetryBlocked = fmt.Errorf("%w: ghost", jobs.ErrUnknownSchedule)
	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/schedules/ghost/retry-blocked", nil)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, ReasonJobScheduleNotFound, jobsReason(t, w))

	w = jobsCall(t, r, "POST", Prefix+"/admin/jobs/schedules/%20/retry-blocked", nil)
	require.Equal(t, http.StatusBadRequest, w.Code, "a blank schedule id is a caller mistake")
	require.Equal(t, ReasonInvalidRequest, jobsReason(t, w))
}
