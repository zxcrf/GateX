package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Jobs is the operation surface of the platform job queue (gatex/jobs). It is a
// narrow port: this package never imports River, it only calls these GateX
// methods and maps their errors through the single error table.
//
// Optional: without it (nil) the /admin/jobs routes are not mounted. A job
// queue that exists but is switched off answers 503 through the same table.
type Jobs interface {
	ListQueues(ctx context.Context) ([]jobs.QueueInfo, error)
	ListJobs(ctx context.Context, filter jobs.JobFilter) (jobs.JobPage, error)
	ListSchedules(ctx context.Context) ([]jobs.ScheduleInfo, error)
	UpdateSchedule(ctx context.Context, id string, upd jobs.ScheduleUpdate) (jobs.ScheduleInfo, error)
	TriggerNow(ctx context.Context, id string) (int, error)
	Backfill(ctx context.Context, id string, start, end time.Time, order jobs.BackfillOrder) (int, error)
	RetryJob(ctx context.Context, id int64) error
	RetryBlocked(ctx context.Context, scheduleID string) (int64, error)
	CancelJob(ctx context.Context, id int64) error
	PauseQueue(ctx context.Context, name string) error
	ResumeQueue(ctx context.Context, name string) error
}

// jobStates are River's job states, accepted as the ?state filter. They are
// plain strings on purpose: httpapi knows the vocabulary of the operation
// surface, never River's types.
var jobStates = map[string]struct{}{
	"available": {}, "cancelled": {}, "completed": {}, "discarded": {},
	"pending": {}, "retryable": {}, "running": {}, "scheduled": {},
}

// jobQueueDTO is one bulkhead with its pause state and per-state counts.
type jobQueueDTO struct {
	Name        string           `json:"name"`
	MaxWorkers  int              `json:"max_workers"`
	Paused      bool             `json:"paused"`
	PausedAt    *time.Time       `json:"paused_at"`
	StateCounts map[string]int64 `json:"state_counts"`
}

// jobAttemptErrorDTO is one failed attempt with its own timestamp.
type jobAttemptErrorDTO struct {
	Attempt int       `json:"attempt"`
	At      time.Time `json:"at"`
	Error   string    `json:"error"`
}

// jobWindowDTO is the read-only window identity of a schedule window job.
type jobWindowDTO struct {
	ScheduleID string    `json:"schedule_id"`
	JobKind    string    `json:"job_kind"`
	Start      time.Time `json:"start"`
	End        time.Time `json:"end"`
	Manual     bool      `json:"manual"`
	// Backfill marks a replay of the same kind as manual; omitted when false, so
	// a naturally dispatched window keeps its original shape.
	Backfill bool `json:"backfill,omitempty"`
}

// jobItemDTO is one async job as the operation surface shows it.
type jobItemDTO struct {
	ID           int64                `json:"id"`
	Kind         string               `json:"kind"`
	Queue        string               `json:"queue"`
	State        string               `json:"state"`
	Priority     int                  `json:"priority"`
	Attempt      int                  `json:"attempt"`
	MaxAttempts  int                  `json:"max_attempts"`
	CreatedAt    time.Time            `json:"created_at"`
	ScheduledAt  time.Time            `json:"scheduled_at"`
	FinalizedAt  *time.Time           `json:"finalized_at"`
	Errors       []string             `json:"errors"`
	ErrorEntries []jobAttemptErrorDTO `json:"error_entries"`
	Tags         []string             `json:"tags"`
	Unique       bool                 `json:"unique"`
	Window       *jobWindowDTO        `json:"window,omitempty"`
}

// jobPageDTO is one page plus the opaque cursor of the next one ("" = last).
type jobPageDTO struct {
	Items      []jobItemDTO `json:"items"`
	NextCursor string       `json:"next_cursor"`
}

// jobScheduleDTO is one registered schedule with its cadence, catch-up policy,
// watermarks and live lag.
type jobScheduleDTO struct {
	ID                   string     `json:"id"`
	Kind                 string     `json:"kind"`
	Queue                string     `json:"queue"`
	ScheduleType         string     `json:"schedule_type"`
	IntervalSeconds      int64      `json:"interval_seconds"`
	Cron                 string     `json:"cron,omitempty"`
	Timezone             string     `json:"timezone"`
	CatchupPolicy        string     `json:"catchup_policy"`
	MisfireGraceSeconds  int64      `json:"misfire_grace_seconds"`
	MaxCatchupWindows    int        `json:"max_catchup_windows"`
	MaxCatchupAgeSeconds int64      `json:"max_catchup_age_seconds"`
	TimeoutSeconds       int64      `json:"timeout_seconds"`
	WindowMode           string     `json:"window_mode"`
	WindowDelaySeconds   int64      `json:"window_delay_seconds"`
	MaxAttempts          int        `json:"max_attempts"`
	NextWindowStart      *time.Time `json:"next_window_start"`
	Enabled              bool       `json:"enabled"`
	ConfigOverridden     bool       `json:"config_overridden"`
	NextRunAt            time.Time  `json:"next_run_at"`
	LagSeconds           int64      `json:"lag_seconds"`
	LastDispatchedWindow *time.Time `json:"last_dispatched_window"`
	LastCompletedWindow  *time.Time `json:"last_completed_window"`
	LastStartedAt        *time.Time `json:"last_started_at"`
	LastFinishedAt       *time.Time `json:"last_finished_at"`
	LastStatus           string     `json:"last_status"`
	LastError            string     `json:"last_error"`
	LastWarning          string     `json:"last_warning"`
	LastDurationMS       int64      `json:"last_duration_ms"`
	ConsecutiveFailures  int        `json:"consecutive_failures"`
}

// jobScheduleUpdateReq is the operator override of PUT /admin/jobs/schedules/:id.
// Every field is optional; durations are seconds so the JSON stays plain
// numbers.
type jobScheduleUpdateReq struct {
	Enabled              *bool   `json:"enabled"`
	CatchupPolicy        *string `json:"catchup_policy"`
	MisfireGraceSeconds  *int64  `json:"misfire_grace_seconds"`
	MaxCatchupWindows    *int    `json:"max_catchup_windows"`
	MaxCatchupAgeSeconds *int64  `json:"max_catchup_age_seconds"`
	TimeoutSeconds       *int64  `json:"timeout_seconds"`
	Queue                *string `json:"queue"`
	EverySeconds         *int64  `json:"every_seconds"`
	Cron                 *string `json:"cron"`
	Timezone             *string `json:"timezone"`
	WindowMode           *string `json:"window_mode"`
	WindowDelaySeconds   *int64  `json:"window_delay_seconds"`
	MaxAttempts          *int    `json:"max_attempts"`
}

// jobBackfillReq is the manual replay range of
// POST /admin/jobs/schedules/:id/backfill.
type jobBackfillReq struct {
	Start string `json:"start"`
	End   string `json:"end"`
	Order string `json:"order"`
}

// registerJobs mounts the platform operation surface (only platform
// administrators reach /admin) when a job queue is wired.
func (a *API) registerJobs(ad gin.IRouter) {
	if a == nil || a.d.Jobs == nil {
		return
	}
	g := ad.Group("/jobs")
	g.GET("/queues", a.listJobQueues)
	g.POST("/queues/:name/pause", a.pauseJobQueue)
	g.POST("/queues/:name/resume", a.resumeJobQueue)

	g.GET("/items", a.listJobItems)
	g.POST("/items/:id/retry", a.retryJobItem)
	g.POST("/items/:id/cancel", a.cancelJobItem)

	g.GET("/schedules", a.listJobSchedules)
	g.PUT("/schedules/:id", a.updateJobSchedule)
	g.POST("/schedules/:id/trigger", a.triggerJobSchedule)
	g.POST("/schedules/:id/backfill", a.backfillJobSchedule)
	g.POST("/schedules/:id/retry-blocked", a.retryBlockedJobSchedule)
}

func toJobQueueDTO(q jobs.QueueInfo) jobQueueDTO {
	counts := q.StateCounts
	if counts == nil {
		counts = map[string]int64{}
	}
	return jobQueueDTO{
		Name: q.Name, MaxWorkers: q.MaxWorkers, Paused: q.Paused,
		PausedAt: q.PausedAt, StateCounts: counts,
	}
}

func toJobItemDTO(j jobs.JobInfo) jobItemDTO {
	errs, tags := j.Errors, j.Tags
	if errs == nil {
		errs = []string{}
	}
	if tags == nil {
		tags = []string{}
	}
	// Always an allocated slice: an empty attempt list must serialize as [] so
	// the console can iterate without a null check.
	entries := make([]jobAttemptErrorDTO, 0, len(j.AttemptErrors))
	for _, e := range j.AttemptErrors {
		entries = append(entries, jobAttemptErrorDTO{Attempt: e.Attempt, At: e.At, Error: e.Error})
	}
	var win *jobWindowDTO
	if j.Window != nil {
		win = &jobWindowDTO{
			ScheduleID: j.Window.ScheduleID, JobKind: j.Window.JobKind,
			Start: j.Window.Start, End: j.Window.End, Manual: j.Window.Manual,
			Backfill: j.Window.Backfill,
		}
	}
	return jobItemDTO{
		ID: j.ID, Kind: j.Kind, Queue: j.Queue, State: j.State, Priority: j.Priority,
		Attempt: j.Attempt, MaxAttempts: j.MaxAttempts, CreatedAt: j.CreatedAt,
		ScheduledAt: j.ScheduledAt, FinalizedAt: j.FinalizedAt, Errors: errs,
		ErrorEntries: entries, Tags: tags, Unique: j.Unique, Window: win,
	}
}

func toJobScheduleDTO(s jobs.ScheduleInfo) jobScheduleDTO {
	return jobScheduleDTO{
		ID: s.ID, Kind: s.Kind, Queue: s.Queue, ScheduleType: string(s.ScheduleType),
		IntervalSeconds: int64(s.Interval / time.Second), Cron: s.Cron, Timezone: s.Timezone,
		CatchupPolicy: string(s.Catchup), MisfireGraceSeconds: int64(s.MisfireGrace / time.Second),
		MaxCatchupWindows: s.MaxCatchupWindows, MaxCatchupAgeSeconds: int64(s.MaxCatchupAge / time.Second),
		TimeoutSeconds: int64(s.Timeout / time.Second), Enabled: s.Enabled,
		WindowMode: string(s.WindowMode), WindowDelaySeconds: int64(s.WindowDelay / time.Second),
		MaxAttempts: s.MaxAttempts, NextWindowStart: s.NextWindowStart,
		ConfigOverridden: s.ConfigOverridden, NextRunAt: s.NextRunAt,
		LagSeconds:           int64(s.Lag / time.Second),
		LastDispatchedWindow: s.LastDispatched, LastCompletedWindow: s.LastCompleted,
		LastStartedAt: s.LastStartedAt, LastFinishedAt: s.LastFinishedAt,
		LastStatus: s.LastStatus, LastError: s.LastError, LastWarning: s.LastWarning,
		LastDurationMS:      s.LastDuration.Milliseconds(),
		ConsecutiveFailures: s.ConsecutiveFailures,
	}
}

// jobScheduleID reads the :id of a schedule (a stable string key, not a
// numeric id).
func jobScheduleID(c *gin.Context) (string, bool) {
	id := strings.TrimSpace(c.Param("id"))
	if id == "" || len(id) > 128 {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid schedule id")
		return "", false
	}
	return id, true
}

// splitCSV reads a comma separated query filter into its non-empty values.
func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// listJobQueues serves GET /admin/jobs/queues.
func (a *API) listJobQueues(c *gin.Context) {
	queues, err := a.d.Jobs.ListQueues(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make([]jobQueueDTO, 0, len(queues))
	for _, q := range queues {
		out = append(out, toJobQueueDTO(q))
	}
	response.Success(c, out)
}

// setJobQueuePaused pauses or resumes one bulkhead, refusing a name that is not
// a configured bulkhead (pausing an unknown queue would write a river_queue row
// this deployment never works).
func (a *API) setJobQueuePaused(c *gin.Context, pause bool) {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "queue name is required")
		return
	}
	queues, err := a.d.Jobs.ListQueues(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	known := false
	for _, q := range queues {
		if q.Name == name {
			known = true
			break
		}
	}
	if !known {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "unknown queue "+name)
		return
	}
	if pause {
		err = a.d.Jobs.PauseQueue(c.Request.Context(), name)
	} else {
		err = a.d.Jobs.ResumeQueue(c.Request.Context(), name)
	}
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"name": name, "paused": pause})
}

// pauseJobQueue serves POST /admin/jobs/queues/:name/pause.
func (a *API) pauseJobQueue(c *gin.Context) { a.setJobQueuePaused(c, true) }

// resumeJobQueue serves POST /admin/jobs/queues/:name/resume.
func (a *API) resumeJobQueue(c *gin.Context) { a.setJobQueuePaused(c, false) }

// listJobItems serves GET /admin/jobs/items. Filters are ANDed; ?schedule=<id>
// narrows by the schedule's own tag (jobs.ScheduleTag), which is the only way
// to find one schedule's windows without a busy neighbour crowding the page.
func (a *API) listJobItems(c *gin.Context) {
	filter := jobs.JobFilter{
		Queues: splitCSV(c.Query("queue")),
		Kinds:  splitCSV(c.Query("kind")),
		States: splitCSV(c.Query("state")),
		Tags:   splitCSV(c.Query("tag")),
		After:  strings.TrimSpace(c.Query("cursor")),
	}
	if schedule := strings.TrimSpace(c.Query("schedule")); schedule != "" {
		filter.Tags = append(filter.Tags, jobs.ScheduleTag(schedule))
	}
	for _, state := range filter.States {
		if _, ok := jobStates[state]; !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "unknown job state "+state)
			return
		}
	}
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		limit, ok := parseID(raw)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid limit")
			return
		}
		if limit > int64(MaxPageSize) {
			limit = int64(MaxPageSize)
		}
		filter.Limit = int(limit)
	}
	page, err := a.d.Jobs.ListJobs(c.Request.Context(), filter)
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := jobPageDTO{Items: make([]jobItemDTO, 0, len(page.Jobs)), NextCursor: page.NextCursor}
	for _, j := range page.Jobs {
		out.Items = append(out.Items, toJobItemDTO(j))
	}
	response.Success(c, out)
}

// retryJobItem serves POST /admin/jobs/items/:id/retry. Retrying the
// dead-lettered window of an oldest-first schedule also clears the block, so the
// chain resumes on its own.
func (a *API) retryJobItem(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Jobs.RetryJob(c.Request.Context(), id); err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"job_id": id, "retried": true})
}

// cancelJobItem serves POST /admin/jobs/items/:id/cancel.
func (a *API) cancelJobItem(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Jobs.CancelJob(c.Request.Context(), id); err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"job_id": id, "cancelled": true})
}

// listJobSchedules serves GET /admin/jobs/schedules.
func (a *API) listJobSchedules(c *gin.Context) {
	schedules, err := a.d.Jobs.ListSchedules(c.Request.Context())
	if err != nil {
		fail(c, err, nil)
		return
	}
	out := make([]jobScheduleDTO, 0, len(schedules))
	for _, s := range schedules {
		out = append(out, toJobScheduleDTO(s))
	}
	response.Success(c, out)
}

// updateJobSchedule serves PUT /admin/jobs/schedules/:id: enable/disable or
// change the cadence and catch-up policy. The override is validated before it
// reaches the store, and the store validates again with its own bulkhead table.
func (a *API) updateJobSchedule(c *gin.Context) {
	id, ok := jobScheduleID(c)
	if !ok {
		return
	}
	var req jobScheduleUpdateReq
	if !bindOptionalJSON(c, &req) {
		return
	}
	upd, err := scheduleUpdate(req)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, err.Error())
		return
	}
	if scheduleUpdateEmpty(upd) {
		// The store flips config_overridden unconditionally, so an empty update
		// would silently freeze the row against the deployment defaults forever.
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "at least one field is required")
		return
	}
	// The queue check needs the deployment's bulkhead table, so it is made
	// here; everything else Validate rejects without a store.
	if upd.Queue != nil {
		queues, err := a.d.Jobs.ListQueues(c.Request.Context())
		if err != nil {
			fail(c, err, nil)
			return
		}
		known := map[string]struct{}{}
		for _, q := range queues {
			known[q.Name] = struct{}{}
		}
		if err := upd.Validate(func(name string) bool {
			_, ok := known[name]
			return ok
		}); err != nil {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, err.Error())
			return
		}
	} else if err := upd.Validate(nil); err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, err.Error())
		return
	}
	info, err := a.d.Jobs.UpdateSchedule(c.Request.Context(), id, upd)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, toJobScheduleDTO(info))
}

// scheduleUpdate converts the request DTO; seconds become durations and nil
// fields stay nil (untouched).
//
// Seconds are bounded before the multiplication: the table columns are
// PostgreSQL INTEGER, and a value above math.MaxInt32 seconds would either
// overflow int64 (silently becoming a tiny or negative duration) or reach the
// database out of range (a 500). Both are the caller's mistake: 400.
func scheduleUpdate(req jobScheduleUpdateReq) (jobs.ScheduleUpdate, error) {
	upd := jobs.ScheduleUpdate{
		Enabled: req.Enabled, Queue: req.Queue, Cron: req.Cron, Timezone: req.Timezone,
	}
	if req.CatchupPolicy != nil {
		policy := jobs.CatchupPolicy(strings.TrimSpace(*req.CatchupPolicy))
		upd.Catchup = &policy
	}
	if req.WindowMode != nil {
		mode := jobs.WindowMode(strings.TrimSpace(*req.WindowMode))
		upd.WindowMode = &mode
	}
	var err error
	seconds := func(field string, v *int64) *time.Duration {
		if v == nil {
			return nil
		}
		if *v < 0 || *v > math.MaxInt32 {
			err = fmt.Errorf("%s must be between 0 and %d seconds", field, math.MaxInt32)
			return nil
		}
		d := time.Duration(*v) * time.Second
		return &d
	}
	upd.MisfireGrace = seconds("misfire_grace_seconds", req.MisfireGraceSeconds)
	upd.MaxCatchupAge = seconds("max_catchup_age_seconds", req.MaxCatchupAgeSeconds)
	upd.Timeout = seconds("timeout_seconds", req.TimeoutSeconds)
	upd.Every = seconds("every_seconds", req.EverySeconds)
	upd.WindowDelay = seconds("window_delay_seconds", req.WindowDelaySeconds)
	if err != nil {
		return jobs.ScheduleUpdate{}, err
	}
	upd.MaxCatchupWindows = req.MaxCatchupWindows
	upd.MaxAttempts = req.MaxAttempts
	return upd, nil
}

// scheduleUpdateEmpty reports an override that would change nothing. Sending it
// must not flip config_overridden.
func scheduleUpdateEmpty(upd jobs.ScheduleUpdate) bool {
	return upd.Enabled == nil && upd.Catchup == nil && upd.MisfireGrace == nil &&
		upd.MaxCatchupWindows == nil && upd.MaxCatchupAge == nil && upd.Timeout == nil &&
		upd.Queue == nil && upd.Every == nil && upd.Cron == nil && upd.Timezone == nil &&
		upd.WindowMode == nil && upd.WindowDelay == nil && upd.MaxAttempts == nil
}

// triggerJobSchedule serves POST /admin/jobs/schedules/:id/trigger: run the
// schedule once for the window starting now, without touching the watermarks.
func (a *API) triggerJobSchedule(c *gin.Context) {
	id, ok := jobScheduleID(c)
	if !ok {
		return
	}
	inserted, err := a.d.Jobs.TriggerNow(c.Request.Context(), id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"schedule_id": id, "inserted": inserted})
}

// backfillJobSchedule serves POST /admin/jobs/schedules/:id/backfill: replay
// [start, end) in the requested order as an additive replay (no watermark is
// moved).
func (a *API) backfillJobSchedule(c *gin.Context) {
	id, ok := jobScheduleID(c)
	if !ok {
		return
	}
	var req jobBackfillReq
	if !bindJSON(c, &req) {
		return
	}
	start, ok := parseJobTime(c, "start", req.Start)
	if !ok {
		return
	}
	end, ok := parseJobTime(c, "end", req.End)
	if !ok {
		return
	}
	order := jobs.BackfillOldestFirst
	if raw := strings.TrimSpace(req.Order); raw != "" {
		order = jobs.BackfillOrder(raw)
	}
	if !order.Valid() {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "order must be oldest_first or newest_first")
		return
	}
	if !end.After(start) {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "end must be after start")
		return
	}
	inserted, err := a.d.Jobs.Backfill(c.Request.Context(), id, start, end, order)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"schedule_id": id, "inserted": inserted})
}

// parseJobTime reads one RFC 3339 instant of a replay range (400 on failure).
func parseJobTime(c *gin.Context, name, raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, name+" is required")
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, name+" must be an RFC 3339 timestamp")
		return time.Time{}, false
	}
	return at, true
}

// retryBlockedJobSchedule serves POST /admin/jobs/schedules/:id/retry-blocked:
// retry the dead-lettered (or cancelled) window of an oldest-first schedule and
// clear the block so the chain catches up.
func (a *API) retryBlockedJobSchedule(c *gin.Context) {
	id, ok := jobScheduleID(c)
	if !ok {
		return
	}
	jobID, err := a.d.Jobs.RetryBlocked(c.Request.Context(), id)
	if err != nil {
		fail(c, err, nil)
		return
	}
	response.Success(c, gin.H{"schedule_id": id, "job_id": jobID})
}
