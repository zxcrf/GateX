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
	ScheduleID     string    `json:"schedule_id"`
	JobKind        string    `json:"job_kind"`
	WindowStart    time.Time `json:"window_start"`
	WindowEnd      time.Time `json:"window_end"`
	TimeoutSeconds int       `json:"timeout_seconds"`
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
			w.svc.onWindowFinished(context.WithoutCancel(ctx), args, time.Since(started), fmt.Errorf("panic: %v", p), final)
			panic(p)
		}
		w.svc.onWindowFinished(context.WithoutCancel(ctx), args, time.Since(started), err, final)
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
		opts.UniqueOpts = river.UniqueOpts{ByArgs: true, ByPeriod: o.UniquePeriod}
	}
	return opts
}

// insertScheduleWindowsTx inserts the windows of one schedule inside the
// dispatcher transaction. The unique key (schedule_id, window_start) makes a
// re-dispatch of the same window a no-op instead of a duplicate.
func (b *bridge) insertScheduleWindowsTx(ctx context.Context, tx *sql.Tx, spec ScheduleSpec, windows []dispatchWindow) (int, error) {
	if len(windows) == 0 {
		return 0, nil
	}
	params := make([]river.InsertManyParams, 0, len(windows))
	for _, w := range windows {
		params = append(params, river.InsertManyParams{
			Args: scheduleWindowArgs{
				ScheduleID:     spec.ID,
				JobKind:        spec.Kind,
				WindowStart:    w.Window.Start.UTC(),
				WindowEnd:      w.Window.End.UTC(),
				TimeoutSeconds: int(spec.Timeout / time.Second),
			},
			InsertOpts: &river.InsertOpts{
				Queue:       w.Queue,
				Priority:    w.Priority,
				MaxAttempts: b.svc.opt.MaxAttempts,
				UniqueOpts:  river.UniqueOpts{ByArgs: true},
			},
		})
	}
	results, err := b.client.InsertManyTx(ctx, tx, params)
	if err != nil {
		return 0, fmt.Errorf("jobs: insert schedule windows: %w", err)
	}
	inserted := 0
	for _, res := range results {
		if res != nil && !res.UniqueSkippedAsDuplicate {
			inserted++
		}
	}
	return inserted, nil
}

// ---- operation surface ----

func (b *bridge) listQueues(ctx context.Context) []QueueInfo {
	opt := b.svc.opt
	paused := map[string]bool{}
	rows, err := b.svc.db.QueryContext(ctx, `SELECT name, paused_at FROM river_queue`)
	if err == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			var pausedAt sql.NullTime
			if err := rows.Scan(&name, &pausedAt); err == nil {
				paused[name] = pausedAt.Valid
			}
		}
	}
	out := make([]QueueInfo, 0, len(opt.Queues))
	for _, q := range opt.Queues {
		out = append(out, QueueInfo{Name: q.Name, MaxWorkers: q.MaxWorkers, Paused: paused[q.Name]})
	}
	return out
}

func (b *bridge) listJobs(ctx context.Context, filter JobFilter) ([]JobInfo, error) {
	params := river.NewJobListParams().First(int(filter.Limit))
	if len(filter.Queues) > 0 {
		params = params.Queues(filter.Queues...)
	}
	if len(filter.Kinds) > 0 {
		params = params.Kinds(filter.Kinds...)
	}
	if len(filter.States) > 0 {
		states := make([]rivertype.JobState, 0, len(filter.States))
		for _, state := range filter.States {
			states = append(states, rivertype.JobState(state))
		}
		params = params.States(states...)
	}
	res, err := b.client.JobList(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("jobs: list jobs: %w", err)
	}
	out := make([]JobInfo, 0, len(res.Jobs))
	for _, job := range res.Jobs {
		info := JobInfo{
			ID: job.ID, Kind: job.Kind, Queue: job.Queue, State: string(job.State),
			Priority: int(job.Priority), Attempt: job.Attempt, MaxAttempts: job.MaxAttempts,
			CreatedAt: job.CreatedAt, ScheduledAt: job.ScheduledAt, FinalizedAt: job.FinalizedAt,
			EncodedArgs: job.EncodedArgs,
		}
		for _, attempt := range job.Errors {
			info.Errors = append(info.Errors, attempt.Error)
		}
		out = append(out, info)
	}
	return out, nil
}

// scheduleJobs finds the latest job of one schedule (by encoded arguments), for
// operator retry of a dead letter.
func (b *bridge) scheduleJobs(ctx context.Context, scheduleID string, states []string, limit int) ([]rivertype.JobRow, error) {
	params := river.NewJobListParams().Kinds(KindScheduleWindow).First(limit)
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
	var out []rivertype.JobRow
	for _, job := range res.Jobs {
		var args scheduleWindowArgs
		if err := json.Unmarshal(job.EncodedArgs, &args); err != nil || args.ScheduleID != scheduleID {
			continue
		}
		out = append(out, *job)
	}
	return out, nil
}

// JobFilter narrows ListJobs.
type JobFilter struct {
	Queues []string
	Kinds  []string
	States []string
	Limit  int
}

func (b *bridge) retryJob(ctx context.Context, id int64) error {
	if _, err := b.client.JobRetry(ctx, id); err != nil {
		return fmt.Errorf("jobs: retry job %d: %w", id, err)
	}
	return nil
}

func (b *bridge) cancelJob(ctx context.Context, id int64) error {
	if _, err := b.client.JobCancel(ctx, id); err != nil {
		return fmt.Errorf("jobs: cancel job %d: %w", id, err)
	}
	return nil
}

func (b *bridge) pauseQueue(ctx context.Context, name string) error {
	if err := b.client.QueuePause(ctx, name, nil); err != nil {
		return fmt.Errorf("jobs: pause queue %s: %w", name, err)
	}
	return nil
}

func (b *bridge) resumeQueue(ctx context.Context, name string) error {
	if err := b.client.QueueResume(ctx, name, nil); err != nil {
		return fmt.Errorf("jobs: resume queue %s: %w", name, err)
	}
	return nil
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
