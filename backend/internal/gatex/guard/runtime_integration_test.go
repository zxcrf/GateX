//go:build integration

package guard_test

// Integration tests for the hot-reload runtime. They need a real PostgreSQL
// because the two refresh paths are defined in terms of it: the poll compares
// the cheap fingerprint of the policy and key-policy tables, and a reload
// rebuilds the rule set from the enabled rows. Nothing here is stubbed, so the
// tests fail if the runtime, the DAO and the schema disagree.
//
// TestMain lives in main_test.go and is shared by every file of this package.

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
)

// newRuntimeStore returns a runtime and its DAO over a freshly migrated,
// isolated database. The runtime is stopped when the test ends, so no poll loop
// outlives it.
func newRuntimeStore(t *testing.T, opts guard.RuntimeOptions) (*guard.Runtime, *guard.Store) {
	t.Helper()
	db := testharness.New(t)
	st := guard.New(db.DB)
	rt := guard.NewRuntime(st, opts)
	t.Cleanup(func() { rt.Stop(context.Background()) })
	return rt, st
}

// snapshotVersion is the published snapshot version the runtime is serving, or
// -1 before the first successful load.
func snapshotVersion(rt *guard.Runtime) int64 {
	snap := rt.Snapshot()
	if snap == nil || snap.Rules == nil {
		return -1
	}
	return snap.Rules.SnapshotVersion
}

// keywordsContain reports whether the current rule set carries the keyword rule
// with this id.
func keywordsContain(rt *guard.Runtime, ruleID int64) bool {
	snap := rt.Snapshot()
	if snap == nil || snap.Rules == nil {
		return false
	}
	for _, r := range snap.Rules.Keywords {
		if r.ID == ruleID {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Reload
// ---------------------------------------------------------------------------

// TestRuntimeReloadSwapsTheSnapshot: a reload republishes the policy on every
// call but rebuilds the rule set only when active_snapshot_version moved. That
// distinction is the whole point of the two-track design, so it is asserted
// directly rather than inferred from a side effect.
func TestRuntimeReloadSwapsTheSnapshot(t *testing.T) {
	ctx := context.Background()
	rt, st := newRuntimeStore(t, guard.RuntimeOptions{PollInterval: 50 * time.Millisecond})

	// 1) The cold load: a real snapshot over the seeded rules, still on the
	// zero snapshot version ("nothing published yet").
	require.NoError(t, rt.Reload(ctx))
	require.NotNil(t, rt.Snapshot())
	require.True(t, rt.Status().Ready)
	require.Equal(t, int64(0), snapshotVersion(rt), "an unpublished rule set is snapshot version 0")

	// 2) An unpublished rule write must not rebuild the rule set: the version is
	// the trigger, not the row count.
	created := mustCreateRule(t, st, keywordRule("zz-runtime-edited-keyword"))
	require.NoError(t, rt.Reload(ctx))
	require.Equal(t, int64(0), snapshotVersion(rt), "an unpublished edit must not move the snapshot version")
	require.False(t, keywordsContain(rt, created.ID),
		"an unpublished rule must not enter the compiled set")

	// 3) Publishing points the policy at a new version, so the next reload
	// rebuilds the rule set and the rule appears.
	snap, err := st.PublishSnapshot(ctx, 1, "checksum-abc", nil, "", 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), snap.Version)

	require.NoError(t, rt.Reload(ctx))
	require.Equal(t, int64(1), snapshotVersion(rt))
	require.True(t, keywordsContain(rt, created.ID),
		"a published rule must be in the compiled keyword list")
	require.True(t, rt.Status().Ready)
	require.Equal(t, int64(1), rt.Status().SnapshotVersion)
}

// ---------------------------------------------------------------------------
// Polling
// ---------------------------------------------------------------------------

// TestRuntimePollConvergesWithoutNotify: the poll is the correctness floor. With
// no Redis and no local Notify, a publication must still reach the instance
// within one poll interval.
func TestRuntimePollConvergesWithoutNotify(t *testing.T) {
	ctx := context.Background()
	rt, st := newRuntimeStore(t, guard.RuntimeOptions{PollInterval: 50 * time.Millisecond})

	rt.Start(ctx)
	require.Eventually(t, func() bool { return rt.Snapshot() != nil },
		5*time.Second, 10*time.Millisecond, "Start must load a first snapshot synchronously")
	require.Equal(t, int64(0), snapshotVersion(rt))

	created := mustCreateRule(t, st, keywordRule("zz-runtime-polled-keyword"))
	_, err := st.PublishSnapshot(ctx, 1, "checksum-poll", nil, "", 0)
	require.NoError(t, err)

	require.Eventually(t, func() bool { return snapshotVersion(rt) == 1 },
		3*time.Second, 20*time.Millisecond,
		"the poll loop must converge on the published snapshot version")
	require.True(t, keywordsContain(rt, created.ID),
		"the polled reload must rebuild the rule set, not only the policy")
}

// ---------------------------------------------------------------------------
// Lifecycle
// ---------------------------------------------------------------------------

// TestRuntimeStopReleasesGoroutines: Stop leaves the last snapshot in force (the
// engine keeps serving) and releases every refresh goroutine, and both Start and
// Stop are idempotent.
func TestRuntimeStopReleasesGoroutines(t *testing.T) {
	ctx := context.Background()
	rt, _ := newRuntimeStore(t, guard.RuntimeOptions{PollInterval: 50 * time.Millisecond})

	// Measured before Start so the runtime's own goroutines are the delta.
	baseline := runtime.NumGoroutine()

	rt.Start(ctx)
	require.Eventually(t, func() bool { return rt.Snapshot() != nil },
		5*time.Second, 10*time.Millisecond)

	require.NotPanics(t, func() { rt.Stop(ctx) })
	require.True(t, rt.Status().Ready, "Stop must keep the last snapshot; the engine keeps serving")
	require.NotNil(t, rt.Snapshot())

	// A restart after a stop must work, and a second stop must not panic.
	require.NotPanics(t, func() {
		rt.Start(ctx)
		rt.Stop(ctx)
	})
	require.NotPanics(t, func() { rt.Stop(ctx) })

	require.Eventually(t, func() bool { return runtime.NumGoroutine() <= baseline+2 },
		3*time.Second, 20*time.Millisecond,
		"the refresh goroutines must exit after Stop (baseline %d)", baseline)
}

// ---------------------------------------------------------------------------
// Notify
// ---------------------------------------------------------------------------

// TestRuntimeNotifyWakesThisInstance: Notify is the fast path. The poll interval
// is deliberately longer than the test's deadline, so converging can only have
// happened through the wake channel.
func TestRuntimeNotifyWakesThisInstance(t *testing.T) {
	ctx := context.Background()
	rt, st := newRuntimeStore(t, guard.RuntimeOptions{PollInterval: 10 * time.Second})

	rt.Start(ctx)
	require.Eventually(t, func() bool { return rt.Snapshot() != nil },
		5*time.Second, 10*time.Millisecond)
	require.Equal(t, int64(0), snapshotVersion(rt))

	created := mustCreateRule(t, st, keywordRule("zz-runtime-notified-keyword"))
	_, err := st.PublishSnapshot(ctx, 1, "checksum-notify", nil, "", 0)
	require.NoError(t, err)

	rt.Notify(ctx, "snapshot")

	require.Eventually(t, func() bool { return snapshotVersion(rt) == 1 },
		2*time.Second, 20*time.Millisecond,
		"a local Notify must wake the runtime long before the 10s tick")
	require.True(t, keywordsContain(rt, created.ID))
}
