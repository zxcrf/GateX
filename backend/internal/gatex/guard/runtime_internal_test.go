//go:build unit

package guard

// Internal tests for the hot-reload runtime: the pure rule-set compiler it
// shares with the engine tests, and the lifecycle and status paths that must
// work with no store, no Redis and no goroutines. Nothing here touches a
// database; the polling and wake paths are covered by the integration tests,
// which need a real PostgreSQL to converge against.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// compileRuleSet: bucketing
// ---------------------------------------------------------------------------

// TestCompileRuleSetBuckets: compileRuleSet is the one place the enabled rows
// turn into the engine's working set, so every bucket and every drop is
// asserted here rather than in a copy of the logic.
func TestCompileRuleSetBuckets(t *testing.T) {
	kw1 := mkRule(1, RuleTypeKeyword, "机密")
	kw2 := mkRule(2, RuleTypeKeyword, "api")

	wl := mkRule(3, RuleTypeWhitelist, "非机密文件")
	wl.Action = ActionAllow

	phone := mkRule(4, RuleTypeBuiltin, "")
	phone.DetectorCode = DetectorCodePhoneCN

	// A builtin row bound to a code the engine does not implement matches
	// nothing, which looks exactly like "no PII in this request".
	bogus := mkRule(5, RuleTypeBuiltin, "")
	bogus.DetectorCode = DetectorCode("no_such_detector")

	anchored := mkRule(6, RuleTypeRegex, `EMP-\d{6}`)
	anchored.AnchorPrefix = "EMP-"

	free := mkRule(7, RuleTypeRegex, `\d{4}-\d{4}`)

	// An uncompilable pattern must not take the whole set down.
	bad := mkRule(8, RuleTypeRegex, `EMP-(`)

	unknown := mkRule(9, RuleType("no_such_type"), "whatever")

	rows := []Rule{kw1, kw2, wl, phone, bogus, anchored, free, bad, unknown}

	require.NotPanics(t, func() {
		set := compileRuleSet(rows, 7, nil)
		require.NotNil(t, set)

		require.Equal(t, int64(7), set.SnapshotVersion)
		// A dropped row still counts: RuleCount is how many rows the set was
		// built from, and the warn log is what reports the drop.
		require.Equal(t, len(rows), set.RuleCount)

		require.Equal(t, []int64{kw1.ID, kw2.ID}, ruleIDsOf(set.Keywords))
		require.Equal(t, []int64{wl.ID}, ruleIDsOf(set.Whitelists))

		// Only the legal detector code survives.
		require.Len(t, set.Builtins, 1)
		require.Equal(t, phone.ID, set.Builtins[DetectorCodePhoneCN].ID)
		require.NotContains(t, set.Builtins, DetectorCode("no_such_detector"))

		// The uncompilable pattern is skipped, the two legal ones are split by
		// anchor prefix.
		require.Len(t, set.AnchoredRegexes, 1)
		require.Equal(t, anchored.ID, set.AnchoredRegexes[0].rule.ID)
		require.Len(t, set.FreeRegexes, 1)
		require.Equal(t, free.ID, set.FreeRegexes[0].rule.ID)

		// The unknown rule_type reached no bucket at all.
		require.NotContains(t, ruleIDsOf(set.Keywords), unknown.ID)
		require.NotContains(t, ruleIDsOf(set.Whitelists), unknown.ID)
		for _, r := range set.Builtins {
			require.NotEqual(t, unknown.ID, r.ID)
		}

		// The two automata carry the word lists and the anchor prefixes.
		require.Positive(t, set.NormAC.NodeCount())
		require.Positive(t, set.AnchorAC.NodeCount())
		require.Equal(t, set.NormAC.NodeCount()+set.AnchorAC.NodeCount(), set.ACNodes)
	})
}

// TestCompileRuleSetDuplicateDetectorCode: two rows bound to the same detector
// code are a store-level conflict, but a set built from them must stay
// deterministic: the first row wins and the second is dropped.
func TestCompileRuleSetDuplicateDetectorCode(t *testing.T) {
	first := mkRule(11, RuleTypeBuiltin, "")
	first.DetectorCode = DetectorCodeEmail
	first.Name = "first"

	second := mkRule(12, RuleTypeBuiltin, "")
	second.DetectorCode = DetectorCodeEmail
	second.Name = "second"

	set := compileRuleSet([]Rule{first, second}, 0, nil)

	require.Len(t, set.Builtins, 1)
	kept, ok := set.Builtins[DetectorCodeEmail]
	require.True(t, ok)
	require.Equal(t, first.ID, kept.ID, "the first row wins")
	require.Equal(t, "first", kept.Name)
	// Both rows are still counted, matching the "dropped rows still count"
	// semantics of RuleCount.
	require.Equal(t, 2, set.RuleCount)
}

// ruleIDsOf is the id list of a rule slice, in order.
func ruleIDsOf(rows []Rule) []int64 {
	out := make([]int64, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out
}

// ---------------------------------------------------------------------------
// Status and lifecycle without a store
// ---------------------------------------------------------------------------

// TestRuntimeStatusWithoutSnapshot: before the first successful reload the
// engine has nothing to read, so Status must report "not ready" and the
// cold-start fail mode instead of a half-filled snapshot.
func TestRuntimeStatusWithoutSnapshot(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{ColdStartFailMode: FailModeClosed})
	require.Nil(t, rt.Snapshot())

	st := rt.Status()
	require.False(t, st.Ready)
	require.Equal(t, FailModeClosed, st.FailMode, "the cold-start mode is what applies before the first load")
	require.Nil(t, st.LastReloadAt)
	require.Empty(t, st.LastError)
	require.Nil(t, st.LastErrorAt)

	// A reload without a store cannot succeed, and the failure must be visible
	// through Status rather than only through the error.
	err := rt.Reload(context.Background())
	require.Error(t, err)

	st = rt.Status()
	require.False(t, st.Ready, "a failed reload leaves the runtime unready")
	require.NotEmpty(t, st.LastError)
	require.NotNil(t, st.LastErrorAt)
	require.WithinDuration(t, time.Now(), *st.LastErrorAt, time.Minute)
}

// TestRuntimeNotifyWithoutRedis: Notify is best-effort by contract. A nil Redis
// client must not block the caller or panic, because the write it announces is
// already committed.
func TestRuntimeNotifyWithoutRedis(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})

	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.Notify(context.Background(), "policy")
		// The wake channel is buffered with one slot, so a second call must not
		// block on a full channel either.
		rt.Notify(context.Background(), "snapshot")
	}()

	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("Notify blocked with no Redis client")
	}
}

// TestRuntimeStopWithoutStart: Stop is safe on a runtime that was never
// started, so a composition root can defer it unconditionally.
func TestRuntimeStopWithoutStart(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})

	require.NotPanics(t, func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			rt.Stop(context.Background())
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("Stop on a never-started runtime did not return")
		}
	})
}

// TestRuntimeOptionsDefaults: the zero RuntimeOptions must normalise. The
// ColdStartFailMode check is the important one: its zero value is "" and not
// FailModeOpen, so an unset field left raw would reach the engine as an unknown
// fail mode.
func TestRuntimeOptionsDefaults(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})

	require.Equal(t, FailModeOpen, rt.opt.ColdStartFailMode, "an unset fail mode must normalise to fail_open")
	require.Equal(t, defaultPollInterval, rt.opt.PollInterval)
	require.Equal(t, 15*time.Second, rt.opt.PollInterval)
	require.Equal(t, defaultInitialLoadTimeout, rt.opt.InitialLoadTimeout)
	require.Equal(t, 10*time.Second, rt.opt.InitialLoadTimeout)
	require.NotNil(t, rt.log, "a nil logger must be replaced so the error paths never dereference nil")

	// An explicit fail_closed is kept, and a negative duration is replaced by
	// the default rather than firing a ticker immediately.
	opt := RuntimeOptions{ColdStartFailMode: FailModeClosed, PollInterval: -time.Second}
	opt.defaults()
	require.Equal(t, FailModeClosed, opt.ColdStartFailMode)
	require.Equal(t, defaultPollInterval, opt.PollInterval)
}

// ---------------------------------------------------------------------------
// WaitForSnapshot: publication must mean "serving"
// ---------------------------------------------------------------------------

// TestRuntimeWaitForSnapshotAlreadyLive: a version the engine already serves
// returns immediately, so the wait costs one atomic load on the common path.
func TestRuntimeWaitForSnapshotAlreadyLive(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})
	rt.snap.Store(&CompiledSnapshot{Policy: Policy{ActiveSnapshotVersion: 4}})

	started := time.Now()
	require.True(t, rt.WaitForSnapshot(context.Background(), 4, time.Second))
	require.Less(t, time.Since(started), 100*time.Millisecond)
}

// TestRuntimeWaitForSnapshotTimesOut: a reload that never lands must not hang
// the caller. The write is already committed, so the wait is bounded and the
// failure is reported through Status instead.
func TestRuntimeWaitForSnapshotTimesOut(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})
	rt.snap.Store(&CompiledSnapshot{Policy: Policy{ActiveSnapshotVersion: 1}})

	started := time.Now()
	require.False(t, rt.WaitForSnapshot(context.Background(), 2, 120*time.Millisecond))
	require.GreaterOrEqual(t, time.Since(started), 100*time.Millisecond)
}

// TestRuntimeWaitForSnapshotSeesTheReload: the wait must observe a snapshot
// swapped in by the reload goroutine, which is the whole point of it.
func TestRuntimeWaitForSnapshotSeesTheReload(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})
	rt.snap.Store(&CompiledSnapshot{Policy: Policy{ActiveSnapshotVersion: 1}})

	go func() {
		time.Sleep(30 * time.Millisecond)
		rt.snap.Store(&CompiledSnapshot{Policy: Policy{ActiveSnapshotVersion: 2}})
	}()

	require.True(t, rt.WaitForSnapshot(context.Background(), 2, 2*time.Second))
}

// TestRuntimeWaitForSnapshotHonoursContext: a caller that goes away must not
// keep the wait alive until the timeout.
func TestRuntimeWaitForSnapshotHonoursContext(t *testing.T) {
	rt := NewRuntime(nil, RuntimeOptions{})
	rt.snap.Store(&CompiledSnapshot{Policy: Policy{ActiveSnapshotVersion: 1}})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	started := time.Now()
	require.False(t, rt.WaitForSnapshot(ctx, 9, 5*time.Second))
	require.Less(t, time.Since(started), time.Second)
}
