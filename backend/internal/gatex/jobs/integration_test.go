//go:build integration

package jobs_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/jobs"
)

func TestMain(m *testing.M) { os.Exit(testharness.Run(m)) }

type pingArgs struct {
	ID string `json:"id"`
}

func (pingArgs) Kind() string { return "test.ping" }

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newService(t *testing.T, db *testharness.DB, mutate func(*jobs.Options)) *jobs.Service {
	t.Helper()
	opt := jobs.Options{
		Enabled:            true,
		WorkerEnabled:      true,
		PollOnly:           true,
		DispatcherInterval: time.Hour, // tests drive DispatchDue explicitly
		FetchPollInterval:  50 * time.Millisecond,
		MaxAttempts:        1,
		Logger:             quietLogger(),
	}
	if mutate != nil {
		mutate(&opt)
	}
	svc, err := jobs.New(db.DB, opt)
	require.NoError(t, err)
	return svc
}

func startService(t *testing.T, svc *jobs.Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, svc.Start(ctx))
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer stopCancel()
		_ = svc.Stop(stopCtx)
		cancel()
	})
}

func declare(t *testing.T, svc *jobs.Service, spec jobs.ScheduleSpec, handler jobs.Handler) {
	t.Helper()
	require.NoError(t, svc.Schedule(spec, handler))
	require.NoError(t, svc.SyncDefaults(context.Background()))
}

func setNextRun(t *testing.T, db *testharness.DB, id string, at time.Time) {
	t.Helper()
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $2, last_dispatched_window = NULL,
		last_completed_window = NULL, last_status = 'idle', consecutive_failures = 0 WHERE id = $1`, id, at)
	require.NoError(t, err)
}

func scheduleRow(t *testing.T, db *testharness.DB, id string) (next time.Time, status string, completed *time.Time, overridden bool) {
	t.Helper()
	var completedAt sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT next_run_at, last_status, last_completed_window, config_overridden
		FROM gatex_job_schedules WHERE id = $1`, id).Scan(&next, &status, &completedAt, &overridden))
	if completedAt.Valid {
		completed = &completedAt.Time
	}
	return next, status, completed, overridden
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// ---- enqueue semantics ----

func TestEnqueueTxCommitsAndRollsBackWithTheBusinessWrite(t *testing.T) {
	db := testharness.New(t)
	got := make(chan string, 8)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(_ context.Context, a pingArgs) error {
		got <- a.ID
		return nil
	}))
	startService(t, svc)
	ctx := context.Background()

	tx, err := db.Begin()
	require.NoError(t, err)
	require.NoError(t, svc.EnqueueTx(ctx, tx, pingArgs{ID: "rolled-back"}))
	require.NoError(t, tx.Rollback())
	select {
	case id := <-got:
		t.Fatalf("a rolled-back enqueue was worked: %s", id)
	case <-time.After(700 * time.Millisecond):
	}

	tx, err = db.Begin()
	require.NoError(t, err)
	require.NoError(t, svc.EnqueueTx(ctx, tx, pingArgs{ID: "committed"}))
	require.NoError(t, tx.Commit())
	select {
	case id := <-got:
		require.Equal(t, "committed", id)
	case <-time.After(5 * time.Second):
		t.Fatal("the committed job was never worked")
	}
}

func TestEnqueueUniqueDeduplicatesLiveJobs(t *testing.T) {
	db := testharness.New(t)
	got := make(chan string, 8)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(_ context.Context, a pingArgs) error {
		got <- a.ID
		return nil
	}))
	startService(t, svc)
	ctx := context.Background()

	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "once"}, jobs.WithUnique(0)))
	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "once"}, jobs.WithUnique(0)))
	select {
	case id := <-got:
		require.Equal(t, "once", id)
	case <-time.After(5 * time.Second):
		t.Fatal("the unique job was never worked")
	}
	select {
	case id := <-got:
		t.Fatalf("the duplicate ran as well: %s", id)
	case <-time.After(700 * time.Millisecond):
	}
}

func TestNewWithPgxListenerWakesAConsumerReplica(t *testing.T) {
	db := testharness.New(t)
	got := make(chan time.Time, 4)

	consumer := newService(t, db, func(o *jobs.Options) {
		o.PollOnly = false
		o.ListenerDSN = db.DSN
		o.FetchPollInterval = 5 * time.Second // only NOTIFY can be faster
	})
	require.NoError(t, jobs.Register(consumer, func(_ context.Context, a pingArgs) error {
		got <- time.Now()
		return nil
	}))
	startService(t, consumer)

	producer := newService(t, db, func(o *jobs.Options) { o.WorkerEnabled = false })
	startService(t, producer)

	start := time.Now()
	require.NoError(t, producer.Enqueue(context.Background(), pingArgs{ID: "notify"}))
	select {
	case at := <-got:
		require.Less(t, at.Sub(start), 3*time.Second, "a 5s poll interval would have hidden a poll-only wakeup")
	case <-time.After(6 * time.Second):
		t.Fatal("the consumer replica was never woken")
	}
}

// ---- dispatcher leadership ----

func TestDispatcherElectsOneLeaderAndHandsOver(t *testing.T) {
	db := testharness.New(t)
	a := newService(t, db, func(o *jobs.Options) { o.DispatcherInterval = 50 * time.Millisecond })
	b := newService(t, db, func(o *jobs.Options) { o.DispatcherInterval = 50 * time.Millisecond })
	startService(t, a)
	startService(t, b)

	waitFor(t, 5*time.Second, "one dispatcher leader", func() bool {
		return a.IsDispatcherLeader() != b.IsDispatcherLeader()
	})

	var leader, follower *jobs.Service
	if a.IsDispatcherLeader() {
		leader, follower = a, b
	} else {
		leader, follower = b, a
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, leader.Stop(stopCtx))
	waitFor(t, 5*time.Second, "the follower to take the dispatcher lock", follower.IsDispatcherLeader)
}

// ---- catch-up policies end-to-end ----

func TestSkipPolicyDoesNotReplayPastGrace(t *testing.T) {
	db := testharness.New(t)
	var runs int
	var mu sync.Mutex
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "skip", Kind: "skip", Every: time.Hour,
		Catchup: jobs.CatchupSkip, MisfireGrace: 60 * time.Second},
		func(_ context.Context, _ jobs.Window) error {
			mu.Lock()
			runs++
			mu.Unlock()
			return nil
		})
	startService(t, svc)
	now := time.Now()
	setNextRun(t, db, "skip", now.Add(-3*time.Hour))

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
	next, _, _, _ := scheduleRow(t, db, "skip")
	require.True(t, next.After(now.Add(30*time.Minute)), "advanced to the next natural trigger")
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Zero(t, runs)
}

func TestLatestOnlyCollapsesTheBacklog(t *testing.T) {
	db := testharness.New(t)
	got := make(chan time.Time, 4)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "latest", Kind: "latest", Every: time.Hour,
		Catchup: jobs.CatchupLatestOnly},
		func(_ context.Context, win jobs.Window) error {
			got <- win.Start
			return nil
		})
	startService(t, svc)
	now := time.Now().Truncate(time.Second)
	newest := now.Add(-30 * time.Minute)
	setNextRun(t, db, "latest", now.Add(-3*time.Hour-30*time.Minute))

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	select {
	case start := <-got:
		require.True(t, newest.Equal(start), "newest %s, got %s", newest, start)
	case <-time.After(5 * time.Second):
		t.Fatal("the collapsed window was never worked")
	}
	waitFor(t, 5*time.Second, "the watermark", func() bool {
		_, status, completed, _ := scheduleRow(t, db, "latest")
		return status == "succeeded" && completed != nil && completed.Equal(newest)
	})
}

func TestNewestFirstQueuesNewestHighPriorityAndOlderInCatchup(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "newest", Kind: "newest", Every: time.Hour,
		Catchup: jobs.CatchupNewestFirst, MaxCatchupWindows: 2},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	now := time.Now().Truncate(time.Second)
	newest := now.Add(-30 * time.Minute)
	setNextRun(t, db, "newest", now.Add(-3*time.Hour-30*time.Minute))

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, n, "max_catchup_windows caps the replay")

	type row struct {
		queue    string
		priority int
		start    time.Time
	}
	rows, err := db.Query(`SELECT args->>'window_start', queue, priority FROM river_job
		WHERE kind = 'gatex_schedule_window' ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var got []row
	for rows.Next() {
		var r row
		var startText string
		require.NoError(t, rows.Scan(&startText, &r.queue, &r.priority))
		r.start, err = time.Parse(time.RFC3339Nano, startText)
		require.NoError(t, err)
		got = append(got, r)
	}
	require.Len(t, got, 2)
	require.Equal(t, jobs.QueueDefault, got[0].queue)
	require.Equal(t, 1, got[0].priority)
	require.True(t, newest.Equal(got[0].start), "newest %s, got %s", newest, got[0].start)
	require.Equal(t, jobs.QueueCatchup, got[1].queue)
	require.Equal(t, 4, got[1].priority)
	require.True(t, newest.Add(-time.Hour).Equal(got[1].start))

	var warning string
	require.NoError(t, db.QueryRow(`SELECT last_warning FROM gatex_job_schedules WHERE id = 'newest'`).Scan(&warning))
	require.Contains(t, warning, "catch-up gap")
}

func TestOldestFirstReplaysStrictlyInOrder(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)

	var mu sync.Mutex
	var starts []time.Time
	inflight, maxInflight := 0, 0
	declare(t, svc, jobs.ScheduleSpec{ID: "oldest", Kind: "oldest", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, win jobs.Window) error {
			mu.Lock()
			inflight++
			if inflight > maxInflight {
				maxInflight = inflight
			}
			starts = append(starts, win.Start.UTC())
			mu.Unlock()
			time.Sleep(15 * time.Millisecond)
			mu.Lock()
			inflight--
			mu.Unlock()
			return nil
		})
	startService(t, svc)
	now := time.Now().Truncate(time.Second)
	first := now.Add(-3 * time.Hour)
	setNextRun(t, db, "oldest", first)

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n, "only one window in flight")

	waitFor(t, 10*time.Second, "the whole chain to replay", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(starts) == 4
	})
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, 1, maxInflight, "the chain never overlaps")
	for i, start := range starts {
		require.True(t, first.Add(time.Duration(i)*time.Hour).Equal(start), "window %d", i)
	}
}

func TestOldestFirstDeadLetterBlocksAndRetryResumes(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)

	var mu sync.Mutex
	var starts []time.Time
	failFirst := true
	declare(t, svc, jobs.ScheduleSpec{ID: "dlq", Kind: "dlq", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, win jobs.Window) error {
			mu.Lock()
			defer mu.Unlock()
			starts = append(starts, win.Start.UTC())
			if failFirst {
				failFirst = false
				return errors.New("boom")
			}
			return nil
		})
	startService(t, svc)
	now := time.Now().Truncate(time.Second)
	first := now.Add(-3 * time.Hour)
	setNextRun(t, db, "dlq", first)

	_, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	waitFor(t, 10*time.Second, "the dead letter", func() bool {
		_, status, _, _ := scheduleRow(t, db, "dlq")
		return status == "blocked"
	})
	mu.Lock()
	require.Len(t, starts, 1)
	mu.Unlock()

	// The chain must not skip the failed window.
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	require.Len(t, starts, 1)
	mu.Unlock()

	jobID, err := svc.RetryBlocked(context.Background(), "dlq")
	require.NoError(t, err)
	require.Positive(t, jobID)
	waitFor(t, 20*time.Second, "the chain to catch up after the retry", func() bool {
		_, status, completed, _ := scheduleRow(t, db, "dlq")
		return status == "succeeded" && completed != nil && now.Equal(*completed)
	})
	mu.Lock()
	got := append([]time.Time(nil), starts...)
	mu.Unlock()
	// W1 ran twice: the failed attempt and its operator retry. Then W2..W4.
	require.Len(t, got, 5)
	wantOrder := []time.Time{
		first, first,
		first.Add(time.Hour), first.Add(2 * time.Hour), first.Add(3 * time.Hour),
	}
	for i := range wantOrder {
		require.True(t, wantOrder[i].Equal(got[i]), "run %d: want %s, got %s", i, wantOrder[i], got[i])
	}
	_, status, completed, _ := scheduleRow(t, db, "dlq")
	require.Equal(t, "succeeded", status)
	require.NotNil(t, completed)
	require.True(t, now.Equal(*completed), "last completed %s, got %s", now, *completed)
}

func TestSyncDefaultsPreservesOperatorOverride(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	spec := jobs.ScheduleSpec{ID: "override", Kind: "override", Every: time.Hour,
		Queue: jobs.QueueDefault, Catchup: jobs.CatchupSkip}
	require.NoError(t, svc.Schedule(spec, func(_ context.Context, _ jobs.Window) error { return nil }))
	require.NoError(t, svc.SyncDefaults(context.Background()))

	latest := jobs.CatchupLatestOnly
	_, err := svc.UpdateSchedule(context.Background(), "override", jobs.ScheduleUpdate{Catchup: &latest})
	require.NoError(t, err)

	// A redeploy with changed defaults must not overwrite the override.
	svc2 := newService(t, db, nil)
	changed := jobs.ScheduleSpec{ID: "override", Kind: "override", Every: 2 * time.Hour,
		Queue: jobs.QueueMaintenance, Catchup: jobs.CatchupNewestFirst}
	require.NoError(t, svc2.Schedule(changed, func(_ context.Context, _ jobs.Window) error { return nil }))
	require.NoError(t, svc2.SyncDefaults(context.Background()))

	var queue, catchup string
	var interval int
	var overridden bool
	require.NoError(t, db.QueryRow(`SELECT queue, catchup_policy, interval_seconds, config_overridden
		FROM gatex_job_schedules WHERE id = 'override'`).Scan(&queue, &catchup, &interval, &overridden))
	require.True(t, overridden)
	require.Equal(t, jobs.QueueDefault, queue)
	require.Equal(t, string(jobs.CatchupLatestOnly), catchup)
	require.Equal(t, 3600, interval)
}

// ---- graceful shutdown ----

func TestStopDrainsShortJobAndReturnsLongJobToAvailable(t *testing.T) {
	db := testharness.New(t)
	shortStarted := make(chan struct{}, 1)
	shortDone := make(chan struct{}, 1)
	longStarted := make(chan struct{}, 1)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(ctx context.Context, a pingArgs) error {
		switch a.ID {
		case "short":
			shortStarted <- struct{}{}
			time.Sleep(150 * time.Millisecond)
			shortDone <- struct{}{}
			return nil
		default:
			longStarted <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, svc.Start(ctx))

	require.NoError(t, svc.Enqueue(context.Background(), pingArgs{ID: "long"}, jobs.WithQueue(jobs.QueueMaintenance)))
	select {
	case <-longStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the long job never started")
	}
	require.NoError(t, svc.Enqueue(context.Background(), pingArgs{ID: "short"}))
	select {
	case <-shortStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the short job never started")
	}

	stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer stopCancel()
	require.NoError(t, svc.Stop(stopCtx))

	select {
	case <-shortDone:
	default:
		t.Fatal("the in-flight short job did not finish during the graceful drain")
	}
	require.Equal(t, "completed", jobState(t, db, "short"))
	waitFor(t, 5*time.Second, "the interrupted job to be available again", func() bool {
		return jobState(t, db, "long") == "available"
	})
	var attempt int
	require.NoError(t, db.QueryRow(`SELECT attempt FROM river_job WHERE kind = 'test.ping'
		AND args->>'id' = 'long' ORDER BY id DESC LIMIT 1`).Scan(&attempt))
	require.Zero(t, attempt, "an interruption does not consume an attempt")
}

func jobState(t *testing.T, db *testharness.DB, id string) string {
	t.Helper()
	var state string
	err := db.QueryRow(`SELECT state FROM river_job WHERE kind = 'test.ping'
		AND args->>'id' = $1 ORDER BY id DESC LIMIT 1`, id).Scan(&state)
	if err != nil {
		return ""
	}
	return state
}
