// Package jobs is GateX's platform-wide durable asynchronous job queue and
// periodic scheduler. It is a deep module: business packages never import River
// and never see its types.
//
// Boundary rules (enforced by the depguard rules in backend/.golangci.yml):
//   - Only river_bridge.go imports github.com/riverqueue/river* (the migration
//     runner in internal/repository is the other allowed entry point).
//   - This package never imports a GateX business package. Business code
//     registers plain handlers (func(context.Context, Window) error) and plain
//     payloads (Payload: Kind() string), so it can stay River-free.
//
// Lifecycle: New builds the container, business registration runs through
// Schedule / Register, and Start (after every registration) opens the River
// client, starts the workers and the single-leader ScheduleDispatcher. Stop
// drains in two phases (Stop, then StopAndCancel) and releases the listener
// pool.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"time"
)

// Queue names. They are the bulkheads that keep maintenance and catch-up work
// from starving the gateway's short default jobs.
const (
	// QueueDefault is for short, latency-sensitive async jobs.
	QueueDefault = "default"
	// QueueMaintenance is for cleanup, aggregation and audit jobs.
	QueueMaintenance = "maintenance"
	// QueueCatchup is for historical catch-up windows.
	QueueCatchup = "catchup"
)

// KindScheduleWindow is the River job kind of a dispatched schedule window. The
// business identity travels in the arguments (ScheduleID / JobKind) so one
// stable kind survives schedule renames across releases.
const KindScheduleWindow = "gatex_schedule_window"

// ScheduleTag is the tag every job of one schedule carries, so the operation
// surface finds a schedule's own jobs (and dead letters) directly. Filtering
// through a shared list page instead would let a busy neighbour push them out of
// the page.
//
// River only accepts tags matching \A[\w][\w\-]+[\w]\z (no colon, no dot), so the
// schedule ID is sanitized for readability and suffixed with a hash of the raw ID:
// two IDs that sanitize alike must never share jobs.
func ScheduleTag(scheduleID string) string {
	const (
		prefix  = "schedule-"
		maxBase = 48
	)
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(scheduleID))
	base := make([]rune, 0, len(scheduleID))
	for _, r := range scheduleID {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			base = append(base, r)
		default:
			base = append(base, '-')
		}
	}
	safe := strings.Trim(string(base), "-_")
	if safe == "" {
		safe = "job"
	}
	if len(safe) > maxBase {
		safe = safe[:maxBase]
	}
	return prefix + safe + "-" + fmt.Sprintf("%08x", hash.Sum32())
}

// Payload is a strongly typed asynchronous job argument set. Its Kind is the
// stable name that routes the job to its registered handler; renaming a kind
// needs River's expand-and-contract deploy rule.
type Payload interface {
	Kind() string
}

// Window is the half-open period [Start, End) a periodic or backfilled job
// works on. Both bounds are absolute instants in the schedule's timezone
// (Asia/Shanghai by default, matching the product's reporting zone).
type Window struct {
	Start time.Time
	End   time.Time
}

// IsZero reports whether the window is the zero value.
func (w Window) IsZero() bool { return w.Start.IsZero() && w.End.IsZero() }

// CatchupPolicy decides what happens to the windows a stopped replica missed.
type CatchupPolicy string

const (
	// CatchupSkip dispatches a due window inside its misfire grace and skips
	// every missed window past it, jumping to the next natural trigger.
	CatchupSkip CatchupPolicy = "skip"
	// CatchupLatestOnly collapses all missed windows into the newest one.
	CatchupLatestOnly CatchupPolicy = "latest_only"
	// CatchupNewestFirst replays the newest missed window first, then older
	// ones in descending order, bounded by MaxCatchupWindows.
	CatchupNewestFirst CatchupPolicy = "newest_first"
	// CatchupOldestFirst replays strictly in order, one window in flight at a
	// time; a discarded window blocks the chain until an operator retries it.
	CatchupOldestFirst CatchupPolicy = "oldest_first"
)

// Valid reports whether p is one of the four policies.
func (p CatchupPolicy) Valid() bool {
	switch p {
	case CatchupSkip, CatchupLatestOnly, CatchupNewestFirst, CatchupOldestFirst:
		return true
	}
	return false
}

// ScheduleType is the cadence kind of a schedule.
type ScheduleType string

const (
	// ScheduleInterval is a fixed period.
	ScheduleInterval ScheduleType = "interval"
	// ScheduleCron is a five-field cron expression in the schedule's timezone.
	ScheduleCron ScheduleType = "cron"
)

// WindowMode decides when a window of a schedule is dispatched.
type WindowMode string

const (
	// WindowModeForward dispatches a window at its start: the handler runs while
	// the data of the interval is still being written.
	WindowModeForward WindowMode = "forward"
	// WindowModeClosed dispatches a window only once its data range has closed
	// (window end, plus WindowDelay), so the handler always sees a complete
	// interval instead of a racing tail.
	WindowModeClosed WindowMode = "closed"
)

// Valid reports whether m is one of the two window modes.
func (m WindowMode) Valid() bool { return m == WindowModeForward || m == WindowModeClosed }

// Defaults of a schedule and of the worker.
const (
	DefaultTimezone           = "Asia/Shanghai"
	DefaultMisfireGrace       = 60 * time.Second
	DefaultMaxCatchupWindows  = 30
	DefaultTimeout            = 5 * time.Minute
	DefaultMaxAttempts        = 25
	DefaultDispatcherInterval = 5 * time.Second
	DefaultCompletedRetention = 7 * 24 * time.Hour
	DefaultDiscardedRetention = 30 * 24 * time.Hour
	DefaultCancelledRetention = 24 * time.Hour
	// DefaultJobListLimit is the page size ListJobs uses when the filter leaves
	// it unset.
	DefaultJobListLimit = 100
)

// ScheduleSpec is the durable declaration of a periodic job. Every field except
// ID and Kind has a default; ID and Kind must be unique across the process.
type ScheduleSpec struct {
	// ID is the stable primary key in gatex_job_schedules.
	ID string
	// Kind is the business name of the job (for logs and operation surfaces).
	Kind string
	// Queue is the bulkhead the near-time window goes to (default default).
	Queue string
	// Every is the cadence of an interval schedule (exactly one of Every and
	// Cron is set).
	Every time.Duration
	// Cron is a standard five-field expression (minute resolution).
	Cron string
	// Timezone is the IANA zone of the cron expression (default Asia/Shanghai).
	Timezone string
	// Catchup is the recovery policy (default skip).
	Catchup CatchupPolicy
	// MisfireGrace is the skip policy's tolerance (default 60s, deliberately
	// above River's worst-case 15s leader handover).
	MisfireGrace time.Duration
	// MaxCatchupWindows bounds a single newest-first replay (default 30).
	MaxCatchupWindows int
	// MaxCatchupAge skips windows older than this in an oldest-first replay
	// (zero means no age limit).
	MaxCatchupAge time.Duration
	// Timeout bounds one run (default 5m); it becomes the worker timeout.
	Timeout time.Duration
	// WindowMode decides when a window runs: forward (default) at its start,
	// closed after its end plus WindowDelay.
	WindowMode WindowMode
	// WindowDelay is how long a closed window waits after its end before it is
	// dispatched (0 = right after the boundary).
	WindowDelay time.Duration
	// MaxAttempts is the attempt budget of this schedule's windows (0 means the
	// deployment default, Options.MaxAttempts).
	MaxAttempts int
	// Disabled registers the schedule switched off (default false).
	Disabled bool
}

// Type reports the cadence kind of the spec.
func (s ScheduleSpec) Type() ScheduleType {
	if s.Cron != "" {
		return ScheduleCron
	}
	return ScheduleInterval
}

// Validate checks and defaults a spec. It returns an error for anything that
// cannot be persisted (the table's CHECK constraints are the second line of
// defence).
func (s *ScheduleSpec) Validate() error {
	s.ID = strings.TrimSpace(s.ID)
	s.Kind = strings.TrimSpace(s.Kind)
	s.Cron = strings.TrimSpace(s.Cron)
	if s.ID == "" {
		return errors.New("jobs: schedule ID is required")
	}
	if s.Kind == "" {
		return errors.New("jobs: schedule kind is required")
	}
	if s.Queue == "" {
		s.Queue = QueueDefault
	}
	if s.Timezone == "" {
		s.Timezone = DefaultTimezone
	}
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return errors.New("jobs: unknown schedule timezone " + s.Timezone)
	}
	_ = loc
	hasInterval := s.Every > 0
	hasCron := s.Cron != ""
	switch {
	case hasInterval && hasCron:
		return errors.New("jobs: schedule " + s.ID + " sets both Every and Cron")
	case !hasInterval && !hasCron:
		return errors.New("jobs: schedule " + s.ID + " needs Every or Cron")
	case hasCron:
		if _, err := parseCronSpec(s.Cron); err != nil {
			return errors.New("jobs: schedule " + s.ID + " has an invalid cron expression: " + err.Error())
		}
	}
	if s.Catchup == "" {
		s.Catchup = CatchupSkip
	}
	if !s.Catchup.Valid() {
		return errors.New("jobs: schedule " + s.ID + " has an unknown catchup policy " + string(s.Catchup))
	}
	if s.MisfireGrace < 0 {
		return errors.New("jobs: schedule " + s.ID + " has a negative MisfireGrace")
	}
	if s.MisfireGrace == 0 {
		s.MisfireGrace = DefaultMisfireGrace
	}
	if s.MaxCatchupWindows == 0 {
		s.MaxCatchupWindows = DefaultMaxCatchupWindows
	}
	if s.MaxCatchupWindows < 0 {
		return errors.New("jobs: schedule " + s.ID + " has a negative MaxCatchupWindows")
	}
	if s.MaxCatchupAge < 0 {
		return errors.New("jobs: schedule " + s.ID + " has a negative MaxCatchupAge")
	}
	if s.Timeout == 0 {
		s.Timeout = DefaultTimeout
	}
	if s.Timeout < 0 {
		return errors.New("jobs: schedule " + s.ID + " has a negative Timeout")
	}
	if s.WindowMode == "" {
		s.WindowMode = WindowModeForward
	}
	if !s.WindowMode.Valid() {
		return errors.New("jobs: schedule " + s.ID + " has an unknown window mode " + string(s.WindowMode))
	}
	if s.WindowDelay < 0 {
		return errors.New("jobs: schedule " + s.ID + " has a negative WindowDelay")
	}
	if s.WindowDelay/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: schedule %s has a WindowDelay above the maximum of %d seconds", s.ID, math.MaxInt32)
	}
	if s.MaxAttempts < 0 || int64(s.MaxAttempts) > math.MaxInt32 {
		return fmt.Errorf("jobs: schedule %s has a MaxAttempts outside 0..%d", s.ID, math.MaxInt32)
	}
	return nil
}

// EnqueueOption tunes one asynchronous enqueue.
type EnqueueOption func(*enqueueOptions)

type enqueueOptions struct {
	Queue        string
	Priority     int
	MaxAttempts  int
	ScheduledAt  time.Time
	Tags         []string
	Unique       bool
	UniqueByArgs bool
	UniquePeriod time.Duration
}

// WithQueue inserts the job into a specific bulkhead.
func WithQueue(queue string) EnqueueOption {
	return func(o *enqueueOptions) { o.Queue = queue }
}

// WithPriority sets River's priority (1 highest .. 4 lowest).
func WithPriority(priority int) EnqueueOption {
	return func(o *enqueueOptions) { o.Priority = priority }
}

// WithMaxAttempts overrides the default attempt budget.
func WithMaxAttempts(n int) EnqueueOption {
	return func(o *enqueueOptions) { o.MaxAttempts = n }
}

// WithScheduledAt delays the job until the given instant.
func WithScheduledAt(at time.Time) EnqueueOption {
	return func(o *enqueueOptions) { o.ScheduledAt = at }
}

// WithTags attaches searchable tags. River only accepts ASCII word characters and
// hyphens (`\A[\w][\w\-]+[\w]\z`, at most 255 characters), so a tag with a colon
// or a dot is rejected when the job is inserted.
func WithTags(tags ...string) EnqueueOption {
	return func(o *enqueueOptions) { o.Tags = append(o.Tags, tags...) }
}

// WithUnique enforces a single live job per encoded payload: a new job is
// deduplicated while an identical one is pending, scheduled, available, retryable
// or running. A completed, cancelled or discarded job never blocks the next
// enqueue, so the same work can always be requested again.
//
// A non-zero period additionally dedupes per period bucket. That variant keeps
// River's default unique states (including completed, which is retained for
// DefaultCompletedRetention), so "at most once per period" survives completion.
func WithUnique(period time.Duration) EnqueueOption {
	return func(o *enqueueOptions) {
		o.Unique = true
		o.UniqueByArgs = true
		o.UniquePeriod = period
	}
}

// BackfillOrder is the replay order of a manual backfill.
type BackfillOrder string

const (
	// BackfillOldestFirst replays [start..end] in ascending order.
	BackfillOldestFirst BackfillOrder = "oldest_first"
	// BackfillNewestFirst replays [start..end] in descending order.
	BackfillNewestFirst BackfillOrder = "newest_first"
)

// Valid reports whether o is a known replay order.
func (o BackfillOrder) Valid() bool { return o == BackfillOldestFirst || o == BackfillNewestFirst }

// Errors of the public surface.
var (
	// ErrDisabled is returned when the subsystem is switched off (the test
	// default; production enables it in wire.go).
	ErrDisabled = errors.New("jobs: the job queue is disabled")
	// ErrDuplicateSchedule is returned by Schedule for a reused ID.
	ErrDuplicateSchedule = errors.New("jobs: duplicate schedule ID")
	// ErrDuplicateKind is returned by Register for a reused payload kind.
	ErrDuplicateKind = errors.New("jobs: duplicate job kind")
	// ErrNotStarted is returned by Enqueue before Start.
	ErrNotStarted = errors.New("jobs: the job queue is not started")
	// ErrUnknownSchedule is returned for an ID that is not declared.
	ErrUnknownSchedule = errors.New("jobs: unknown schedule")
	// ErrJobNotFound is returned for a River job ID that does not exist.
	ErrJobNotFound = errors.New("jobs: unknown job")
	// ErrInvalidArgument is returned for a caller-supplied value the operation
	// surface refuses before or instead of persisting it (an undecodable list
	// cursor, a backfill range that cannot be replayed, a schedule override that
	// fails Validate). The HTTP layer maps it to 400.
	ErrInvalidArgument = errors.New("jobs: invalid argument")
	// ErrJobNotRetryable is returned when a job cannot be made runnable again
	// (it is still running, so its cancellation has not been finalized).
	ErrJobNotRetryable = errors.New("jobs: job is not retryable")
)

// QueueInfo is the operation surface's view of one bulkhead.
type QueueInfo struct {
	Name        string
	MaxWorkers  int
	Paused      bool
	PausedAt    *time.Time
	StateCounts map[string]int64
}

// JobAttemptError preserves the attempt number and timestamp of one failed run.
type JobAttemptError struct {
	Attempt int
	At      time.Time
	Error   string
}

// ScheduleWindowSummary is the read-only window identity carried by a
// KindScheduleWindow job.
type ScheduleWindowSummary struct {
	ScheduleID string
	JobKind    string
	Start      time.Time
	End        time.Time
	Manual     bool
	// Backfill marks an operator backfill window: like Manual, it is an additive
	// replay that never moves the watermarks nor blocks an oldest-first chain.
	Backfill bool
}

// JobInfo is the operation surface's view of one River job.
type JobInfo struct {
	ID            int64
	Kind          string
	Queue         string
	State         string
	Priority      int
	Attempt       int
	MaxAttempts   int
	CreatedAt     time.Time
	ScheduledAt   time.Time
	FinalizedAt   *time.Time
	EncodedArgs   []byte
	Errors        []string
	AttemptErrors []JobAttemptError
	Tags          []string
	Unique        bool
	// Window is the decoded identity of a KindScheduleWindow job and nil for
	// every other kind: arbitrary business arguments are never exposed here.
	Window *ScheduleWindowSummary
}

// JobPage is one page of ListJobs. NextCursor is opaque and empty when this page
// was not filled, which is the last page: pass it back as JobFilter.After to
// continue.
type JobPage struct {
	Jobs       []JobInfo
	NextCursor string
}

// JobFilter narrows ListJobs. Everything set is ANDed: queues, kinds, states and
// tags must all match, After continues a previous page.
type JobFilter struct {
	Queues []string
	Kinds  []string
	States []string
	Tags   []string
	Limit  int
	After  string
}

// ScheduleInfo is the operation surface's view of one schedule row.
type ScheduleInfo struct {
	ID                string
	Kind              string
	Queue             string
	ScheduleType      ScheduleType
	Interval          time.Duration
	Cron              string
	Timezone          string
	Catchup           CatchupPolicy
	MisfireGrace      time.Duration
	MaxCatchupWindows int
	MaxCatchupAge     time.Duration
	Timeout           time.Duration
	WindowMode        WindowMode
	WindowDelay       time.Duration
	// NextWindowStart is the anchor of a closed schedule: the start of the window
	// still to close (nil in forward mode).
	NextWindowStart     *time.Time
	MaxAttempts         int
	Enabled             bool
	ConfigOverridden    bool
	NextRunAt           time.Time
	LastDispatched      *time.Time
	LastCompleted       *time.Time
	LastStartedAt       *time.Time
	LastFinishedAt      *time.Time
	LastStatus          string
	LastError           string
	LastWarning         string
	LastDuration        time.Duration
	ConsecutiveFailures int
	Lag                 time.Duration
}

// ScheduleUpdate is the operator override applied by UpdateSchedule. Nil fields
// are left untouched; any applied update flips config_overridden to true so the
// deployment defaults stop overwriting it.
//
// Every and Cron are mutually exclusive: setting one switches the cadence type
// and clears the other column. Timezone applies to a cron expression.
type ScheduleUpdate struct {
	Enabled           *bool
	Catchup           *CatchupPolicy
	MisfireGrace      *time.Duration
	MaxCatchupWindows *int
	MaxCatchupAge     *time.Duration
	Timeout           *time.Duration
	Queue             *string
	Every             *time.Duration
	Cron              *string
	Timezone          *string
	WindowMode        *WindowMode
	WindowDelay       *time.Duration
	MaxAttempts       *int
}

// Validate checks an override before it is persisted: the cadence stays mutually
// exclusive and parseable, every numeric field stays inside the table's CHECK
// constraints, and the queue must be a registered bulkhead. queueRegistered is
// the deployment's bulkhead table; nil skips the queue check (defence in depth
// for a caller without one).
func (u ScheduleUpdate) Validate(queueRegistered func(string) bool) error {
	if u.Every != nil && u.Cron != nil {
		return errors.New("jobs: update sets both Every and Cron")
	}
	if u.Every != nil && *u.Every < time.Second {
		return fmt.Errorf("jobs: update period %s is below the one-second resolution of interval schedules", *u.Every)
	}
	if u.Every != nil && *u.Every/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: update period %s exceeds the maximum of %d seconds", *u.Every, math.MaxInt32)
	}
	if u.Cron != nil {
		if strings.TrimSpace(*u.Cron) == "" {
			return errors.New("jobs: update cron expression is empty")
		}
		if _, err := parseCronSpec(strings.TrimSpace(*u.Cron)); err != nil {
			return errors.New("jobs: update has an invalid cron expression: " + err.Error())
		}
	}
	if u.Timezone != nil {
		zone := strings.TrimSpace(*u.Timezone)
		// time.LoadLocation("") quietly means UTC, while a blank schedule
		// timezone means DefaultTimezone: refuse the blank one instead of storing
		// a value that runs differently from what it says.
		if zone == "" {
			return errors.New("jobs: update timezone is empty")
		}
		// Same rule as httpapi's namedLocation: "Local" resolves to whatever
		// zone the container happens to have, so it is never a stable schedule.
		if strings.EqualFold(zone, "Local") {
			return errors.New("jobs: update timezone must be an IANA zone, not Local")
		}
		if _, err := time.LoadLocation(zone); err != nil {
			return errors.New("jobs: update has an unknown timezone " + zone)
		}
	}
	if u.Catchup != nil && !u.Catchup.Valid() {
		return errors.New("jobs: update has an unknown catchup policy " + string(*u.Catchup))
	}
	if u.MisfireGrace != nil && *u.MisfireGrace < 0 {
		return errors.New("jobs: update has a negative MisfireGrace")
	}
	if u.MisfireGrace != nil && *u.MisfireGrace/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: update MisfireGrace exceeds the maximum of %d seconds", math.MaxInt32)
	}
	if u.MaxCatchupWindows != nil && *u.MaxCatchupWindows < 1 {
		return errors.New("jobs: update needs at least one catch-up window")
	}
	if u.MaxCatchupWindows != nil && int64(*u.MaxCatchupWindows) > math.MaxInt32 {
		return fmt.Errorf("jobs: update MaxCatchupWindows exceeds the maximum of %d", math.MaxInt32)
	}
	if u.MaxCatchupAge != nil && *u.MaxCatchupAge < 0 {
		return errors.New("jobs: update has a negative MaxCatchupAge")
	}
	if u.MaxCatchupAge != nil && *u.MaxCatchupAge/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: update MaxCatchupAge exceeds the maximum of %d seconds", math.MaxInt32)
	}
	if u.Timeout != nil && *u.Timeout < time.Second {
		return errors.New("jobs: update timeout must be at least one second")
	}
	if u.Timeout != nil && *u.Timeout/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: update timeout exceeds the maximum of %d seconds", math.MaxInt32)
	}
	if u.Queue != nil {
		name := strings.TrimSpace(*u.Queue)
		if name == "" {
			return errors.New("jobs: update queue is empty")
		}
		if queueRegistered != nil && !queueRegistered(name) {
			return errors.New("jobs: update names an unregistered queue " + name)
		}
	}
	if u.WindowMode != nil && !u.WindowMode.Valid() {
		return errors.New("jobs: update has an unknown window mode " + string(*u.WindowMode))
	}
	if u.WindowDelay != nil && *u.WindowDelay < 0 {
		return errors.New("jobs: update has a negative WindowDelay")
	}
	if u.WindowDelay != nil && *u.WindowDelay/time.Second > math.MaxInt32 {
		return fmt.Errorf("jobs: update WindowDelay exceeds the maximum of %d seconds", math.MaxInt32)
	}
	if u.MaxAttempts != nil && (*u.MaxAttempts < 0 || int64(*u.MaxAttempts) > math.MaxInt32) {
		return fmt.Errorf("jobs: update MaxAttempts must be between 0 and %d", math.MaxInt32)
	}
	return nil
}

// Handler is the business body of one periodic schedule.
type Handler func(ctx context.Context, win Window) error
