//go:build integration

package jobs_test

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"sort"
	"sync"
	"sync/atomic"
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

func ptrTo[T any](v T) *T { return &v }

func waitRun(t *testing.T, got <-chan string, want string) {
	t.Helper()
	select {
	case id := <-got:
		require.Equal(t, want, id)
	case <-time.After(10 * time.Second):
		t.Fatalf("the job %q was never worked", want)
	}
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

// advisoryLockPID returns the pid of the session holding the dispatcher's
// advisory lock in this database, when one holds it.
func advisoryLockPID(t *testing.T, db *testharness.DB) (int64, bool) {
	t.Helper()
	var pid int64
	err := db.QueryRow(`SELECT pid FROM pg_locks WHERE locktype = 'advisory'
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		LIMIT 1`).Scan(&pid)
	if err != nil {
		return 0, false
	}
	return pid, true
}

// A leader whose lock connection dies must step down: PostgreSQL releases the
// session lock with the connection, so another replica can lead while the stale
// one keeps dispatching — a silent double leader. The proof that the fix works is
// the lock being taken again on a *new* backend.
func TestDispatcherStepsDownWhenItsLockConnectionDies(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, func(o *jobs.Options) { o.DispatcherInterval = 50 * time.Millisecond })
	startService(t, svc)
	waitFor(t, 10*time.Second, "the dispatcher to lead", svc.IsDispatcherLeader)

	stalePID, ok := advisoryLockPID(t, db)
	require.True(t, ok, "the leader holds the session advisory lock")

	var terminated bool
	require.NoError(t, db.QueryRow(`SELECT pg_terminate_backend($1)`, stalePID).Scan(&terminated))
	require.True(t, terminated)

	waitFor(t, 15*time.Second, "the dispatcher to lead on a fresh lock connection", func() bool {
		pid, held := advisoryLockPID(t, db)
		return held && pid != stalePID && svc.IsDispatcherLeader()
	})
}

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
	// Anchored half an hour before the last boundary, so the newest due window is
	// the one that started 30m ago: past the 60s grace, like every older one.
	setNextRun(t, db, "skip", now.Add(-3*time.Hour-30*time.Minute))

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Zero(t, n)
	next, _, _, _ := scheduleRow(t, db, "skip")
	require.True(t, next.After(now.Add(10*time.Minute)), "advanced to the next natural trigger, got %s", next)
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Zero(t, runs)
}

// A replica that comes back 5s after a boundary it missed by hours must still run
// that boundary's window: the grace belongs to the newest due window.
func TestSkipPolicyRunsTheNewestWindowInsideItsGrace(t *testing.T) {
	db := testharness.New(t)
	got := make(chan time.Time, 4)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "skipgrace", Kind: "skipgrace", Every: time.Hour,
		Catchup: jobs.CatchupSkip, MisfireGrace: 60 * time.Second},
		func(_ context.Context, win jobs.Window) error {
			got <- win.Start
			return nil
		})
	startService(t, svc)
	// The newest due window started 5s ago; the two before it started hours ago.
	now := time.Now().Truncate(time.Second)
	newest := now.Add(-5 * time.Second)
	setNextRun(t, db, "skipgrace", newest.Add(-2*time.Hour))

	n, err := svc.DispatchDue(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, n)
	select {
	case start := <-got:
		require.True(t, newest.Equal(start), "newest %s, got %s", newest, start)
	case <-time.After(10 * time.Second):
		t.Fatal("the window inside its grace was never worked")
	}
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

// ---- enqueue dedupe scope and manual replay (#144 review items 4) ----

// WithUnique(0) is a live-only dedupe: once the job is completed, the same payload
// must be insertable again instead of being silently swallowed for seven days.
func TestEnqueueUniqueWithoutPeriodRunsAgainAfterCompletion(t *testing.T) {
	db := testharness.New(t)
	got := make(chan string, 8)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(_ context.Context, a pingArgs) error {
		got <- a.ID
		return nil
	}))
	startService(t, svc)
	ctx := context.Background()

	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "again"}, jobs.WithUnique(0)))
	waitRun(t, got, "again")
	waitFor(t, 5*time.Second, "the first unique job to complete", func() bool {
		return jobState(t, db, "again") == "completed"
	})

	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "again"}, jobs.WithUnique(0)))
	waitRun(t, got, "again")
}

func TestBackfillReplaysCompletedWindows(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "replay", Kind: "replay", Every: time.Hour},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	start := now.Add(-3 * time.Hour)
	end := start.Add(2 * time.Hour)

	inserted, err := svc.Backfill(ctx, "replay", start, end, jobs.BackfillOldestFirst)
	require.NoError(t, err)
	require.Equal(t, 2, inserted)
	waitFor(t, 10*time.Second, "both backfilled windows to complete", func() bool {
		return finishedWindows(t, db, "replay") == 2
	})

	// A completed window must not be treated as a duplicate: an operator re-runs
	// the same range to repair it.
	again, err := svc.Backfill(ctx, "replay", start, end, jobs.BackfillOldestFirst)
	require.NoError(t, err)
	require.Equal(t, 2, again)
	waitFor(t, 10*time.Second, "the replayed windows to complete", func() bool {
		return finishedWindows(t, db, "replay") == 4
	})
}

func TestTriggerNowIsManualAndLeavesTheWatermarksAlone(t *testing.T) {
	db := testharness.New(t)
	worked := make(chan jobs.Window, 4)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "manual", Kind: "manual", Every: time.Hour},
		func(_ context.Context, win jobs.Window) error {
			worked <- win
			return nil
		})
	startService(t, svc)
	ctx := context.Background()

	// The natural next window is in the future and the chain already completed an
	// older one; a manual run must move neither.
	future := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	past := time.Now().Add(-5 * time.Hour).Truncate(time.Second)
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $2, last_dispatched_window = $3,
		last_completed_window = $3, last_status = 'succeeded' WHERE id = $1`, "manual", future, past)
	require.NoError(t, err)

	before := time.Now()
	inserted, err := svc.TriggerNow(ctx, "manual")
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
	select {
	case win := <-worked:
		require.False(t, win.Start.After(before.Add(time.Second)), "the manual window starts at the current instant, got %s", win.Start)
		require.False(t, win.End.Before(before.Add(30*time.Minute)), "and spans a full hour, got %s", win.End)
	case <-time.After(10 * time.Second):
		t.Fatal("the manual window was never worked")
	}
	waitFor(t, 10*time.Second, "the manual window to complete", func() bool {
		return finishedWindows(t, db, "manual") == 1
	})

	next, status, completed, _ := scheduleRow(t, db, "manual")
	require.True(t, future.Equal(next), "next_run_at must not move, got %s", next)
	require.NotNil(t, completed)
	require.True(t, past.Equal(*completed), "last_completed_window must not move, got %s", *completed)
	require.Equal(t, "succeeded", status, "the manual run must not rewrite last_status")

	// A second trigger is a second explicit run, not a duplicate.
	inserted, err = svc.TriggerNow(ctx, "manual")
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
}

// finishedWindows counts the completed schedule windows of one schedule.
func finishedWindows(t *testing.T, db *testharness.DB, scheduleID string) int {
	t.Helper()
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM river_job WHERE kind = 'gatex_schedule_window'
		AND state = 'completed' AND args->>'schedule_id' = $1`, scheduleID).Scan(&n)
	if err != nil {
		return 0
	}
	return n
}

// ---- operator cancel / retry (#144 review item 5) ----

// lastWindowFor returns the newest schedule window job of one schedule.
func lastWindowFor(t *testing.T, db *testharness.DB, scheduleID string) (int64, string) {
	t.Helper()
	var (
		id    int64
		state string
	)
	err := db.QueryRow(`SELECT id, state FROM river_job WHERE kind = 'gatex_schedule_window'
		AND args->>'schedule_id' = $1 ORDER BY id DESC LIMIT 1`, scheduleID).Scan(&id, &state)
	require.NoError(t, err)
	return id, state
}

// holdArgs is a job that parks until the test releases it, so a bulkhead with
// MaxWorkers=1 can be occupied deterministically.
type holdArgs struct {
	ID string `json:"id"`
}

func (holdArgs) Kind() string { return "test.hold" }

// oneWorkerQueues gives every bulkhead a single worker, so one held job occupies
// its lane without racing River's asynchronous QueuePause (#149).
func oneWorkerQueues(o *jobs.Options) {
	o.Queues = []jobs.QueueOption{
		{Name: jobs.QueueDefault, MaxWorkers: 1},
		{Name: jobs.QueueMaintenance, MaxWorkers: 1},
		{Name: jobs.QueueCatchup, MaxWorkers: 1},
	}
}

// holdQueues registers the hold job and returns a channel that receives once per
// started hold job plus the release channel. Every started hold must be awaited
// before the lane it occupies is known to be busy.
func holdQueues(t *testing.T, svc *jobs.Service) (started <-chan struct{}, release chan struct{}) {
	t.Helper()
	startedCh := make(chan struct{}, 8)
	releaseCh := make(chan struct{})
	require.NoError(t, jobs.Register(svc, func(ctx context.Context, _ holdArgs) error {
		startedCh <- struct{}{}
		select {
		case <-releaseCh:
		case <-ctx.Done():
		}
		return nil
	}))
	return startedCh, releaseCh
}

// Cancelling a window that never ran must block the chain: the slot was consumed,
// so the next window must not run past it, and the operator has to retry it.
func TestOldestFirstCancelBeforeItRunsBlocksThenRetryResumes(t *testing.T) {
	db := testharness.New(t)
	var runs int32
	svc := newService(t, db, oneWorkerQueues)
	started, release := holdQueues(t, svc)
	declare(t, svc, jobs.ScheduleSpec{ID: "cancel", Kind: "cancel", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, _ jobs.Window) error {
			atomic.AddInt32(&runs, 1)
			return nil
		})
	startService(t, svc)
	ctx := context.Background()

	// Keep the dispatched window available so it is cancelled before any worker
	// picks it up: the bulkhead's only worker is held by another job, which — unlike
	// QueuePause — takes effect before DispatchDue returns.
	require.NoError(t, svc.Enqueue(ctx, holdArgs{ID: "hold"}))
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the hold job never started")
	}
	now := time.Now().Truncate(time.Second)
	first := now.Add(-3 * time.Hour)
	setNextRun(t, db, "cancel", first)

	n, err := svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	jobID, state := lastWindowFor(t, db, "cancel")
	require.Equal(t, "available", state)

	require.NoError(t, svc.CancelJob(ctx, jobID))
	waitFor(t, 10*time.Second, "the oldest-first chain to block", func() bool {
		_, status, _, _ := scheduleRow(t, db, "cancel")
		return status == "blocked"
	})
	n, err = svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "a blocked chain dispatches nothing")
	require.Zero(t, atomic.LoadInt32(&runs))

	close(release)
	// The documented recovery for a blocked chain has to find a cancelled window,
	// not only a dead letter.
	retried, err := svc.RetryBlocked(ctx, "cancel")
	require.NoError(t, err)
	require.Equal(t, jobID, retried)
	waitFor(t, 20*time.Second, "the chain to catch up after the retry", func() bool {
		_, status, completed, _ := scheduleRow(t, db, "cancel")
		return status == "succeeded" && completed != nil && now.Equal(*completed)
	})
	require.Equal(t, int32(4), atomic.LoadInt32(&runs), "W1 retried plus W2..W4")
}

// Cancelling a running window is not a shutdown: it must block the chain too, so a
// future scan cannot step over the consumed window.
func TestOldestFirstCancelRunningWindowBlocksThenRetryResumes(t *testing.T) {
	db := testharness.New(t)
	var calls int32
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "cancelrun", Kind: "cancelrun", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(ctx context.Context, _ jobs.Window) error {
			if atomic.AddInt32(&calls, 1) == 1 {
				<-ctx.Done() // only the cancelled first attempt parks here
				return ctx.Err()
			}
			return nil
		})
	startService(t, svc)
	ctx := context.Background()

	now := time.Now().Truncate(time.Second)
	first := now.Add(-3 * time.Hour)
	setNextRun(t, db, "cancelrun", first)
	n, err := svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	jobID, _ := lastWindowFor(t, db, "cancelrun")
	waitFor(t, 10*time.Second, "the window to start running", func() bool {
		_, state := lastWindowFor(t, db, "cancelrun")
		return state == "running"
	})

	// River refuses to touch a running job, so the retry must say so instead of
	// silently doing nothing.
	require.ErrorIs(t, svc.RetryJob(ctx, jobID), jobs.ErrJobNotRetryable)

	require.NoError(t, svc.CancelJob(ctx, jobID))
	waitFor(t, 20*time.Second, "the cancelled chain to block", func() bool {
		_, status, _, _ := scheduleRow(t, db, "cancelrun")
		return status == "blocked"
	})
	// A cancelled running job is finalized by the completer slightly after the
	// handler returns; retrying before that is a no-op River never reports.
	waitFor(t, 20*time.Second, "the job to be finalized as cancelled", func() bool {
		_, state := lastWindowFor(t, db, "cancelrun")
		return state == "cancelled"
	})

	require.NoError(t, svc.RetryJob(ctx, jobID))
	waitFor(t, 20*time.Second, "the chain to catch up after the retry", func() bool {
		_, status, completed, _ := scheduleRow(t, db, "cancelrun")
		return status == "succeeded" && completed != nil && now.Equal(*completed)
	})
}

// ---- operation surface contracts (#144 review item 6) ----

func TestOperationalSurfaceQueuesJobsAndOverrides(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(_ context.Context, _ pingArgs) error { return nil }))
	declare(t, svc, jobs.ScheduleSpec{ID: "ops", Kind: "ops", Every: time.Hour, Queue: jobs.QueueDefault},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()

	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "tagged"}, jobs.WithTags("ops-e2e")))
	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "untagged"}))
	waitFor(t, 10*time.Second, "the tagged job to complete", func() bool {
		return jobState(t, db, "tagged") == "completed" && jobState(t, db, "untagged") == "completed"
	})

	// Queues report their pause state and per-state counts.
	queues, err := svc.ListQueues(ctx)
	require.NoError(t, err)
	require.Len(t, queues, 3)
	defaultQueue := queues[0]
	require.Equal(t, jobs.QueueDefault, defaultQueue.Name)
	require.False(t, defaultQueue.Paused)
	require.Nil(t, defaultQueue.PausedAt)
	require.Positive(t, defaultQueue.StateCounts["completed"])
	require.NoError(t, svc.PauseQueue(ctx, jobs.QueueDefault))
	queues, err = svc.ListQueues(ctx)
	require.NoError(t, err)
	require.True(t, queues[0].Paused)
	require.NotNil(t, queues[0].PausedAt)
	require.NoError(t, svc.ResumeQueue(ctx, jobs.QueueDefault))

	// Jobs filter by tag and page through the cursor.
	page, err := svc.ListJobs(ctx, jobs.JobFilter{Tags: []string{"ops-e2e"}})
	require.NoError(t, err)
	require.Len(t, page.Jobs, 1)
	require.Equal(t, "test.ping", page.Jobs[0].Kind)
	require.Equal(t, []string{"ops-e2e"}, page.Jobs[0].Tags)
	first, err := svc.ListJobs(ctx, jobs.JobFilter{Limit: 1})
	require.NoError(t, err)
	require.Len(t, first.Jobs, 1)
	require.NotEmpty(t, first.NextCursor)
	second, err := svc.ListJobs(ctx, jobs.JobFilter{Limit: 1, After: first.NextCursor})
	require.NoError(t, err)
	require.Len(t, second.Jobs, 1)
	require.NotEqual(t, first.Jobs[0].ID, second.Jobs[0].ID)
	all, err := svc.ListJobs(ctx, jobs.JobFilter{Limit: 10})
	require.NoError(t, err)
	require.Empty(t, all.NextCursor, "a page that was not filled is the last one")
	_, err = svc.ListJobs(ctx, jobs.JobFilter{After: "not-a-cursor"})
	require.Error(t, err)

	// The override surface validates before persisting and reports a missing row.
	interval := 5 * time.Minute
	info, err := svc.UpdateSchedule(ctx, "ops", jobs.ScheduleUpdate{Every: &interval})
	require.NoError(t, err)
	require.Equal(t, jobs.ScheduleInterval, info.ScheduleType)
	require.Equal(t, interval, info.Interval)
	cron := "0 3 * * *"
	zone := "UTC"
	info, err = svc.UpdateSchedule(ctx, "ops", jobs.ScheduleUpdate{Cron: &cron, Timezone: &zone})
	require.NoError(t, err)
	require.Equal(t, jobs.ScheduleCron, info.ScheduleType)
	require.Equal(t, cron, info.Cron)
	require.Zero(t, info.Interval, "the cron override clears the interval column")
	require.Equal(t, zone, info.Timezone)

	_, err = svc.UpdateSchedule(ctx, "ops", jobs.ScheduleUpdate{Queue: ptrTo("bulkhead-nobody-works")})
	require.Error(t, err, "an unregistered queue is refused")
	_, err = svc.UpdateSchedule(ctx, "ops", jobs.ScheduleUpdate{Cron: ptrTo("not a cron")})
	require.Error(t, err)
	_, err = svc.UpdateSchedule(ctx, "missing-schedule", jobs.ScheduleUpdate{Catchup: ptrTo(jobs.CatchupLatestOnly)})
	require.ErrorIs(t, err, jobs.ErrUnknownSchedule)
}

// ---- job item window identity and per-attempt errors (#172) ----

func TestListJobsReportsWindowIdentityAndAttemptErrors(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	require.NoError(t, jobs.Register(svc, func(_ context.Context, _ pingArgs) error { return nil }))
	declare(t, svc, jobs.ScheduleSpec{ID: "summary", Kind: "summary", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, _ jobs.Window) error { return errors.New("window boom") })
	startService(t, svc)
	ctx := context.Background()

	now := time.Now().Truncate(time.Second)
	start := now.Add(-2 * time.Hour)
	setNextRun(t, db, "summary", start)
	_, err := svc.DispatchDue(ctx)
	require.NoError(t, err)
	waitFor(t, 10*time.Second, "the failed window to be dead-lettered", func() bool {
		return discardedWindows(t, db, "summary") == 1
	})

	page, err := svc.ListJobs(ctx, jobs.JobFilter{Kinds: []string{jobs.KindScheduleWindow}})
	require.NoError(t, err)
	require.Len(t, page.Jobs, 1)
	job := page.Jobs[0]
	require.NotNil(t, job.Window)
	require.Equal(t, "summary", job.Window.ScheduleID)
	require.Equal(t, "summary", job.Window.JobKind)
	require.True(t, start.Equal(job.Window.Start), "want %s, got %s", start, job.Window.Start)
	require.True(t, start.Add(time.Hour).Equal(job.Window.End), "want %s, got %s", start.Add(time.Hour), job.Window.End)
	require.False(t, job.Window.Manual)
	require.Equal(t, []string{"window boom"}, job.Errors)
	require.Len(t, job.AttemptErrors, 1)
	require.Equal(t, 1, job.AttemptErrors[0].Attempt)
	require.False(t, job.AttemptErrors[0].At.IsZero())
	require.Equal(t, "window boom", job.AttemptErrors[0].Error)
	require.NotEmpty(t, job.EncodedArgs, "the raw arguments stay available")

	// A manual run carries the flag, so the console can tell a replay apart.
	inserted, err := svc.TriggerNow(ctx, "summary")
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
	waitFor(t, 10*time.Second, "the manual window to be dead-lettered", func() bool {
		return discardedWindows(t, db, "summary") == 2
	})
	page, err = svc.ListJobs(ctx, jobs.JobFilter{Kinds: []string{jobs.KindScheduleWindow}})
	require.NoError(t, err)
	require.Len(t, page.Jobs, 2)
	manual := 0
	for _, job := range page.Jobs {
		require.NotNil(t, job.Window)
		require.Equal(t, "summary", job.Window.ScheduleID)
		if job.Window.Manual {
			manual++
		}
	}
	require.Equal(t, 1, manual, "exactly the triggered window is manual")

	// A business job of another kind never exposes a window.
	require.NoError(t, svc.Enqueue(ctx, pingArgs{ID: "plain"}))
	waitFor(t, 10*time.Second, "the plain job to complete", func() bool {
		return jobState(t, db, "plain") == "completed"
	})
	plain, err := svc.ListJobs(ctx, jobs.JobFilter{Kinds: []string{"test.ping"}})
	require.NoError(t, err)
	require.Len(t, plain.Jobs, 1)
	require.Nil(t, plain.Jobs[0].Window)
	require.Empty(t, plain.Jobs[0].AttemptErrors)
}

// discardedWindows counts the dead-lettered schedule windows of one schedule.
func discardedWindows(t *testing.T, db *testharness.DB, scheduleID string) int {
	t.Helper()
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM river_job WHERE kind = 'gatex_schedule_window'
		AND state = 'discarded' AND args->>'schedule_id' = $1`, scheduleID).Scan(&n)
	if err != nil {
		return 0
	}
	return n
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

// ---- backfill isolation, alignment and batching (#178 item 1/2) ----

// A backfilled window is a replay: its failure must not move the watermarks and
// must never block an oldest-first chain (that was the production bug: a failed
// replay locked the live schedule until an operator noticed).
func TestBackfillLeavesTheOldestFirstChainAlone(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "replay-chain", Kind: "replay-chain", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, _ jobs.Window) error { return errors.New("replay boom") })
	startService(t, svc)
	ctx := context.Background()

	// The chain is idle and its next natural window is a day away.
	future := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $2, last_dispatched_window = NULL,
		last_completed_window = NULL, last_status = 'succeeded' WHERE id = $1`, "replay-chain", future)
	require.NoError(t, err)

	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour)
	inserted, err := svc.Backfill(ctx, "replay-chain", start, start.Add(2*time.Hour), jobs.BackfillOldestFirst)
	require.NoError(t, err)
	require.Equal(t, 2, inserted)
	waitFor(t, 20*time.Second, "the backfilled windows to be dead-lettered", func() bool {
		return discardedWindows(t, db, "replay-chain") == 2
	})

	next, status, completed, _ := scheduleRow(t, db, "replay-chain")
	require.True(t, future.Equal(next), "a backfill must not move next_run_at, got %s", next)
	require.Equal(t, "succeeded", status, "a failed backfill must not block the chain")
	require.Nil(t, completed, "a backfill must not move the completed watermark")
}

// Backfilled windows must be the natural ones — same lattice, same unique key —
// even for a historical range that starts inside a window, and a range wider than
// one insert batch must still be inserted as one ordered replay.
func TestBackfillAlignsToTheCadenceAndBatches(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "align", Kind: "align", Every: time.Minute},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()

	// The anchor is the row's own next_run_at; the requested range deliberately
	// starts in the middle of a window.
	anchor, _, _, _ := scheduleRow(t, db, "align")
	start := anchor.Add(-20*time.Hour + 13*time.Second)
	end := start.Add(20 * time.Hour)
	inserted, err := svc.Backfill(ctx, "align", start, end, jobs.BackfillOldestFirst)
	require.NoError(t, err)
	require.Equal(t, 1200, inserted, "20h of minute windows, inserted in 500-row batches")

	rows, err := db.Query(`SELECT (args->>'window_start')::timestamptz, state FROM river_job
		WHERE kind = 'gatex_schedule_window' AND args->>'schedule_id' = 'align'
		ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var starts []time.Time
	for rows.Next() {
		var at time.Time
		var state string
		require.NoError(t, rows.Scan(&at, &state))
		require.Equal(t, "available", state, "a replay of past ranges is runnable at once, not parked as scheduled")
		starts = append(starts, at)
	}
	require.NoError(t, rows.Err())
	require.Len(t, starts, 1200)
	for i, at := range starts {
		require.Zero(t, at.Sub(anchor)%time.Minute, "window %s is not on the anchor lattice", at)
		require.False(t, at.Before(start), "window %s is before the requested start", at)
		require.True(t, at.Before(end), "window %s is at or after the requested end", at)
		if i > 0 {
			require.True(t, at.After(starts[i-1]),
				"oldest_first must insert in ascending window order (River fetches by priority, scheduled_at, id)")
		}
	}
}

// A replay that already owns the pending window's key must still let the chain
// move on: the dispatcher's own insert is deduped, so the replay is that window's
// run and closing it cannot be left to the watermark path a replay skips.
func TestBackfillOfThePendingWindowClosesTheOldestFirstFrontier(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, oneWorkerQueues)
	started, release := holdQueues(t, svc)
	declare(t, svc, jobs.ScheduleSpec{ID: "frontier", Kind: "frontier", Every: time.Hour,
		Catchup: jobs.CatchupOldestFirst},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()

	// Occupy both lanes the test needs frozen: catch-up (where the replay lands)
	// and default (where the natural window would land).
	require.NoError(t, svc.Enqueue(ctx, holdArgs{ID: "catchup"}, jobs.WithQueue(jobs.QueueCatchup)))
	require.NoError(t, svc.Enqueue(ctx, holdArgs{ID: "default"}))
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("a hold job never started")
		}
	}

	now := time.Now().Truncate(time.Second)
	first := now.Add(-3 * time.Hour)
	setNextRun(t, db, "frontier", first)

	inserted, err := svc.Backfill(ctx, "frontier", first, first.Add(time.Hour), jobs.BackfillOldestFirst)
	require.NoError(t, err)
	require.Equal(t, 1, inserted, "the replay owns the pending window")

	// The dispatcher's insert for that window is deduped, yet its watermark moves:
	// without the replay completion the chain would wait on it forever.
	n, err := svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "the replayed window is already live")
	next, _, completed, _ := scheduleRow(t, db, "frontier")
	require.True(t, first.Add(time.Hour).Equal(next), "the dispatcher advanced past the window anyway")
	require.Nil(t, completed)

	close(release)
	waitFor(t, 20*time.Second, "the replayed window to complete", func() bool {
		return finishedWindows(t, db, "frontier") == 1
	})
	_, _, completed, _ = scheduleRow(t, db, "frontier")
	require.NotNil(t, completed, "a successful replay closes the window it replayed")
	require.True(t, first.Equal(*completed))

	n, err = svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n, "the chain moves on instead of waiting on the replay")
}

// A replay of past ranges is runnable the moment it is inserted (no future
// ScheduledAt, which River turns into the `scheduled` state), and the catch-up
// queue then consumes it in exactly the requested order.
//
// The order is the insertion order: one replay lands in one transaction, so every
// window of it shares the transaction's `now()` as scheduled_at, and River fetches
// with `ORDER BY priority ASC, scheduled_at ASC, id ASC`.
func TestBackfillReplaysInTheRequestedOrder(t *testing.T) {
	for _, tc := range []struct {
		name      string
		order     jobs.BackfillOrder
		ascending bool
	}{
		{"oldest_first", jobs.BackfillOldestFirst, true},
		{"newest_first", jobs.BackfillNewestFirst, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := testharness.New(t)
			ctx := context.Background()
			spec := jobs.ScheduleSpec{ID: "ordered", Kind: "ordered", Every: time.Minute}

			// Phase 1: the insert-only replica (gatex.jobs.worker_enabled=false)
			// queues the replay and never works it, which is exactly the contract the
			// operation surface observes.
			writer := newService(t, db, func(o *jobs.Options) { o.WorkerEnabled = false })
			declare(t, writer, spec, func(_ context.Context, _ jobs.Window) error { return nil })
			startService(t, writer)

			anchor, _, _, _ := scheduleRow(t, db, "ordered")
			start := anchor.Add(-4 * time.Minute)
			inserted, err := writer.Backfill(ctx, "ordered", start, anchor, tc.order)
			require.NoError(t, err)
			require.Equal(t, 4, inserted)

			rows, err := db.Query(`SELECT DISTINCT state FROM river_job
				WHERE kind = 'gatex_schedule_window' AND args->>'schedule_id' = 'ordered'`)
			require.NoError(t, err)
			var states []string
			for rows.Next() {
				var state string
				require.NoError(t, rows.Scan(&state))
				states = append(states, state)
			}
			require.NoError(t, rows.Close())
			require.Equal(t, []string{"available"}, states,
				"a replay of past ranges must be runnable at once, never parked as scheduled")
			require.NoError(t, writer.Stop(ctx))

			// Phase 2: one worker in the catch-up bulkhead, so the consumption order
			// is observable instead of interleaved.
			worked := make(chan jobs.Window, 8)
			worker := newService(t, db, oneWorkerQueues)
			declare(t, worker, spec, func(_ context.Context, win jobs.Window) error {
				worked <- win
				return nil
			})
			startService(t, worker)

			var got []time.Time
			for len(got) < 4 {
				select {
				case win := <-worked:
					got = append(got, win.Start)
				case <-time.After(30 * time.Second):
					t.Fatalf("only %d of the 4 replayed windows ran: %v", len(got), got)
				}
			}
			want := make([]time.Time, 4)
			for i := range want {
				if tc.ascending {
					want[i] = start.Add(time.Duration(i) * time.Minute).UTC()
				} else {
					want[i] = start.Add(time.Duration(3-i) * time.Minute).UTC()
				}
			}
			gotUTC := make([]time.Time, len(got))
			for i := range got {
				gotUTC[i] = got[i].UTC()
			}
			require.Equal(t, want, gotUTC, "%s must be consumed in the requested order", tc.order)
		})
	}
}

// ---- closed data interval semantics (#178 item 3) ----

// closedWatermarks reads a closed schedule's anchor and next trigger.
func closedWatermarks(t *testing.T, db *testharness.DB, scheduleID string) (next time.Time, anchor *time.Time) {
	t.Helper()
	var at sql.NullTime
	require.NoError(t, db.QueryRow(`SELECT next_run_at, next_window_start FROM gatex_job_schedules
		WHERE id = $1`, scheduleID).Scan(&next, &at))
	if at.Valid {
		value := at.Time
		anchor = &value
	}
	return next, anchor
}

// A closed schedule runs a range only after the range ended, plus its delay.
func TestClosedScheduleDispatchesAfterTheWindowCloses(t *testing.T) {
	db := testharness.New(t)
	worked := make(chan jobs.Window, 4)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "closed", Kind: "closed", Every: time.Hour,
		WindowMode: jobs.WindowModeClosed, WindowDelay: 30 * time.Minute},
		func(_ context.Context, win jobs.Window) error {
			worked <- win
			return nil
		})
	startService(t, svc)
	ctx := context.Background()

	// Exactly one range is due: the one that ended at `closed` and already waited
	// out its 30m delay, while the following range's delay has not elapsed. Deriving
	// it from the delay keeps the test independent of the minute it runs at.
	delay := 30 * time.Minute
	closed := time.Now().Add(-delay).Truncate(time.Hour)
	first := closed.Add(-time.Hour)
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_window_start = $2, next_run_at = $3,
		last_status = 'idle' WHERE id = $1`, "closed", first, closed.Add(delay))
	require.NoError(t, err)

	n, err := svc.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	select {
	case win := <-worked:
		require.True(t, first.Equal(win.Start), "want %s, got %s", first, win.Start)
		require.True(t, closed.Equal(win.End), "want %s, got %s", closed, win.End)
	case <-time.After(20 * time.Second):
		t.Fatal("the closed window was never worked")
	}
	waitFor(t, 20*time.Second, "the window to succeed", func() bool {
		_, status, _, _ := scheduleRow(t, db, "closed")
		return status == "succeeded"
	})

	next, _, completed, _ := scheduleRow(t, db, "closed")
	require.True(t, closed.Add(time.Hour+delay).Equal(next),
		"the next trigger is the following window end plus the delay, got %s", next)
	require.NotNil(t, completed)
	require.True(t, first.Equal(*completed))
	var anchor time.Time
	require.NoError(t, db.QueryRow(`SELECT next_window_start FROM gatex_job_schedules WHERE id = 'closed'`).Scan(&anchor))
	require.True(t, closed.Equal(anchor), "the anchor advanced to the next closed window, got %s", anchor)
}

// A closed schedule that was down while its data ranges closed must replay every
// one of them after a restart: the anchor is progress, not a declaration, so
// SyncDefaults keeps it and the first scan after Start dispatches what was missed.
func TestClosedScheduleCatchesUpAfterDowntimeRestart(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()

	// An injected clock makes the downtime deterministic: the ranges close while no
	// replica is running.
	var clockMu sync.Mutex
	base := time.Now().Add(-6 * time.Hour).Truncate(time.Hour)
	now := base
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	setNow := func(at time.Time) {
		clockMu.Lock()
		now = at
		clockMu.Unlock()
	}
	withClock := func(o *jobs.Options) { o.Now = clock }
	spec := jobs.ScheduleSpec{ID: "closed-restart", Kind: "closed_restart", Every: time.Hour,
		WindowMode: jobs.WindowModeClosed}
	declareOn := func(t *testing.T, svc *jobs.Service, worked chan<- jobs.Window) {
		declare(t, svc, spec, func(_ context.Context, win jobs.Window) error {
			worked <- win
			return nil
		})
	}

	firstRuns := make(chan jobs.Window, 8)
	first := newService(t, db, withClock)
	declareOn(t, first, firstRuns)
	startService(t, first)

	// A new closed schedule anchors on the window containing now, so its first run
	// happens when that window closes (base + 1h).
	next, anchor := closedWatermarks(t, db, "closed-restart")
	require.NotNil(t, anchor)
	require.True(t, base.Equal(*anchor), "the anchor is the window containing now, got %s", *anchor)
	require.True(t, base.Add(time.Hour).Equal(next), "the first trigger is that window's end, got %s", next)

	setNow(base.Add(time.Hour))
	dispatched, err := first.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, dispatched)
	select {
	case win := <-firstRuns:
		require.True(t, base.Equal(win.Start), "want %s, got %s", base, win.Start)
		require.True(t, base.Add(time.Hour).Equal(win.End), "want %s, got %s", base.Add(time.Hour), win.End)
	case <-time.After(30 * time.Second):
		t.Fatal("the first closed window never ran")
	}
	waitFor(t, 30*time.Second, "the first closed window to finish", func() bool {
		return finishedWindows(t, db, "closed-restart") == 1
	})

	// The replica stops, and three more ranges close while nothing is running.
	require.NoError(t, first.Stop(ctx))
	setNow(base.Add(4 * time.Hour))

	// The restart resyncs the declarations: the watermarks are progress and must
	// survive, even though a fresh anchor would now be base + 4h.
	secondRuns := make(chan jobs.Window, 8)
	second := newService(t, db, withClock)
	declareOn(t, second, secondRuns)
	next, anchor = closedWatermarks(t, db, "closed-restart")
	require.NotNil(t, anchor)
	require.True(t, base.Add(time.Hour).Equal(*anchor), "a restart must not reset next_window_start, got %s", *anchor)
	require.True(t, base.Add(2*time.Hour).Equal(next), "nor next_run_at, got %s", next)
	startService(t, second)

	// The first scan replays every range that closed during the downtime.
	dispatched, err = second.DispatchDue(ctx)
	require.NoError(t, err)
	require.Equal(t, 3, dispatched, "every range that closed during the downtime is replayed")

	var got []string
	for len(got) < 3 {
		select {
		case win := <-secondRuns:
			require.Equal(t, time.Hour, win.End.Sub(win.Start), "a replay keeps the natural window length")
			got = append(got, win.Start.UTC().Format(time.RFC3339))
		case <-time.After(30 * time.Second):
			t.Fatalf("only %d of the 3 missed ranges ran: %v", len(got), got)
		}
	}
	// The three ranges run concurrently on the default bulkhead, so their finishing
	// order is not part of the contract; their boundaries are.
	sort.Strings(got)
	require.Equal(t, []string{
		base.Add(time.Hour).UTC().Format(time.RFC3339),
		base.Add(2 * time.Hour).UTC().Format(time.RFC3339),
		base.Add(3 * time.Hour).UTC().Format(time.RFC3339),
	}, got, "every missed range is replayed on its natural boundary")
	waitFor(t, 30*time.Second, "all missed ranges to finish", func() bool {
		return finishedWindows(t, db, "closed-restart") == 4
	})

	finalNext, finalAnchor := closedWatermarks(t, db, "closed-restart")
	require.NotNil(t, finalAnchor)
	require.True(t, base.Add(4*time.Hour).Equal(*finalAnchor), "the anchor advanced past the replay, got %s", *finalAnchor)
	require.True(t, base.Add(5*time.Hour).Equal(finalNext), "the next trigger waits for the open range, got %s", finalNext)
}

// Triggering a closed schedule replays the last range that already closed, never a
// window cut out at the current instant.
func TestClosedScheduleTriggerNowRunsTheLastClosedRange(t *testing.T) {
	db := testharness.New(t)
	worked := make(chan jobs.Window, 4)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "closed-manual", Kind: "closed-manual", Every: time.Hour,
		WindowMode: jobs.WindowModeClosed, WindowDelay: time.Hour},
		func(_ context.Context, win jobs.Window) error {
			worked <- win
			return nil
		})
	startService(t, svc)
	ctx := context.Background()

	future := time.Now().Add(6 * time.Hour).Truncate(time.Second)
	past := time.Now().Add(-6 * time.Hour).Truncate(time.Second)
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $2, next_window_start = NULL,
		last_dispatched_window = NULL, last_completed_window = $3, last_status = 'succeeded'
		WHERE id = $1`, "closed-manual", future, past)
	require.NoError(t, err)

	inserted, err := svc.TriggerNow(ctx, "closed-manual")
	require.NoError(t, err)
	require.Equal(t, 1, inserted)
	select {
	case win := <-worked:
		require.False(t, win.End.After(time.Now()), "only ranges that already closed may run, got %s", win.End)
		require.Zero(t, win.End.Sub(win.Start)%time.Hour, "the range must be a natural one")
		require.Zero(t, win.Start.UnixNano()%int64(time.Hour), "the range must be lattice aligned, got %s", win.Start)
	case <-time.After(20 * time.Second):
		t.Fatal("the manual closed window was never worked")
	}
	waitFor(t, 20*time.Second, "the manual window to complete", func() bool {
		return finishedWindows(t, db, "closed-manual") == 1
	})

	next, status, completed, _ := scheduleRow(t, db, "closed-manual")
	require.True(t, future.Equal(next), "a manual run must not move next_run_at, got %s", next)
	require.Equal(t, "succeeded", status, "a manual run must not rewrite last_status")
	require.NotNil(t, completed)
	require.True(t, past.Equal(*completed), "a manual run must not move the completed watermark, got %s", *completed)
}

// ---- per-schedule attempt budget and cadence retiming (#178 item 4) ----

// windowAttempts is the attempt budget one schedule's newest window was inserted
// with.
func windowAttempts(t *testing.T, db *testharness.DB, scheduleID string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT max_attempts FROM river_job
		WHERE kind = 'gatex_schedule_window' AND args->>'schedule_id' = $1
		ORDER BY id DESC LIMIT 1`, scheduleID).Scan(&n))
	return n
}

func TestScheduleAttemptBudgetOverridesTheGlobalDefault(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, func(o *jobs.Options) { o.MaxAttempts = 7 })
	declare(t, svc, jobs.ScheduleSpec{ID: "budget", Kind: "budget", Every: time.Hour, MaxAttempts: 2},
		func(_ context.Context, _ jobs.Window) error { return nil })
	declare(t, svc, jobs.ScheduleSpec{ID: "budget-default", Kind: "budget-default", Every: time.Hour},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()

	first := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	setNextRun(t, db, "budget", first)
	setNextRun(t, db, "budget-default", first)
	_, err := svc.DispatchDue(ctx)
	require.NoError(t, err)

	require.Equal(t, 2, windowAttempts(t, db, "budget"), "the schedule's own budget wins")
	require.Equal(t, 7, windowAttempts(t, db, "budget-default"), "0 means the deployment default")
}

// A cadence override takes effect at once: the watermarks are re-derived from now
// inside the row lock, and a closed schedule gets its anchor (and loses it again
// when it goes back to forward).
func TestUpdateScheduleRetimesTheWatermarks(t *testing.T) {
	db := testharness.New(t)
	svc := newService(t, db, nil)
	declare(t, svc, jobs.ScheduleSpec{ID: "retime", Kind: "retime", Every: time.Hour},
		func(_ context.Context, _ jobs.Window) error { return nil })
	startService(t, svc)
	ctx := context.Background()

	far := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	_, err := db.Exec(`UPDATE gatex_job_schedules SET next_run_at = $2 WHERE id = $1`, "retime", far)
	require.NoError(t, err)

	every := 15 * time.Minute
	before := time.Now()
	info, err := svc.UpdateSchedule(ctx, "retime", jobs.ScheduleUpdate{Every: &every})
	require.NoError(t, err)
	require.Equal(t, every, info.Interval)
	require.WithinDuration(t, before, info.NextRunAt, 10*time.Second,
		"a forward interval override starts now, not at the old firing point")
	require.True(t, info.ConfigOverridden)

	mode := jobs.WindowModeClosed
	delay := 2 * time.Minute
	attempts := 3
	info, err = svc.UpdateSchedule(ctx, "retime",
		jobs.ScheduleUpdate{WindowMode: &mode, WindowDelay: &delay, MaxAttempts: &attempts})
	require.NoError(t, err)
	require.Equal(t, jobs.WindowModeClosed, info.WindowMode)
	require.Equal(t, delay, info.WindowDelay)
	require.Equal(t, 3, info.MaxAttempts)
	require.NotNil(t, info.NextWindowStart)
	require.False(t, info.NextWindowStart.After(time.Now()), "the anchor is the window containing now")
	require.True(t, info.NextRunAt.After(time.Now()), "a closed window never runs before its range ends")
	require.Equal(t, info.NextWindowStart.Add(every).Add(delay), info.NextRunAt)

	forward := jobs.WindowModeForward
	info, err = svc.UpdateSchedule(ctx, "retime", jobs.ScheduleUpdate{WindowMode: &forward})
	require.NoError(t, err)
	require.Nil(t, info.NextWindowStart, "leaving closed mode clears the anchor")
	require.Equal(t, jobs.WindowModeForward, info.WindowMode)
}
