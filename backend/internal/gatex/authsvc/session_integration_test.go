//go:build integration

package authsvc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestSession_NotStoredInClearAndExpiresAbsolutely(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	l := e.login("p@example.com", "")
	e.sel(l.SessionToken, p.Member.ID)

	for _, k := range e.mr.Keys() {
		require.NotContains(t, k, l.SessionToken)
		if v, err := e.mr.Get(k); err == nil {
			require.NotContains(t, v, l.SessionToken)
		}
		if ms, err := e.mr.Members(k); err == nil {
			for _, m := range ms {
				require.NotContains(t, m, l.SessionToken)
			}
		}
	}
	key := "gatex:sess:" + session.HashToken(l.SessionToken)
	require.True(t, e.mr.Exists(key))
	require.Equal(t, sessionTTL, e.mr.TTL(key))

	e.mr.FastForward(sessionTTL - time.Hour)
	_, err := e.svc.Memberships(ctx, l.SessionToken)
	require.NoError(t, err)
	require.Equal(t, time.Hour, e.mr.TTL(key), "activity does not slide the expiry")
	e.mr.FastForward(2 * time.Hour)
	_, err = e.svc.Memberships(ctx, l.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
}

func TestLogout_RevokesSessionAndEveryFamily(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	pB := e.join(p.User, beta.ID, domain.RoleTeamMember, "member")
	other := e.person("o@example.com", acme.ID, domain.RoleTeamMember)
	l, lo := e.login("p@example.com", ""), e.login("o@example.com", "")
	a, b := e.sel(l.SessionToken, p.Member.ID), e.sel(l.SessionToken, pB.ID)
	o := e.sel(lo.SessionToken, other.Member.ID)

	require.NoError(t, e.svc.Logout(ctx, l.SessionToken))
	require.False(t, e.refreshable(a.Tokens.RefreshToken))
	require.False(t, e.refreshable(b.Tokens.RefreshToken))
	require.True(t, e.refreshable(o.Tokens.RefreshToken), "other sessions untouched")
	_, err := e.svc.Me(ctx, l.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	_, err = e.svc.SelectTeam(ctx, l.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID})
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	require.NoError(t, e.svc.Logout(ctx, l.SessionToken), "logout is idempotent")
	require.NoError(t, e.svc.Logout(ctx, "gxs_nonsense"))
}

func TestChangePassword(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	// A platform admin: admin row in root plus an ordinary row in acme.
	adm := e.platformAdmin("root@example.com")
	mem := e.join(adm.User, acme.ID, domain.RoleTeamMember, "member")
	var memHashBefore string
	require.NoError(t, e.db.QueryRow(`SELECT password_hash FROM gatex_gateway_users WHERE id=$1`, mem.NativeUserID).Scan(&memHashBefore))

	s1, s2 := e.login("root@example.com", "1.1.1.1"), e.login("root@example.com", "1.1.1.2")
	admS1, admS2 := e.sel(s1.SessionToken, adm.Member.ID), e.sel(s2.SessionToken, adm.Member.ID)
	memS2 := e.sel(s2.SessionToken, mem.ID)
	oldAdminAccess := admS1.Tokens.AccessToken
	require.Equal(t, 200, func() int { c, _ := e.whoami(oldAdminAccess); return c }())

	require.ErrorIs(t, e.svc.ChangePassword(ctx, s1.SessionToken, "wrong-old-pass", "brand-new-pass-1"), authsvc.ErrWrongOldPassword)
	require.ErrorIs(t, e.svc.ChangePassword(ctx, s1.SessionToken, goodPW, "short"), authsvc.ErrInvalidPassword)
	require.ErrorIs(t, e.svc.ChangePassword(ctx, s1.SessionToken, goodPW, goodPW), authsvc.ErrPasswordUnchanged)
	_, err := e.svc.Me(ctx, s1.SessionToken)
	require.NoError(t, err, "failed changes keep the session")

	require.NoError(t, e.st.SetMustChangePassword(ctx, adm.User.ID, true))
	require.NoError(t, e.svc.ChangePassword(ctx, s1.SessionToken, goodPW, "brand-new-pass-1"))

	u, err := e.st.GetUserByIDRaw(ctx, adm.User.ID)
	require.NoError(t, err)
	require.False(t, u.MustChangePassword, "must_change_password cleared")

	// Current session survives; the other session and its families die.
	_, err = e.svc.Me(ctx, s1.SessionToken)
	require.NoError(t, err)
	_, err = e.svc.Me(ctx, s2.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	require.False(t, e.refreshable(memS2.Tokens.RefreshToken), "other session's non-admin family revoked")
	require.False(t, e.refreshable(admS2.Tokens.RefreshToken))

	// New password works for GateX login, old does not.
	require.ErrorIs(t, e.loginErr("root@example.com", goodPW, "5.5.5.5"), authsvc.ErrInvalidCredentials)
	require.NotNil(t, func() *authsvc.LoginResult {
		r, err := e.svc.Login(ctx, authsvc.LoginInput{Email: "root@example.com", Password: "brand-new-pass-1", ClientIP: "203.0.113.9"})
		require.NoError(t, err)
		return r
	}())

	// Upstream admin row: hash synced (upstream login with the new password), old
	// access token dead because the token fingerprint changed.
	admRow := e.nativeUser(adm.Member.NativeUserID)
	_, _, err = e.auth.Login(ctx, admRow.Email, "brand-new-pass-1")
	require.NoError(t, err)
	code, _ := e.whoami(oldAdminAccess)
	require.Equal(t, 401, code)
	require.False(t, e.refreshable(admS1.Tokens.RefreshToken))

	// Non-admin row's hash is untouched.
	var memHashAfter string
	require.NoError(t, e.db.QueryRow(`SELECT password_hash FROM gatex_gateway_users WHERE id=$1`, mem.NativeUserID).Scan(&memHashAfter))
	require.Equal(t, memHashBefore, memHashAfter)
	_, _, err = e.auth.Login(ctx, e.nativeUser(mem.NativeUserID).Email, "brand-new-pass-1")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
}

func TestChangePassword_ThrottlesOldPasswordGuessing(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	l := e.login("p@example.com", "")
	for i := 0; i < 5; i++ {
		require.ErrorIs(t, e.svc.ChangePassword(ctx, l.SessionToken, "guess-guess-1", "brand-new-pass-1"), authsvc.ErrWrongOldPassword)
	}
	require.ErrorIs(t, e.svc.ChangePassword(ctx, l.SessionToken, goodPW, "brand-new-pass-1"), authsvc.ErrTooManyAttempts)
}

func TestPersonDisableAndForceLogoutKillEverything(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	pB := e.join(p.User, beta.ID, domain.RoleTeamMember, "member")
	l := e.login("p@example.com", "")
	a, b := e.sel(l.SessionToken, p.Member.ID), e.sel(l.SessionToken, pB.ID)
	// A refresh token that GateX never recorded (e.g. minted before a crash).
	unrecorded, err := e.auth.GenerateTokenPair(ctx, e.nativeUser(p.Member.NativeUserID), "ffffffffffffffffffffffffffffffff")
	require.NoError(t, err)

	require.NoError(t, e.st.SetUserStatus(ctx, p.User.ID, domain.StatusDisabled))
	_, err = e.svc.Me(ctx, l.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid, "a disabled person's session is dead immediately")
	_, ferr := e.svc.ForceLogout(ctx, p.User.ID)
	require.NoError(t, ferr)

	for _, rt := range []string{a.Tokens.RefreshToken, b.Tokens.RefreshToken, unrecorded.RefreshToken} {
		require.False(t, e.refreshable(rt))
	}
	for _, at := range []string{a.Tokens.AccessToken, b.Tokens.AccessToken, unrecorded.AccessToken} {
		code, _ := e.whoami(at)
		require.Equal(t, 401, code, "already issued access tokens stop validating")
	}
	require.ErrorIs(t, e.loginErr("p@example.com", goodPW, ""), authsvc.ErrInvalidCredentials)
	for _, k := range e.mr.Keys() {
		require.NotContains(t, k, "gatex:sess:", "no session data left behind")
	}
}

func TestAdminResetPassword(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	l := e.login("p@example.com", "")
	a := e.sel(l.SessionToken, p.Member.ID)

	require.ErrorIs(t, e.svc.AdminResetPassword(ctx, p.User.ID, "tiny", true), authsvc.ErrInvalidPassword)
	require.NoError(t, e.svc.AdminResetPassword(ctx, p.User.ID, "temp-pass-123", true))
	_, err := e.svc.Me(ctx, l.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	require.False(t, e.refreshable(a.Tokens.RefreshToken))
	code, _ := e.whoami(a.Tokens.AccessToken)
	require.Equal(t, 401, code)
	require.ErrorIs(t, e.loginErr("p@example.com", goodPW, ""), authsvc.ErrInvalidCredentials)

	res, err := e.svc.Login(ctx, authsvc.LoginInput{Email: "p@example.com", Password: "temp-pass-123", ClientIP: "203.0.113.9"})
	require.NoError(t, err)
	require.True(t, res.User.MustChangePassword)
	_, err = e.svc.SelectTeam(ctx, res.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID})
	require.ErrorIs(t, err, authsvc.ErrPasswordChangeRequired)
	require.NoError(t, e.svc.ChangePassword(ctx, res.SessionToken, "temp-pass-123", "chosen-pass-123"))
	_, err = e.svc.SelectTeam(ctx, res.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID})
	require.NoError(t, err)
}

func TestMeAndUpdateMe(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	l := e.login("p@example.com", "")
	v, err := e.svc.UpdateMe(ctx, l.SessionToken, "Pat")
	require.NoError(t, err)
	require.Equal(t, "Pat", v.DisplayName)
	me, err := e.svc.Me(ctx, l.SessionToken)
	require.NoError(t, err)
	require.Equal(t, "Pat", me.DisplayName)
	_, err = e.svc.UpdateMe(ctx, l.SessionToken, string(make([]rune, 101)))
	require.Error(t, err)
}

func TestSessionBindingMismatchRevokes(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	e.settings.binding.Store(true)
	bound := service.WithSessionBinding(context.Background(), &service.SessionBinding{IP: "1.1.1.1", UserAgent: "ua"})
	res, err := e.svc.Login(bound, authsvc.LoginInput{Email: "p@example.com", Password: goodPW, ClientIP: "203.0.113.9"})
	require.NoError(t, err)
	_, err = e.svc.SelectTeam(bound, res.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID})
	require.NoError(t, err)

	moved := service.WithSessionBinding(context.Background(), &service.SessionBinding{IP: "2.2.2.2", UserAgent: "ua"})
	_, err = e.svc.Me(moved, res.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	_, err = e.svc.Me(bound, res.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid, "the mismatch revoked the session")
}
