//go:build integration

package authsvc_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

func (e *env) selErr(token string, in authsvc.SelectTeamInput) error {
	_, err := e.svc.SelectTeam(context.Background(), token, in)
	return err
}

func TestSelectTeam_MintsTokensForMappedRowAndSwitching(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("eve@example.com", acme.ID, domain.RoleTeamMember)
	mB := e.join(p.User, beta.ID, domain.RoleTeamAdmin, "member")
	login := e.login("eve@example.com", "")
	require.Len(t, login.Memberships, 2)

	a := e.sel(login.SessionToken, p.Member.ID)
	b := e.sel(login.SessionToken, mB.ID)
	require.Equal(t, p.Member.NativeUserID, a.Native.ID)
	require.Equal(t, mB.NativeUserID, b.Native.ID)
	require.NotEqual(t, a.Native.ID, b.Native.ID, "switching teams yields a different upstream user")
	require.Equal(t, a.Native.ID, a.Membership.NativeUserID)

	for _, r := range []*authsvc.SelectTeamResult{a, b} {
		code, uid := e.whoami(r.Tokens.AccessToken)
		require.Equal(t, 200, code, "minted access token passes the real JWT middleware")
		require.Equal(t, r.Native.ID, uid)
		require.NotEmpty(t, r.Tokens.RefreshToken)
		require.True(t, e.refreshable(r.Tokens.RefreshToken), "refresh works through the real upstream path")
	}
	sess, err := e.sessions.Get(context.Background(), login.SessionToken)
	require.NoError(t, err)
	require.Len(t, sess.Families, 2)
}

func TestSelectTeam_NotFoundCases(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	mid := e.team(acme.ID, "mid")
	leaf := e.team(mid.ID, "leaf")
	other := e.team(e.rootTeam.ID, "other")
	me := e.person("me@example.com", acme.ID, domain.RoleTeamMember)
	them := e.person("them@example.com", other.ID, domain.RoleTeamMember)
	inLeaf := e.join(me.User, leaf.ID, domain.RoleTeamMember, "member")
	disabledTeam := e.team(e.rootTeam.ID, "off")
	inOff := e.join(me.User, disabledTeam.ID, domain.RoleTeamMember, "member")
	nativeOff := e.team(e.rootTeam.ID, "nativeoff")
	inNativeOff := e.join(me.User, nativeOff.ID, domain.RoleTeamMember, "member")
	l := e.login("me@example.com", "")

	live := func(id int64) { require.NoError(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: id})) }
	notFound := func(id int64, why string) {
		require.ErrorIs(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: id}), authsvc.ErrMemberNotFound, why)
	}
	live(me.Member.ID)
	live(inLeaf.ID)

	notFound(them.Member.ID, "someone else's member id")
	notFound(999999, "nonexistent member id")

	require.NoError(t, e.st.SetTeamStatus(ctx, disabledTeam.ID, domain.StatusDisabled))
	notFound(inOff.ID, "disabled team")
	require.NoError(t, e.st.SetTeamStatus(ctx, mid.ID, domain.StatusDisabled))
	notFound(inLeaf.ID, "live team under a disabled ancestor")
	e.exec(`UPDATE gatex_gateway_users SET status='disabled' WHERE id=$1`, inNativeOff.NativeUserID)
	notFound(inNativeOff.ID, "disabled upstream row")
	require.NoError(t, e.st.SetMemberStatus(ctx, me.Member.ID, domain.StatusDisabled))
	notFound(me.Member.ID, "disabled member")

	// Another person's session cannot use my member id either.
	themLogin := e.login("them@example.com", "")
	require.ErrorIs(t, e.selErr(themLogin.SessionToken, authsvc.SelectTeamInput{MemberID: inLeaf.ID}), authsvc.ErrMemberNotFound)
	sess, err := e.sessions.Get(ctx, themLogin.SessionToken)
	require.NoError(t, err)
	require.Empty(t, sess.Families, "failed selections record and mint nothing")
}

func TestSelectTeam_PasswordChangeRequiredAndBackendMode(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("pat@example.com", acme.ID, domain.RoleTeamMember)
	adm := e.platformAdmin("root@example.com")

	require.NoError(t, e.st.SetMustChangePassword(ctx, p.User.ID, true))
	l := e.login("pat@example.com", "")
	require.ErrorIs(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID}), authsvc.ErrPasswordChangeRequired)
	require.NoError(t, e.svc.ChangePassword(ctx, l.SessionToken, goodPW, "another-pass-9"))
	require.NoError(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID}), "flag cleared by the change")

	e.settings.backend.Store(true)
	require.ErrorIs(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: p.Member.ID}), authsvc.ErrBackendMode)
	al := e.login("root@example.com", "")
	require.NoError(t, e.selErr(al.SessionToken, authsvc.SelectTeamInput{MemberID: adm.Member.ID}), "admin rows are allowed in backend mode")
	_, err := e.svc.Authenticate(ctx, l.SessionToken)
	require.NoError(t, err, "a refused selection keeps the session")
}

func TestSelectTeam_TOTPForAdminRows(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	adm := e.platformAdmin("root@example.com")
	member := e.join(adm.User, acme.ID, domain.RoleTeamMember, "member")
	e.totp.enabled[adm.Member.NativeUserID] = true
	e.totp.enabled[member.NativeUserID] = true // inert on member rows
	l := e.login("root@example.com", "")

	require.ErrorIs(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: adm.Member.ID}), authsvc.ErrTOTPRequired)
	require.ErrorIs(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: adm.Member.ID, TOTPCode: "000000"}), authsvc.ErrTOTPInvalid)
	s, err := e.sessions.Get(ctx, l.SessionToken)
	require.NoError(t, err, "TOTP failures never invalidate the session")
	require.Empty(t, s.Families)

	res, err := e.svc.SelectTeam(ctx, l.SessionToken, authsvc.SelectTeamInput{MemberID: adm.Member.ID, TOTPCode: "123456"})
	require.NoError(t, err)
	code, uid := e.whoami(res.Tokens.AccessToken)
	require.Equal(t, 200, code)
	require.Equal(t, adm.Member.NativeUserID, uid)

	require.NoError(t, e.selErr(l.SessionToken, authsvc.SelectTeamInput{MemberID: member.ID}), "member row needs no code")
}

func TestSelectTeam_PreviousRefreshTokenOnlyRevokesOwnFamilies(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("p1@example.com", acme.ID, domain.RoleTeamMember)
	pB := e.join(p.User, beta.ID, domain.RoleTeamMember, "member")
	q := e.person("p2@example.com", acme.ID, domain.RoleTeamMember)
	lp, lq := e.login("p1@example.com", ""), e.login("p2@example.com", "")

	a := e.sel(lp.SessionToken, p.Member.ID)
	qa := e.sel(lq.SessionToken, q.Member.ID)

	// A token of another person's session is ignored.
	res, err := e.svc.SelectTeam(context.Background(), lp.SessionToken,
		authsvc.SelectTeamInput{MemberID: pB.ID, PreviousRefreshToken: qa.Tokens.RefreshToken})
	require.NoError(t, err)
	require.True(t, e.refreshable(qa.Tokens.RefreshToken), "foreign family must not be revoked")
	require.True(t, e.refreshable(a.Tokens.RefreshToken), "unrelated own family kept when not named")
	_ = res

	// Garbage and unknown tokens are ignored too.
	require.NoError(t, e.selErr(lp.SessionToken, authsvc.SelectTeamInput{MemberID: pB.ID, PreviousRefreshToken: "rt_garbage"}))

	// Own family is revoked after the new pair exists.
	a2 := e.sel(lp.SessionToken, p.Member.ID)
	b, err := e.svc.SelectTeam(context.Background(), lp.SessionToken,
		authsvc.SelectTeamInput{MemberID: pB.ID, PreviousRefreshToken: a2.Tokens.RefreshToken})
	require.NoError(t, err)
	require.False(t, e.refreshable(a2.Tokens.RefreshToken), "previous family revoked")
	require.True(t, e.refreshable(b.Tokens.RefreshToken))
	s, err := e.sessions.Get(context.Background(), lp.SessionToken)
	require.NoError(t, err)
	require.NotContains(t, s.Families, "")
}

func TestSelectTeam_ConcurrentSelectsKeepEveryFamily(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{Window: time.Hour, PerPair: 1000, PerIP: 1000, EmailDelayAfter: 1000, EmailDelay: time.Millisecond})
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("p1@example.com", acme.ID, domain.RoleTeamMember)
	pB := e.join(p.User, beta.ID, domain.RoleTeamMember, "member")
	l := e.login("p1@example.com", "")

	const n = 16
	var wg sync.WaitGroup
	res := make([]*authsvc.SelectTeamResult, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := p.Member.ID
			if i%2 == 1 {
				id = pB.ID
			}
			res[i], errs[i] = e.svc.SelectTeam(context.Background(), l.SessionToken, authsvc.SelectTeamInput{MemberID: id})
		}(i)
	}
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i])
	}
	s, err := e.sessions.Get(context.Background(), l.SessionToken)
	require.NoError(t, err)
	require.Len(t, s.Families, n, "every concurrently minted family is recorded exactly once")

	require.NoError(t, e.svc.Logout(context.Background(), l.SessionToken))
	for i := range res {
		require.False(t, e.refreshable(res[i].Tokens.RefreshToken), "family %d survived logout", i)
	}
}

func TestLogin_ConcurrentLoginsOfOnePerson(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{Window: time.Hour, PerPair: 1000, PerIP: 1000, EmailDelayAfter: 1000, EmailDelay: time.Millisecond})
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("p1@example.com", acme.ID, domain.RoleTeamMember)
	const n = 12
	toks := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := e.svc.Login(context.Background(), authsvc.LoginInput{Email: "p1@example.com", Password: goodPW, ClientIP: "203.0.113.9"})
			if err == nil {
				toks[i] = r.SessionToken
			}
		}(i)
	}
	wg.Wait()
	for i, tok := range toks {
		require.NotEmpty(t, tok, "login %d failed", i)
		_, err := e.svc.SelectTeam(context.Background(), tok, authsvc.SelectTeamInput{MemberID: p.Member.ID})
		require.NoError(t, err)
	}
	_, ferr := e.svc.ForceLogout(context.Background(), p.User.ID)
	require.NoError(t, ferr)
	for _, tok := range toks {
		_, err := e.svc.Authenticate(context.Background(), tok)
		require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	}
}
