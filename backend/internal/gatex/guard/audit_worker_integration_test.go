//go:build integration

package guard_test

// Integration tests for the bypass audit worker and the retention cleanup. They
// need a real PostgreSQL because both are defined in terms of it: the worker's
// only observable effect is a row in gatex_guard_events, and the cleanup's
// mutual exclusion is a session-scoped advisory lock that no stub can imitate.
//
// TestMain lives in main_test.go and is shared by every file of this package.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// ---------------------------------------------------------------------------
// AuditWorker
// ---------------------------------------------------------------------------

// TestAuditWorkerFlushesToTheStore: the flush interval is an hour, so the rows
// can only have been written by Stop's final drain. That is the path a process
// shutdown takes, and it is the one that must not lose the tail of the trail.
func TestAuditWorkerFlushesToTheStore(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	w := guard.NewAuditWorker(st, guard.RuntimeOptions{
		AuditQueueSize:     16,
		AuditBatchSize:     100,
		AuditFlushInterval: time.Hour,
	}, nil)

	w.Start(ctx)
	for i := 0; i < 3; i++ {
		ev := gatewayEvent(fmt.Sprintf("req-audit-%d", i))
		ev.FinalAction = guard.ActionBlock
		ev.DataLevel = 5
		ev.SensitiveContent = true
		ev.HitCount = 1
		ev.InputExcerpt = "[BLOCKED]"
		ev.LatencyUS = 42
		ev.SnapshotVersion = 7
		ev.Hits = []guard.AuditHit{{
			RuleID:    11,
			RuleType:  guard.RuleTypeKeyword,
			Category:  "sensitive",
			Action:    guard.ActionBlock,
			MaskStyle: guard.MaskStyleReplace,
			DataLevel: 5,
			Offset:    0,
			Length:    2,
			Preview:   "**",
		}}
		w.Enqueue(ev)
	}
	w.Stop(ctx)

	queued, dropped, flushed, failed := w.Stats()
	require.Equal(t, int64(3), queued)
	require.Zero(t, dropped)
	require.Equal(t, int64(3), flushed, "Stop must write what the queue still held")
	require.Zero(t, failed)

	rows, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, rows, 3)

	byRequest := make(map[string]guard.AuditEvent, len(rows))
	for _, row := range rows {
		byRequest[row.RequestID] = row
	}
	got, ok := byRequest["req-audit-1"]
	require.True(t, ok, "every enqueued event must be readable back")

	require.Equal(t, guard.EventSourceGateway, got.Source)
	require.Equal(t, guard.ActionBlock, got.FinalAction)
	require.Equal(t, int16(5), got.DataLevel)
	require.True(t, got.SensitiveContent)
	require.Equal(t, 1, got.HitCount)
	require.Empty(t, got.InputExcerpt,
		"the list does not select the excerpt; only GetEvent reads it")
	require.Equal(t, 42, got.LatencyUS)
	require.Equal(t, int64(7), got.SnapshotVersion)
	require.Len(t, got.Hits, 1)
	require.Equal(t, int64(11), got.Hits[0].RuleID)
	require.Equal(t, "**", got.Hits[0].Preview)
	require.WithinDuration(t, time.Now(), got.CreatedAt, time.Minute,
		"the row is stamped with the flush instant, not year 1")

	detail, err := st.GetEvent(ctx, got.ID)
	require.NoError(t, err)
	require.Equal(t, "[BLOCKED]", detail.InputExcerpt)
	require.Equal(t, got.Decision, detail.Decision, "decision_json round-trips")
}

// TestAuditWorkerSurvivesTheStartupContext: the composition root starts the
// worker with the context of the wiring phase and cancels it as soon as wiring
// returns (wire.go's defer cancel()). The worker must not follow that context:
// if it did, the loop would exit immediately, set stopping, and every event of
// the process lifetime would be dropped — an audit trail with zero rows while
// the gateway keeps serving. This is the regression test for that P0.
func TestAuditWorkerSurvivesTheStartupContext(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	w := guard.NewAuditWorker(st, guard.RuntimeOptions{
		AuditQueueSize:     16,
		AuditBatchSize:     100,
		AuditFlushInterval: 50 * time.Millisecond,
	}, nil)

	startupCtx, cancelStartup := context.WithCancel(context.Background())
	w.Start(startupCtx)
	t.Cleanup(func() { w.Stop(context.Background()) })

	// Simulate wire.go's defer cancel() firing as ProvideModule returns.
	cancelStartup()
	// Give the loop time to observe the cancellation: on the buggy code it
	// returns here, which is what makes the assertions below deterministic.
	time.Sleep(100 * time.Millisecond)

	w.Enqueue(gatewayEvent("req-after-startup-cancel"))

	_, dropped, _, _ := w.Stats()
	require.Zero(t, dropped, "the worker must still accept events after the startup context is cancelled")

	require.Eventually(t, func() bool {
		_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
		return err == nil && total == 1
	}, 10*time.Second, 20*time.Millisecond,
		"the event must reach the store: the worker has to outlive the startup context")

	queued, dropped, flushed, failed := w.Stats()
	require.Equal(t, int64(1), queued)
	require.Zero(t, dropped)
	require.Equal(t, int64(1), flushed)
	require.Zero(t, failed)
}

// TestAuditWorkerDropsWhenFull: a worker that was never started has no consumer,
// so a queue of one accepts exactly one event and drops the rest. Nothing may
// reach the store.
func TestAuditWorkerDropsWhenFull(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	w := guard.NewAuditWorker(st, guard.RuntimeOptions{AuditQueueSize: 1}, nil)
	for i := 0; i < 10; i++ {
		w.Enqueue(gatewayEvent(fmt.Sprintf("req-drop-%d", i)))
	}

	queued, dropped, flushed, failed := w.Stats()
	require.Equal(t, int64(1), queued)
	require.Equal(t, int64(9), dropped)
	require.Zero(t, flushed)
	require.Zero(t, failed)

	_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Zero(t, total, "a dropped event must not be written later")
}

// ---------------------------------------------------------------------------
// Retention
// ---------------------------------------------------------------------------

// retentionLockID must match guard.RetentionLockID. The test pins the value on
// purpose: two instances that disagree on the key would both clean up at once,
// which is exactly what the lock exists to prevent.
const retentionLockID int64 = 0x6774786775617264

// insertAgedEvents writes oldCount rows dated 30 days back and freshCount rows
// dated now, and returns the total.
func insertAgedEvents(t *testing.T, st *guard.Store, oldCount, freshCount int) int {
	t.Helper()
	old := time.Now().UTC().AddDate(0, 0, -30)
	events := make([]guard.AuditEvent, 0, oldCount+freshCount)
	for i := 0; i < oldCount; i++ {
		ev := gatewayEvent(fmt.Sprintf("req-old-%d", i))
		ev.CreatedAt = old
		events = append(events, ev)
	}
	for i := 0; i < freshCount; i++ {
		events = append(events, gatewayEvent(fmt.Sprintf("req-new-%d", i)))
	}
	require.NoError(t, st.BatchInsertEvents(context.Background(), events))
	return len(events)
}

// TestRetentionDeletesPastTheWindow: a 7-day window must remove the rows dated
// 30 days back and keep the fresh ones. The interval is short so the test does
// not wait for the production hour.
func TestRetentionDeletesPastTheWindow(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)
	require.Equal(t, 5, insertAgedEvents(t, st, 3, 2))

	w := guard.NewRetentionWorker(st, func() guard.Policy {
		return guard.Policy{AuditRetentionDays: 7}
	}, guard.RuntimeOptions{RetentionInterval: 50 * time.Millisecond}, nil)
	w.Start(ctx)
	t.Cleanup(func() { w.Stop(context.Background()) })

	require.Eventually(t, func() bool {
		_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
		return err == nil && total == 2
	}, 10*time.Second, 20*time.Millisecond, "the rows past the window must be deleted")

	rows, _, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	for _, row := range rows {
		require.NotContains(t, row.RequestID, "req-old-", "an expired row survived the cleanup")
	}
}

// TestRetentionSurvivesTheStartupContext: same defect as the audit worker, same
// consequence — a cleanup loop that dies with the wiring context never prunes
// the trail. The rows are inserted only after the cancellation, so the only way
// they can disappear is a loop that is still ticking.
func TestRetentionSurvivesTheStartupContext(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)

	w := guard.NewRetentionWorker(st, func() guard.Policy {
		return guard.Policy{AuditRetentionDays: 7}
	}, guard.RuntimeOptions{RetentionInterval: 50 * time.Millisecond}, nil)

	startupCtx, cancelStartup := context.WithCancel(context.Background())
	w.Start(startupCtx)
	t.Cleanup(func() { w.Stop(context.Background()) })

	// Simulate wire.go's defer cancel() firing as ProvideModule returns.
	cancelStartup()
	// Give the loop time to observe the cancellation: on the buggy code it
	// returns here and no later tick ever runs.
	time.Sleep(100 * time.Millisecond)

	require.Equal(t, 3, insertAgedEvents(t, st, 3, 0))

	require.Eventually(t, func() bool {
		_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
		return err == nil && total == 0
	}, 10*time.Second, 20*time.Millisecond,
		"the cleanup must keep ticking after the startup context is cancelled")

	// And it must still stop on demand: rows inserted after Stop stay put.
	w.Stop(context.Background())
	require.Equal(t, 2, insertAgedEvents(t, st, 2, 0))
	time.Sleep(300 * time.Millisecond)

	_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 2, total, "a stopped worker must not clean up any more")
}

// TestRetentionSkipsWhenLocked: another session holds the advisory lock, so
// every round must skip. The rows stay, which is what proves the lock is
// actually consulted rather than taken for granted.
func TestRetentionSkipsWhenLocked(t *testing.T) {
	ctx := context.Background()
	st, db := newGuardStore(t)
	require.Equal(t, 3, insertAgedEvents(t, st, 3, 0))

	// The lock is session-scoped, so it has to be held on a dedicated
	// connection that stays open for the whole test.
	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	var locked bool
	require.NoError(t, conn.QueryRowContext(ctx,
		`SELECT pg_try_advisory_lock($1)`, retentionLockID).Scan(&locked))
	require.True(t, locked, "the test must hold the lock before the worker starts")
	t.Cleanup(func() {
		var unlocked bool
		_ = conn.QueryRowContext(context.Background(),
			`SELECT pg_advisory_unlock($1)`, retentionLockID).Scan(&unlocked)
		_ = conn.Close()
	})

	w := guard.NewRetentionWorker(st, func() guard.Policy {
		return guard.Policy{AuditRetentionDays: 7}
	}, guard.RuntimeOptions{RetentionInterval: 50 * time.Millisecond}, nil)
	w.Start(ctx)
	t.Cleanup(func() { w.Stop(context.Background()) })

	// Several rounds at 50ms: if the lock were ignored, the first one would
	// already have deleted the rows.
	time.Sleep(400 * time.Millisecond)

	_, total, err := st.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 3, total, "a round that cannot take the lock must delete nothing")
}
