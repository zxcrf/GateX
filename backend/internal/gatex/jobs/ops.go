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
	win := cad.windowAt(s.now())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(),
		[]dispatchWindow{{Window: win, Queue: row.Queue, Priority: 1}}, true)
	if err != nil {
		return 0, err
	}
	return inserted, tx.Commit()
}

// Backfill inserts every window in [start, end) in the requested order, reusing
// the same unique key as the dispatcher. Watermarks are untouched: a backfill is
// an additive replay, not a schedule advance.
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
	var windows []dispatchWindow
	for cur := start; cur.Before(end); {
		win := cad.windowAt(cur)
		windows = append(windows, dispatchWindow{Window: win, Queue: QueueCatchup, Priority: 4})
		next := win.End
		if !next.After(cur) {
			break
		}
		cur = next
		if len(windows) >= 100000 {
			return 0, fmt.Errorf("%w: backfill range is too large", ErrInvalidArgument)
		}
	}
	if len(windows) == 0 {
		return 0, nil
	}
	if order == BackfillNewestFirst {
		sort.Slice(windows, func(i, j int) bool { return windows[i].Window.Start.After(windows[j].Window.Start) })
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(), windows, false)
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
	if isWindow && !args.Manual {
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
	if !isWindow || args.Manual || state != jobStateCancelled {
		// Not a schedule window, a manual replay, or still running (the
		// finish callback records that one).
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
