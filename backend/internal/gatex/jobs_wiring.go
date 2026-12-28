package gatex

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

// The business schedules of #140. Their IDs are stable: operators address a
// schedule by ID on the operation surface (#141), so renaming one orphans its
// watermarks and its dead letters.
const (
	planDowngradeScheduleID = "subplans.downgrade"
	retentionScheduleID     = "reqlog.retention"
	retentionPollKind       = "reqlog.retention.poll"
)

// planDowngradeInterval is how often due plan downgrades are applied (each one
// is due dueAhead before its subscription ends, longer than this).
const planDowngradeInterval = 15 * time.Second

// retentionPollPayload is the asynchronous observer of a running retention
// round. It carries the instant it was scheduled for only so that a poll job
// can enqueue its successor while it is still running: River's live unique
// states include running, so a payload without this field would dedupe the
// successor against the job that is inserting it.
type retentionPollPayload struct {
	ScheduledFor time.Time `json:"scheduled_for"`
}

// Kind implements jobs.Payload (and River's JobArgs shape through it).
func (retentionPollPayload) Kind() string { return retentionPollKind }

// registerJobs is the single registration table of the platform's asynchronous
// jobs and periodic schedules. Every business module registers here; nothing
// else may add workers or schedules to m.Jobs.
//
// A registration must fail startup on duplicates (jobs.Schedule /
// jobs.Register return ErrDuplicateSchedule / ErrDuplicateKind). The schedules
// only exist when their business service does: a deployment without plans, or
// with the request log off, has no row for them.
func (m *Module) registerJobs() error {
	if m.Jobs == nil || !m.Jobs.Enabled() {
		return nil
	}
	if m.Plans != nil {
		if err := m.Jobs.Schedule(jobs.ScheduleSpec{
			ID:      planDowngradeScheduleID,
			Kind:    planDowngradeScheduleID,
			Every:   planDowngradeInterval,
			Queue:   jobs.QueueDefault,
			Catchup: jobs.CatchupSkip,
		}, m.runPlanDowngrades); err != nil {
			return err
		}
	}
	if m.retention != nil {
		if err := m.Jobs.Schedule(jobs.ScheduleSpec{
			ID:       retentionScheduleID,
			Kind:     retentionScheduleID,
			Cron:     "0 2 * * *",
			Timezone: "Asia/Shanghai",
			Queue:    jobs.QueueMaintenance,
			Catchup:  jobs.CatchupLatestOnly,
		}, m.startRetentionRound); err != nil {
			return err
		}
		if err := jobs.Register(m.Jobs, m.pollRetention); err != nil {
			return err
		}
	}
	return nil
}

// runPlanDowngrades applies the due plan changes. Every replica runs it; the
// per-member lock keeps one change applied once.
func (m *Module) runPlanDowngrades(ctx context.Context, _ jobs.Window) error {
	n, err := m.Plans.RunDue(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		m.log.Info("gatex: plan downgrades applied", "count", n)
	}
	return nil
}

// startRetentionRound starts the daily round (or takes over the observation of
// a round a previous process left running). The schedule's window is only the
// trigger: the cutoff is computed from the instant the round actually starts,
// like the old 02:00 tick did, so a latest_only catch-up after a missed 02:00
// deletes up to today, not up to the missed window's end.
func (m *Module) startRetentionRound(ctx context.Context, _ jobs.Window) error {
	running, err := m.retention.StartDailyRound(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	if !running {
		return nil
	}
	return m.enqueueRetentionPoll(ctx)
}

// pollRetention observes the round once; while its Elasticsearch task is still
// running it schedules the next observation.
func (m *Module) pollRetention(ctx context.Context, _ retentionPollPayload) error {
	running, err := m.retention.Poll(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	if !running {
		return nil
	}
	return m.enqueueRetentionPoll(ctx)
}

// enqueueRetentionPoll schedules the next observation of the running round.
// WithUnique(0) dedupes an identical intent (same scheduled instant) across
// replicas and retries; the successor of a running poll has a different
// ScheduledFor, so it is never swallowed by the job that enqueues it.
func (m *Module) enqueueRetentionPoll(ctx context.Context) error {
	next := time.Now().UTC().Add(reqlog.RetentionPollInterval).Truncate(time.Second)
	return m.Jobs.Enqueue(ctx, retentionPollPayload{
		ScheduledFor: next,
	}, jobs.WithQueue(jobs.QueueMaintenance), jobs.WithScheduledAt(next), jobs.WithUnique(0))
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
