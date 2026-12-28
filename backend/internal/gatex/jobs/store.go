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
}

// NewStore wraps a PostgreSQL pool.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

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
	enabled, config_overridden, next_run_at, last_dispatched_window, last_completed_window,
	last_started_at, last_finished_at, last_status, last_error, last_warning, last_duration_ms,
	consecutive_failures, created_at, updated_at`

func scanSchedule(scan func(dest ...any) error) (scheduleRow, error) {
	var (
		row                            scheduleRow
		scheduleType, catchup, tz      string
		intervalSecs, graceSecs        sql.NullInt64
		maxWindows, maxAge, timeoutSec sql.NullInt64
		cronExpr                       sql.NullString
		lastDispatched, lastCompleted  sql.NullTime
		lastStarted, lastFinished      sql.NullTime
		lastDurationMs                 int64
	)
	err := scan(&row.ID, &row.Kind, &row.Queue, &scheduleType, &intervalSecs, &cronExpr, &tz,
		&catchup, &graceSecs, &maxWindows, &maxAge, &timeoutSec, &row.Enabled, &row.ConfigOverridden,
		&row.NextRunAt, &lastDispatched, &lastCompleted, &lastStarted, &lastFinished, &row.LastStatus,
		&row.LastError, &row.LastWarning, &lastDurationMs, &row.ConsecutiveFailures, &row.CreatedAt, &row.UpdatedAt)
	if err != nil {
		return row, err
	}
	row.ScheduleType = ScheduleType(scheduleType)
	row.Catchup = CatchupPolicy(catchup)
	row.Timezone = tz
	row.Cron = cronExpr.String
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
func (s *Store) UpsertDefault(ctx context.Context, tx sqlExec, spec ScheduleSpec, nextRunAt time.Time) error {
	interval := sql.NullInt64{}
	if spec.Type() == ScheduleInterval {
		interval = sql.NullInt64{Int64: int64(spec.Every / time.Second), Valid: true}
	}
	cronExpr := sql.NullString{}
	if spec.Type() == ScheduleCron {
		cronExpr = sql.NullString{String: spec.Cron, Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO gatex_job_schedules (
			id, kind, queue, schedule_type, interval_seconds, cron_expr, timezone,
			catchup_policy, misfire_grace_seconds, max_catchup_windows, max_catchup_age_seconds,
			timeout_seconds, enabled, config_overridden, next_run_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,FALSE,$14)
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
			enabled = EXCLUDED.enabled,
			updated_at = NOW()
		WHERE gatex_job_schedules.config_overridden = FALSE`,
		spec.ID, spec.Kind, spec.Queue, string(spec.Type()), interval, cronExpr, spec.Timezone,
		string(spec.Catchup), int64(spec.MisfireGrace/time.Second), spec.MaxCatchupWindows,
		int64(spec.MaxCatchupAge/time.Second), int64(spec.Timeout/time.Second), !spec.Disabled,
		nextRunAt.UTC())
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

// Advance records that the windows up to last were dispatched and the next one
// starts at nextRunAt.
func (s *Store) Advance(ctx context.Context, tx *sql.Tx, id string, nextRunAt time.Time, last Window, startedAt time.Time) error {
	seqStart := sql.NullTime{}
	if !last.IsZero() {
		seqStart = sql.NullTime{Time: last.Start.UTC(), Valid: true}
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE gatex_job_schedules SET
			next_run_at = $2,
			last_dispatched_window = CASE
				WHEN $3::timestamptz IS NULL THEN last_dispatched_window
				ELSE GREATEST(COALESCE(last_dispatched_window, $3::timestamptz), $3::timestamptz)
			END,
			last_started_at = $4,
			last_status = CASE WHEN last_status = 'blocked' THEN last_status ELSE 'running' END,
			updated_at = NOW()
		WHERE id = $1`, id, nextRunAt.UTC(), seqStart, startedAt.UTC())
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

// UpdateOverride applies an operator override and sets config_overridden so the
// deployment defaults never overwrite it again.
//
// The override is validated (cadence exclusivity and syntax, numeric CHECK
// bounds, registered queue) before the UPDATE, and a row that does not exist is
// reported as ErrUnknownSchedule instead of silently doing nothing.
func (s *Store) UpdateOverride(ctx context.Context, id string, upd ScheduleUpdate) error {
	if err := upd.Validate(s.queueRegistered); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}
	sets := []string{"config_overridden = TRUE", "updated_at = NOW()"}
	args := []any{id}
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
	res, err := s.db.ExecContext(ctx, `UPDATE gatex_job_schedules SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...)
	if err != nil {
		return fmt.Errorf("jobs: update schedule %s: %w", id, err)
	}
	if affected, err := res.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("%w: %s", ErrUnknownSchedule, id)
	}
	return nil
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
