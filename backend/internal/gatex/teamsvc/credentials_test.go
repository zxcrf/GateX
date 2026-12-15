//go:build integration

package teamsvc_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type authSettings struct{ binding atomic.Bool }

func (*authSettings) IsBackendModeEnabled(context.Context) bool      { return false }
func (a *authSettings) IsSessionBindingEnabled(context.Context) bool { return a.binding.Load() }

type noTotp struct{}

func (noTotp) IsTotpEnabledForUser(context.Context, int64) (bool, error) { return false, nil }
func (noTotp) VerifyCode(context.Context, int64, string) error           { return service.ErrTotpInvalidCode }

// realCreds wires the REAL authsvc.Service, GateX session store (miniredis) and
// upstream AuthService into a teamsvc.Service on the env's database.
type realCreds struct {
	svc  *teamsvc.Service
	auth *service.AuthService
}

func newRealCreds(t *testing.T, e *env) *realCreds {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	refresh := repository.NewRefreshTokenCache(rdb)
	cfg := &config.Config{}
	cfg.JWT.Secret = "test-jwt-secret-test-jwt-secret-1234"
	cfg.JWT.AccessTokenExpireMinutes = 15
	cfg.JWT.RefreshTokenExpireDays = 7
	auth := service.NewAuthService(e.client, e.users, nil, refresh, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	sessions, err := session.New(rdb, 7*24*time.Hour)
	require.NoError(t, err)
	as, err := authsvc.New(authsvc.Deps{Store: e.st, Sessions: sessions, Redis: rdb, Auth: auth, Users: e.users,
		Settings: &authSettings{}, Totp: noTotp{}, RefreshTokens: refresh})
	require.NoError(t, err)
	t.Cleanup(func() { service.SetGatexTokenGuard(nil) })

	d := e.deps()
	d.Sessions = auth
	d.PersonSessions = as
	svc, err := teamsvc.New(e.st, d)
	require.NoError(t, err)
	return &realCreds{svc: svc, auth: auth}
}

// pair mints an upstream token pair for a member row (the way select-team does,
// with a GateX-chosen family id).
func (r *realCreds) pair(e *env, nativeID int64, fam string) *service.TokenPair {
	e.t.Helper()
	u, err := e.users.GetByID(context.Background(), nativeID)
	require.NoError(e.t, err)
	p, err := r.auth.GenerateTokenPair(context.Background(), u, fam)
	require.NoError(e.t, err)
	return p
}

func (r *realCreds) refreshable(rt string) bool {
	_, err := r.auth.RefreshTokenPair(context.Background(), rt)
	return err == nil
}

// M5: person-level operations kill upstream credentials of ALL the person's rows.
func TestPersonOperationsKillUpstreamRefreshTokensOfEveryRow(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	rc := newRealCreds(t, e)
	a, b := e.team(e.root, "aa"), e.team(e.root, "bb")
	_, ma := e.memberEmail(a, "h@x.com", domain.RoleTeamMember)
	_, mb := e.memberEmail(b, "h@x.com", domain.RoleTeamMember)
	_, bystander := e.memberEmail(a, "other@x.com", domain.RoleTeamMember)

	t.Run("password reset", func(t *testing.T) {
		pa, pb := rc.pair(e, ma.NativeUserID, "fa-1"), rc.pair(e, mb.NativeUserID, "fb-1")
		keep := rc.pair(e, bystander.NativeUserID, "fo-1")
		pw, err := rc.svc.ResetPersonPassword(bg, e.rootAdm, ma.GatexUserID, "")
		require.NoError(t, err)
		require.NotEmpty(t, pw)
		require.False(t, rc.refreshable(pa.RefreshToken), "row A refresh token must be dead")
		require.False(t, rc.refreshable(pb.RefreshToken), "row B refresh token must be dead")
		require.True(t, rc.refreshable(keep.RefreshToken), "other people are untouched")
		u, err := e.st.GetUserByIDRaw(bg, ma.GatexUserID)
		require.NoError(t, err)
		require.True(t, u.MustChangePassword)
	})

	t.Run("person disable", func(t *testing.T) {
		pa, pb := rc.pair(e, ma.NativeUserID, "fa-2"), rc.pair(e, mb.NativeUserID, "fb-2")
		require.NoError(t, setPerson(rc.svc, bg, e.rootAdm, ma.GatexUserID, domain.StatusDisabled))
		require.NoError(t, setPerson(rc.svc, bg, e.rootAdm, ma.GatexUserID, domain.StatusActive))
		// re-enabled, yet the tokens minted before the disable stay dead
		require.False(t, rc.refreshable(pa.RefreshToken))
		require.False(t, rc.refreshable(pb.RefreshToken))
		// a fresh login path still works
		require.True(t, rc.refreshable(rc.pair(e, mb.NativeUserID, "fb-3").RefreshToken))
	})
}

// Flip-first ordering: when the GateX write fails nothing was changed upstream
// either, so no half state exists; and an upstream admin disabling a row by hand is
// overridden by Reconcile (GateX is the source of truth).
func TestFailedGateXWriteChangesNothingUpstream(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)

	_, err := e.db.Exec(`CREATE OR REPLACE FUNCTION gx_block() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'writes down'; END $$ LANGUAGE plpgsql;
CREATE TRIGGER gx_block_member BEFORE UPDATE OF gatex_status ON team_memberships FOR EACH ROW EXECUTE FUNCTION gx_block();
CREATE TRIGGER gx_block_team BEFORE UPDATE OF status ON teams FOR EACH ROW EXECUTE FUNCTION gx_block();
CREATE TRIGGER gx_block_user BEFORE UPDATE OF status ON users FOR EACH ROW EXECUTE FUNCTION gx_block()`)
	require.NoError(t, err)

	require.Error(t, e.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
	_, err = e.svc.RemoveMember(bg, e.rootAdm, m.ID)
	require.Error(t, err)
	_, err = e.svc.SetTeamStatus(bg, e.rootAdm, a.ID, domain.StatusDisabled)
	require.Error(t, err)
	_, err = e.svc.SetPersonStatus(bg, e.rootAdm, m.GatexUserID, domain.StatusDisabled)
	require.Error(t, err)
	require.Equal(t, service.StatusActive, e.upstream(m.NativeUserID).Status, "nothing changed upstream")
	require.Equal(t, domain.StatusActive, e.detail(m.ID).Status)

	// an upstream admin disabling a row by hand is overridden by Reconcile
	_, err = e.db.Exec(`DROP TRIGGER gx_block_member ON team_memberships; DROP TRIGGER gx_block_team ON teams; DROP TRIGGER gx_block_user ON users`)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, m.NativeUserID)
	require.NoError(t, err)
	rep, err := e.svc.Reconcile(bg, e.rootAdm, a.Path)
	require.NoError(t, err)
	require.Len(t, rep.OverriddenUpstreamDisable, 1)
	require.Equal(t, m.ID, rep.OverriddenUpstreamDisable[0].MemberID)
	require.Equal(t, service.StatusActive, e.upstream(m.NativeUserID).Status)
}

// ForceLogoutResult.AdminRowUntouched is surfaced by the operations that call ForceLogout.
func TestAdminRowUntouchedIsSurfaced(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	a := e.team(e.root, "aa")
	_, m := e.member(a, domain.RoleTeamMember)
	e.people.untouched = true
	res, err := e.svc.RemoveMember(bg, e.rootAdm, m.ID)
	require.NoError(t, err)
	require.True(t, res.PersonDisabled)
	require.True(t, res.AdminRowUntouched)

	_, m2 := e.member(a, domain.RoleTeamMember)
	pres, err := e.svc.SetPersonStatus(bg, e.rootAdm, m2.GatexUserID, domain.StatusDisabled)
	require.NoError(t, err)
	require.True(t, pres.AdminRowUntouched)
}

// NEW-2: the platform can close a tampered admin row; a genuine one is never touched.
func TestPlatformClosesTamperedAdminRows(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	rc := newRealCreds(t, e)
	tr := newTree(e)
	a := tr.a
	adminA := e.actor(tr.adm["aa"])

	mk := func() (*domain.MemberDetail, *service.TokenPair) {
		_, m := e.member(a, domain.RoleTeamMember)
		pair := rc.pair(e, m.NativeUserID, uniq("fam"))
		e.tamper(m.NativeUserID)
		return m, pair
	}

	t.Run("SetMemberStatus(disabled)", func(t *testing.T) {
		m, pair := mk()
		require.NoError(t, rc.svc.SetMemberStatus(bg, e.rootAdm, m.ID, domain.StatusDisabled))
		up := e.upstream(m.NativeUserID)
		require.Equal(t, service.RoleUser, up.Role, "the previous admin access is gone on the next request (role is re-read from the row)")
		require.Equal(t, service.StatusDisabled, up.Status)
		require.False(t, rc.refreshable(pair.RefreshToken), "the old refresh token cannot refresh")
	})
	t.Run("ForceLogoutMember", func(t *testing.T) {
		m, pair := mk()
		before := e.upstream(m.NativeUserID).PasswordHash
		require.NoError(t, rc.svc.ForceLogoutMember(bg, e.rootAdm, m.ID))
		up := e.upstream(m.NativeUserID)
		require.Equal(t, service.RoleUser, up.Role)
		require.NotEqual(t, before, up.PasswordHash, "the hash was rotated")
		require.False(t, rc.refreshable(pair.RefreshToken))
	})
	t.Run("RemoveMember", func(t *testing.T) {
		m, pair := mk()
		_, err := rc.svc.RemoveMember(bg, e.rootAdm, m.ID)
		require.NoError(t, err)
		up := e.upstream(m.NativeUserID)
		require.Equal(t, service.RoleUser, up.Role)
		require.Equal(t, service.StatusDisabled, up.Status)
		require.False(t, rc.refreshable(pair.RefreshToken))
	})
	t.Run("ContainTamperedAdminRow", func(t *testing.T) {
		m, pair := mk()
		before := e.upstream(m.NativeUserID).PasswordHash
		res, err := rc.svc.ContainTamperedAdminRow(bg, e.rootAdm, m.ID)
		require.NoError(t, err)
		require.True(t, res.Demoted)
		require.True(t, res.SessionsRevoked)
		require.True(t, res.PasswordRotated)
		require.Equal(t, service.StatusActive, res.Status, "the member itself is still active in GateX")
		up := e.upstream(m.NativeUserID)
		require.Equal(t, service.RoleUser, up.Role)
		require.NotEqual(t, before, up.PasswordHash)
		require.False(t, rc.refreshable(pair.RefreshToken))
		// team admins cannot see or use it
		_, m2 := e.member(a, domain.RoleTeamMember)
		e.tamper(m2.NativeUserID)
		_, err = rc.svc.ContainTamperedAdminRow(bg, adminA, m2.ID)
		require.ErrorIs(t, err, domain.ErrNotFound)
		require.Equal(t, service.RoleAdmin, e.upstream(m2.NativeUserID).Role, "non-platform actors never write admin rows")
	})
	t.Run("Reconcile option", func(t *testing.T) {
		m, _ := mk()
		rep, err := rc.svc.Reconcile(bg, e.rootAdm, a.Path)
		require.NoError(t, err)
		require.Equal(t, service.RoleAdmin, e.upstream(m.NativeUserID).Role, "default: only reported")
		var suspicious bool
		for _, r := range rep.AdminRows {
			suspicious = suspicious || (r.MemberID == m.ID && r.Suspicious)
		}
		require.True(t, suspicious)
		rep, err = rc.svc.ReconcileWith(bg, e.rootAdm, a.Path, teamsvc.ReconcileOptions{ContainTampered: true})
		require.NoError(t, err)
		require.Contains(t, rep.ContainedTampered, m.ID)
		require.Equal(t, service.RoleUser, e.upstream(m.NativeUserID).Role)
	})
	t.Run("genuine platform-admin row", func(t *testing.T) {
		root := e.detail(e.mustMemberOf(e.adminNID))
		before := e.upstream(e.adminNID)
		_, err := rc.svc.ContainTamperedAdminRow(bg, e.rootAdm, root.ID)
		require.ErrorIs(t, err, teamsvc.ErrPlatformAdminHolder)
		require.ErrorIs(t, rc.svc.ForceLogoutMember(bg, e.rootAdm, root.ID), teamsvc.ErrPlatformAdminHolder)
		rep, err := rc.svc.ReconcileWith(bg, e.rootAdm, e.root.Path, teamsvc.ReconcileOptions{ContainTampered: true})
		require.NoError(t, err)
		require.NotContains(t, rep.ContainedTampered, root.ID)
		after := e.upstream(e.adminNID)
		require.Equal(t, service.RoleAdmin, after.Role)
		require.Equal(t, before.PasswordHash, after.PasswordHash)
		require.Equal(t, before.Status, after.Status)
		require.ElementsMatch(t, before.AllowedGroups, after.AllowedGroups)
	})
}
