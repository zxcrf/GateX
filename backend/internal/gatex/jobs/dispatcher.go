package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// dispatcherAdvisoryLockID is the session lock the single dispatcher leader
// holds. It is one above migrationsAdvisoryLockID's sibling range by
// construction (any stable, unused int64 works).
const dispatcherAdvisoryLockID int64 = 694208311321144028

// lockProbeTimeout bounds the per-tick health check of the lock connection. It
// is short so a dead connection costs one scan period, not a stalled loop.
const lockProbeTimeout = 3 * time.Second

// dispatchWindow is one window to insert, with its bulkhead and priority.
type dispatchWindow struct {
	Window   Window
	Queue    string
	Priority int
	// ScheduledAt orders one insertion deterministically (zero = right now): a
	// backfill gives its windows microsecond increments so the catch-up queue
	// consumes them in the order the operator asked for.
	ScheduledAt time.Time
}

// dispatchPlan is the pure outcome of applying a catch-up policy to one
// schedule row at one instant.
type dispatchPlan struct {
	Windows   []dispatchWindow
	NextRunAt time.Time
	// NextWindowStart is the closed-mode anchor after this dispatch: the start of
	// the next window still to close. Nil in forward mode, where NextRunAt already
	// is the boundary.
	NextWindowStart *time.Time
	Warning         string
	Wait            bool
}

// inFlight reports whether a window of an oldest-first chain has been
// dispatched but not completed yet.
func (r scheduleRow) inFlight() bool {
	if r.LastDispatched == nil {
		return false
	}
	return r.LastCompleted == nil || r.LastDispatched.After(*r.LastCompleted)
}

// spec reconstructs the declared schedule from its stored row.
func (r scheduleRow) spec() ScheduleSpec {
	spec := ScheduleSpec{
		ID:                r.ID,
		Kind:              r.Kind,
		Queue:             r.Queue,
		Cron:              r.Cron,
		Timezone:          r.Timezone,
		Catchup:           r.Catchup,
		MisfireGrace:      r.MisfireGrace,
		MaxCatchupWindows: r.MaxCatchupWindows,
		MaxCatchupAge:     r.MaxCatchupAge,
		Timeout:           r.Timeout,
		WindowMode:        r.WindowMode,
		WindowDelay:       r.WindowDelay,
		MaxAttempts:       r.MaxAttempts,
		Disabled:          !r.Enabled,
	}
	if r.ScheduleType == ScheduleInterval {
		spec.Every = r.Interval
	}
	return spec
}

// planDispatch decides which windows to insert for one row. It is pure so the
// four catch-up policies are unit-testable without PostgreSQL.
func planDispatch(row scheduleRow, now time.Time) (dispatchPlan, error) {
	plan := dispatchPlan{NextRunAt: row.NextRunAt}
	spec := row.spec()
	if spec.Disabled || row.NextRunAt.IsZero() {
		return plan, nil
	}
	cad, err := newCadence(spec)
	if err != nil {
		return plan, err
	}
	// Only an oldest-first chain must wait for its single in-flight window;
	// skipping a dead letter would silently lose that window.
	if spec.Catchup == CatchupOldestFirst && (row.LastStatus == "blocked" || row.inFlight()) {
		plan.Wait = true
		return plan, nil
	}

	if spec.WindowMode == WindowModeClosed {
		return planClosedDispatch(row, spec, cad, now), nil
	}

	keep := 1
	if spec.Catchup == CatchupNewestFirst {
		keep = spec.MaxCatchupWindows
	}
	due := cad.collect(row.NextRunAt, now, keep)
	if due.Total == 0 {
		return plan, nil
	}

	switch spec.Catchup {
	case CatchupSkip:
		// The grace window belongs to the newest due window: a replica that
		// comes back inside it must still run that window, even when the older
		// missed ones are long past their grace ("skip" drops those by
		// definition).
		if now.Sub(due.Last.Start) > spec.MisfireGrace {
			plan.NextRunAt = cad.firstStartAfter(now, row.NextRunAt)
			return plan, nil
		}
		plan.Windows = []dispatchWindow{{Window: due.Last, Queue: spec.Queue, Priority: 1}}
		plan.NextRunAt = due.Last.End

	case CatchupLatestOnly:
		plan.Windows = []dispatchWindow{{Window: due.Last, Queue: spec.Queue, Priority: 1}}
		plan.NextRunAt = due.Last.End

	case CatchupNewestFirst:
		plan.Windows = make([]dispatchWindow, 0, len(due.Newest))
		for i := len(due.Newest) - 1; i >= 0; i-- {
			win := due.Newest[i]
			queue, priority := QueueCatchup, 4
			if i == len(due.Newest)-1 {
				queue, priority = spec.Queue, 1
			}
			plan.Windows = append(plan.Windows, dispatchWindow{Window: win, Queue: queue, Priority: priority})
		}
		if due.Total > len(due.Newest) {
			plan.Warning = fmt.Sprintf("catch-up gap: %d older windows were not dispatched (max_catchup_windows=%d)",
				due.Total-len(due.Newest), spec.MaxCatchupWindows)
		}
		plan.NextRunAt = due.Last.End

	case CatchupOldestFirst:
		// Age out only the stale prefix of the backlog: the windows that are
		// still fresh must be replayed, not discarded with it.
		candidate, aged, ok := cad.oldestWithinAge(row.NextRunAt, now, spec.MaxCatchupAge)
		if aged.Count > 0 {
			plan.Warning = fmt.Sprintf("catch-up age: %d window(s) %s..%s were older than max_catchup_age=%s and were skipped",
				aged.Count, aged.From.Start.Format(time.RFC3339), aged.To.Start.Format(time.RFC3339), spec.MaxCatchupAge)
		}
		if !ok {
			// Every due window aged out (a backlog deeper than the walk cap):
			// dispatch nothing and wait for the next natural trigger.
			plan.NextRunAt = cad.firstStartAfter(now, row.NextRunAt)
			return plan, nil
		}
		plan.Windows = []dispatchWindow{{Window: candidate, Queue: spec.Queue, Priority: 1}}
		plan.NextRunAt = candidate.End

	default:
		return plan, errors.New("jobs: unknown catchup policy " + string(spec.Catchup))
	}
	return plan, nil
}

// maxClosedDispatchWindows bounds one closed-mode pass. Every window it picks is
// already closed and due, so the cap only stops a long downtime from materializing
// a week of them in one transaction; whatever is left stays due for the next scan.
const maxClosedDispatchWindows = 100

// planClosedDispatch decides which closed windows may run now.
//
// A closed window is due only once its data range ended, plus the schedule's
// window delay, so its handler never sees a racing tail. Windows replay in order —
// next_window_start advances with every dispatch — so a downtime delays the replay
// instead of skipping a range. The four catch-up policies and the misfire grace
// describe "what to do with windows missed while nobody was leading", which closed
// mode answers by construction; only oldest_first's block-on-failure still applies
// (it is checked before this branch).
func planClosedDispatch(row scheduleRow, spec ScheduleSpec, cad *cadence, now time.Time) dispatchPlan {
	plan := dispatchPlan{NextRunAt: row.NextRunAt}
	if row.NextWindowStart == nil {
		// A closed schedule is anchored by SyncDefaults, or by the override that
		// switched it to closed; without an anchor there is nothing to run yet.
		return plan
	}
	win := cad.windowAt(*row.NextWindowStart)
	if !win.End.After(win.Start) {
		// A cadence that cannot compute its own window (a cron expression with no
		// next fire) must not dispatch a zero-length range.
		return plan
	}
	if win.End.Add(spec.WindowDelay).After(now) {
		return plan
	}
	if spec.Catchup == CatchupOldestFirst {
		// The chain runs one window at a time and dispatches the next from its
		// finish callback, so a slow run never overlaps the following range.
		next := cad.windowAt(win.End)
		start := next.Start
		plan.Windows = []dispatchWindow{{Window: win, Queue: spec.Queue, Priority: 1}}
		plan.NextRunAt = next.End.Add(spec.WindowDelay)
		plan.NextWindowStart = &start
		return plan
	}
	// Every other policy may keep the already-closed ranges in flight at once: a
	// period shorter than the scan interval would otherwise never catch up.
	for len(plan.Windows) < maxClosedDispatchWindows {
		plan.Windows = append(plan.Windows, dispatchWindow{Window: win, Queue: spec.Queue, Priority: 1})
		next := cad.windowAt(win.End)
		if !next.End.After(next.Start) {
			break
		}
		start := next.Start
		plan.NextRunAt = next.End.Add(spec.WindowDelay)
		plan.NextWindowStart = &start
		win = next
		if win.End.Add(spec.WindowDelay).After(now) {
			break
		}
	}
	return plan
}

// dispatcher is the single-leader schedule scanner. It holds a session advisory
// lock for as long as it leads, so only one replica dispatches windows.
type dispatcher struct {
	svc      *Service
	interval time.Duration
	cancel   context.CancelFunc
	done     chan struct{}
}

func newDispatcher(svc *Service) *dispatcher {
	interval := svc.opt.DispatcherInterval
	if interval <= 0 {
		interval = DefaultDispatcherInterval
	}
	return &dispatcher{svc: svc, interval: interval, done: make(chan struct{})}
}

func (d *dispatcher) start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	d.cancel = cancel
	go d.run(ctx)
}

func (d *dispatcher) stop() {
	if d.cancel != nil {
		d.cancel()
	}
	<-d.done
}

func (d *dispatcher) run(ctx context.Context) {
	defer close(d.done)
	ticker := time.NewTicker(d.interval)
	defer ticker.Stop()
	var lockConn *sql.Conn
	defer func() {
		if lockConn == nil {
			return
		}
		d.svc.setLeader(false)
		releaseLock(lockConn)
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if lockConn == nil {
			conn, ok := d.tryAcquire(ctx)
			if !ok {
				continue
			}
			lockConn = conn
			d.svc.setLeader(true)
			d.svc.log.Info("gatex.jobs: schedule dispatcher elected leader")
		} else if err := probeConn(ctx, lockConn); err != nil {
			// The session lock probably died with its connection (a PostgreSQL
			// restart, a network blip, an idle-session kill); another replica may
			// lead now. Step down before dispatching, otherwise two dispatchers
			// run concurrently and the row locks only hide it.
			d.svc.log.Warn("gatex.jobs: dispatcher lock connection is dead; stepping down", "error", err)
			releaseLock(lockConn)
			lockConn = nil
			d.svc.setLeader(false)
			continue
		}
		if _, err := d.dispatchDue(ctx, d.svc.now()); err != nil {
			d.svc.log.Error("gatex.jobs: dispatch pass", "error", err)
		}
	}
}

// probeConn checks that the connection holding the session advisory lock is
// still usable, so a silent disconnect can never leave a stale leader.
func probeConn(ctx context.Context, conn *sql.Conn) error {
	probeCtx, cancel := context.WithTimeout(ctx, lockProbeTimeout)
	defer cancel()
	return conn.PingContext(probeCtx)
}

// releaseLock gives the session advisory lock back and closes the connection.
// The unlock is best effort and must run before the close: a probe that failed
// for a reason other than a dead socket (a slow server hitting the probe timeout)
// leaves a live session behind, and returning it to the pool still holding the
// lock would make this replica — or a later one on the same session — unable to
// become leader.
func releaseLock(conn *sql.Conn) {
	unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock($1)`, dispatcherAdvisoryLockID)
	cancel()
	_ = conn.Close()
}

func (d *dispatcher) tryAcquire(ctx context.Context) (*sql.Conn, bool) {
	conn, err := d.svc.db.Conn(ctx)
	if err != nil {
		d.svc.log.Warn("gatex.jobs: dispatcher lock connection", "error", err)
		return nil, false
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, dispatcherAdvisoryLockID).Scan(&locked); err != nil || !locked {
		_ = conn.Close()
		return nil, false
	}
	return conn, true
}

// dispatchDue scans the due schedules and dispatches them. It is exported
// through Service.DispatchDue for operations and tests.
func (d *dispatcher) dispatchDue(ctx context.Context, now time.Time) (int, error) {
	rows, err := d.svc.store.Due(ctx, now, 100)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, row := range rows {
		n, err := d.dispatchRow(ctx, row.ID, now)
		if err != nil {
			d.svc.log.Error("gatex.jobs: dispatch schedule", "schedule", row.ID, "error", err)
			continue
		}
		if n > 0 {
			d.svc.log.Info("gatex.jobs: dispatched windows", "schedule", row.ID, "windows", n)
		}
		total += n
	}
	return total, nil
}

// dispatchRow applies the plan for one schedule inside a row-locked
// transaction: the window inserts and the watermark advance commit together.
func (d *dispatcher) dispatchRow(ctx context.Context, scheduleID string, now time.Time) (int, error) {
	tx, err := d.svc.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("jobs: begin dispatch tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	row, err := d.svc.store.LockState(ctx, tx, scheduleID)
	if err != nil {
		return 0, err
	}
	plan, err := planDispatch(row, now)
	if err != nil {
		return 0, err
	}
	if plan.Wait {
		return 0, nil
	}
	if len(plan.Windows) == 0 {
		if plan.NextRunAt.After(row.NextRunAt) {
			if err := d.svc.store.Advance(ctx, tx, scheduleID, plan, now); err != nil {
				return 0, err
			}
		}
		if plan.Warning != "" {
			if err := d.svc.store.SetWarning(ctx, tx, scheduleID, plan.Warning); err != nil {
				return 0, err
			}
		}
		return 0, tx.Commit()
	}
	if d.svc.bridge == nil {
		return 0, ErrDisabled
	}
	inserted, err := d.svc.bridge.insertScheduleWindowsTx(ctx, tx, row.spec(), plan.Windows, originScheduled)
	if err != nil {
		return 0, err
	}
	if err := d.svc.store.Advance(ctx, tx, scheduleID, plan, now); err != nil {
		return 0, err
	}
	if plan.Warning != "" {
		if err := d.svc.store.SetWarning(ctx, tx, scheduleID, plan.Warning); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("jobs: commit dispatch: %w", err)
	}
	return inserted, nil
}
