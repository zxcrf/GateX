package gatex

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// The business schedules of #140. Their IDs are stable: operators address a
// schedule by ID on the operation surface (#141), so renaming one orphans its
// watermarks and its dead letters.
const (
	planDowngradeScheduleID = "subplans.downgrade"
	retentionScheduleID     = "reqlog.retention"
	retentionPollKind       = "reqlog.retention.poll"
	// The two usage rollup schedules of #179 (docs/gatex/design/usage-rollup.md).
	// The hourly one owns gatex_usage_hourly and never writes the daily table;
	// the daily one reconciles yesterday and compresses it (single writer).
	usageHourlyScheduleID         = "usage.rollup.hourly"
	usageDailyReconcileScheduleID = "usage.rollup.daily_reconcile"
)

// allowedLateness is how many already closed hours one hourly run re-reads
// behind the hour that just closed: a usage row is written when the call
// finishes, so a long stream can land after its hour closed (#177 audit).
const usageHourlyLookback = 3 * time.Hour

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
	if m.Rollup != nil {
		// A closed hourly window is dispatched 10 minutes after its hour ends:
		// the allowance for the usage row written when the call finished. The
		// handler re-reads the two hours before it as well (allowed lateness).
		if err := m.Jobs.Schedule(jobs.ScheduleSpec{
			ID:          usageHourlyScheduleID,
			Kind:        usageHourlyScheduleID,
			Cron:        "0 * * * *",
			Timezone:    "UTC",
			Queue:       jobs.QueueMaintenance,
			WindowMode:  jobs.WindowModeClosed,
			WindowDelay: 10 * time.Minute,
			MaxAttempts: 5,
		}, m.runUsageHourlyRollup); err != nil {
			return err
		}
		// The daily reconcile runs after Asia/Shanghai midnight: it calibrates
		// yesterday's 24 hours into the hourly table and compresses the day.
		if err := m.Jobs.Schedule(jobs.ScheduleSpec{
			ID:          usageDailyReconcileScheduleID,
			Kind:        usageDailyReconcileScheduleID,
			Cron:        "0 0 * * *",
			Timezone:    "Asia/Shanghai",
			Queue:       jobs.QueueMaintenance,
			WindowMode:  jobs.WindowModeClosed,
			WindowDelay: 15 * time.Minute,
			MaxAttempts: 5,
		}, m.runUsageDailyReconcile); err != nil {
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

// usageHourlyWindow is the hour range one hourly run rebuilds: the hour that
// just closed plus the two before it (allowed lateness for a call that finished
// after its hour closed), clamped so it never reaches back into a previous
// Asia/Shanghai day. ok is false when the whole window belongs to a past day:
// the daily reconcile replays those hours once per day, and 24 hourly runs must
// not scan them again after a long outage.
func usageHourlyWindow(win jobs.Window, now time.Time) (start, end time.Time, ok bool) {
	end = rollup.HourFloor(win.End)
	today := rollup.ShanghaiDayStart(now)
	if !end.After(today) {
		return time.Time{}, time.Time{}, false
	}
	start = end.Add(-usageHourlyLookback)
	if start.Before(today) {
		start = today
	}
	if !start.Before(end) {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

// usageDailyWindow is the day one daily reconcile compresses: the day the
// window closed at, clamped to yesterday (today is still being written and
// belongs to the hourly layer).
func usageDailyWindow(win jobs.Window, now time.Time) (start, end time.Time, ok bool) {
	end = rollup.ShanghaiDayStart(win.End)
	if today := rollup.ShanghaiDayStart(now); end.After(today) {
		end = today
	}
	start = end.AddDate(0, 0, -1)
	if !start.Before(end) {
		return time.Time{}, time.Time{}, false
	}
	return start, end, true
}

// runUsageHourlyRollup rebuilds the closed hours of one hourly trigger into the
// hourly table. It never touches the daily table: that is the daily reconcile's
// single-writer job.
func (m *Module) runUsageHourlyRollup(ctx context.Context, win jobs.Window) error {
	return m.runUsageHourlyRollupAt(ctx, win, time.Now())
}

// runUsageHourlyRollupAt is runUsageHourlyRollup with an explicit clock, so the
// outage recovery of #179 can be tested at any day and hour.
func (m *Module) runUsageHourlyRollupAt(ctx context.Context, win jobs.Window, now time.Time) error {
	start, end, ok := usageHourlyWindow(win, now)
	if !ok {
		m.log.Info("gatex usage rollup: hourly window closed before today; the daily reconcile owns it",
			"window_end", win.End.UTC().Format(time.RFC3339))
		return nil
	}
	stats, err := m.Rollup.RebuildHours(ctx, start, end)
	if err != nil {
		if errors.Is(err, rollup.ErrBeforeRetention) {
			m.log.Warn("gatex usage rollup: hourly window is before the raw retention floor; skipped",
				"start", start.Format(time.RFC3339), "error", err)
			return nil
		}
		return err
	}
	m.log.Info("gatex usage rollup: hourly pass done",
		"start", start.Format(time.RFC3339), "end", end.Format(time.RFC3339),
		"hours", stats.Slices, "rows", stats.Rows, "deleted", stats.Deleted)
	return nil
}

// runUsageDailyReconcile calibrates yesterday's 24 hours into the hourly table
// (logged as a difference when the totals move) and compresses the day into the
// daily table.
func (m *Module) runUsageDailyReconcile(ctx context.Context, win jobs.Window) error {
	return m.runUsageDailyReconcileAt(ctx, win, time.Now())
}

// runUsageDailyReconcileAt is runUsageDailyReconcile with an explicit clock.
func (m *Module) runUsageDailyReconcileAt(ctx context.Context, win jobs.Window, now time.Time) error {
	start, end, ok := usageDailyWindow(win, now)
	if !ok {
		return nil
	}
	// Calibrate the 24 hours from the raw table first. The hourly schedule never
	// re-reads yesterday (its lookback is clamped to today's midnight), so a row
	// that landed after its hour was last rebuilt would otherwise stay missing
	// from both layers.
	hours, err := m.Rollup.RebuildHours(ctx, start, end)
	switch {
	case err == nil:
		if hours.BeforeSum != hours.AfterSum {
			m.log.Warn("gatex usage rollup: the reconcile changed the hour totals",
				"day", start.Format("2006-01-02"),
				"requests_before", hours.BeforeSum, "requests_after", hours.AfterSum)
		}
	case errors.Is(err, rollup.ErrBeforeRetention):
		// The raw tables no longer reach that far back: compact what the hourly
		// table still holds, and let CompactDays mark the coverage partial.
		m.log.Warn("gatex usage rollup: day is before the raw retention floor; calibrating from the hours that are left",
			"start", start.Format(time.RFC3339), "error", err)
	default:
		return err
	}
	stats, err := m.Rollup.CompactDays(ctx, start, end)
	if err != nil {
		if errors.Is(err, rollup.ErrBeforeRetention) {
			m.log.Warn("gatex usage rollup: day is before the raw retention floor; skipped",
				"start", start.Format(time.RFC3339), "error", err)
			return nil
		}
		return err
	}
	if err := m.Rollup.MarkReconciled(ctx, rollup.GranularityHour, start, end); err != nil {
		return err
	}
	if stats.BeforeSum != stats.AfterSum {
		m.log.Warn("gatex usage rollup: the reconcile changed the day totals",
			"day", start.Format("2006-01-02"),
			"requests_before", stats.BeforeSum, "requests_after", stats.AfterSum)
	}
	m.log.Info("gatex usage rollup: day reconciled",
		"day", start.Format("2006-01-02"), "rows", stats.Rows, "deleted", stats.Deleted,
		"requests", stats.AfterSum)
	return nil
}

// startUsageRollupBackfill runs the cold-start backfill of #179 §4 when the
// deployment asks for it. It never fails startup: the rollup is derived state,
// and a missed bootstrap is repaired by re-running it (the claim is durable).
func (m *Module) startUsageRollupBackfill(ctx context.Context) {
	if m.Rollup == nil {
		return
	}
	if err := m.bootstrapUsageRollup(ctx, time.Now()); err != nil {
		m.log.Warn("gatex usage rollup: cold-start backfill", "error", err)
	}
}

// bootstrapUsageRollup claims the one-shot bootstrap and replays the raw
// history: one daily window per complete Asia/Shanghai day, newest first, into
// the catchup queue, plus the closed hours of the deployment day rebuilt
// immediately so its morning is not blank. A second replica (or a restart) sees
// the claim and does nothing; a claim left unfinished is resumed.
func (m *Module) bootstrapUsageRollup(ctx context.Context, now time.Time) error {
	if !m.opt.UsageRollup.AutoBackfillOnStartup {
		return nil
	}
	plan, err := m.Rollup.BootstrapPlan(ctx)
	if err != nil || plan == nil {
		return err
	}
	taken, err := m.Rollup.ClaimBootstrap(ctx, *plan)
	if err != nil || !taken {
		return err
	}
	if plan.HasHistory() {
		days, err := m.Jobs.Backfill(ctx, usageDailyReconcileScheduleID,
			plan.OldestDay, plan.TodayStart, jobs.BackfillNewestFirst)
		if err != nil {
			return fmt.Errorf("enqueue %d history days: %w", int(plan.TodayStart.Sub(plan.OldestDay)/(24*time.Hour)), err)
		}
		m.log.Info("gatex usage rollup: cold-start backfill enqueued",
			"oldest_day", plan.OldestDay.Format("2006-01-02"),
			"today_start", plan.TodayStart.Format(time.RFC3339), "windows", days, "resumed", plan.Resumed)
	}
	if plan.HasClosedHours() {
		stats, err := m.Rollup.RebuildHours(ctx, plan.TodayStart, plan.LastClosedHour)
		if err != nil && !errors.Is(err, rollup.ErrBeforeRetention) {
			return fmt.Errorf("rebuild the deployment day: %w", err)
		}
		m.log.Info("gatex usage rollup: deployment day hours rebuilt",
			"start", plan.TodayStart.Format(time.RFC3339), "end", plan.LastClosedHour.Format(time.RFC3339),
			"hours", stats.Slices, "rows", stats.Rows)
	}
	return m.Rollup.MarkBootstrapEnqueued(ctx, now)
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
	m.startUsageRollupBackfill(ctx)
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
