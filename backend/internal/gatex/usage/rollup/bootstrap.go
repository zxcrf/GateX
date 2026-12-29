package rollup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// bootstrapLockClass serialises the cold-start claim across replicas; the object
// key is constant because there is exactly one claim.
const bootstrapLockClass int32 = 0x47585242 // "GXRB"

// BootstrapPlan is the cold-start backfill of #179 §4: the complete Asia/Shanghai
// days [OldestDay, TodayStart) go to the daily reconcile one day per window
// (newest first), and the closed hours of the deployment day
// [TodayStart, LastClosedHour) are rebuilt directly so the first morning of a
// new deployment is not blank.
type BootstrapPlan struct {
	OldestDay      time.Time
	TodayStart     time.Time
	LastClosedHour time.Time
	// Resumed marks a claim an earlier process made but did not finish
	// enqueueing (it crashed between the claim and the backfill).
	Resumed bool
}

// HasHistory reports whether the plan has at least one complete day to replay.
func (p BootstrapPlan) HasHistory() bool { return p.OldestDay.Before(p.TodayStart) }

// HasClosedHours reports whether the deployment day already has closed hours.
func (p BootstrapPlan) HasClosedHours() bool { return p.LastClosedHour.After(p.TodayStart) }

// BootstrapPlan reads the claim row, or plans a first one from the raw tables.
// It returns (nil, nil) once the history has been enqueued: the same deployment
// never claims again, however often it restarts.
func (s *Store) BootstrapPlan(ctx context.Context) (*BootstrapPlan, error) {
	var (
		plan     BootstrapPlan
		enqueued sql.NullTime
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT oldest_day, today_start, last_closed_hour, enqueued_at
		   FROM `+bootstrapTable+` WHERE id = 1`).
		Scan(&plan.OldestDay, &plan.TodayStart, &plan.LastClosedHour, &enqueued)
	switch {
	case err == nil:
		if enqueued.Valid {
			return nil, nil
		}
		// A DATE scans as a UTC midnight; the stored value is an Asia/Shanghai
		// calendar day, so re-anchor it before using it as a range bound.
		plan.OldestDay = dayOnly(plan.OldestDay)
		plan.Resumed = true
		return &plan, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("rollup: read bootstrap claim: %w", err)
	}

	var oldest sql.NullTime
	if err := s.db.QueryRowContext(ctx, `SELECT MIN(created_at) FROM usage_logs`).Scan(&oldest); err != nil {
		return nil, fmt.Errorf("rollup: raw history start: %w", err)
	}
	today := s.todayStart()
	plan.TodayStart = today
	plan.OldestDay = today
	if oldest.Valid {
		if day := shanghaiDayStart(oldest.Time); day.Before(today) {
			plan.OldestDay = day
		}
	}
	plan.LastClosedHour = s.lastClosedHour()
	return &plan, nil
}

// dayOnly re-anchors a calendar date to its Asia/Shanghai midnight, undoing the
// UTC midnight a DATE column scans as.
func dayOnly(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, AsiaShanghai)
}

// ClaimBootstrap takes the one-shot cold-start claim. It refuses (false) when
// another replica holds the claim lock, when the claim already exists, or when
// the rollup tables are not empty — a deployment that already has summary has
// nothing to bootstrap, and rewriting its whole history on every restart would
// be an expensive no-op at best.
func (s *Store) ClaimBootstrap(ctx context.Context, plan BootstrapPlan) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("rollup: begin bootstrap claim: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var locked bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1::int4, 0)`, bootstrapLockClass).Scan(&locked); err != nil {
		return false, fmt.Errorf("rollup: bootstrap lock: %w", err)
	}
	if !locked {
		return false, nil
	}
	// A claim that exists but never finished enqueueing is resumed, not
	// re-claimed: the windows it would insert carry the same
	// (schedule_id, window_start) unique keys, so a second attempt can only
	// complete it.
	var enqueued sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT enqueued_at FROM `+bootstrapTable+` WHERE id = 1`).Scan(&enqueued)
	switch {
	case err == nil:
		return !enqueued.Valid, nil
	case !errors.Is(err, sql.ErrNoRows):
		return false, fmt.Errorf("rollup: read bootstrap claim: %w", err)
	}
	var present bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM `+hourlyTable+` LIMIT 1)
		     OR EXISTS (SELECT 1 FROM `+dailyTable+` LIMIT 1)`).Scan(&present); err != nil {
		return false, fmt.Errorf("rollup: inspect rollup for the bootstrap: %w", err)
	}
	if present {
		s.log.Info("gatex usage rollup: cold-start backfill skipped, the rollup already holds rows")
		return false, nil
	}
	insert, err := tx.ExecContext(ctx,
		`INSERT INTO `+bootstrapTable+` (id, oldest_day, today_start, last_closed_hour)
		 VALUES (1, $1, $2, $3) ON CONFLICT (id) DO NOTHING`,
		plan.OldestDay, plan.TodayStart, plan.LastClosedHour)
	if err != nil {
		return false, fmt.Errorf("rollup: claim bootstrap: %w", err)
	}
	if n, err := insert.RowsAffected(); err != nil {
		return false, fmt.Errorf("rollup: claim bootstrap: %w", err)
	} else if n == 0 {
		return false, nil
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("rollup: commit bootstrap claim: %w", err)
	}
	s.log.Info("gatex usage rollup: cold-start backfill claimed",
		"oldest_day", plan.OldestDay.Format("2006-01-02"),
		"today_start", plan.TodayStart.Format(time.RFC3339),
		"last_closed_hour", plan.LastClosedHour.Format(time.RFC3339))
	return true, nil
}

// MarkBootstrapEnqueued records that the historical windows are in the queue, so
// no later restart enqueues them again.
func (s *Store) MarkBootstrapEnqueued(ctx context.Context, at time.Time) error {
	if _, err := s.db.ExecContext(ctx,
		`UPDATE `+bootstrapTable+` SET enqueued_at = $1 WHERE id = 1`, at.UTC()); err != nil {
		return fmt.Errorf("rollup: mark the bootstrap enqueued: %w", err)
	}
	return nil
}
