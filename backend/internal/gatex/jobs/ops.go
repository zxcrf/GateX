package jobs

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// ListSchedules returns the durable schedule rows with their lag.
func (s *Service) ListSchedules(ctx context.Context) ([]ScheduleInfo, error) {
	if s == nil || !s.opt.Enabled {
		return nil, ErrDisabled
	}
	rows, err := s.store.List(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]ScheduleInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, scheduleInfo(row, now))
	}
	return out, nil
}

func scheduleInfo(row scheduleRow, now time.Time) ScheduleInfo {
	info := ScheduleInfo{
		ID: row.ID, Kind: row.Kind, Queue: row.Queue, ScheduleType: row.ScheduleType,
		Interval: row.Interval, Cron: row.Cron, Timezone: row.Timezone, Catchup: row.Catchup,
		MisfireGrace: row.MisfireGrace, MaxCatchupWindows: row.MaxCatchupWindows,
		MaxCatchupAge: row.MaxCatchupAge, Timeout: row.Timeout, Enabled: row.Enabled,
		WindowMode: row.WindowMode, WindowDelay: row.WindowDelay, MaxAttempts: row.MaxAttempts,
		NextWindowStart:  row.NextWindowStart,
		ConfigOverridden: row.ConfigOverridden, NextRunAt: row.NextRunAt,
		LastDispatched: row.LastDispatched, LastCompleted: row.LastCompleted,
		LastStartedAt: row.LastStartedAt, LastFinishedAt: row.LastFinishedAt,
		LastStatus: row.LastStatus, LastError: row.LastError, LastWarning: row.LastWarning,
		LastDuration: row.LastDuration, ConsecutiveFailures: row.ConsecutiveFailures,
	}
	if lag := now.Sub(row.NextRunAt); lag > 0 {
		info.Lag = lag
	}
	return info
}

// ListQueues returns the bulkheads and whether an operator paused them.
func (s *Service) ListQueues(ctx context.Context) ([]QueueInfo, error) {
	if s == nil || !s.opt.Enabled {
		return nil, ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return nil, ErrNotStarted
	}
	return b.listQueues(ctx)
}

// ListJobs returns one page of River jobs filtered by queue, kind, state and tag.
// Pass JobPage.NextCursor back as JobFilter.After to continue.
func (s *Service) ListJobs(ctx context.Context, filter JobFilter) (JobPage, error) {
	if s == nil || !s.opt.Enabled {
		return JobPage{}, ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return JobPage{}, ErrNotStarted
	}
	return b.listJobs(ctx, filter)
}

// UpdateSchedule applies an operator override. It flips config_overridden so
// deployment defaults stop refreshing the row.
func (s *Service) UpdateSchedule(ctx context.Context, id string, upd ScheduleUpdate) (ScheduleInfo, error) {
	if s == nil || !s.opt.Enabled {
		return ScheduleInfo{}, ErrDisabled
	}
	if err := s.store.UpdateOverride(ctx, id, upd); err != nil {
		return ScheduleInfo{}, err
	}
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return ScheduleInfo{}, err
	}
	return scheduleInfo(row, s.now()), nil
}

// TriggerNow runs the schedule once for the window that starts at the current
// instant, without waiting for its natural trigger.
//
// The inserted window is marked manual: its completion never moves next_run_at,
// last_completed_window or last_dispatched_window, so triggering a schedule whose
// next natural window is still in the future cannot poison the watermarks nor
// break an oldest-first chain. Uniqueness covers live jobs only, so repeated
// triggers each insert a run.
//
// A closed schedule is triggered for the latest window that has already closed
// (its end is at or before now), never for a window cut out at the current
// instant: its handler may only see complete data ranges.
func (s *Service) TriggerNow(ctx context.Context, id string) (int, error) {
	if s == nil || !s.opt.Enabled {
		return 0, ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return 0, ErrNotStarted
	}
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	cad, err := newCadence(row.spec())
	if err != nil {
		return 0, err
	}
	now := s.now()
	win := cad.windowAt(now)
	if row.WindowMode == WindowModeClosed {
		// A closed row's next_run_at is a trigger time, not a boundary; only
		// next_window_start names a lattice point (an unanchored row falls back to
		// the epoch grid of its period).
		anchor := time.Time{}
		if row.NextWindowStart != nil {
			anchor = *row.NextWindowStart
		}
		if win, err = closedWindowBefore(cad, now, anchor); err != nil {
			return 0, err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(),
		[]dispatchWindow{{Window: win, Queue: row.Queue, Priority: 1}}, originManual)
	if err != nil {
		return 0, err
	}
	return inserted, tx.Commit()
}

// closedWindowBefore returns the latest natural window that closed at or before
// now, i.e. the one whose end is the last window boundary at or before it.
// anchor is the row's own boundary watermark, so an interval schedule keeps the
// lattice it actually runs on even after its period was changed.
func closedWindowBefore(cad *cadence, now, anchor time.Time) (Window, error) {
	end, ok := cad.lastStartAtOrBefore(now, anchor)
	if !ok {
		return Window{}, fmt.Errorf("%w: no natural window closes at or before %s", ErrInvalidArgument, now.Format(time.RFC3339))
	}
	start, ok := cad.lastStartAtOrBefore(end.Add(-time.Nanosecond), anchor)
	if !ok {
		return Window{}, fmt.Errorf("%w: no natural window closes at or before %s", ErrInvalidArgument, now.Format(time.RFC3339))
	}
	win := cad.windowAt(start)
	if !win.End.After(win.Start) {
		return Window{}, fmt.Errorf("%w: schedule cadence has no window closing at or before %s", ErrInvalidArgument, now.Format(time.RFC3339))
	}
	return win, nil
}

// maxBackfillWindows bounds one backfill range. A wider request either points at
// the wrong schedule or would bury the catch-up queue, so it is refused as the
// caller's mistake instead of being half applied.
const maxBackfillWindows = 100000

// Backfill inserts the windows of [start, end) in the requested order, reusing
// the same unique key as the dispatcher. Watermarks are untouched: a backfill is
// an additive replay, not a schedule advance.
//
// A window is replayed when its natural start s satisfies start <= s < end, and
// the boundaries are the natural ones — the interval lattice anchored at
// next_run_at, cron fires in the schedule's timezone — so a backfill never cuts a
// skewed first window that would miss the (schedule_id, window_start) key of the
// window the dispatcher writes. A range that contains no boundary at all is
// refused rather than answered with "0 inserted".
func (s *Service) Backfill(ctx context.Context, id string, start, end time.Time, order BackfillOrder) (int, error) {
	if s == nil || !s.opt.Enabled {
		return 0, ErrDisabled
	}
	if !order.Valid() {
		return 0, fmt.Errorf("%w: unknown backfill order %s", ErrInvalidArgument, order)
	}
	if !end.After(start) {
		return 0, fmt.Errorf("%w: backfill end must be after start", ErrInvalidArgument)
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return 0, ErrNotStarted
	}
	row, err := s.store.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	cad, err := newCadence(row.spec())
	if err != nil {
		return 0, err
	}
	// The boundary lattice follows the mode: a closed schedule advances
	// next_window_start, while its next_run_at is a trigger time (window end plus
	// delay) and never a boundary. A closed row without an anchor falls back to the
	// epoch grid its period defines.
	anchor := row.NextRunAt
	if row.WindowMode == WindowModeClosed {
		anchor = time.Time{}
		if row.NextWindowStart != nil {
			anchor = *row.NextWindowStart
		}
	}
	var windows []dispatchWindow
	for cur := cad.firstStartAtOrAfter(start, anchor); !cur.IsZero() && cur.Before(end); {
		win := cad.windowAt(cur)
		if !win.End.After(win.Start) {
			// A malformed cadence must not spin forever (the CHECK constraints
			// reject zero periods; defence in depth).
			return 0, fmt.Errorf("%w: schedule %s has a window without duration", ErrInvalidArgument, id)
		}
		windows = append(windows, dispatchWindow{Window: win, Queue: QueueCatchup, Priority: 4})
		if len(windows) > maxBackfillWindows {
			return 0, fmt.Errorf("%w: backfill range is too large", ErrInvalidArgument)
		}
		cur = win.End
	}
	if len(windows) == 0 {
		return 0, fmt.Errorf("%w: backfill range [%s, %s) contains no window boundary of schedule %s",
			ErrInvalidArgument, start.Format(time.RFC3339), end.Format(time.RFC3339), id)
	}
	if order == BackfillNewestFirst {
		sort.Slice(windows, func(i, j int) bool { return windows[i].Window.Start.After(windows[j].Window.Start) })
	}
	// The replay order is the insertion order: every window of one range lands in
	// the same transaction (one scheduled_at), and River fetches by
	// priority → scheduled_at → id, so the catch-up queue consumes them exactly as
	// requested. A per-window future ScheduledAt would instead park them all in the
	// `scheduled` state, which is not what a replay of past ranges means.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(), windows, originBackfill)
	if err != nil {
		return 0, err
	}
	return inserted, tx.Commit()
}

// RetryJob re-enqueues a discarded or cancelled River job. Retrying an
// oldest-first window whose schedule is blocked clears the block, so the chain
// resumes and catches up instead of waiting for a second operator action.
func (s *Service) RetryJob(ctx context.Context, id int64) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	// Read the window identity before the retry: after it the job is
	// available and may already be running again.
	args, state, isWindow, err := b.windowJob(ctx, id)
	if err != nil {
		return err
	}
	if state == jobStateRunning {
		// River refuses to touch a running job, so the retry would be a silent
		// no-op that leaves a blocked chain blocked forever.
		return fmt.Errorf("%w: job %d is still running", ErrJobNotRetryable, id)
	}
	if state, err = b.retryJob(ctx, id); err != nil {
		return err
	}
	if state != jobStateAvailable {
		return fmt.Errorf("%w: job %d stayed %s", ErrJobNotRetryable, id, state)
	}
	if isWindow && !args.Manual && !args.Backfill {
		s.clearBlockedChain(ctx, args.ScheduleID)
	}
	return nil
}

// CancelJob cancels a pending or running River job.
//
// A schedule window cancelled before a worker picked it up never reaches the
// finish callback, so an oldest-first chain would wait on it forever: the block
// is recorded here instead. A running window reports its own cancellation.
func (s *Service) CancelJob(ctx context.Context, id int64) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	if err := b.cancelJob(ctx, id); err != nil {
		return err
	}
	args, state, isWindow, err := b.windowJob(ctx, id)
	if err != nil {
		return err
	}
	if !isWindow || args.Manual || args.Backfill || state != jobStateCancelled {
		// Not a schedule window, a replay, or still running (the finish callback
		// records that one).
		return nil
	}
	if err := s.blockChain(ctx, args.ScheduleID, "window cancelled before it ran"); err != nil {
		return err
	}
	return nil
}

// River's job states as plain strings, so operations never import River.
const (
	jobStateAvailable = "available"
	jobStateCancelled = "cancelled"
	jobStateRunning   = "running"
)

// blockChain marks an oldest-first chain blocked so it stops dispatching behind a
// consumed window. Other policies simply record the failure.
func (s *Service) blockChain(ctx context.Context, scheduleID, message string) error {
	row, err := s.store.Get(ctx, scheduleID)
	if err != nil {
		if errors.Is(err, ErrUnknownSchedule) {
			return nil
		}
		return err
	}
	if row.Catchup != CatchupOldestFirst {
		return s.store.RecordFailure(ctx, scheduleID, message, 0, false)
	}
	return s.store.SetBlocked(ctx, scheduleID, message)
}

// clearBlockedChain resumes an oldest-first chain whose retried window is live
// again. It is a no-op for every other policy and for an unblocked schedule.
func (s *Service) clearBlockedChain(ctx context.Context, scheduleID string) {
	row, err := s.store.Get(ctx, scheduleID)
	if err != nil {
		s.log.Warn("gatex.jobs: load schedule after retry", "schedule", scheduleID, "error", err)
		return
	}
	if row.Catchup != CatchupOldestFirst || row.LastStatus != "blocked" {
		return
	}
	if err := s.store.ClearBlocked(ctx, scheduleID); err != nil {
		s.log.Warn("gatex.jobs: clear blocked chain", "schedule", scheduleID, "error", err)
	}
}

// PauseQueue stops fetching from one bulkhead.
func (s *Service) PauseQueue(ctx context.Context, name string) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	return b.pauseQueue(ctx, name)
}

// ResumeQueue undoes PauseQueue.
func (s *Service) ResumeQueue(ctx context.Context, name string) error {
	if s == nil || !s.opt.Enabled {
		return ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return ErrNotStarted
	}
	return b.resumeQueue(ctx, name)
}

// RetryBlocked retries the dead-lettered window of an oldest-first schedule and
// clears the blocked state, resuming the chain. It returns the retried job ID.
func (s *Service) RetryBlocked(ctx context.Context, scheduleID string) (int64, error) {
	if s == nil || !s.opt.Enabled {
		return 0, ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return 0, ErrNotStarted
	}
	// An unknown schedule is a not-found, like every other schedule endpoint;
	// only a known schedule can be out of windows to retry.
	if _, err := s.store.Get(ctx, scheduleID); err != nil {
		return 0, err
	}
	// A blocked chain comes from either a dead letter or a cancelled window, so
	// the operator's "retry the blocked schedule" action has to see both.
	jobs, err := b.scheduleJobs(ctx, scheduleID, []string{"discarded", "cancelled"}, 50)
	if err != nil {
		return 0, err
	}
	if len(jobs) == 0 {
		return 0, fmt.Errorf("%w: schedule %s has no discarded or cancelled window to retry", ErrJobNotRetryable, scheduleID)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID > jobs[j].ID })
	jobID := jobs[0].ID
	if err := s.RetryJob(ctx, jobID); err != nil {
		return 0, err
	}
	return jobID, nil
}

// DispatcherInterval exposes the configured scan period (documentation and
// tests).
func (s *Service) DispatcherInterval() time.Duration {
	if s == nil {
		return 0
	}
	return s.opt.DispatcherInterval
}
