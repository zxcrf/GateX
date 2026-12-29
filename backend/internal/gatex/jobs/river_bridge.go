package jobs

// This is the only file allowed to import River. Everything River-specific —
// driver selection, worker types, unique options, retention, events — is
// confined here so a River upgrade touches one file.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverdatabasesql"
	"github.com/riverqueue/river/rivertype"
)

// scheduleWindowArgs is the stable envelope of every dispatched schedule
// window. The business kind travels inside the arguments so schedule renames
// never need a River kind migration.
type scheduleWindowArgs struct {
	// ScheduleID and WindowStart are the window's identity and the only fields
	// tagged river:"unique": they form the (schedule_id, window_start) unique
	// key, so changing the timeout, the display kind or the replay flags can
	// never fork the dedupe hash of an already dispatched window.
	ScheduleID     string    `json:"schedule_id" river:"unique"`
	JobKind        string    `json:"job_kind"`
	WindowStart    time.Time `json:"window_start" river:"unique"`
	WindowEnd      time.Time `json:"window_end"`
	TimeoutSeconds int       `json:"timeout_seconds"`
	// Manual marks an operator TriggerNow run: it is an additive replay that
	// must never move the schedule watermarks or resume an oldest-first chain.
	Manual bool `json:"manual,omitempty"`
	// Backfill marks an operator Backfill window. It is a replay of the same
	// kind: a completed, failed, cancelled or dead-lettered backfill window
	// never moves a watermark and never blocks an oldest-first chain, because
	// it says nothing about where the schedule really stands.
	Backfill bool `json:"backfill,omitempty"`
}

// Kind implements Payload.
func (scheduleWindowArgs) Kind() string { return KindScheduleWindow }

// scheduleWorker runs one schedule window through its registered handler and
// records the watermark, terminal failure and dead-letter state.
type scheduleWorker struct {
	river.WorkerDefaults[scheduleWindowArgs]
	svc *Service
}

func (w *scheduleWorker) Timeout(job *river.Job[scheduleWindowArgs]) time.Duration {
	if secs := job.Args.TimeoutSeconds; secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return DefaultTimeout
}

func (w *scheduleWorker) Work(ctx context.Context, job *river.Job[scheduleWindowArgs]) (err error) {
	args := job.Args
	win := Window{Start: args.WindowStart, End: args.WindowEnd}
	final := job.Attempt >= job.MaxAttempts
	started := w.svc.now()
	defer func() {
		if p := recover(); p != nil {
			w.svc.onWindowFinished(context.WithoutCancel(ctx), args, w.svc.now().Sub(started), fmt.Errorf("panic: %v", p), final)
			panic(p)
		}
		w.svc.onWindowFinished(context.WithoutCancel(ctx), args, w.svc.now().Sub(started), err, final)
	}()
	return w.svc.runSchedule(ctx, args, win)
}

// riverWorkers aliases River's worker bundle so service.go never imports River.
type riverWorkers = river.Workers

// typedWorkerAdder returns a registration closure for a typed business worker.
func typedWorkerAdder[T Payload](fn func(context.Context, T) error) func(workers *riverWorkers) error {
	return func(workers *riverWorkers) error {
		if err := river.AddWorkerSafely(workers, &typedWorker[T]{fn: fn}); err != nil {
			return fmt.Errorf("jobs: register worker: %w", err)
		}
		return nil
	}
}

// typedWorker adapts a typed business handler to River.
type typedWorker[T interface {
	Payload
	river.JobArgs
}] struct {
	river.WorkerDefaults[T]
	fn func(context.Context, T) error
}

func (w *typedWorker[T]) Work(ctx context.Context, job *river.Job[T]) error {
	return w.fn(ctx, job.Args)
}

// bridge owns the River client and its dedicated listener pool.
type bridge struct {
	svc        *Service
	client     *river.Client[*sql.Tx]
	listener   *pgxpool.Pool
	cancelSub  func()
	hasWorkers bool
}

func newBridge(ctx context.Context, svc *Service, adders []func(workers *riverWorkers) error, hasSchedules bool) (*bridge, error) {
	b := &bridge{svc: svc}
	workers := river.NewWorkers()
	for _, add := range adders {
		if err := add(workers); err != nil {
			return nil, err
		}
	}
	if hasSchedules {
		if err := river.AddWorkerSafely(workers, &scheduleWorker{svc: svc}); err != nil {
			return nil, fmt.Errorf("jobs: register schedule worker: %w", err)
		}
	}
	hasWorkers := len(adders) > 0 || hasSchedules
	b.hasWorkers = hasWorkers

	opt := svc.opt
	queues := make(map[string]river.QueueConfig, len(opt.Queues))
	for _, q := range opt.Queues {
		queues[q.Name] = river.QueueConfig{MaxWorkers: q.MaxWorkers}
	}
	// River rejects a poll interval shorter than the cooldown; tests shorten
	// the poll to observe NOTIFY, so derive a valid cooldown from it.
	fetchCooldown := 100 * time.Millisecond
	if opt.FetchPollInterval > 0 && opt.FetchPollInterval <= fetchCooldown {
		fetchCooldown = opt.FetchPollInterval / 2
	}
	cfg := &river.Config{
		Queues:                      queues,
		Workers:                     workers,
		CompletedJobRetentionPeriod: opt.CompletedRetention,
		DiscardedJobRetentionPeriod: opt.DiscardedRetention,
		CancelledJobRetentionPeriod: opt.CancelledRetention,
		FetchPollInterval:           opt.FetchPollInterval,
		FetchCooldown:               fetchCooldown,
		// Insert-only replicas (worker_enabled=false, or a process with no
		// registrations yet) enqueue kinds their own bundle deliberately
		// lacks; a worker replica validates them.
		SkipUnknownJobCheck: !opt.WorkerEnabled || !hasWorkers,
		Logger:              svc.log,
		ErrorHandler:        &alertErrorHandler{log: svc.log},
	}

	driver := riverdatabasesql.New(svc.db)
	if opt.ListenerDSN != "" && !opt.PollOnly {
		poolCfg, err := pgxpool.ParseConfig(opt.ListenerDSN)
		if err != nil {
			return nil, fmt.Errorf("jobs: parse listener DSN: %w", err)
		}
		poolCfg.MinConns = 0
		poolCfg.MaxConns = opt.ListenerPoolMaxConns
		listener, err := pgxpool.NewWithConfig(ctx, poolCfg)
		if err != nil {
			return nil, fmt.Errorf("jobs: listener pool: %w", err)
		}
		pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		pingErr := listener.Ping(pingCtx)
		cancel()
		if pingErr != nil {
			listener.Close()
			return nil, fmt.Errorf("jobs: listener pool is not usable: %w", pingErr)
		}
		b.listener = listener
		driver = riverdatabasesql.NewWithPgxListener(svc.db, listener)
	}

	client, err := river.NewClient(driver, cfg)
	if err != nil {
		b.closeListener()
		return nil, fmt.Errorf("jobs: river client: %w", err)
	}
	b.client = client
	return b, nil
}

func (b *bridge) closeListener() {
	if b.listener != nil {
		b.listener.Close()
		b.listener = nil
	}
}

// start starts workers when the deployment runs them (worker_enabled).
func (b *bridge) start(ctx context.Context, workerEnabled bool) error {
	if !workerEnabled {
		b.svc.log.Info("gatex.jobs: insert-only mode (worker disabled)")
		return nil
	}
	if !b.hasWorkers {
		// No registrations yet (the registration table is filled by the
		// consuming slices); the dispatcher still runs, and River refuses a
		// client with an empty worker bundle, so do not start it.
		b.svc.log.Info("gatex.jobs: no workers registered yet; dispatcher-only mode")
		return nil
	}
	if err := b.client.Start(ctx); err != nil {
		return fmt.Errorf("jobs: start river client: %w", err)
	}
	b.subscribe()
	return nil
}

// subscribe emits structured alerts for failed attempts and dead letters.
func (b *bridge) subscribe() {
	events, cancel := b.client.Subscribe(river.EventKindJobFailed)
	b.cancelSub = cancel
	go func() {
		for ev := range events {
			if ev.Job == nil {
				continue
			}
			job := ev.Job
			deadLetter := job.State == rivertype.JobStateDiscarded
			level := slog.LevelWarn
			msg := "gatex.jobs: job attempt failed"
			if deadLetter {
				level = slog.LevelError
				msg = "gatex.jobs: job exhausted its attempts (dead letter)"
			}
			b.svc.log.Log(context.Background(), level, msg,
				"job_id", job.ID, "kind", job.Kind, "queue", job.Queue,
				"attempt", job.Attempt, "max_attempts", job.MaxAttempts, "state", string(job.State))
		}
	}()
}

// stop drains in two phases: graceful Stop bounded by ctx, then StopAndCancel.
func (b *bridge) stop(ctx context.Context, workerEnabled bool, cancelTimeout time.Duration) error {
	if b.cancelSub != nil {
		b.cancelSub()
		b.cancelSub = nil
	}
	var err error
	if workerEnabled && b.client != nil {
		err = b.client.Stop(ctx)
		if err != nil {
			// A timeout is the expected signal to escalate to the hard stop; other
			// errors are reported after the listener is released.
			b.svc.log.Warn("gatex.jobs: graceful stop did not finish in time; cancelling in-flight jobs", "error", err)
			hardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelTimeout)
			hardErr := b.client.StopAndCancel(hardCtx)
			cancel()
			if hardErr != nil {
				b.svc.log.Warn("gatex.jobs: hard stop", "error", hardErr)
				err = hardErr
			} else {
				err = nil
			}
		}
	}
	b.closeListener()
	return err
}

// insert enqueues one payload, optionally inside a caller transaction.
func (b *bridge) insert(ctx context.Context, tx *sql.Tx, payload Payload, o enqueueOptions) error {
	args, ok := payload.(river.JobArgs)
	if !ok {
		return errors.New("jobs: payload does not satisfy the River job args shape")
	}
	opts := b.insertOpts(o)
	var err error
	if tx != nil {
		_, err = b.client.InsertTx(ctx, tx, args, opts)
	} else {
		_, err = b.client.Insert(ctx, args, opts)
	}
	if err != nil {
		return fmt.Errorf("jobs: enqueue %s: %w", payload.Kind(), err)
	}
	return nil
}

func (b *bridge) insertOpts(o enqueueOptions) *river.InsertOpts {
	opts := &river.InsertOpts{
		Queue:       o.Queue,
		Priority:    o.Priority,
		MaxAttempts: o.MaxAttempts,
		ScheduledAt: o.ScheduledAt,
		Tags:        o.Tags,
	}
	if opts.Queue == "" {
		opts.Queue = QueueDefault
	}
	if opts.Priority == 0 {
		opts.Priority = 2
	}
	if opts.MaxAttempts == 0 {
		opts.MaxAttempts = b.svc.opt.MaxAttempts
	}
	if o.Unique {
		// A period bucket keeps River's default unique states (which include
		// completed, the whole point of "at most once per period"). Period 0
		// dedupes live jobs only, so a finished job never blocks the next
		// enqueue of the same payload.
		if o.UniquePeriod > 0 {
			opts.UniqueOpts = river.UniqueOpts{ByArgs: true, ByPeriod: o.UniquePeriod}
		} else {
			opts.UniqueOpts = liveUnique()
		}
	}
	return opts
}

// liveJobStates are the River states in which a job is still going to run, or is
// running right now. Dedupe over exactly these states (never over completed,
// cancelled or discarded) is what "one live job per key" means.
func liveJobStates() []rivertype.JobState {
	return []rivertype.JobState{
		rivertype.JobStateAvailable,
		rivertype.JobStatePending,
		rivertype.JobStateRetryable,
		rivertype.JobStateRunning,
		rivertype.JobStateScheduled,
	}
}

// liveUnique is the unique configuration of a live-only dedupe. River's default
// states also contain completed, which would silently swallow a re-dispatch of a
// window that already ran (backfill and manual trigger both rely on re-running).
func liveUnique() river.UniqueOpts {
	return river.UniqueOpts{ByArgs: true, ByState: liveJobStates()}
}

// windowOrigin says why a window was inserted. Only a naturally dispatched
// window is a schedule advance; the two replay origins must leave the
// watermarks and the oldest-first chain alone.
type windowOrigin int

const (
	// originScheduled is a window the dispatcher dispatched on its own cadence.
	originScheduled windowOrigin = iota
	// originManual is an operator TriggerNow run.
	originManual
	// originBackfill is an operator Backfill range replay.
	originBackfill
)

// scheduleWindowBatchSize bounds one InsertManyTx call, so a large backfill
// never builds a single enormous statement or forks one huge INSERT on a
// replica. The transaction still covers the whole range.
const scheduleWindowBatchSize = 500

// insertScheduleWindowsTx inserts the windows of one schedule inside the
// dispatcher transaction. The unique key (schedule_id, window_start) makes a
// re-dispatch of the same window a no-op instead of a duplicate while a job for
// it is still live; a window that already completed can be dispatched again on
// purpose (backfill and manual replay both rely on that).
func (b *bridge) insertScheduleWindowsTx(ctx context.Context, tx *sql.Tx, spec ScheduleSpec, windows []dispatchWindow, origin windowOrigin) (int, error) {
	if len(windows) == 0 {
		return 0, nil
	}
	// A schedule's own attempt budget wins over the deployment default; 0 means
	// "not set", exactly like Options.MaxAttempts.
	attempts := spec.MaxAttempts
	if attempts <= 0 {
		attempts = b.svc.opt.MaxAttempts
	}
	inserted := 0
	for start := 0; start < len(windows); start += scheduleWindowBatchSize {
		batch := windows[start:min(start+scheduleWindowBatchSize, len(windows))]
		params := make([]river.InsertManyParams, 0, len(batch))
		for _, w := range batch {
			opts := &river.InsertOpts{
				Queue:       w.Queue,
				Priority:    w.Priority,
				MaxAttempts: attempts,
				Tags:        []string{ScheduleTag(spec.ID)},
				UniqueOpts:  liveUnique(),
			}
			if !w.ScheduledAt.IsZero() {
				opts.ScheduledAt = w.ScheduledAt
			}
			params = append(params, river.InsertManyParams{
				Args: scheduleWindowArgs{
					ScheduleID:     spec.ID,
					JobKind:        spec.Kind,
					WindowStart:    w.Window.Start.UTC(),
					WindowEnd:      w.Window.End.UTC(),
					TimeoutSeconds: int(spec.Timeout / time.Second),
					Manual:         origin == originManual,
					Backfill:       origin == originBackfill,
				},
				InsertOpts: opts,
			})
		}
		results, err := b.client.InsertManyTx(ctx, tx, params)
		if err != nil {
			return 0, fmt.Errorf("jobs: insert schedule windows: %w", err)
		}
		for _, res := range results {
			if res != nil && !res.UniqueSkippedAsDuplicate {
				inserted++
			}
		}
	}
	return inserted, nil
}

// ---- operation surface ----

// listQueues reports the configured bulkheads with their pause state and the
// per-state job counts of the queue. The configured set is the truth: a
// river_queue row left behind by a retired queue is not reported.
func (b *bridge) listQueues(ctx context.Context) ([]QueueInfo, error) {
	out := make([]QueueInfo, 0, len(b.svc.opt.Queues))
	index := make(map[string]int, len(b.svc.opt.Queues))
	for _, q := range b.svc.opt.Queues {
		index[q.Name] = len(out)
		out = append(out, QueueInfo{Name: q.Name, MaxWorkers: q.MaxWorkers, StateCounts: map[string]int64{}})
	}
	pausedRows, err := b.svc.db.QueryContext(ctx, `SELECT name, paused_at FROM river_queue`)
	if err != nil {
		return nil, fmt.Errorf("jobs: list queues: %w", err)
	}
	for pausedRows.Next() {
		var (
			name     string
			pausedAt sql.NullTime
		)
		if err := pausedRows.Scan(&name, &pausedAt); err != nil {
			_ = pausedRows.Close()
			return nil, fmt.Errorf("jobs: scan queue: %w", err)
		}
		i, ok := index[name]
		if !ok {
			continue
		}
		if pausedAt.Valid {
			at := pausedAt.Time
			out[i].Paused = true
			out[i].PausedAt = &at
		}
	}
	if err := pausedRows.Err(); err != nil {
		_ = pausedRows.Close()
		return nil, fmt.Errorf("jobs: list queues: %w", err)
	}
	if err := pausedRows.Close(); err != nil {
		return nil, fmt.Errorf("jobs: close queue rows: %w", err)
	}

	countRows, err := b.svc.db.QueryContext(ctx, `SELECT queue, state, COUNT(*) FROM river_job GROUP BY queue, state`)
	if err != nil {
		return nil, fmt.Errorf("jobs: count queue jobs: %w", err)
	}
	for countRows.Next() {
		var (
			queue, state string
			count        int64
		)
		if err := countRows.Scan(&queue, &state, &count); err != nil {
			_ = countRows.Close()
			return nil, fmt.Errorf("jobs: scan queue count: %w", err)
		}
		if i, ok := index[queue]; ok {
			out[i].StateCounts[state] = count
		}
	}
	if err := countRows.Err(); err != nil {
		_ = countRows.Close()
		return nil, fmt.Errorf("jobs: count queue jobs: %w", err)
	}
	if err := countRows.Close(); err != nil {
		return nil, fmt.Errorf("jobs: close queue count rows: %w", err)
	}
	return out, nil
}

// listJobs returns one page of River jobs. The cursor is opaque and round-trips
// through JobPage.NextCursor / JobFilter.After.
func (b *bridge) listJobs(ctx context.Context, filter JobFilter) (JobPage, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultJobListLimit
	}
	params := river.NewJobListParams().First(limit)
	if len(filter.Queues) > 0 {
		params = params.Queues(filter.Queues...)
	}
	if len(filter.Kinds) > 0 {
		params = params.Kinds(filter.Kinds...)
	}
	if len(filter.Tags) > 0 {
		params = params.TagsAll(filter.Tags...)
	}
	if len(filter.States) > 0 {
		states := make([]rivertype.JobState, 0, len(filter.States))
		for _, state := range filter.States {
			states = append(states, rivertype.JobState(state))
		}
		params = params.States(states...)
	}
	if filter.After != "" {
		var cursor river.JobListCursor
		if err := cursor.UnmarshalText([]byte(filter.After)); err != nil {
			return JobPage{}, fmt.Errorf("%w: decode job list cursor: %v", ErrInvalidArgument, err)
		}
		params = params.After(&cursor)
	}
	res, err := b.client.JobList(ctx, params)
	if err != nil {
		return JobPage{}, fmt.Errorf("jobs: list jobs: %w", err)
	}
	page := JobPage{Jobs: make([]JobInfo, 0, len(res.Jobs))}
	for _, job := range res.Jobs {
		info := JobInfo{
			ID: job.ID, Kind: job.Kind, Queue: job.Queue, State: string(job.State),
			Priority: int(job.Priority), Attempt: job.Attempt, MaxAttempts: job.MaxAttempts,
			CreatedAt: job.CreatedAt, ScheduledAt: job.ScheduledAt, FinalizedAt: job.FinalizedAt,
			EncodedArgs: job.EncodedArgs, Tags: job.Tags, Unique: len(job.UniqueKey) > 0,
		}
		for _, attempt := range job.Errors {
			info.Errors = append(info.Errors, attempt.Error)
			info.AttemptErrors = append(info.AttemptErrors, JobAttemptError{
				Attempt: attempt.Attempt, At: attempt.At, Error: attempt.Error,
			})
		}
		// Only a schedule window's own envelope is surfaced: any other kind
		// keeps its payload private and reports no window.
		if job.Kind == KindScheduleWindow {
			var args scheduleWindowArgs
			if err := json.Unmarshal(job.EncodedArgs, &args); err == nil && args.ScheduleID != "" {
				info.Window = &ScheduleWindowSummary{
					ScheduleID: args.ScheduleID, JobKind: args.JobKind,
					Start: args.WindowStart, End: args.WindowEnd, Manual: args.Manual,
					Backfill: args.Backfill,
				}
			}
		}
		page.Jobs = append(page.Jobs, info)
	}
	// River always returns a cursor for a non-empty page, so only hand one out
	// when the page was actually filled: an empty NextCursor means "last page"
	// and saves the caller a trailing empty request.
	if res.LastCursor != nil && len(res.Jobs) >= limit {
		text, err := res.LastCursor.MarshalText()
		if err != nil {
			return JobPage{}, fmt.Errorf("jobs: encode job list cursor: %w", err)
		}
		page.NextCursor = string(text)
	}
	return page, nil
}

// scheduleJobs lists the jobs of one schedule in the given states, for operator
// retry of a dead letter. The schedule tag narrows the query in Postgres, so a
// neighbouring schedule's dead letters can never crowd this one's out of the
// page.
func (b *bridge) scheduleJobs(ctx context.Context, scheduleID string, states []string, limit int) ([]rivertype.JobRow, error) {
	params := river.NewJobListParams().Kinds(KindScheduleWindow).TagsAll(ScheduleTag(scheduleID)).First(limit)
	if len(states) > 0 {
		converted := make([]rivertype.JobState, 0, len(states))
		for _, state := range states {
			converted = append(converted, rivertype.JobState(state))
		}
		params = params.States(converted...)
	}
	res, err := b.client.JobList(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("jobs: list schedule jobs: %w", err)
	}
	out := make([]rivertype.JobRow, 0, len(res.Jobs))
	for _, job := range res.Jobs {
		var args scheduleWindowArgs
		if err := json.Unmarshal(job.EncodedArgs, &args); err != nil || args.ScheduleID != scheduleID {
			continue
		}
		out = append(out, *job)
	}
	return out, nil
}

// windowJob returns the River state of one job plus the schedule window it
// carries; ok is false for a job of another kind. Operations use it to tell a
// window that never ran from one that is still running.
func (b *bridge) windowJob(ctx context.Context, id int64) (scheduleWindowArgs, string, bool, error) {
	var args scheduleWindowArgs
	job, err := b.client.JobGet(ctx, id)
	if err != nil {
		return args, "", false, jobGetError(err, id)
	}
	state := string(job.State)
	if job.Kind != KindScheduleWindow {
		return args, state, false, nil
	}
	if err := json.Unmarshal(job.EncodedArgs, &args); err != nil {
		return args, state, false, fmt.Errorf("jobs: decode job %d arguments: %w", id, err)
	}
	return args, state, true, nil
}

// retryJob makes the job available again and reports the state it ended up in.
// River leaves a running job untouched (its cancellation is not final yet) and
// still returns a row, so the caller has to inspect the state instead of
// assuming the retry took effect.
func (b *bridge) retryJob(ctx context.Context, id int64) (string, error) {
	job, err := b.client.JobRetry(ctx, id)
	if err != nil {
		return "", jobGetError(fmt.Errorf("jobs: retry job %d: %w", id, err), id)
	}
	return string(job.State), nil
}

func (b *bridge) cancelJob(ctx context.Context, id int64) error {
	if _, err := b.client.JobCancel(ctx, id); err != nil {
		return jobGetError(fmt.Errorf("jobs: cancel job %d: %w", id, err), id)
	}
	return nil
}

// jobGetError reports a missing River job as ErrJobNotFound so the operation
// surface can answer 404 instead of a generic failure.
func jobGetError(err error, id int64) error {
	if errors.Is(err, rivertype.ErrNotFound) {
		return fmt.Errorf("%w: job %d", ErrJobNotFound, id)
	}
	return err
}

func (b *bridge) pauseQueue(ctx context.Context, name string) error {
	if err := b.client.QueuePause(ctx, name, nil); err != nil {
		return queueOpError(fmt.Errorf("jobs: pause queue %s: %w", name, err))
	}
	return nil
}

func (b *bridge) resumeQueue(ctx context.Context, name string) error {
	if err := b.client.QueueResume(ctx, name, nil); err != nil {
		return queueOpError(fmt.Errorf("jobs: resume queue %s: %w", name, err))
	}
	return nil
}

// queueOpError reports a bulkhead River has no row for as "not started": the
// client only creates river_queue rows when it starts its workers, so pausing a
// bulkhead on an insert-only replica (or before any client started) is a 503,
// not a 500.
func queueOpError(err error) error {
	if errors.Is(err, rivertype.ErrNotFound) {
		return fmt.Errorf("%w: the queue has not been created yet", ErrNotStarted)
	}
	return err
}

// alertErrorHandler turns every failed attempt and panic into one structured
// log line (the event subscription adds the dead-letter alert).
type alertErrorHandler struct{ log *slog.Logger }

func (h *alertErrorHandler) HandleError(_ context.Context, job *rivertype.JobRow, err error) *river.ErrorHandlerResult {
	h.log.Warn("gatex.jobs: error handler", "job_id", job.ID, "kind", job.Kind, "attempt", job.Attempt, "error", err)
	return &river.ErrorHandlerResult{}
}

func (h *alertErrorHandler) HandlePanic(_ context.Context, job *rivertype.JobRow, panicVal any, trace string) *river.ErrorHandlerResult {
	h.log.Error("gatex.jobs: job panicked", "job_id", job.ID, "kind", job.Kind, "panic", panicVal)
	_ = trace
	return &river.ErrorHandlerResult{}
}
