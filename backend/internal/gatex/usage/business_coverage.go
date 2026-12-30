package usage

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// The data-completeness report of the operations board (issue 198): which
// settled hours of the selected window have no complete rollup slice, folded
// into contiguous intervals and attributed to the hourly rollup schedule.
//
// It reads gatex_usage_rollup_coverage and gatex_job_schedules only. usage_logs
// is never touched: a gap is a property of the summaries, not of the raw table.
// The platform view sees the intervals and the schedule state; a team view sees
// the business-friendly status and the affected days, never a schedule id, an
// operator message or an internal error.

// The two schedules that own the summaries (gatex/jobs_wiring.go). They are
// spelled here because this package never imports the composition root.
const (
	businessHourlyScheduleID = "usage.rollup.hourly"
	businessDailyScheduleID  = "usage.rollup.daily_reconcile"
)

// The attribution of a window's gaps.
const (
	// BusinessCoverageComplete: every settled hour of the window is summarized;
	// the page stays silent.
	BusinessCoverageComplete = "complete"
	// BusinessCoveragePending: gaps exist and the hourly schedule is healthy;
	// the next run is due at NextRunAt.
	BusinessCoveragePending = "pending"
	// BusinessCoverageCatchingUp: a run is in flight or a failed one is being
	// retried.
	BusinessCoverageCatchingUp = "catching_up"
	// BusinessCoverageStalled: the schedule is paused, failed, blocked or
	// missing; only an operator can move it.
	BusinessCoverageStalled = "stalled"
)

// The coverage state of one natural day of the window.
const (
	BusinessCoverageDayMissing = "missing"
	BusinessCoverageDayPartial = "partial"
)

// BusinessCoverageGap is one contiguous run of settled hours without a complete
// summary. Start/End are UTC instants on hour boundaries.
type BusinessCoverageGap struct {
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	Hours        int       `json:"hours"`
	MissingHours int       `json:"missing_hours"`
	PartialHours int       `json:"partial_hours"`
}

// BusinessCoverageDay is a natural day (in the window's zone) holding at least
// one hour without a complete summary, so the daily charts can tell it from a
// genuinely zero-traffic day.
type BusinessCoverageDay struct {
	Date   string `json:"date"`
	Status string `json:"status"`
}

// BusinessCoverageSchedule is one rollup schedule's live state. It is returned
// to the platform view only.
type BusinessCoverageSchedule struct {
	ID                  string     `json:"id"`
	Enabled             bool       `json:"enabled"`
	NextRunAt           time.Time  `json:"next_run_at"`
	LastStatus          string     `json:"last_status"`
	LastStartedAt       *time.Time `json:"last_started_at"`
	LastCompletedWindow *time.Time `json:"last_completed_window"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastError           string     `json:"last_error,omitempty"`
}

// BusinessCoverage is the answer of GET .../business/coverage.
type BusinessCoverage struct {
	Window   BusinessWindow `json:"window"`
	Timezone string         `json:"timezone"`
	// RollupOnly is false when the report still reads usage_logs (the #180
	// fallback): the page then has no gap banner to show.
	RollupOnly bool   `json:"rollup_only"`
	Status     string `json:"status"`
	// Complete: the window has no settled gap; the banner stays hidden.
	Complete bool                  `json:"complete"`
	Days     []BusinessCoverageDay `json:"days"`
	// Gaps, Schedules, NextRunAt and Reason are the platform view's detail; a
	// team view receives none of them.
	Gaps      []BusinessCoverageGap      `json:"gaps,omitempty"`
	Schedules []BusinessCoverageSchedule `json:"schedules,omitempty"`
	NextRunAt *time.Time                 `json:"next_run_at,omitempty"`
	// Reason is a machine-readable attribution (schedule_paused, schedule_failed,
	// run_in_flight, retrying, awaiting_next_run, scheduler_missing).
	Reason string `json:"reason,omitempty"`
}

// budgetDay is the accumulation of one natural day while the hours are walked.
type budgetDay struct {
	expected, covered, missing, partial, hoursInDay int
}

// BusinessCoverage reports the settled hours of w without a complete summary.
// A running period is inspected to now, capped at the newest settled hour
// (businessRollupWindowDelay), so the hour still in flight is "not yet due" and
// never a gap. A window the caller is not allowed to read is domain.ErrNotFound.
func (s *Service) BusinessCoverage(ctx context.Context, sc BusinessScope, w BusinessWindow) (*BusinessCoverage, error) {
	if _, err := s.businessScope(ctx, sc); err != nil {
		return nil, err
	}
	loc := w.Location()
	// Without rollup-only reads the board answers from usage_logs and has no
	// gap banner to show.
	if !w.RollupOnly {
		return &BusinessCoverage{
			Window: w, Timezone: loc.String(), Status: BusinessCoverageComplete, Complete: true,
			Days: []BusinessCoverageDay{}, Gaps: []BusinessCoverageGap{}, Schedules: []BusinessCoverageSchedule{},
		}, nil
	}
	now := s.now()
	first := businessHourCeil(w.Start)
	limit := w.End
	if limit.After(now) {
		limit = now
	}
	if settled := businessHourFloor(now.Add(-businessRollupWindowDelay)); settled.Before(limit) {
		limit = settled
	}
	out := &BusinessCoverage{
		Window: w, Timezone: loc.String(), RollupOnly: w.RollupOnly,
		Days: []BusinessCoverageDay{}, Gaps: []BusinessCoverageGap{}, Schedules: []BusinessCoverageSchedule{},
	}
	if !limit.After(first) {
		out.Status, out.Complete = BusinessCoverageComplete, true
		return out, nil
	}

	hours := make(map[int64]string, int(limit.Sub(first)/time.Hour)+1)
	schedules := map[string]*BusinessCoverageSchedule{}
	err := s.readTx(ctx, DashboardQueryTimeout, func(ctx context.Context, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT EXTRACT(EPOCH FROM bucket_start)::bigint, status
			   FROM `+businessRollupCoverageTable+`
			  WHERE granularity = 'hour' AND bucket_start >= $1 AND bucket_start < $2`,
			first, limit)
		if err != nil {
			return fmt.Errorf("gatex usage: read coverage gaps: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				epoch  int64
				status string
			)
			if err := rows.Scan(&epoch, &status); err != nil {
				return fmt.Errorf("gatex usage: scan coverage gaps: %w", err)
			}
			hours[epoch] = status
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("gatex usage: read coverage gaps: %w", err)
		}
		return s.readCoverageSchedules(ctx, tx, schedules)
	})
	if err != nil {
		return nil, err
	}
	out.Schedules = orderedSchedules(schedules)

	// Walk the settled hours: a complete one closes a run, a partial or missing
	// one extends it.
	days := map[string]*budgetDay{}
	var gap *BusinessCoverageGap
	flush := func() {
		if gap != nil {
			out.Gaps = append(out.Gaps, *gap)
			gap = nil
		}
	}
	for h := first; h.Before(limit); h = h.Add(time.Hour) {
		local := h.In(loc)
		y, m, d := local.Date()
		key := local.Format("2006-01-02")
		ds := days[key]
		if ds == nil {
			midnight := time.Date(y, m, d, 0, 0, 0, 0, loc)
			ds = &budgetDay{hoursInDay: int(midnight.AddDate(0, 0, 1).Sub(midnight) / time.Hour)}
			days[key] = ds
		}
		ds.expected++
		switch hours[h.Unix()] {
		case "complete":
			flush()
			ds.covered++
		case "partial":
			if gap == nil {
				gap = &BusinessCoverageGap{Start: h}
			}
			gap.End, gap.Hours, gap.PartialHours = h.Add(time.Hour), gap.Hours+1, gap.PartialHours+1
			ds.partial++
		default:
			if gap == nil {
				gap = &BusinessCoverageGap{Start: h}
			}
			gap.End, gap.Hours, gap.MissingHours = h.Add(time.Hour), gap.Hours+1, gap.MissingHours+1
			ds.missing++
		}
	}
	flush()

	for date, ds := range days {
		if ds.missing+ds.partial == 0 {
			continue
		}
		// Only a whole day with nothing summarized is "missing"; a day the
		// window only partly covers (or partly summarized) is "partial".
		status := BusinessCoverageDayPartial
		if ds.covered == 0 && ds.expected >= ds.hoursInDay {
			status = BusinessCoverageDayMissing
		}
		out.Days = append(out.Days, BusinessCoverageDay{Date: date, Status: status})
	}
	sort.Slice(out.Days, func(i, j int) bool { return out.Days[i].Date < out.Days[j].Date })

	out.Complete = len(out.Gaps) == 0
	out.Status = BusinessCoverageComplete
	if !out.Complete {
		status, reason := classifyCoverage(schedules[businessHourlyScheduleID])
		out.Status, out.Reason = status, reason
		if sc.Platform {
			if hourly := schedules[businessHourlyScheduleID]; hourly != nil {
				next := hourly.NextRunAt
				out.NextRunAt = &next
			}
		}
	}
	if !sc.Platform {
		out.Gaps, out.Schedules, out.NextRunAt, out.Reason = nil, nil, nil, ""
	}
	return out, nil
}

// classifyCoverage attributes a gap to the hourly schedule's live state.
func classifyCoverage(hourly *BusinessCoverageSchedule) (string, string) {
	switch {
	case hourly == nil:
		return BusinessCoverageStalled, "scheduler_missing"
	case !hourly.Enabled:
		return BusinessCoverageStalled, "schedule_paused"
	case hourly.LastStatus == "failed" || hourly.LastStatus == "blocked":
		return BusinessCoverageStalled, "schedule_failed"
	case hourly.LastStatus == "running":
		return BusinessCoverageCatchingUp, "run_in_flight"
	case hourly.ConsecutiveFailures > 0:
		return BusinessCoverageCatchingUp, "retrying"
	default:
		return BusinessCoveragePending, "awaiting_next_run"
	}
}

// readCoverageSchedules reads the two rollup schedules of the board. A
// deployment without the job queue has no row: the caller treats that as a
// missing scheduler.
func (s *Service) readCoverageSchedules(ctx context.Context, tx *sql.Tx, out map[string]*BusinessCoverageSchedule) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, enabled, next_run_at, last_status, last_error, consecutive_failures,
		        last_started_at, last_completed_window
		   FROM gatex_job_schedules
		  WHERE id IN ($1, $2)`, businessHourlyScheduleID, businessDailyScheduleID)
	if err != nil {
		return fmt.Errorf("gatex usage: read rollup schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			sc         BusinessCoverageSchedule
			started    sql.NullTime
			completed  sql.NullTime
			enabled    bool
			lastError  string
			failures   int
			lastStatus string
			nextRunAt  time.Time
			scheduleID string
		)
		if err := rows.Scan(&scheduleID, &enabled, &nextRunAt, &lastStatus, &lastError, &failures, &started, &completed); err != nil {
			return fmt.Errorf("gatex usage: scan rollup schedule: %w", err)
		}
		sc = BusinessCoverageSchedule{
			ID: scheduleID, Enabled: enabled, NextRunAt: nextRunAt, LastStatus: lastStatus,
			ConsecutiveFailures: failures, LastError: truncateCoverageError(lastError),
		}
		if started.Valid {
			at := started.Time
			sc.LastStartedAt = &at
		}
		if completed.Valid {
			at := completed.Time
			sc.LastCompletedWindow = &at
		}
		out[scheduleID] = &sc
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("gatex usage: read rollup schedules: %w", err)
	}
	return nil
}

// orderedSchedules fixes the answer's order (hourly then daily) so it does not
// depend on the map.
func orderedSchedules(m map[string]*BusinessCoverageSchedule) []BusinessCoverageSchedule {
	out := make([]BusinessCoverageSchedule, 0, len(m))
	for _, id := range []string{businessHourlyScheduleID, businessDailyScheduleID} {
		if row := m[id]; row != nil {
			out = append(out, *row)
		}
	}
	return out
}

// truncateCoverageError keeps an operator message out of a runaway length; the
// team view never receives it at all.
func truncateCoverageError(msg string) string {
	const max = 500
	if len(msg) <= max {
		return msg
	}
	return msg[:max]
}

// businessHourCeil is the first UTC hour boundary at or after t.
func businessHourCeil(t time.Time) time.Time {
	floor := businessHourFloor(t)
	if floor.Equal(t) {
		return floor
	}
	return floor.Add(time.Hour)
}
