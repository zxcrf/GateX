//go:build integration

package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

func TestLockMembershipContextReportsChain(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "aa")
	a1 := e.team(a.ID, "aa1")
	u, _ := e.human(a1.ID, "u@x.com", domain.RoleTeamMember)

	var mc *store.MembershipContext
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		var err error
		mc, err = e.st.LockMembershipContext(ctx, a1.ID, u.ID)
		return err
	}))
	require.True(t, mc.ChainActive)
	require.Equal(t, a1.ID, mc.Team.ID)
	require.Equal(t, u.ID, mc.User.ID)

	require.NoError(t, e.st.SetTeamStatus(bg, a.ID, domain.StatusDisabled))
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		var err error
		mc, err = e.st.LockMembershipContext(ctx, a1.ID, 0)
		return err
	}))
	require.False(t, mc.ChainActive, "a disabled ancestor makes the chain inactive")
	require.Nil(t, mc.User)

	// CreateMemberWithChain reports the same; the insert itself is allowed
	u2 := &domain.User{Email: "v@x.com", PasswordHash: "h"}
	m := &domain.Member{TeamID: a1.ID, Role: domain.RoleTeamMember}
	var chain bool
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.CreateUser(ctx, u2); err != nil {
			return err
		}
		m.GatexUserID = u2.ID
		m.NativeUserID = e.nativeUser(ctx, "n-v")
		var err error
		chain, err = e.st.CreateMemberWithChain(ctx, m)
		return err
	}))
	require.False(t, chain)

	// removed member reactivated under the disabled ancestor reports it too
	_, err := e.st.RemoveMember(bg, m.ID)
	require.NoError(t, err)
	chain, err = e.st.ReactivateMemberWithChain(bg, m.ID, domain.RoleTeamMember)
	require.NoError(t, err)
	require.False(t, chain)
	require.NoError(t, e.st.SetTeamStatus(bg, a.ID, domain.StatusActive))
	_, err = e.st.RemoveMember(bg, m.ID)
	require.NoError(t, err)
	chain, err = e.st.ReactivateMemberWithChain(bg, m.ID, domain.RoleTeamMember)
	require.NoError(t, err)
	require.True(t, chain)

	// unknown / deleted teams
	require.Error(t, e.st.WithTx(bg, func(ctx context.Context) error {
		_, err := e.st.LockMembershipContext(ctx, 987654, 0)
		return err
	}))
}

func TestIdempotentLedgerInsert(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "aa")
	_, m := e.human(a.ID, "u@x.com", domain.RoleTeamAdmin)
	actor, to := m.NativeUserID, m.NativeUserID
	mk := func(amount float64) *domain.BalanceTransfer {
		return &domain.BalanceTransfer{ActorNativeUserID: &actor, ToNativeUserID: &to, Amount: amount, Kind: domain.TransferKindMint}
	}
	first := mk(5)
	require.NoError(t, e.st.InsertBalanceTransferKeyed(bg, first, "k1"))
	got, err := e.st.GetBalanceTransferByKey(bg, actor, "k1")
	require.NoError(t, err)
	require.Equal(t, first.ID, got.ID)

	err = e.st.InsertBalanceTransferKeyed(bg, mk(5), "k1")
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, store.IdempotencyConstraint, store.Constraint(err))
	require.NoError(t, e.st.InsertBalanceTransferKeyed(bg, mk(5), "k2"))
	require.NoError(t, e.st.InsertBalanceTransfer(bg, mk(5))) // unkeyed rows are unconstrained
	require.NoError(t, e.st.InsertBalanceTransfer(bg, mk(5)))
	_, err = e.st.GetBalanceTransferByKey(bg, actor, "nope")
	require.ErrorIs(t, err, domain.ErrNotFound)
	require.ErrorIs(t, e.st.InsertBalanceTransferKeyed(bg, mk(5), ""), domain.ErrInvalidState)
	noActor := mk(5)
	noActor.ActorNativeUserID = nil
	require.ErrorIs(t, e.st.InsertBalanceTransferKeyed(bg, noActor, "k3"), domain.ErrInvalidState)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM pg_indexes WHERE indexname = $1`, store.IdempotencyConstraint))
}

func TestListOptsExcludeUpstreamAdminRows(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "aa")
	_, plain := e.human(a.ID, "p@x.com", domain.RoleTeamMember)
	_, adm := e.human(a.ID, "a@x.com", domain.RoleTeamMember)
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, adm.NativeUserID)
	require.NoError(t, err)
	hide := store.ListOpts{ExcludeUpstreamAdmins: true}

	rows, total, err := e.st.ListMembersByTeamOpts(bg, a.ID, store.NonRemoved, store.Page{}, hide)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, plain.ID, rows[0].ID)
	_, total, err = e.st.ListMembersByTeamOpts(bg, a.ID, store.NonRemoved, store.Page{}, store.ListOpts{})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	rows, total, err = e.st.ListMembersByScopeOpts(bg, r.Path, store.NonRemoved, store.Page{}, hide)
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, plain.ID, rows[0].ID)

	c, err := e.st.CountMembersByStatusOpts(bg, a.ID, hide)
	require.NoError(t, err)
	require.Equal(t, 1, c[domain.StatusActive])
	c, err = e.st.CountMembersByStatusInScopeOpts(bg, r.Path, hide)
	require.NoError(t, err)
	require.Equal(t, 1, c[domain.StatusActive])
	ids, err := e.st.ListNativeUserIDsByScopeOpts(bg, r.Path, hide)
	require.NoError(t, err)
	require.Equal(t, []int64{plain.NativeUserID}, ids)
	all, err := e.st.ListNativeUserIDsByScope(bg, r.Path)
	require.NoError(t, err)
	require.Len(t, all, 2)
}

func TestGetMemberDetailLockTeamBlocksMoveUntilCommit(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a, b := e.team(r.ID, "aa"), e.team(r.ID, "bb")
	_, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)

	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- e.st.WithTx(bg, func(ctx context.Context) error {
			d, err := e.st.GetMemberDetailLockTeam(ctx, m.ID)
			if err != nil {
				return err
			}
			if d.Team.ID != a.ID {
				t.Errorf("wrong team %d", d.Team.ID)
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	moved := make(chan error, 1)
	go func() { moved <- e.st.MoveTeam(bg, a.ID, b.ID) }()
	require.Eventually(t, func() bool {
		return e.count(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	}, 20*time.Second, 5*time.Millisecond, "MoveTeam must wait for the member's team lock")
	select {
	case err := <-moved:
		t.Fatalf("MoveTeam finished while the member's team was locked: %v", err)
	default:
	}
	close(release)
	require.NoError(t, <-done)
	require.NoError(t, <-moved)
	_, err := e.st.GetMemberDetailLockTeam(bg, 987654)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

// N6: the team moves under a disabled ancestor between lockChain's path read
// and its locks; the chain must be recomputed for the new position.
func TestLockChainRetriesWhenTeamMovedBeforeLocking(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a, b := e.team(r.ID, "aa"), e.team(r.ID, "bb")
	c := e.team(a.ID, "cc")
	require.NoError(t, e.st.SetTeamStatus(bg, b.ID, domain.StatusDisabled))

	calls := 0
	restore := store.SetLockChainHook(func() {
		calls++
		if calls == 1 {
			require.NoError(t, e.st.MoveTeam(bg, c.ID, b.ID))
		}
	})
	defer restore()

	u := &domain.User{Email: "n6@x.com", PasswordHash: "h"}
	m := &domain.Member{TeamID: c.ID, Role: domain.RoleTeamMember}
	var chain bool
	require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
		if err := e.st.CreateUser(ctx, u); err != nil {
			return err
		}
		m.GatexUserID = u.ID
		m.NativeUserID = e.nativeUser(ctx, "n-n6")
		var err error
		chain, err = e.st.CreateMemberWithChain(ctx, m)
		return err
	}))
	require.False(t, chain, "the creator must see the NEW chain under the disabled ancestor")
	require.GreaterOrEqual(t, calls, 2)
	moved, err := e.st.GetTeamByIDRaw(bg, c.ID)
	require.NoError(t, err)
	require.Contains(t, moved.Path, "/")
	require.NotContains(t, moved.Path, "/"+itoa64(a.ID)+"/")

}

// gatex_0002 and gatex_0003 through the REAL migration runner: the whole set once,
// then both files again after forgetting that they were applied (the DDL must be
// idempotent), then a no-op run.
func TestLaterMigrationsRunTwiceThroughRunner(t *testing.T) {
	db := testharness.NewEmpty(t)
	bg := context.Background()
	require.NoError(t, repository.ApplyMigrations(bg, db.DB))
	names := []string{"gatex_0002_transfer_idempotency.sql", "gatex_0003_projection_pending.sql"}
	var n int
	for _, name := range names {
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE filename = $1`, name).Scan(&n))
		require.Equal(t, 1, n, name)
		_, err := db.Exec(`DELETE FROM schema_migrations WHERE filename = $1`, name)
		require.NoError(t, err)
	}
	require.NoError(t, repository.ApplyMigrations(bg, db.DB), "second run of the DDL")
	for _, name := range names {
		require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE filename = $1`, name).Scan(&n))
		require.Equal(t, 1, n, name)
	}
	require.NoError(t, repository.ApplyMigrations(bg, db.DB), "third run is a no-op")
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'gatex_balance_transfers' AND column_name = 'idempotency_key'`).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM pg_indexes WHERE indexname IN ('gatex_balance_transfers_idem_uidx', 'gatex_projection_pending_due_idx')`).Scan(&n))
	require.Equal(t, 2, n)
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'gatex_projection_pending'`).Scan(&n))
	require.Equal(t, 7, n)
}

func TestProjectionQueueSemantics(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "aa")
	a1 := e.team(a.ID, "aa1")
	_, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	_, m1 := e.human(a1.ID, "v@x.com", domain.RoleTeamMember)
	_, gone := e.human(a.ID, "w@x.com", domain.RoleTeamMember)
	_, rerr := e.st.RemoveMember(bg, gone.ID)
	require.NoError(t, rerr)

	// set-based enqueue: team (exact), subtree, person, ids; removed members are skipped
	require.NoError(t, e.st.EnqueueProjectionTeam(bg, a.ID, "t"))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_projection_pending`))
	require.NoError(t, e.st.EnqueueProjectionSubtree(bg, a.ID, "s"))
	require.Equal(t, 2, e.count(`SELECT COUNT(*) FROM gatex_projection_pending`))
	require.NoError(t, e.st.EnqueueProjectionUser(bg, m.GatexUserID, "u"))
	require.NoError(t, e.st.EnqueueProjectionMember(bg, m1.ID, "m"))
	require.NoError(t, e.st.EnqueueProjectionIDs(bg, []int64{m.NativeUserID, m.NativeUserID, m1.NativeUserID}, "i"))
	require.NoError(t, e.st.EnqueueProjectionIDs(bg, nil, "i"))
	require.Equal(t, 2, e.count(`SELECT COUNT(*) FROM gatex_projection_pending`), "one row per upstream id")
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, gone.NativeUserID))

	// versions: bumped by every enqueue; compare-and-delete only matches the version seen
	v1, ok, err := e.st.PendingVersion(bg, nil, m.NativeUserID)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, e.st.EnqueueProjectionIDs(bg, []int64{m.NativeUserID}, "again"))
	v2, _, err := e.st.PendingVersion(bg, nil, m.NativeUserID)
	require.NoError(t, err)
	require.Greater(t, v2, v1)
	lk, err := e.st.AcquireRowLock(bg, m.NativeUserID) // ClearPending needs the lock handle
	require.NoError(t, err)
	cleared, err := e.st.ClearPending(bg, lk, v1)
	require.NoError(t, err)
	require.False(t, cleared, "a re-enqueue after the read must survive")
	cleared, err = e.st.ClearPending(bg, lk, v2)
	require.NoError(t, err)
	require.True(t, cleared)
	lk.Release()
	_, ok, err = e.st.PendingVersion(bg, nil, m.NativeUserID)
	require.NoError(t, err)
	require.False(t, ok)

	// failures: upsert, attempts, last_error; the version is untouched
	require.NoError(t, e.st.MarkPendingFailed(bg, nil, m.NativeUserID, "projection", "boom", 0))
	require.NoError(t, e.st.MarkPendingFailed(bg, nil, m.NativeUserID, "projection", "boom2", 0))
	rows, err := e.st.ListPending(bg, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1, "the failed row is in backoff, so only the healthy one is due")
	require.Equal(t, m1.NativeUserID, rows[0].NativeUserID)
	stt, err := e.st.PendingStats(bg)
	require.NoError(t, err)
	require.Equal(t, 2, stt.Count)
	require.Equal(t, 1, stt.Due)
	require.Equal(t, 1, stt.Backoff)
	require.Equal(t, 2, stt.MaxAttempts)

	// ListProjectionRows: non-removed members under the scope with the upstream status
	pr, err := e.st.ListProjectionRows(bg, a.Path)
	require.NoError(t, err)
	require.Len(t, pr, 2)
	for _, p := range pr {
		require.Equal(t, "active", p.UpstreamStatus)
	}
	_, err = e.st.ListProjectionRows(bg, "bogus")
	require.Error(t, err)

	// enqueue joins the caller's transaction: a rollback leaves no queue row
	_, err = e.db.Exec(`DELETE FROM gatex_projection_pending`)
	require.NoError(t, err)
	_ = e.st.WithTx(bg, func(ctx context.Context) error {
		require.NoError(t, e.st.EnqueueProjectionTeam(ctx, a.ID, "t"))
		return context.Canceled
	})
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending`))
}

// Backoff schedule: 5 s * 2^(attempts-1) with +-20% jitter, capped at 10 minutes;
// a re-enqueue makes the row due at once and keeps attempts; a failure of an
// OLDER version (re-enqueued meanwhile) does not push the new state out.
func TestPendingBackoffSchedule(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "aa")
	_, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	secsUntilDue := func() float64 {
		var d float64
		require.NoError(t, e.db.QueryRow(`SELECT EXTRACT(EPOCH FROM (next_attempt_at - NOW())) FROM gatex_projection_pending WHERE native_user_id = $1`, m.NativeUserID).Scan(&d))
		return d
	}
	for attempt, base := range []float64{5, 10, 20, 40, 80, 160, 320, 600, 600} {
		require.NoError(t, e.st.MarkPendingFailed(bg, nil, m.NativeUserID, "projection", "boom", 0))
		got := secsUntilDue()
		require.InDeltaf(t, base, got, base*0.21+0.5, "attempt %d: backoff around %v s, got %v", attempt+1, base, got)
		require.LessOrEqual(t, got, 600*1.21)
	}

	// re-enqueue: due now, attempts kept
	require.NoError(t, e.st.EnqueueProjectionMember(bg, mustMemberID(t, e, m.NativeUserID), "again"))
	require.LessOrEqual(t, secsUntilDue(), 0.5)
	var attempts int
	require.NoError(t, e.db.QueryRow(`SELECT attempts FROM gatex_projection_pending WHERE native_user_id = $1`, m.NativeUserID).Scan(&attempts))
	require.Equal(t, 9, attempts)

	// a failure of an older projection (version changed since) keeps the new state due
	v, _, err := e.st.PendingVersion(bg, nil, m.NativeUserID)
	require.NoError(t, err)
	require.NoError(t, e.st.EnqueueProjectionMember(bg, mustMemberID(t, e, m.NativeUserID), "newer"))
	require.NoError(t, e.st.MarkPendingFailed(bg, nil, m.NativeUserID, "projection", "old failure", v))
	require.LessOrEqual(t, secsUntilDue(), 0.5, "the newer state must be tried at once")

	// stats: stuck rows are listed with a truncated error
	for i := 0; i < 2; i++ {
		require.NoError(t, e.st.MarkPendingFailed(bg, nil, m.NativeUserID, "projection", strings.Repeat("x", 400), 0))
	}
	st, err := e.st.PendingStats(bg)
	require.NoError(t, err)
	require.Equal(t, 1, st.Stuck)
	require.Len(t, st.StuckRows, 1)
	require.Equal(t, m.NativeUserID, st.StuckRows[0].NativeUserID)
	require.LessOrEqual(t, len(st.StuckRows[0].LastError), 200)
	require.GreaterOrEqual(t, st.StuckRows[0].Attempts, store.StuckAttempts)
}

func mustMemberID(t *testing.T, e *env, nativeID int64) int64 {
	t.Helper()
	m, err := e.st.GetMemberByNativeUserIDRaw(context.Background(), nativeID)
	require.NoError(t, err)
	return m.ID
}
