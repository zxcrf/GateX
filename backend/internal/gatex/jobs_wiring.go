package gatex

import (
	"context"
	"fmt"
	"time"
)

// registerJobs is the single registration table of the platform's asynchronous
// jobs and periodic schedules. Every business module registers here; nothing
// else may add workers or schedules to m.Jobs.
//
// Slice 2 (#139) ships the core only. The first business entries land with the
// consuming slices: runPlanChanges / reqlog / retention in #140 and the
// operation surface in #141. A registration must fail startup on duplicates
// (jobs.Schedule / jobs.Register return ErrDuplicateSchedule / ErrDuplicateKind).
func (m *Module) registerJobs() error {
	if m.Jobs == nil || !m.Jobs.Enabled() {
		return nil
	}
	return nil
}

// startJobs registers, syncs the durable schedule declarations and starts the
// queue. Start must receive a long-lived context: the ctx handed to New is a
// startup timeout cancelled as soon as ProvideModule returns, so using it would
// hard-stop River immediately.
func (m *Module) startJobs(ctx context.Context) error {
	if m.Jobs == nil || !m.Jobs.Enabled() {
		return nil
	}
	if err := m.registerJobs(); err != nil {
		return fmt.Errorf("gatex: register jobs: %w", err)
	}
	if err := m.Jobs.SyncDefaults(ctx); err != nil {
		return fmt.Errorf("gatex: sync job schedules: %w", err)
	}
	jobsCtx, cancel := context.WithCancel(context.Background())
	m.jobsCancel = cancel
	if err := m.Jobs.Start(jobsCtx); err != nil {
		cancel()
		return fmt.Errorf("gatex: start job queue: %w", err)
	}
	return nil
}

// stopJobs runs the two-phase drain before any other subsystem shuts down. The
// graceful budget is min(jobsDrainBudget, the caller's remaining deadline), so
// short test deadlines stay short; the hard stop of bridge.stop follows inside
// the same call. Only after the drain does jobsCancel release the long-lived
// context.
func (m *Module) stopJobs(ctx context.Context) {
	if m.Jobs == nil {
		return
	}
	drainCtx := ctx
	var cancel context.CancelFunc
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > jobsDrainBudget {
		drainCtx, cancel = context.WithTimeout(ctx, jobsDrainBudget)
	}
	if err := m.Jobs.Stop(drainCtx); err != nil {
		m.log.Warn("gatex: job queue drain", "error", err)
	}
	if cancel != nil {
		cancel()
	}
	if m.jobsCancel != nil {
		m.jobsCancel()
		m.jobsCancel = nil
	}
}
