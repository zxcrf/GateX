//go:build integration

package gatex

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage/rollup"
)

// The outage-recovery cases of #179 §4: a short stop is repaired by the hourly
// schedule alone, a multi-day stop by one daily window per missed day, and a
// cold start by the one-shot bootstrap. The handlers are driven with explicit
// windows and a pinned clock, which is what the closed-window dispatcher would
// hand them.

type rollupClock struct{ at atomic.Pointer[time.Time] }

func (c *rollupClock) Now() time.Time { return *c.at.Load() }
func (c *rollupClock) Set(at time.Time) {
	v := at
	c.at.Store(&v)
}

type rollupEnv struct {
	t    *testing.T
	db   *testharness.DB
	st   *rollup.Store
	clk  *rollupClock
	m    *Module
	acct int64
	user int64
	key  int64
}

func newRollupEnv(t *testing.T) *rollupEnv {
	t.Helper()
	db := testharness.New(t)
	clk := &rollupClock{}
	clk.Set(time.Date(2026, 3, 5, 2, 0, 0, 0, time.UTC))
	st := rollup.New(db.DB, rollup.Options{Logger: rollupQuiet(), Now: clk.Now})
	e := &rollupEnv{t: t, db: db, st: st, clk: clk}
	e.m = &Module{log: rollupQuiet(), Rollup: st, opt: Options{UsageRollup: UsageRollupOptions{AutoBackfillOnStartup: true}}}
	require.NoError(t, db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acc','anthropic','oauth') RETURNING id`).Scan(&e.acct))
	require.NoError(t, db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash) VALUES ('u@x.test','x') RETURNING id`).Scan(&e.user))
	require.NoError(t, db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-rollup','k') RETURNING id`, e.user).Scan(&e.key))
	return e
}

func rollupQuiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// traffic writes one usage row per hour of [from, to) (UTC), one token and half
// a cent each, the shape a steady gateway produces.
func (e *rollupEnv) traffic(from, to time.Time) {
	e.t.Helper()
	for at := from; at.Before(to); at = at.Add(time.Hour) {
		_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model,
  input_tokens, output_tokens, actual_cost, total_cost, created_at)
VALUES ($1,$2,$3,'m-a',1,0,0.5,0.5,$4)`, e.user, e.key, e.acct, at.Add(5*time.Minute))
		require.NoError(e.t, err)
	}
}

// runHourlyWindows drives every hourly trigger the closed cron would dispatch
// over [from, to), in order.
func (e *rollupEnv) runHourlyWindows(from, to, now time.Time) {
	e.t.Helper()
	for at := from; at.Before(to); at = at.Add(time.Hour) {
		win := jobs.Window{Start: at, End: at.Add(time.Hour)}
		require.NoError(e.t, e.m.runUsageHourlyRollupAt(context.Background(), win, now))
	}
}

// runDailyWindows drives every daily trigger over the Asia/Shanghai days
// [from, to), in order.
func (e *rollupEnv) runDailyWindows(from, to, now time.Time) {
	e.t.Helper()
	for at := from; at.Before(to); at = at.AddDate(0, 0, 1) {
		win := jobs.Window{Start: at, End: at.AddDate(0, 0, 1)}
		require.NoError(e.t, e.m.runUsageDailyReconcileAt(context.Background(), win, now))
	}
}

func (e *rollupEnv) scalar(query string, args ...any) int64 {
	e.t.Helper()
	var n int64
	require.NoError(e.t, e.db.QueryRow(query, args...).Scan(&n))
	return n
}

func dayStart(t time.Time) time.Time {
	y, m, d := t.In(rollup.AsiaShanghai).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, rollup.AsiaShanghai)
}

// Case A: the service stops at 10:00, usage keeps landing until 13:00, and the
// 13:15 restart rebuilds exactly the three closed hours from the raw table.
func TestUsageRollupShortOutageRepairsTheClosedHours(t *testing.T) {
	e := newRollupEnv(t)
	local := time.Date(2026, 3, 2, 0, 0, 0, 0, rollup.AsiaShanghai)
	now := local.Add(13*time.Hour + 15*time.Minute)
	e.clk.Set(now)
	e.traffic(local.Add(10*time.Hour), local.Add(13*time.Hour))

	// The dispatcher hands over the three hourly windows that closed while the
	// service was down.
	e.runHourlyWindows(local.Add(10*time.Hour), local.Add(13*time.Hour), now)

	require.EqualValues(t, 3, e.scalar(`SELECT COUNT(DISTINCT bucket_hour) FROM gatex_usage_hourly`))
	require.EqualValues(t, 3, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage
		WHERE granularity='hour' AND bucket_start >= $1`, local.Add(10*time.Hour).UTC()))
	require.EqualValues(t, 1, e.scalar(`SELECT requests FROM gatex_usage_hourly WHERE bucket_hour = $1`,
		local.Add(10*time.Hour).UTC()))
	// Every bucket matches the raw table exactly.
	require.EqualValues(t, 0, e.scalar(`SELECT COUNT(*) FROM (
		SELECT date_trunc('hour', created_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS bucket_hour,
		       COUNT(*) AS raw_requests
		  FROM usage_logs WHERE created_at >= $1 AND created_at < $2
		 GROUP BY 1) r
		FULL JOIN (SELECT bucket_hour, requests FROM gatex_usage_hourly) h USING (bucket_hour)
		WHERE h.requests IS DISTINCT FROM r.raw_requests`, local.UTC(), now.UTC()))
	// The daily table belongs to the daily reconcile: the hourly pass never
	// writes it.
	require.EqualValues(t, 0, e.scalar(`SELECT COUNT(*) FROM gatex_usage_daily`))
}

// Case B: a three-day outage. The hourly schedule must not rescan the days
// before today (the daily reconcile owns them, once per day), and the result of
// both layers matches the raw table.
func TestUsageRollupMultiDayOutageUsesOneDailyWindowPerDay(t *testing.T) {
	e := newRollupEnv(t)
	today := time.Date(2026, 3, 5, 0, 0, 0, 0, rollup.AsiaShanghai)
	now := today.Add(11*time.Hour + 20*time.Minute)
	e.clk.Set(now)
	// The outage started at the beginning of 3/2: three whole days of history
	// (3/2..3/4) plus the deployment morning (3/5, closed hours 00:00-11:00).
	history := today.AddDate(0, 0, -3)
	e.traffic(history, today)
	e.traffic(today, today.Add(10*time.Hour))

	// The dispatcher replays every missed hourly and daily window in order.
	e.runHourlyWindows(history, today.Add(10*time.Hour), now)
	e.runDailyWindows(history, today, now)

	// Three historical days: 24 hours each in the hourly table, one row per day
	// in the daily table, and both watermarks.
	require.EqualValues(t, 3, e.scalar(`SELECT COUNT(*) FROM gatex_usage_daily`))
	require.EqualValues(t, 3, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage WHERE granularity='day'`))
	require.EqualValues(t, 3*24, e.scalar(`SELECT COUNT(*) FROM gatex_usage_hourly WHERE bucket_hour < $1`, today.UTC()))
	require.EqualValues(t, 10, e.scalar(`SELECT COUNT(*) FROM gatex_usage_hourly WHERE bucket_hour >= $1`, today.UTC()))
	require.EqualValues(t, 24, e.scalar(`SELECT requests FROM gatex_usage_daily WHERE bucket_day = $1`, history))
	require.EqualValues(t, 24*3+10, e.scalar(`SELECT SUM(requests) FROM gatex_usage_hourly`))
	require.EqualValues(t, 24*3, e.scalar(`SELECT SUM(requests) FROM gatex_usage_daily`))
	require.EqualValues(t, 24*3+10, e.scalar(`SELECT COUNT(*) FROM usage_logs`), "every raw row is represented")

	// Zero duplicate scanning: the old hourly windows are no-ops, so the
	// computed_at the daily reconcile left behind does not move.
	var computedBefore time.Time
	require.NoError(t, e.db.QueryRow(`SELECT computed_at FROM gatex_usage_rollup_coverage
		WHERE granularity='hour' AND bucket_start = $1`, history.Add(5*time.Hour).UTC()).Scan(&computedBefore))
	e.runHourlyWindows(history, today, now)
	var computedAfter time.Time
	require.NoError(t, e.db.QueryRow(`SELECT computed_at FROM gatex_usage_rollup_coverage
		WHERE granularity='hour' AND bucket_start = $1`, history.Add(5*time.Hour).UTC()).Scan(&computedAfter))
	require.True(t, computedBefore.Equal(computedAfter), "a skipped hourly window must not rewrite history")
	require.EqualValues(t, 24*3+10, e.scalar(`SELECT SUM(requests) FROM gatex_usage_hourly`))
}

// The daily reconcile re-reads yesterday's 24 hours from the raw tables before it
// compacts: the hourly schedule never looks back into yesterday, so a call that
// finished late (and the task label written with it) reaches both layers only
// through this pass.
func TestUsageRollupDailyReconcileAbsorbsLateData(t *testing.T) {
	e := newRollupEnv(t)
	ctx := context.Background()
	yesterday := time.Date(2026, 3, 4, 0, 0, 0, 0, rollup.AsiaShanghai)
	today := yesterday.AddDate(0, 0, 1)
	// 00:20 the next day: yesterday's daily window closed 15 minutes ago.
	now := today.Add(20 * time.Minute)
	e.clk.Set(now)
	e.traffic(yesterday, today)

	// While the service ran, the hourly schedule covered the day up to 22:00. The
	// 23:00 bucket is the known gap: its window only closes after midnight, when
	// the hourly handler leaves it to the daily reconcile.
	e.clk.Set(yesterday.Add(23*time.Hour + 30*time.Minute))
	e.runHourlyWindows(yesterday, today.Add(-time.Hour), e.clk.Now())
	require.EqualValues(t, 23, e.scalar(`SELECT COUNT(*) FROM gatex_usage_hourly`))

	// A late call finishes at 23:40 and its label lands with it.
	lateAt := yesterday.Add(23*time.Hour + 40*time.Minute)
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, request_id,
  input_tokens, output_tokens, actual_cost, total_cost, created_at)
VALUES ($1,$2,$3,'m-a','late-req',5,1,0.5,0.5,$4)`, e.user, e.key, e.acct, lateAt)
	require.NoError(t, err)
	_, err = e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro)
VALUES ('late-req',$1,200,$2,'software')`, e.key, lateAt)
	require.NoError(t, err)

	e.clk.Set(now)
	require.NoError(t, e.m.runUsageDailyReconcileAt(ctx, jobs.Window{Start: yesterday, End: today}, now))

	// Both the hour bucket and the day bucket absorbed the late call and its label.
	lastHour := yesterday.Add(23 * time.Hour).UTC()
	require.EqualValues(t, 1, e.scalar(`SELECT requests FROM gatex_usage_hourly
		WHERE bucket_hour = $1 AND task_macro = 'unlabelled'`, lastHour), "the on-time call stays unlabelled")
	require.EqualValues(t, 1, e.scalar(`SELECT requests FROM gatex_usage_hourly
		WHERE bucket_hour = $1 AND task_macro = 'software'`, lastHour))
	require.EqualValues(t, 25, e.scalar(`SELECT SUM(requests) FROM gatex_usage_daily WHERE bucket_day = $1`, yesterday))
	require.EqualValues(t, 1, e.scalar(`SELECT requests FROM gatex_usage_daily
		WHERE bucket_day = $1 AND task_macro = 'software'`, yesterday))

	// Both watermarks say the slice was re-read.
	var hourReconciled, dayReconciled bool
	require.NoError(t, e.db.QueryRow(`SELECT reconciled_at IS NOT NULL FROM gatex_usage_rollup_coverage
		WHERE granularity='hour' AND bucket_start = $1`, lastHour).Scan(&hourReconciled))
	require.True(t, hourReconciled, "the hour watermark records the calibration")
	require.NoError(t, e.db.QueryRow(`SELECT reconciled_at IS NOT NULL FROM gatex_usage_rollup_coverage
		WHERE granularity='day' AND bucket_start = $1`, yesterday).Scan(&dayReconciled))
	require.True(t, dayReconciled)
}

// Case C: a cold start over ten days of raw history, two replicas booting at
// once, then a restart. Exactly one claim, the history enqueued once newest
// first, the deployment morning rebuilt directly.
func TestUsageRollupColdStartBootstrapsOnce(t *testing.T) {
	e := newRollupEnv(t)
	ctx := e.startQueue(t)

	today := time.Date(2026, 3, 12, 0, 0, 0, 0, rollup.AsiaShanghai)
	now := today.Add(10*time.Hour + 20*time.Minute)
	e.clk.Set(now)
	history := today.AddDate(0, 0, -10)
	e.traffic(history, today)
	e.traffic(today, today.Add(9*time.Hour))

	// Two replicas boot at the same time.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = e.m.bootstrapUsageRollup(ctx, now)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		require.NoErrorf(t, err, "replica %d", i)
	}
	require.EqualValues(t, 1, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_bootstrap`),
		"the claim is single-row")

	// Ten daily windows, enqueued once, newest first.
	type window struct {
		ScheduleID string `json:"schedule_id"`
		Start      string `json:"window_start"`
		End        string `json:"window_end"`
	}
	rows, err := e.db.Query(`SELECT args FROM river_job WHERE kind = $1 ORDER BY id`, jobs.KindScheduleWindow)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	windows := []window{}
	for rows.Next() {
		var raw []byte
		require.NoError(t, rows.Scan(&raw))
		var w window
		require.NoError(t, json.Unmarshal(raw, &w))
		windows = append(windows, w)
	}
	require.NoError(t, rows.Err())
	require.Len(t, windows, 10, "one window per historical day, nothing else")
	for i, w := range windows {
		require.Equal(t, usageDailyReconcileScheduleID, w.ScheduleID)
		if i == 0 {
			continue
		}
		prev, err := time.Parse(time.RFC3339Nano, windows[i-1].Start)
		require.NoError(t, err)
		cur, err := time.Parse(time.RFC3339Nano, w.Start)
		require.NoError(t, err)
		require.True(t, cur.Before(prev), "newest first: %s after %s", cur, prev)
	}

	// The deployment day was rebuilt directly: its closed hours are there.
	require.EqualValues(t, 9, e.scalar(`SELECT COUNT(*) FROM gatex_usage_hourly WHERE bucket_hour >= $1`, today.UTC()))
	require.EqualValues(t, 0, e.scalar(`SELECT COUNT(*) FROM gatex_usage_daily`), "no day closed yet")

	// Working the enqueued windows fills the history into both layers.
	for _, w := range windows {
		start, err := time.Parse(time.RFC3339Nano, w.Start)
		require.NoError(t, err)
		end, err := time.Parse(time.RFC3339Nano, w.End)
		require.NoError(t, err)
		require.NoError(t, e.m.runUsageDailyReconcileAt(ctx, jobs.Window{Start: start, End: end}, now))
	}
	require.EqualValues(t, 10, e.scalar(`SELECT COUNT(*) FROM gatex_usage_daily`))
	require.EqualValues(t, 10, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_coverage WHERE granularity='day'`))
	require.EqualValues(t, 10*24+9, e.scalar(`SELECT SUM(requests) FROM gatex_usage_hourly`))
	require.EqualValues(t, 10*24, e.scalar(`SELECT SUM(requests) FROM gatex_usage_daily`))
	require.EqualValues(t, 10*24+9, e.scalar(`SELECT COUNT(*) FROM usage_logs`))

	// A restart does not enqueue again.
	before := e.scalar(`SELECT COUNT(*) FROM river_job WHERE kind = $1`, jobs.KindScheduleWindow)
	require.NoError(t, e.m.bootstrapUsageRollup(ctx, now.Add(6*time.Hour)))
	require.EqualValues(t, before, e.scalar(`SELECT COUNT(*) FROM river_job WHERE kind = $1`, jobs.KindScheduleWindow))
	require.EqualValues(t, 1, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_bootstrap`))
}

// startQueue builds the insert-only job queue of a module stub: the bootstrap
// reads the windows it enqueued, so the queue has to exist for real.
func (e *rollupEnv) startQueue(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	svc, err := jobs.New(e.db.DB, jobs.Options{
		Enabled:            true,
		WorkerEnabled:      false, // insert-only: the test reads the queue, it does not work it
		PollOnly:           true,
		DispatcherInterval: time.Hour,
		FetchPollInterval:  50 * time.Millisecond,
		MaxAttempts:        1,
		Logger:             rollupQuiet(),
	})
	require.NoError(t, err)
	e.m.Jobs = svc
	require.NoError(t, e.m.registerJobs())
	require.NoError(t, svc.SyncDefaults(ctx))
	require.NoError(t, svc.Start(ctx))
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer stopCancel()
		_ = svc.Stop(stopCtx)
		cancel()
	})
	return ctx
}

// A claim an earlier process left unfinished (claimed, never enqueued) is
// resumed by the next start instead of being lost or duplicated.
func TestUsageRollupBootstrapResumesAnUnfinishedClaim(t *testing.T) {
	e := newRollupEnv(t)
	ctx := e.startQueue(t)
	today := time.Date(2026, 3, 12, 0, 0, 0, 0, rollup.AsiaShanghai)
	now := today.Add(10 * time.Hour)
	e.clk.Set(now)
	e.traffic(today.AddDate(0, 0, -2), today)

	// The claim exists, the enqueue never happened.
	_, err := e.db.Exec(`INSERT INTO gatex_usage_rollup_bootstrap (id, oldest_day, today_start, last_closed_hour)
VALUES (1, $1, $2, $3)`, today.AddDate(0, 0, -2), today, today) // last_closed_hour is rebuilt below
	require.NoError(t, err)

	require.NoError(t, e.m.bootstrapUsageRollup(ctx, now))
	require.EqualValues(t, 2, e.scalar(`SELECT COUNT(*) FROM river_job WHERE kind = $1`, jobs.KindScheduleWindow),
		"both historical days are enqueued once")
	require.NotNil(t, e.scalarOrNull(`SELECT 1 FROM gatex_usage_rollup_bootstrap WHERE enqueued_at IS NOT NULL`))

	// A further start enqueues nothing more.
	require.NoError(t, e.m.bootstrapUsageRollup(ctx, now.Add(time.Hour)))
	require.EqualValues(t, 2, e.scalar(`SELECT COUNT(*) FROM river_job WHERE kind = $1`, jobs.KindScheduleWindow))
}

// scalarOrNull runs a one-row query and returns nil when it matched no row.
func (e *rollupEnv) scalarOrNull(query string, args ...any) any {
	e.t.Helper()
	var v int64
	err := e.db.QueryRow(query, args...).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	require.NoError(e.t, err)
	return v
}

// The bootstrap is off unless the deployment asks for it: the zero Options keep
// it out of unit and unrelated integration runs.
func TestUsageRollupBootstrapIsOptIn(t *testing.T) {
	e := newRollupEnv(t)
	e.m.opt.UsageRollup.AutoBackfillOnStartup = false
	require.NoError(t, e.m.bootstrapUsageRollup(context.Background(), time.Now()))
	require.EqualValues(t, 0, e.scalar(`SELECT COUNT(*) FROM gatex_usage_rollup_bootstrap`))
}
