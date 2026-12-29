package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// QueueOption declares one bulkhead.
type QueueOption struct {
	Name       string
	MaxWorkers int
}

// DefaultQueues is the built-in isolation: short default jobs, the small
// maintenance lane and the low-concurrency catch-up lane. Eight workers plus
// one listener connection stay well inside the 80-connection budget shared with
// the gateway and teamsvc.
func DefaultQueues() []QueueOption {
	return []QueueOption{
		{Name: QueueDefault, MaxWorkers: 4},
		{Name: QueueMaintenance, MaxWorkers: 2},
		{Name: QueueCatchup, MaxWorkers: 2},
	}
}

// Options configures the subsystem. The zero value disables it (tests); the
// production wiring enables it in wire.go.
type Options struct {
	// Enabled opens the River client at Start. Off by default so unit and
	// unrelated integration tests never touch River.
	Enabled bool
	// WorkerEnabled runs the workers and the dispatcher (gatex.jobs.worker_enabled,
	// default true in production). False starts in insert-only mode, for future
	// gateway/worker replica splits.
	WorkerEnabled bool
	// ListenerDSN is the DSN of the dedicated pgx LISTEN pool (production:
	// cfg.Database.DSN()). Empty means poll-only.
	ListenerDSN string
	// PollOnly forces the poll-only driver even with a ListenerDSN (tests).
	PollOnly bool
	// ListenerPoolMaxConns is the per-client listener pool cap (default 1; the
	// driver hijacks one connection per running client, so pools must never be
	// shared between clients).
	ListenerPoolMaxConns int32
	// Queues are the bulkheads (default DefaultQueues).
	Queues []QueueOption
	// DispatcherInterval is the due-schedule scan period (default 5s).
	DispatcherInterval time.Duration
	// FetchPollInterval is River's poll fallback (default 1s).
	FetchPollInterval time.Duration
	// MaxAttempts is the attempt budget of a schedule window (default 25).
	MaxAttempts int
	// CompletedRetention, DiscardedRetention and CancelledRetention bound the
	// river_job growth.
	CompletedRetention time.Duration
	DiscardedRetention time.Duration
	CancelledRetention time.Duration
	// HardStopTimeout bounds StopAndCancel after a timed-out graceful Stop
	// (default 5s).
	HardStopTimeout time.Duration
	// Now is the clock (tests override it).
	Now func() time.Time
	// Logger is shared with River.
	Logger *slog.Logger
}

func (o *Options) defaults() {
	if len(o.Queues) == 0 {
		o.Queues = DefaultQueues()
	}
	if o.DispatcherInterval <= 0 {
		o.DispatcherInterval = DefaultDispatcherInterval
	}
	if o.FetchPollInterval <= 0 {
		o.FetchPollInterval = time.Second
	}
	if o.CompletedRetention == 0 {
		o.CompletedRetention = DefaultCompletedRetention
	}
	if o.DiscardedRetention == 0 {
		o.DiscardedRetention = DefaultDiscardedRetention
	}
	if o.CancelledRetention == 0 {
		o.CancelledRetention = DefaultCancelledRetention
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = DefaultMaxAttempts
	}
	if o.HardStopTimeout <= 0 {
		o.HardStopTimeout = 5 * time.Second
	}
	if o.ListenerPoolMaxConns <= 0 {
		o.ListenerPoolMaxConns = 1
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
}

// registeredSchedule is one declaration held in memory.
type registeredSchedule struct {
	spec    ScheduleSpec
	handler Handler
}

// Service is the container of the job subsystem: registrations, the River
// client, the schedule store and the single-leader dispatcher.
type Service struct {
	db  *sql.DB
	opt Options
	log *slog.Logger

	store *Store

	mu           sync.Mutex
	schedules    map[string]registeredSchedule
	order        []string
	kinds        map[string]struct{}
	workerAdders []func(workers *riverWorkers) error

	bridge         *bridge
	dispatcher     *dispatcher
	dispatchCtx    context.Context
	dispatchCancel context.CancelFunc
	leader         atomic.Bool
	started        atomic.Bool
	// stopping is set at the entry of Stop. Only then is a context.Canceled
	// handler error an interruption (River re-queues it without an attempt);
	// any other cancellation is an operator cancel and must be recorded.
	stopping atomic.Bool
	stopOnce sync.Once
}

// New builds the container. It does not connect; Start does.
func New(db *sql.DB, opt Options) (*Service, error) {
	opt.defaults()
	if opt.Enabled && db == nil {
		return nil, errors.New("jobs: enabled without a database")
	}
	seen := make(map[string]struct{}, len(opt.Queues))
	for _, q := range opt.Queues {
		if q.Name == "" {
			return nil, errors.New("jobs: queue name is required")
		}
		if q.MaxWorkers < 1 || q.MaxWorkers > 10000 {
			return nil, fmt.Errorf("jobs: queue %s has an invalid MaxWorkers %d", q.Name, q.MaxWorkers)
		}
		if _, dup := seen[q.Name]; dup {
			return nil, fmt.Errorf("jobs: duplicate queue %s", q.Name)
		}
		seen[q.Name] = struct{}{}
	}
	svc := &Service{
		db:        db,
		opt:       opt,
		log:       opt.Logger,
		store:     NewStore(db),
		schedules: make(map[string]registeredSchedule),
		kinds:     make(map[string]struct{}),
	}
	// An operator override must not point a schedule at a queue this deployment
	// never works; the store asks the container's bulkhead table.
	svc.store.queueRegistered = svc.queueKnown
	svc.store.now = svc.opt.Now
	return svc, nil
}

// queueKnown reports whether name is one of the configured bulkheads.
func (s *Service) queueKnown(name string) bool {
	for _, q := range s.opt.Queues {
		if q.Name == name {
			return true
		}
	}
	return false
}

// Enabled reports whether the subsystem was switched on.
func (s *Service) Enabled() bool { return s != nil && s.opt.Enabled }

// Started reports whether Start completed.
func (s *Service) Started() bool { return s != nil && s.started.Load() }

// IsDispatcherLeader reports whether this replica currently owns the schedule
// dispatcher lock (operations and tests).
func (s *Service) IsDispatcherLeader() bool { return s != nil && s.leader.Load() }

func (s *Service) setLeader(v bool) { s.leader.Store(v) }

func (s *Service) now() time.Time { return s.opt.Now() }

// Schedule declares a periodic job. IDs and payload kinds are process-wide
// unique; a duplicate refuses startup rather than silently shadowing a handler.
func (s *Service) Schedule(spec ScheduleSpec, handler Handler) error {
	if s == nil {
		return errors.New("jobs: nil service")
	}
	if err := spec.Validate(); err != nil {
		return err
	}
	if handler == nil {
		return fmt.Errorf("jobs: schedule %s has no handler", spec.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started.Load() {
		return errors.New("jobs: schedules must be declared before Start")
	}
	if _, ok := s.schedules[spec.ID]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicateSchedule, spec.ID)
	}
	s.schedules[spec.ID] = registeredSchedule{spec: spec, handler: handler}
	s.order = append(s.order, spec.ID)
	return nil
}

// Register declares a strongly typed asynchronous payload and its handler. The
// payload type stays River-free: only Payload.Kind() is required.
func Register[T Payload](s *Service, handler func(context.Context, T) error) error {
	if s == nil {
		return errors.New("jobs: nil service")
	}
	var zero T
	kind := zero.Kind()
	if kind == "" {
		return errors.New("jobs: payload kind is empty")
	}
	if handler == nil {
		return fmt.Errorf("jobs: kind %s has no handler", kind)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started.Load() {
		return errors.New("jobs: workers must be declared before Start")
	}
	if _, ok := s.kinds[kind]; ok {
		return fmt.Errorf("%w: %s", ErrDuplicateKind, kind)
	}
	s.kinds[kind] = struct{}{}
	s.workerAdders = append(s.workerAdders, typedWorkerAdder(handler))
	return nil
}

// SyncDefaults persists the declared schedules. Defaults refresh parameters of
// rows an operator has not overridden; progress (next_run_at) and overrides are
// preserved.
func (s *Service) SyncDefaults(ctx context.Context) error {
	if s == nil || !s.opt.Enabled {
		return nil
	}
	s.mu.Lock()
	specs := make([]ScheduleSpec, 0, len(s.order))
	for _, id := range s.order {
		specs = append(specs, s.schedules[id].spec)
	}
	s.mu.Unlock()

	now := s.now()
	for _, spec := range specs {
		next, anchor, err := initialWatermarks(spec, now)
		if err != nil {
			return err
		}
		if err := s.store.UpsertDefault(ctx, s.db, spec, next, anchor); err != nil {
			return err
		}
	}
	return nil
}

// Start opens the client, starts the workers (worker-enabled deployments) and
// the dispatcher. ctx must outlive the workers: pass a long-lived context, never
// a startup timeout.
func (s *Service) Start(ctx context.Context) error {
	if s == nil {
		return errors.New("jobs: nil service")
	}
	s.mu.Lock()
	if s.started.Load() {
		s.mu.Unlock()
		return nil
	}
	if !s.opt.Enabled {
		s.started.Store(true)
		s.mu.Unlock()
		return nil
	}
	// Snapshot the registrations and release the lock before building the
	// bridge: the bridge only needs copies, never the live container.
	adders := append([]func(workers *riverWorkers) error(nil), s.workerAdders...)
	hasSchedules := len(s.schedules) > 0
	s.mu.Unlock()

	b, err := newBridge(ctx, s, adders, hasSchedules)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.bridge = b
	s.dispatchCtx, s.dispatchCancel = context.WithCancel(ctx)
	s.mu.Unlock()

	if err := b.start(ctx, s.opt.WorkerEnabled); err != nil {
		_ = b.stop(ctx, false, s.opt.HardStopTimeout)
		s.mu.Lock()
		s.bridge = nil
		if s.dispatchCancel != nil {
			s.dispatchCancel()
		}
		s.mu.Unlock()
		return err
	}
	if s.opt.WorkerEnabled {
		d := newDispatcher(s)
		s.mu.Lock()
		s.dispatcher = d
		dispatchCtx := s.dispatchCtx
		s.mu.Unlock()
		d.start(dispatchCtx)
	}
	s.started.Store(true)
	return nil
}

// Stop drains the dispatcher and the workers. The caller bounds the graceful
// phase with ctx; once it expires one StopAndCancel of HardStopTimeout follows
// inside the bridge.
func (s *Service) Stop(ctx context.Context) error {
	if s == nil {
		return nil
	}
	var err error
	s.stopOnce.Do(func() {
		s.stopping.Store(true)
		s.mu.Lock()
		d := s.dispatcher
		cancel := s.dispatchCancel
		b := s.bridge
		s.mu.Unlock()
		if d != nil {
			d.stop()
		}
		if cancel != nil {
			cancel()
		}
		if b != nil {
			err = b.stop(ctx, s.opt.WorkerEnabled, s.opt.HardStopTimeout)
		}
		s.started.Store(false)
	})
	return err
}

// DispatchDue runs one dispatcher pass now (operations and tests).
func (s *Service) DispatchDue(ctx context.Context) (int, error) {
	s.mu.Lock()
	d := s.dispatcher
	s.mu.Unlock()
	if d == nil {
		return 0, ErrNotStarted
	}
	return d.dispatchDue(ctx, s.now())
}

// Enqueue inserts one asynchronous job.
func (s *Service) Enqueue(ctx context.Context, payload Payload, opts ...EnqueueOption) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	return b.insert(ctx, nil, payload, buildEnqueueOptions(opts))
}

// EnqueueTx inserts the job in the caller's native *sql.Tx, so the business
// write and the job commit or roll back together. Ent Store.WithTx transactions
// must not use this (they are *dbent.Tx); use the outbox or a native tx there.
func (s *Service) EnqueueTx(ctx context.Context, tx *sql.Tx, payload Payload, opts ...EnqueueOption) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	if tx == nil {
		return errors.New("jobs: EnqueueTx needs a transaction")
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	return b.insert(ctx, tx, payload, buildEnqueueOptions(opts))
}

func buildEnqueueOptions(opts []EnqueueOption) enqueueOptions {
	var o enqueueOptions
	for _, apply := range opts {
		apply(&o)
	}
	return o
}

// runSchedule executes the registered handler of one schedule window.
func (s *Service) runSchedule(ctx context.Context, args scheduleWindowArgs, win Window) error {
	s.mu.Lock()
	rs, ok := s.schedules[args.ScheduleID]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("jobs: schedule %s is not registered on this replica", args.ScheduleID)
	}
	return rs.handler(ctx, win)
}

// onWindowFinished records the watermark, terminal failure and dead-letter
// state of one finished window. A handler must not return context.Canceled for
// its own reasons: it means "this window was cancelled", and on an oldest-first
// chain that blocks the chain until an operator retries the window.
// For an oldest-first chain it immediately
// dispatches the next window on success, so the replay never idles a scan
// period between windows.
func (s *Service) onWindowFinished(ctx context.Context, args scheduleWindowArgs, duration time.Duration, runErr error, final bool) {
	cancelled := runErr != nil && errors.Is(runErr, context.Canceled)
	if cancelled && s.stopping.Load() {
		// Shutdown interruption: River re-queues the job without consuming an
		// attempt, so the window is not a failure and must not block a chain.
		s.log.Info("gatex.jobs: schedule window interrupted by shutdown", "schedule", args.ScheduleID, "window", args.WindowStart)
		return
	}
	if args.Manual || args.Backfill {
		// An operator TriggerNow or backfill window is an additive replay: it must
		// never move the watermarks (a later window start would poison the chain
		// watermarks) nor resume or block an oldest-first chain. River keeps its
		// state. The one exception is the frontier it occupied: if the window was
		// already dispatched, its replay is that window's run, so a success closes
		// it instead of leaving the chain waiting on a job that never ran.
		if runErr == nil {
			if err := s.store.RecordReplayCompletion(ctx, args.ScheduleID, args.WindowStart); err != nil {
				s.log.Error("gatex.jobs: record replay completion", "schedule", args.ScheduleID, "error", err)
			}
		}
		s.log.Info("gatex.jobs: replay schedule window finished", "schedule", args.ScheduleID,
			"window", args.WindowStart, "manual", args.Manual, "backfill", args.Backfill, "error", runErr)
		return
	}
	row, err := s.store.Get(ctx, args.ScheduleID)
	if err != nil {
		s.log.Error("gatex.jobs: load schedule after run", "schedule", args.ScheduleID, "error", err)
		return
	}
	if runErr == nil {
		if err := s.store.RecordSuccess(ctx, args.ScheduleID, args.WindowStart, duration); err != nil {
			s.log.Error("gatex.jobs: record window success", "schedule", args.ScheduleID, "error", err)
			return
		}
		if row.Catchup == CatchupOldestFirst {
			s.mu.Lock()
			d := s.dispatcher
			s.mu.Unlock()
			if d != nil {
				if _, err := d.dispatchRow(ctx, args.ScheduleID, s.now()); err != nil {
					s.log.Error("gatex.jobs: dispatch next oldest-first window", "schedule", args.ScheduleID, "error", err)
				}
			}
		}
		return
	}
	// A cancelled oldest-first window blocks the chain exactly like a dead
	// letter: its slot was consumed, so the next window must not run past it.
	// The operator either retries the window or the chain stays halted.
	block := (final || cancelled) && row.Catchup == CatchupOldestFirst
	if err := s.store.RecordFailure(ctx, args.ScheduleID, runErr.Error(), duration, block); err != nil {
		s.log.Error("gatex.jobs: record window failure", "schedule", args.ScheduleID, "error", err)
	}
	if final {
		s.log.Error("gatex.jobs: schedule window dead-lettered",
			"schedule", args.ScheduleID, "kind", args.JobKind, "window", args.WindowStart, "error", runErr)
	}
	if block {
		s.log.Error("gatex.jobs: oldest-first chain blocked until an operator retries the window",
			"schedule", args.ScheduleID, "window", args.WindowStart)
	}
}
