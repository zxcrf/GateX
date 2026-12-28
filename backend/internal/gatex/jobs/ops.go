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
	return b.listQueues(ctx), nil
}

// ListJobs returns River jobs filtered by queue, kind and state.
func (s *Service) ListJobs(ctx context.Context, filter JobFilter) ([]JobInfo, error) {
	if s == nil || !s.opt.Enabled {
		return nil, ErrDisabled
	}
	s.mu.Lock()
	b := s.bridge
	s.mu.Unlock()
	if b == nil {
		return nil, ErrNotStarted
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

// TriggerNow inserts the schedule's current window without waiting for its
// natural trigger or moving watermarks; the unique key makes it idempotent.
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
	start := row.NextRunAt
	if start.IsZero() {
		start = s.now()
	}
	win := cad.windowAt(start)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(), []dispatchWindow{{Window: win, Queue: row.Queue, Priority: 1}})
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
		return 0, errors.New("jobs: unknown backfill order " + string(order))
	}
	if !end.After(start) {
		return 0, errors.New("jobs: backfill end must be after start")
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
			return 0, errors.New("jobs: backfill range is too large")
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
	inserted, err := b.insertScheduleWindowsTx(ctx, tx, row.spec(), windows)
	if err != nil {
		return 0, err
	}
	return inserted, tx.Commit()
}

// RetryJob re-enqueues a discarded or failed River job.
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
	return b.retryJob(ctx, id)
}

// CancelJob cancels a pending or running River job.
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
	return b.cancelJob(ctx, id)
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
	jobs, err := b.scheduleJobs(ctx, scheduleID, []string{"discarded"}, 50)
	if err != nil {
		return 0, err
	}
	if len(jobs) == 0 {
		return 0, fmt.Errorf("jobs: schedule %s has no discarded window to retry", scheduleID)
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID > jobs[j].ID })
	jobID := jobs[0].ID
	if err := b.retryJob(ctx, jobID); err != nil {
		return 0, err
	}
	if err := s.store.ClearBlocked(ctx, scheduleID); err != nil {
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
