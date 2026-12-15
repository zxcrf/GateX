//go:build integration

package teamsvc_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (e *env) status(m *domain.MemberDetail) string { return e.upstream(m.NativeUserID).Status }

// Acceptance 4: team disable/enable projection.
func TestTeamDisableProjectsToDescendantsAndRestoresOnlyEligible(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	a1 := e.team(a, "aa1")
	b := e.team(e.root, "bb")
	_, m1 := e.member(a, domain.RoleTeamMember)
	_, m2 := e.member(a, domain.RoleTeamMember) // individually disabled
	_, n1 := e.member(a1, domain.RoleTeamMember)
	_, bm := e.member(b, domain.RoleTeamMember)
	adminA := e.actor(func() *domain.MemberDetail { _, md := e.member(a, domain.RoleTeamAdmin); return md }())

	require.NoError(t, e.svc.SetMemberStatus(bg, adminA, m2.ID, domain.StatusDisabled))
	require.Equal(t, service.StatusDisabled, e.status(m2))
	require.Equal(t, 1, e.sessions.revoked(m2.NativeUserID))

	// A-admin cannot disable A (own team) but the platform can; then A1 is
	// disabled with it.
	require.ErrorIs(t, setTeam(e.svc, bg, adminA, a.ID, domain.StatusDisabled), teamsvc.ErrOwnTeam)
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled))
	for _, m := range []*domain.MemberDetail{m1, m2, n1} {
		require.Equal(t, service.StatusDisabled, e.status(m))
	}
	require.Equal(t, service.StatusActive, e.status(bm)) // sibling untouched
	require.GreaterOrEqual(t, e.sessions.revoked(m1.NativeUserID), 1)
	// GateX rows are unchanged: only the team is disabled
	require.Equal(t, domain.StatusActive, e.detail(m1.ID).Status)

	// listing shows the effective status
	views, _, err := e.svc.ListMembers(bg, e.rootAdm, a.ID, teamsvc.MemberQuery{Subtree: true})
	require.NoError(t, err)
	require.NotEmpty(t, views)
	for _, v := range views {
		require.Equal(t, domain.StatusDisabled, v.EffectiveStatus)
	}

	// re-enable A: m1 and n1 come back, m2 (individually disabled) does not
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusActive))
	require.Equal(t, service.StatusActive, e.status(m1))
	require.Equal(t, service.StatusActive, e.status(n1))
	require.Equal(t, service.StatusDisabled, e.status(m2))

	// a disabled middle team keeps the grandchild disabled when the parent
	// comes back
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a1.ID, domain.StatusDisabled))
	require.Equal(t, service.StatusDisabled, e.status(n1))
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled))
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusActive))
	require.Equal(t, service.StatusDisabled, e.status(n1))
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a1.ID, domain.StatusActive))
	require.Equal(t, service.StatusActive, e.status(n1))

	// A-admin may disable A1 (in scope, not its own team)
	require.NoError(t, setTeam(e.svc, bg, adminA, a1.ID, domain.StatusDisabled))
	require.Equal(t, service.StatusDisabled, e.status(n1))
}

// Only rows whose status really changes are written upstream.
func TestProjectionTouchesOnlyChangedRows(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m1 := e.member(a, domain.RoleTeamMember)
	_, m2 := e.member(a, domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m2.ID, domain.StatusDisabled))
	mark := func(id int64) string {
		var ts string
		require.NoError(t, e.db.QueryRow(`SELECT updated_at::text FROM gatex_gateway_users WHERE id = $1`, id).Scan(&ts))
		return ts
	}
	before := mark(m2.NativeUserID)
	invBefore := e.cache.userInvalidations(m2.NativeUserID)
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, a.ID, domain.StatusDisabled))
	require.Equal(t, before, mark(m2.NativeUserID), "already disabled row must not be rewritten")
	require.Equal(t, invBefore, e.cache.userInvalidations(m2.NativeUserID))
	require.Equal(t, service.StatusDisabled, e.status(m1))
}

func TestPersonDisableProjectsAcrossTeams(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a, b := e.team(e.root, "aa"), e.team(e.root, "bb")
	_, ma := e.memberEmail(a, "h@x.com", domain.RoleTeamMember)
	_, mb := e.memberEmail(b, "h@x.com", domain.RoleTeamMember)
	_, other := e.member(a, domain.RoleTeamMember)

	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, ma.GatexUserID, domain.StatusDisabled))
	require.Equal(t, service.StatusDisabled, e.status(ma))
	require.Equal(t, service.StatusDisabled, e.status(mb))
	require.Equal(t, service.StatusActive, e.status(other))
	u, err := e.st.GetUserByIDRaw(bg, ma.GatexUserID)
	require.NoError(t, err)
	require.Equal(t, domain.DisabledAdmin, u.DisabledReason)
	require.Contains(t, e.people.ids, ma.GatexUserID) // ForceLogout

	// a member that is individually disabled stays so when the person returns
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, mb.ID, domain.StatusDisabled))
	require.NoError(t, setPerson(e.svc, bg, e.rootAdm, ma.GatexUserID, domain.StatusActive))
	require.Equal(t, service.StatusActive, e.status(ma))
	require.Equal(t, service.StatusDisabled, e.status(mb))
}

func TestResetPersonPassword(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)
	pw, err := e.svc.ResetPersonPassword(bg, e.rootAdm, m.GatexUserID, "")
	require.NoError(t, err)
	require.NotEmpty(t, pw)
	u, err := e.st.GetUserByIDRaw(bg, m.GatexUserID)
	require.NoError(t, err)
	require.True(t, u.MustChangePassword)
	require.Contains(t, e.people.ids, m.GatexUserID)
	_, err = e.svc.ResetPersonPassword(bg, e.rootAdm, m.GatexUserID, "short")
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
}

func TestForceLogoutRotatesPasswordKeepsEmail(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)
	before := e.upstream(m.NativeUserID)
	require.NoError(t, e.svc.ForceLogoutMember(bg, e.rootAdm, m.ID))
	after := e.upstream(m.NativeUserID)
	require.NotEqual(t, before.PasswordHash, after.PasswordHash)
	require.Equal(t, before.Email, after.Email)
	require.Equal(t, service.StatusActive, after.Status)
	require.Equal(t, 1, e.sessions.revoked(m.NativeUserID))
}

func TestReconcileRepairsDriftAndReportsTampering(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	g := e.group("g")
	e.grant(a, g)
	_, m1 := e.member(a, domain.RoleTeamMember)
	_, m2 := e.member(a, domain.RoleTeamMember)
	_, m3 := e.member(a, domain.RoleTeamMember)
	_, m4 := e.member(a, domain.RoleTeamMember)
	require.NoError(t, e.svc.SetMemberStatus(bg, e.rootAdm, m3.ID, domain.StatusDisabled))

	// drift: someone enabled the disabled row and disabled an active one
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET status = 'active' WHERE id = $1`, m3.NativeUserID)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, m1.NativeUserID)
	require.NoError(t, err)
	// tampering: email and role edited, groups wiped
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET email = 'edited@evil.com', role = 'admin' WHERE id = $1`, m2.NativeUserID)
	require.NoError(t, err)
	_, err = e.db.Exec(`DELETE FROM user_allowed_groups WHERE user_id = $1`, m4.NativeUserID)
	require.NoError(t, err)

	// a team admin cannot reconcile
	_, err = e.svc.Reconcile(bg, e.actor(func() *domain.MemberDetail { _, md := e.member(a, domain.RoleTeamAdmin); return md }()), a.Path)
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)

	rep, err := e.svc.Reconcile(bg, e.rootAdm, a.Path)
	require.NoError(t, err)
	require.Empty(t, rep.Failed)
	fixed := map[int64]string{}
	for _, f := range rep.StatusFixed {
		fixed[f.MemberID] = f.To
	}
	require.Equal(t, service.StatusActive, fixed[m1.ID])
	require.Equal(t, service.StatusDisabled, fixed[m3.ID])
	require.Equal(t, service.StatusActive, e.status(m1))
	require.Equal(t, service.StatusDisabled, e.status(m3))
	require.Contains(t, rep.GroupsFixed, m4.ID)
	require.Equal(t, []int64{g}, e.upstream(m4.NativeUserID).AllowedGroups)
	// the tampered admin row is never written by the projector
	require.NotContains(t, rep.GroupsFixed, m2.ID)

	got := map[string]teamsvc.Tamper{}
	for _, tp := range rep.Tampered {
		if tp.MemberID == m2.ID {
			got[tp.Field] = tp
		}
	}
	require.Equal(t, "edited@evil.com", got["email"].Actual)
	require.Equal(t, "aa-"+e.detail(m2.ID).User.Email, got["email"].Expected)
	require.Equal(t, "admin", got["role"].Actual)
	// ruling 6: reported only, never rewritten
	require.Equal(t, "edited@evil.com", e.upstream(m2.NativeUserID).Email)
	require.Equal(t, "admin", e.upstream(m2.NativeUserID).Role)

	// a second run is clean for status and groups
	rep, err = e.svc.Reconcile(bg, e.rootAdm, a.Path)
	require.NoError(t, err)
	require.Empty(t, rep.StatusFixed)
	require.Empty(t, rep.GroupsFixed)
}

// The root member row of the platform admin keeps its real email and role.
func TestReconcileLeavesPlatformAdminRowAlone(t *testing.T) {
	e := newEnv(t)
	rep, err := e.svc.Reconcile(context.Background(), e.rootAdm, e.root.Path)
	require.NoError(t, err)
	require.Empty(t, rep.Tampered)
	require.Empty(t, rep.StatusFixed)
	require.Empty(t, rep.Failed)
}

// Acceptance 8: purge ordering and resumability.
func TestPurgeTeamIsResumableAfterMidwayFailure(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	p := e.team(e.root, "pp")
	other := e.team(e.root, "oo")
	_, m1 := e.memberEmail(p, "one@x.com", domain.RoleTeamMember)
	_, m2 := e.memberEmail(p, "two@x.com", domain.RoleTeamMember)
	_, shared := e.memberEmail(p, "shared@x.com", domain.RoleTeamMember)
	_, sharedOther := e.memberEmail(other, "shared@x.com", domain.RoleTeamMember)
	e.fund(m1.NativeUserID, 5)

	// step 4 fails for m2: the team is deleted, m1 is purged, m2 lingers disabled
	e.admin.failDelete[m2.NativeUserID] = true
	rep, err := e.svc.PurgeTeam(bg, e.rootAdm, p.ID)
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 1)
	require.Equal(t, m2.ID, rep.Failed[0].MemberID)
	tp, err := e.st.GetTeamByIDRaw(bg, p.ID)
	require.NoError(t, err)
	require.NotNil(t, tp.DeletedAt)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NOT NULL`, m1.NativeUserID))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NOT NULL`, m1.ID))
	require.Equal(t, 0, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NOT NULL`, m2.NativeUserID))
	// m2 stays claimed (it can no longer come back); its upstream row is still
	// there, which is what marks the purge as unfinished.
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NOT NULL`, m2.ID))
	require.Equal(t, domain.StatusRemoved, e.detail(m2.ID).Status)
	// access is closed throughout: the leftover row is disabled
	require.Equal(t, service.StatusDisabled, e.status(m2))
	// the shared human keeps living in the other team
	require.Equal(t, service.StatusActive, e.status(sharedOther))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NOT NULL`, shared.NativeUserID))
	u, err := e.st.GetUserByEmail(bg, "shared@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, u.Status)
	// the leaked member of a deleted team is no longer reachable by scope
	_, err = e.svc.GetMember(bg, e.rootAdm, m2.ID)
	require.ErrorIs(t, err, domain.ErrNotFound)

	// resume with Reconcile
	delete(e.admin.failDelete, m2.NativeUserID)
	rr, err := e.svc.Reconcile(bg, e.rootAdm, e.root.Path)
	require.NoError(t, err)
	require.Equal(t, []int64{m2.ID}, rr.Purged)
	require.Empty(t, rr.Failed)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NOT NULL`, m2.NativeUserID))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NOT NULL`, m2.ID))

	// re-running the purge on the finished team is a no-op
	rep, err = e.svc.PurgeTeam(bg, e.rootAdm, p.ID)
	require.NoError(t, err)
	require.Empty(t, rep.Purged)
	// the person whose only team was purged is disabled/no_team, email reusable
	u, err = e.st.GetUserByEmail(bg, "one@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.DisabledNoTeam, u.DisabledReason)
}

func TestPurgeTeamResumesAfterFailureBeforeSoftDelete(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	p := e.team(e.root, "pp")
	_, m1 := e.member(p, domain.RoleTeamMember)
	_, m2 := e.member(p, domain.RoleTeamMember)

	// first member is processed, the second fails on session revocation
	e.sessions.fail = nil
	hook := &failSecond{inner: e.sessions}
	d := e.deps()
	d.Sessions = hook
	svc, err := teamsvc.New(e.st, d)
	require.NoError(t, err)
	_, err = svc.PurgeTeam(bg, e.rootAdm, p.ID)
	require.Error(t, err)
	tp, err := e.st.GetTeamByIDRaw(bg, p.ID)
	require.NoError(t, err)
	require.Nil(t, tp.DeletedAt)
	// m2's row was already disabled before the failing revoke: nothing leaks
	statuses := []string{e.status(m1), e.status(m2)}
	require.Contains(t, statuses, service.StatusDisabled)

	// a plain re-run completes everything
	rep, err := e.svc.PurgeTeam(bg, e.rootAdm, p.ID)
	require.NoError(t, err)
	require.Len(t, rep.Purged, 2)
	tp, err = e.st.GetTeamByIDRaw(bg, p.ID)
	require.NoError(t, err)
	require.NotNil(t, tp.DeletedAt)
}

type failSecond struct {
	inner *fakeSessions
	n     int
}

func (f *failSecond) RevokeAllUserSessions(ctx context.Context, id int64) error {
	f.n++
	if f.n == 2 {
		return context.DeadlineExceeded
	}
	return f.inner.RevokeAllUserSessions(ctx, id)
}

func TestDeleteTeamRules(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	p := e.team(e.root, "pp")
	child := e.team(p, "pp1")
	_, m := e.member(p, domain.RoleTeamMember)

	_, err := e.svc.DeleteTeam(bg, e.rootAdm, p.ID)
	require.ErrorIs(t, err, domain.ErrHasMembers)
	_, err = e.svc.PurgeTeam(bg, e.rootAdm, p.ID)
	require.ErrorIs(t, err, domain.ErrHasChildren)
	require.Equal(t, domain.StatusActive, e.detail(m.ID).Status, "a rejected purge removes nobody")
	_, err = e.svc.DeleteTeam(bg, e.rootAdm, e.root.ID)
	require.ErrorIs(t, err, domain.ErrRootImmutable)
	_, err = e.svc.PurgeTeam(bg, e.rootAdm, e.root.ID)
	require.ErrorIs(t, err, domain.ErrRootImmutable)

	_, err = e.svc.DeleteTeam(bg, e.rootAdm, child.ID)
	require.NoError(t, err)
	_, err = e.svc.RemoveMember(bg, e.rootAdm, m.ID)
	require.NoError(t, err)
	rep, err := e.svc.DeleteTeam(bg, e.rootAdm, p.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{m.ID}, rep.Purged)
}

func TestMoveTeamReprojectsStatus(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a, b := e.team(e.root, "aa"), e.team(e.root, "bb")
	c := e.team(a, "cc")
	_, m := e.member(c, domain.RoleTeamMember)
	require.NoError(t, setTeam(e.svc, bg, e.rootAdm, b.ID, domain.StatusDisabled))
	// moving under a disabled team closes access
	require.NoError(t, e.svc.MoveTeam(bg, e.rootAdm, c.ID, b.ID))
	require.Equal(t, service.StatusDisabled, e.status(m))
	require.NoError(t, e.svc.MoveTeam(bg, e.rootAdm, c.ID, a.ID))
	require.Equal(t, service.StatusActive, e.status(m))
	require.ErrorIs(t, e.svc.MoveTeam(bg, e.rootAdm, a.ID, c.ID), domain.ErrCycle)
}
