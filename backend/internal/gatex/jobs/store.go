package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Store persists and reads gatex_job_schedules. It is the only place that knows
// the table's SQL shape.
type Store struct {
	db *sql.DB
	// queueRegistered reports whether a queue name is a configured bulkhead. The
	// container sets it so UpdateOverride refuses an unknown queue before the
	// UPDATE reaches PostgreSQL.
	queueRegistered func(string) bool
	// now is the container's clock: a cadence override re-derives the watermarks
	// from it, so tests can pin the instant.
	now func() time.Time
}

// NewStore wraps a PostgreSQL pool.
func NewStore(db *sql.DB) *Store { return &Store{db: db, now: time.Now} }

// sqlExec is the subset shared by *sql.DB and *sql.Tx.
type sqlExec interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// scheduleRow is the stored form of a schedule.
type scheduleRow struct {
	ID                  string
	Kind                string
	Queue               string
	ScheduleType        ScheduleType
	Interval            time.Duration
	Cron                string
	Timezone            string
	Catchup             CatchupPolicy
	MisfireGrace        time.Duration
	MaxCatchupWindows   int
	MaxCatchupAge       time.Duration
	Timeout             time.Duration
	WindowMode          WindowMode
	WindowDelay         time.Duration
	NextWindowStart     *time.Time
	MaxAttempts         int
	Enabled             bool
	ConfigOverridden    bool
	NextRunAt           time.Time
	LastDispatched      *time.Time
	LastCompleted       *time.Time
	LastStartedAt       *time.Time
	LastFinishedAt      *time.Time
	LastStatus          string
	LastError           string
	LastWarning         string
	LastDuration        time.Duration
	ConsecutiveFailures int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

const scheduleColumns = `id, kind, queue, schedule_type, interval_seconds, cron_expr, timezone,
	catchup_policy, misfire_grace_seconds, max_catchup_windows, max_catchup_age_seconds, timeout_seconds,
	window_mode, window_delay_seconds, next_window_start, max_attempts,
	enabled, config_overridden, next_run_at, last_dispatched_window, last_completed_window,
	last_started_at, last_finished_at, last_status, last_error, last_warning, last_duration_ms,
	consecutive_failures, created_at, updated_at`

func scanSchedule(scan func(dest ...any) error) (scheduleRow, error) {
	var (
		row                            scheduleRow
		scheduleType, catchup, tz      string
		windowMode                     string
		intervalSecs, graceSecs        sql.NullInt64
		maxWindows, maxAge, timeoutSec sql.NullInt64
		windowDelaySecs                int64
		nextWindowStart                sql.NullTime
		cronExpr                       sql.NullString
		lastDispatched, lastCompleted  sql.NullTime
		lastStarted, lastFinished      sql.NullTime
		lastDurationMs                 int64
	)
	err := scan(&row.ID, &row.Kind, &row.Queue, &scheduleType, &intervalSecs, &cronExpr, &tz,
		&catchup, &graceSecs, &maxWindows, &maxAge, &timeoutSec, &windowMode, &windowDelaySecs,
		&nextWindowStart, &row.MaxAttempts, &row.Enabled, &row.ConfigOverridden,
		&row.NextRunAt, &lastDispatched, &lastCompleted, &lastStarted, &lastFinished, &row.LastStatus,
		&row.LastError, &row.LastWarning, &lastDurationMs, &row.ConsecutiveFailures, &row.CreatedAt, &row.UpdatedAt)
	if err != nil {
		return row, err
	}
	row.ScheduleType = ScheduleType(scheduleType)
	row.Catchup = CatchupPolicy(catchup)
	row.Timezone = tz
	row.Cron = cronExpr.String
	row.WindowMode = WindowMode(windowMode)
	row.WindowDelay = time.Duration(windowDelaySecs) * time.Second
	if nextWindowStart.Valid {
		t := nextWindowStart.Time
		row.NextWindowStart = &t
	}
	if intervalSecs.Valid {
		row.Interval = time.Duration(intervalSecs.Int64) * time.Second
	}
	if graceSecs.Valid {
		row.MisfireGrace = time.Duration(graceSecs.Int64) * time.Second
	}
	if maxWindows.Valid {
		row.MaxCatchupWindows = int(maxWindows.Int64)
	}
	if maxAge.Valid {
		row.MaxCatchupAge = time.Duration(maxAge.Int64) * time.Second
	}
	if timeoutSec.Valid {
		row.Timeout = time.Duration(timeoutSec.Int64) * time.Second
	}
	if lastDispatched.Valid {
		t := lastDispatched.Time
		row.LastDispatched = &t
	}
	if lastCompleted.Valid {
		t := lastCompleted.Time
		row.LastCompleted = &t
	}
	if lastStarted.Valid {
		t := lastStarted.Time
		row.LastStartedAt = &t
	}
	if lastFinished.Valid {
		t := lastFinished.Time
		row.LastFinishedAt = &t
	}
	row.LastDuration = time.Duration(lastDurationMs) * time.Millisecond
	return row, nil
}

func (s *Store) scanOne(ctx context.Context, q string, args ...any) (scheduleRow, error) {
	return scanSchedule(s.db.QueryRowContext(ctx, q, args...).Scan)
}

// UpsertDefault writes a deployment default. A row an operator has overridden
// (config_overridden = true) is left untouched, so runtime overrides survive
// restarts and redeploys.
//
// The watermarks are progress, not declaration: an existing row keeps its
// next_run_at and next_window_start while the window mode is unchanged (a restart
// neither loses progress nor replays it). Only a mode switch re-anchors them,
// because a forward watermark is not a closed-mode anchor.
func (s *Store) UpsertDefault(ctx context.Context, tx sqlExec, spec ScheduleSpec, nextRunAt time.Time, nextWindowStart *time.Time) error {
	interval := sql.NullInt64{}
	if spec.Type() == ScheduleInterval {
		interval = sql.NullInt64{Int64: int64(spec.Every / time.Second), Valid: true}
	}
	cronExpr := sql.NullString{}
	if spec.Type() == ScheduleCron {
		cronExpr = sql.NullString{String: spec.Cron, Valid: true}
	}
	anchor := sql.NullTime{}
	if nextWindowStart != nil {
		anchor = sql.NullTime{Time: nextWindowStart.UTC(), Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO gatex_job_schedules (
			id, kind, queue, schedule_type, interval_seconds, cron_expr, timezone,
			catchup_policy, misfire_grace_seconds, max_catchup_windows, max_catchup_age_seconds,
			timeout_seconds, window_mode, window_delay_seconds, next_window_start, max_attempts,
			enabled, config_overridden, next_run_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,FALSE,$18)
		ON CONFLICT (id) DO UPDATE SET
			kind = EXCLUDED.kind,
			queue = EXCLUDED.queue,
			schedule_type = EXCLUDED.schedule_type,
			interval_seconds = EXCLUDED.interval_seconds,
			cron_expr = EXCLUDED.cron_expr,
			timezone = EXCLUDED.timezone,
			catchup_policy = EXCLUDED.catchup_policy,
			misfire_grace_seconds = EXCLUDED.misfire_grace_seconds,
			max_catchup_windows = EXCLUDED.max_catchup_windows,
			max_catchup_age_seconds = EXCLUDED.max_catchup_age_seconds,
			timeout_seconds = EXCLUDED.timeout_seconds,
			window_mode = EXCLUDED.window_mode,
			window_delay_seconds = EXCLUDED.window_delay_seconds,
			max_attempts = EXCLUDED.max_attempts,
			next_window_start = CASE
				WHEN gatex_job_schedules.window_mode <> EXCLUDED.window_mode THEN EXCLUDED.next_window_start
				WHEN EXCLUDED.window_mode = 'closed'
					AND gatex_job_schedules.next_window_start IS NULL THEN EXCLUDED.next_window_start
				ELSE gatex_job_schedules.next_window_start
			END,
			next_run_at = CASE
				WHEN gatex_job_schedules.window_mode <> EXCLUDED.window_mode THEN EXCLUDED.next_run_at
				WHEN EXCLUDED.window_mode = 'closed'
					AND gatex_job_schedules.next_window_start IS NULL THEN EXCLUDED.next_run_at
				ELSE gatex_job_schedules.next_run_at
			END,
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
		WHERE gatex_job_schedules.config_overridden = FALSE`,
		spec.ID, spec.Kind, spec.Queue, string(spec.Type()), interval, cronExpr, spec.Timezone,
		string(spec.Catchup), int64(spec.MisfireGrace/time.Second), spec.MaxCatchupWindows,
		int64(spec.MaxCatchupAge/time.Second), int64(spec.Timeout/time.Second),
		string(spec.WindowMode), int64(spec.WindowDelay/time.Second), anchor, spec.MaxAttempts,
		!spec.Disabled, nextRunAt.UTC())
	if err != nil {
		return fmt.Errorf("jobs: upsert schedule %s: %w", spec.ID, err)
	}
	return nil
}

// Get returns one schedule row.
func (s *Store) Get(ctx context.Context, id string) (scheduleRow, error) {
	row, err := s.scanOne(ctx, `SELECT `+scheduleColumns+` FROM gatex_job_schedules WHERE id = $1`, id)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrUnknownSchedule
	}
	if err != nil {
		return row, fmt.Errorf("jobs: get schedule %s: %w", id, err)
	}
	return row, nil
}

// List returns every schedule, ordered by ID.
func (s *Store) List(ctx context.Context) ([]scheduleRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduleColumns+` FROM gatex_job_schedules ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("jobs: list schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []scheduleRow
	for rows.Next() {
		row, err := scanSchedule(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("jobs: scan schedule: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Due returns the enabled schedules whose next window is due, oldest first.
// Blocked schedules are excluded until an operator retries the discarded job.
func (s *Store) Due(ctx context.Context, now time.Time, limit int) ([]scheduleRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduleColumns+`
		FROM gatex_job_schedules
		WHERE enabled = TRUE AND last_status <> 'blocked' AND next_run_at <= $1
		ORDER BY next_run_at, id
		LIMIT $2`, now.UTC(), limit)
	if err != nil {
		return nil, fmt.Errorf("jobs: due schedules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []scheduleRow
	for rows.Next() {
		row, err := scanSchedule(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("jobs: scan due schedule: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// LockState loads and row-locks one schedule inside tx, so a dispatch decision
// and its watermark advance are atomic against another replica.
func (s *Store) LockState(ctx context.Context, tx *sql.Tx, id string) (scheduleRow, error) {
	row, err := scanSchedule(tx.QueryRowContext(ctx, `SELECT `+scheduleColumns+`
		FROM gatex_job_schedules WHERE id = $1 FOR UPDATE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrUnknownSchedule
	}
	if err != nil {
		return row, fmt.Errorf("jobs: lock schedule %s: %w", id, err)
	}
	return row, nil
}

// Advance records that the plan's windows were dispatched, moving the watermarks
// and (in closed mode) the anchor of the window still to run.
func (s *Store) Advance(ctx context.Context, tx *sql.Tx, id string, plan dispatchPlan, startedAt time.Time) error {
	var last Window
	for _, w := range plan.Windows {
		if w.Window.Start.After(last.Start) {
			last = w.Window
		}
	}
	seqStart := sql.NullTime{}
	if !last.IsZero() {
		seqStart = sql.NullTime{Time: last.Start.UTC(), Valid: true}
	}
	nextWindowStart := sql.NullTime{}
	if plan.NextWindowStart != nil {
		nextWindowStart = sql.NullTime{Time: plan.NextWindowStart.UTC(), Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE gatex_job_schedules SET
			next_run_at = $2,
			next_window_start = $3,
			last_dispatched_window = CASE
				WHEN $4::timestamptz IS NULL THEN last_dispatched_window
				ELSE GREATEST(COALESCE(last_dispatched_window, $4::timestamptz), $4::timestamptz)
			END,
			last_started_at = $5,
			last_status = CASE WHEN last_status = 'blocked' THEN last_status ELSE 'running' END,
			updated_at = NOW()
		WHERE id = $1`, id, plan.NextRunAt.UTC(), nextWindowStart, seqStart, startedAt.UTC())
	if err != nil {
		return fmt.Errorf("jobs: advance schedule %s: %w", id, err)
	}
	return nil
}

// SetWarning stores the last dispatch warning (a truncated or aged-out gap).
func (s *Store) SetWarning(ctx context.Context, tx sqlExec, id, warning string) error {
	_, err := tx.ExecContext(ctx, `UPDATE gatex_job_schedules SET last_warning = $2, updated_at = NOW() WHERE id = $1`, id, warning)
	return err
}

// RecordSuccess records a completed window.
func (s *Store) RecordSuccess(ctx context.Context, id string, windowStart time.Time, duration time.Duration) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE gatex_job_schedules SET
			last_completed_window = GREATEST(COALESCE(last_completed_window, $2::timestamptz), $2::timestamptz),
			last_finished_at = NOW(),
			last_duration_ms = $3,
			last_status = 'succeeded',
			last_error = '',
			consecutive_failures = 0,
			updated_at = NOW()
		WHERE id = $1`, id, windowStart.UTC(), duration.Milliseconds())
	if err != nil {
		return fmt.Errorf("jobs: record success %s: %w", id, err)
	}
	return nil
}

// RecordFailure records a failed or cancelled attempt; block marks the schedule
// blocked (an oldest-first chain must never step over a consumed window).
func (s *Store) RecordFailure(ctx context.Context, id, message string, duration time.Duration, block bool) error {
	status := "failed"
	if block {
		status = "blocked"
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE gatex_job_schedules SET
			last_finished_at = NOW(),
			last_duration_ms = $2,
			last_status = $3,
			last_error = $4,
			consecutive_failures = consecutive_failures + 1,
			updated_at = NOW()
		WHERE id = $1`, id, duration.Milliseconds(), status, message)
	if err != nil {
		return fmt.Errorf("jobs: record failure %s: %w", id, err)
	}
	return nil
}

// SetBlocked marks the schedule blocked without an attempt (operator cancel of
// a schedule window, or a dead letter observed out of band).
func (s *Store) SetBlocked(ctx context.Context, id, message string) error {
	return s.RecordFailure(ctx, id, message, 0, true)
}

// RecordReplayCompletion lets a successful manual or backfilled window close the
// dispatch frontier it occupied.
//
// A replay shares the (schedule_id, window_start) key with the natural window, so
// when a replay is already live the dispatcher's insert for that window is
// deduped — yet the dispatcher still advances last_dispatched_window. Without this
// repair the window would stay "in flight" forever (nothing ever writes
// last_completed_window for a replay) and an oldest-first chain would wait on it
// for good. The update is bounded by the frontier: it never moves
// last_completed_window past last_dispatched_window, and it never invents a
// completion when the dispatcher has not dispatched anything.
func (s *Store) RecordReplayCompletion(ctx context.Context, id string, windowStart time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE gatex_job_schedules SET
			last_completed_window = GREATEST(COALESCE(last_completed_window, $2::timestamptz), $2::timestamptz),
			updated_at = NOW()
		WHERE id = $1
			AND last_dispatched_window IS NOT NULL
			AND $2::timestamptz <= last_dispatched_window`, id, windowStart.UTC())
	if err != nil {
		return fmt.Errorf("jobs: record replay completion %s: %w", id, err)
	}
	return nil
}

// UpdateOverride applies an operator override and sets config_overridden so the
// deployment defaults never overwrite it again.
//
// The override is validated (cadence exclusivity and syntax, numeric CHECK
// bounds, registered queue) before the UPDATE, and a row that does not exist is
// reported as ErrUnknownSchedule instead of silently doing nothing.
//
// A cadence change (every, cron, timezone, window mode or delay) re-derives
// next_run_at — and a closed schedule's next_window_start — from now inside the
// same row-locked transaction, so an operator's new firing point takes effect on
// the next scan instead of after the old cadence's next window.
func (s *Store) UpdateOverride(ctx context.Context, id string, upd ScheduleUpdate) error {
	if err := upd.Validate(s.queueRegistered); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("jobs: update schedule %s: %w", id, err)
	}
	defer func() { _ = tx.Rollback() }()

	row, err := s.LockState(ctx, tx, id)
	if err != nil {
		return err
	}
	nextRunAt, nextWindowStart := row.NextRunAt, row.NextWindowStart
	if upd.changesCadence(row) {
		now := s.now
		if now == nil {
			now = time.Now
		}
		if nextRunAt, nextWindowStart, err = watermarksAfter(row.withOverride(upd), now()); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidArgument, err)
		}
	}
	anchor := sql.NullTime{}
	if nextWindowStart != nil {
		anchor = sql.NullTime{Time: nextWindowStart.UTC(), Valid: true}
	}

	sets := []string{"config_overridden = TRUE", "updated_at = NOW()"}
	args := []any{id, nextRunAt.UTC(), anchor}
	sets = append(sets, "next_run_at = $2", "next_window_start = $3")
	add := func(column string, value any) {
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if upd.Every != nil {
		// An interval override also clears the cron column: the table's CHECK
		// constraint keeps the two cadences mutually exclusive.
		sets = append(sets, "schedule_type = 'interval'", "cron_expr = NULL")
		add("interval_seconds", int64(*upd.Every/time.Second))
	}
	if upd.Cron != nil {
		sets = append(sets, "schedule_type = 'cron'", "interval_seconds = NULL")
		add("cron_expr", strings.TrimSpace(*upd.Cron))
	}
	if upd.Timezone != nil {
		add("timezone", strings.TrimSpace(*upd.Timezone))
	}
	if upd.WindowMode != nil {
		add("window_mode", string(*upd.WindowMode))
	}
	if upd.WindowDelay != nil {
		add("window_delay_seconds", int64(*upd.WindowDelay/time.Second))
	}
	if upd.MaxAttempts != nil {
		add("max_attempts", *upd.MaxAttempts)
	}
	if upd.Enabled != nil {
		add("enabled", *upd.Enabled)
	}
	if upd.Catchup != nil {
		add("catchup_policy", string(*upd.Catchup))
	}
	if upd.MisfireGrace != nil {
		add("misfire_grace_seconds", int64(*upd.MisfireGrace/time.Second))
	}
	if upd.MaxCatchupWindows != nil {
		add("max_catchup_windows", *upd.MaxCatchupWindows)
	}
	if upd.MaxCatchupAge != nil {
		add("max_catchup_age_seconds", int64(*upd.MaxCatchupAge/time.Second))
	}
	if upd.Timeout != nil {
		add("timeout_seconds", int64(*upd.Timeout/time.Second))
	}
	if upd.Queue != nil {
		add("queue", strings.TrimSpace(*upd.Queue))
	}
	res, err := tx.ExecContext(ctx, `UPDATE gatex_job_schedules SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...)
	if err != nil {
		return fmt.Errorf("jobs: update schedule %s: %w", id, err)
	}
	if affected, err := res.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("%w: %s", ErrUnknownSchedule, id)
	}
	return tx.Commit()
}

// changesCadence reports whether an override moves this row's firing point, which
// is what makes the store re-derive the watermarks. A field that cannot move it —
// a timezone on an interval row, a window delay on a forward row, a window mode
// equal to the current one — leaves the watermarks alone, so an innocuous PUT does
// not silently re-time a live schedule.
func (u ScheduleUpdate) changesCadence(row scheduleRow) bool {
	if u.Every != nil || u.Cron != nil {
		return true
	}
	// A timezone only moves cron fires: interval windows are absolute durations.
	if u.Timezone != nil && row.spec().Type() == ScheduleCron {
		return true
	}
	if u.WindowMode != nil {
		return row.WindowMode != *u.WindowMode
	}
	// A delay only re-times a closed schedule's trigger.
	if u.WindowDelay != nil {
		return row.WindowMode == WindowModeClosed
	}
	return false
}

// withOverride returns the row as it will look after upd, so the derived
// watermarks are computed from the post-update cadence.
func (r scheduleRow) withOverride(upd ScheduleUpdate) scheduleRow {
	out := r
	if upd.Every != nil {
		out.ScheduleType, out.Interval, out.Cron = ScheduleInterval, *upd.Every, ""
	}
	if upd.Cron != nil {
		out.ScheduleType, out.Cron, out.Interval = ScheduleCron, strings.TrimSpace(*upd.Cron), 0
	}
	if upd.Timezone != nil {
		out.Timezone = strings.TrimSpace(*upd.Timezone)
	}
	if upd.Queue != nil {
		out.Queue = strings.TrimSpace(*upd.Queue)
	}
	if upd.Catchup != nil {
		out.Catchup = *upd.Catchup
	}
	if upd.MisfireGrace != nil {
		out.MisfireGrace = *upd.MisfireGrace
	}
	if upd.MaxCatchupWindows != nil {
		out.MaxCatchupWindows = *upd.MaxCatchupWindows
	}
	if upd.MaxCatchupAge != nil {
		out.MaxCatchupAge = *upd.MaxCatchupAge
	}
	if upd.Timeout != nil {
		out.Timeout = *upd.Timeout
	}
	if upd.WindowMode != nil {
		out.WindowMode = *upd.WindowMode
	}
	if upd.WindowDelay != nil {
		out.WindowDelay = *upd.WindowDelay
	}
	if upd.MaxAttempts != nil {
		out.MaxAttempts = *upd.MaxAttempts
	}
	if upd.Enabled != nil {
		out.Enabled = *upd.Enabled
	}
	return out
}

// ClearBlocked lets an operator resume an oldest-first chain after retrying the
// dead-lettered job.
func (s *Store) ClearBlocked(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE gatex_job_schedules
		SET last_status = CASE WHEN last_status = 'blocked' THEN 'idle' ELSE last_status END, updated_at = NOW()
		WHERE id = $1`, id)
	return err
}

// ResetNextRun points a schedule's next window at the given boundary (backfill
// and TriggerNow).
func (s *Store) ResetNextRun(ctx context.Context, id string, nextRunAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE gatex_job_schedules SET next_run_at = $2, updated_at = NOW() WHERE id = $1`, id, nextRunAt.UTC())
	return err
}
