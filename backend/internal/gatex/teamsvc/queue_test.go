//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Q-1: a drainer that overlaps an enabler's window must not be able to delete the
// queue entry (the old lock-free fast path did): the enabler holds the row lock
// and is about to write "active" while a disable commits; the drainer would have
// seen truth=disabled and upstream=disabled (not yet written) and cleared the
// entry; the enabler then writes "active" and the process dies. The entry must
// survive, and a later drain must converge the row.
func TestInterleaveFastPathDrainCannotClearEntryInsideEnablersWindow(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)
	require.Zero(t, e.pendingCount())

	var once sync.Once
	drained := make(chan teamsvc.DrainReport, 1)
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID && in.Status == service.StatusActive {
			once.Do(func() {
				// a disable commits together with its queue entry ...
				require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
					if err := e.st.SetMemberStatus(ctx, m.ID, domain.StatusDisabled); err != nil {
						return err
					}
					return e.st.EnqueueProjectionMember(ctx, m.ID, "member_status")
				}))
				// ... and a drainer starts; it must WAIT for the enabler's row lock
				go func() {
					rep, err := e.svc.DrainPending(bg, 10)
					if err != nil {
						t.Errorf("drain: %v", err)
					}
					drained <- rep
				}()
				e.waitBlocked()
				require.Equal(t, 1, e.pendingCount(), "the entry must survive while the enabler holds the lock")
			})
		}
		return nil
	}, func(id int64, in *service.UpdateUserInput) {
		if id == m.NativeUserID && in.Status == service.StatusActive {
			panic("simulated crash right after the write")
		}
	})
	require.Panics(t, func() { _ = e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusActive) })
	e.admin.setHooks(nil, nil)

	rep := <-drained
	require.Equal(t, 1, rep.Drained)
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status, "the drain converged the row after the crash")
	require.Equal(t, domain.StatusDisabled, e.detail(m.ID).Status)
	require.Zero(t, e.pendingCount())
	e.assertConverged()
}

// Structural: the clear function takes the lock handle, which only
// Store.AcquireRowLock can produce, so clearing without the lock does not compile.
// This test pins the behaviour: a panic during a projection is recorded as a
// failure, and the entry stays.
func TestPanicDuringProjectionIsRecordedInTheQueue(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if id == m.NativeUserID {
			panic("boom")
		}
		return nil
	}, nil)
	require.Panics(t, func() { _ = e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled) })
	e.admin.setHooks(nil, nil)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1 AND attempts >= 1 AND last_error LIKE '%panic%'`, m.NativeUserID))
	e.makeDue()
	_, err := e.svc.DrainPending(bg, 10)
	require.NoError(t, err)
	require.Zero(t, e.pendingCount())
	require.Equal(t, service.StatusDisabled, e.upstream(m.NativeUserID).Status)
}

// Q-2: permanently failing rows ahead of a healthy diverged row must not starve it.
func TestPoisonEntriesDoNotStarveTheQueue(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	var poison []*domain.MemberDetail
	for i := 0; i < 3; i++ {
		_, m := e.member(a, domain.RoleTeamMember)
		poison = append(poison, m)
	}
	_, healthy := e.member(a, domain.RoleTeamMember)
	bad := map[int64]bool{}
	for _, m := range poison {
		bad[m.NativeUserID] = true
	}
	e.admin.setHooks(func(id int64, in *service.UpdateUserInput) error {
		if bad[id] {
			return errors.New("permanently failing row")
		}
		return nil
	}, nil)
	// GateX changes (committed with their entries) in this order: poison first
	for _, m := range append(append([]*domain.MemberDetail{}, poison...), healthy) {
		require.NoError(t, e.st.WithTx(bg, func(ctx context.Context) error {
			if err := e.st.SetMemberStatus(ctx, m.ID, domain.StatusDisabled); err != nil {
				return err
			}
			return e.st.EnqueueProjectionMember(ctx, m.ID, "member_status")
		}))
	}
	require.Equal(t, 4, e.pendingCount())

	// pass 1 (limit 3) takes the three oldest = the poison rows; every later pass must reach the healthy one
	_, err := e.svc.DrainPending(bg, 3)
	require.ErrorIs(t, err, teamsvc.ErrProjectionIncomplete)
	rep, err := e.svc.DrainPending(bg, 3)
	require.NoError(t, err, "the poison rows are in backoff, only the healthy one is due")
	require.Equal(t, 1, rep.Attempted)
	require.Equal(t, 1, rep.Drained)
	require.Equal(t, 3, rep.NotDue)
	require.Equal(t, service.StatusDisabled, e.upstream(healthy.NativeUserID).Status)
	for i := 0; i < 3; i++ {
		_, err = e.svc.DrainPending(bg, 3)
		require.NoError(t, err)
	}
	for _, m := range poison {
		require.Equal(t, 1, e.count(`SELECT attempts FROM gatex_projection_pending WHERE native_user_id = $1`, m.NativeUserID), "no retry before the backoff ends")
	}
	st, err := e.svc.PendingStats(bg)
	require.NoError(t, err)
	require.Equal(t, 3, st.Count)
	require.Equal(t, 0, st.Due)
	require.Equal(t, 3, st.Backoff)
	require.Equal(t, 0, st.Stuck)

	// a new state change of a poison row is tried at once (re-enqueue resets the due time)
	require.NoError(t, e.st.EnqueueProjectionMember(bg, poison[0].ID, "changed"))
	rep, err = e.svc.DrainPending(bg, 3)
	require.Error(t, err)
	require.Equal(t, 1, rep.Attempted)
	require.Equal(t, 2, e.count(`SELECT attempts FROM gatex_projection_pending WHERE native_user_id = $1`, poison[0].NativeUserID))

	// the failure is lifted: after the backoff everything converges
	e.admin.setHooks(nil, nil)
	e.makeDue()
	_, err = e.svc.DrainPending(bg, 10)
	require.NoError(t, err)
	require.Zero(t, e.pendingCount())
	e.assertConverged()
}

// A tampered admin row in the queue is not forgotten by a normal drain; an opt-in
// drain, ContainTamperedAdminRow and Reconcile contain it. Protected rows are cleared.
func TestTamperedAdminRowStaysQueuedUntilContained(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	mk := func() *domain.MemberDetail {
		_, m := e.member(tr.a, domain.RoleTeamMember)
		e.tamper(m.NativeUserID)
		require.NoError(t, e.st.EnqueueProjectionMember(bg, m.ID, "member_status"))
		return m
	}
	m1, m2, m3 := mk(), mk(), mk()
	before := e.pendingCount()

	rep, err := e.svc.DrainPending(bg, 100)
	require.NoError(t, err)
	require.Equal(t, 3, rep.Tampered)
	require.Equal(t, before, e.pendingCount(), "tampered entries stay queued")
	for _, m := range []*domain.MemberDetail{m1, m2, m3} {
		require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1 AND last_error = 'tampered admin row: needs containment' AND attempts >= 1 AND next_attempt_at > NOW()`, m.NativeUserID))
		require.Equal(t, service.RoleAdmin, e.upstream(m.NativeUserID).Role, "a normal drain never writes an admin row")
	}
	st, err := e.svc.PendingStats(bg)
	require.NoError(t, err)
	require.Equal(t, 3, st.Backoff)

	// explicit containment clears the entry
	_, err = e.svc.ContainTamperedAdminRow(bg, e.rootAdm, m1.ID)
	require.NoError(t, err)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, m1.NativeUserID))
	// so does Reconcile with the option
	_, err = e.svc.ReconcileWith(bg, e.rootAdm, tr.a.Path, teamsvc.ReconcileOptions{ContainTampered: true})
	require.NoError(t, err)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, m2.NativeUserID))
	require.Equal(t, service.RoleUser, e.upstream(m2.NativeUserID).Role)

	// and so does an opt-in drain
	e.makeDue()
	rep, err = e.svc.DrainPendingWith(bg, 100, teamsvc.DrainOptions{ContainTampered: true})
	require.NoError(t, err)
	require.Equal(t, service.RoleUser, e.upstream(m3.NativeUserID).Role)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, m3.NativeUserID))

	// a protected platform-admin row in the queue is cleared and never touched
	root := e.detail(e.mustMemberOf(e.adminNID))
	require.NoError(t, e.st.EnqueueProjectionMember(bg, root.ID, "person_status"))
	e.makeDue()
	rep, err = e.svc.DrainPendingWith(bg, 100, teamsvc.DrainOptions{ContainTampered: true})
	require.NoError(t, err)
	require.Zero(t, rep.Tampered)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_projection_pending WHERE native_user_id = $1`, e.adminNID))
	require.Equal(t, service.RoleAdmin, e.upstream(e.adminNID).Role)
}

// A root-team team_member row with upstream role admin is a tampered member row
// (demotable) whatever its email says; only a root team_admin row is protected.
func TestRootTeamMemberWithAdminRoleIsDemotableWhateverItsEmail(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	_, m := e.member(e.root, domain.RoleTeamMember)
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin', email = 'not-synthetic@x.com' WHERE id = $1`, m.NativeUserID)
	require.NoError(t, err)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
	up := e.upstream(m.NativeUserID)
	require.Equal(t, service.RoleUser, up.Role)
	require.Equal(t, service.StatusDisabled, up.Status)

	// a root team_admin with a non-synthetic email stays protected
	_, adm := e.member(e.root, domain.RoleTeamAdmin)
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin', email = 'also-not-synthetic@x.com' WHERE id = $1`, adm.NativeUserID)
	require.NoError(t, err)
	require.ErrorIs(t, e.svc.SetMemberStatus(bg, e.rootAdm, adm.ID, domain.StatusDisabled), teamsvc.ErrPlatformAdminHolder)
	require.Equal(t, service.RoleAdmin, e.upstream(adm.NativeUserID).Role)
}
