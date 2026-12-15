//go:build integration

package authsvc_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// rowSnapshot is the whole upstream users row except updated_at.
func (e *env) rowSnapshot(id int64) string {
	e.t.Helper()
	var s string
	require.NoError(e.t, e.db.QueryRow(`SELECT (to_jsonb(u.*) - 'updated_at')::text FROM gatex_gateway_users u WHERE id=$1`, id).Scan(&s))
	return s
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(q, args...).Scan(&n))
	return n
}

func (e *env) nativeHash(id int64) string {
	e.t.Helper()
	var h string
	require.NoError(e.t, e.db.QueryRow(`SELECT password_hash FROM gatex_gateway_users WHERE id=$1`, id).Scan(&h))
	return h
}

func (e *env) promote(id int64) {
	e.exec(`UPDATE gatex_gateway_users SET role='admin' WHERE id=$1`, id)
	e.setNativePassword(id)
}

// ---- H1 ---------------------------------------------------------------------

func TestH1_PromotedSyntheticRowCannotLogInAnywhere(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	bob := e.person("bob@example.com", acme.ID, domain.RoleTeamMember)
	e.promote(bob.Member.NativeUserID)
	native := e.nativeUser(bob.Member.NativeUserID)
	require.Equal(t, service.RoleAdmin, native.Role)

	// password login, token mint, legacy access-token refresh
	_, _, err := e.auth.Login(ctx, native.Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	_, err = e.auth.GenerateToken(ctx, native)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	pair, err := e.auth.GenerateTokenPair(ctx, native, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	_, err = e.auth.RefreshToken(ctx, pair.AccessToken)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	// verified-email OAuth with the guessable synthetic address (the reviewer's
	// sequence): refused, nothing written.
	before := e.rowSnapshot(native.ID)
	_, _, err = e.auth.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "google", ProviderSubject: "attacker-sub-1", Email: native.Email, EmailVerified: true, Username: "attacker"})
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	require.Equal(t, 0, e.count(`SELECT count(*) FROM auth_identities`))
	require.Equal(t, before, e.rowSnapshot(native.ID))

	// password reset redemption with a pre-issued token
	e.setting(service.SettingKeyEmailVerifyEnabled, "true")
	e.setting(service.SettingKeyPasswordResetEnabled, "true")
	token := "0123456789abcdef"
	sum := sha256.Sum256([]byte(token))
	require.NoError(t, repository.NewEmailCache(e.rdb).SetPasswordResetToken(ctx, native.Email,
		&service.PasswordResetTokenData{Token: hex.EncodeToString(sum[:]), CreatedAt: time.Now()}, time.Hour))
	hashBefore := e.nativeHash(native.ID)
	require.ErrorIs(t, e.auth.ResetPassword(ctx, native.Email, token, "attacker-new-pass-1"), service.ErrInvalidResetToken)
	require.Equal(t, hashBefore, e.nativeHash(native.ID))

	// GateX password change must not copy the hash onto the promoted row
	l := e.login("bob@example.com", "")
	require.NoError(t, e.svc.ChangePassword(ctx, l.SessionToken, goodPW, "brand-new-pass-1"))
	require.Equal(t, hashBefore, e.nativeHash(native.ID), "promoted synthetic row is not a platform-admin row")
	_, _, err = e.auth.Login(ctx, native.Email, "brand-new-pass-1")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	_, _, err = e.auth.Login(ctx, native.Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	ok, err := e.svc.IsPlatformAdminRow(ctx, e.nativeUser(native.ID))
	require.NoError(t, err)
	require.False(t, ok)
	holds, err := e.svc.HoldsPlatformAdminRow(ctx, bob.User.ID)
	require.NoError(t, err)
	require.False(t, holds)
}

func TestH1_PromotedRowInRootTeamStillDenied(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	u := &domain.User{Email: "ops@example.com", PasswordHash: e.hash(goodPW)}
	m := e.joinAs(u, e.rootTeam.ID, domain.RoleTeamAdmin, service.RoleAdmin, "root-ops@example.com") // synthetic address
	e.setNativePassword(m.NativeUserID)
	_, _, err := e.auth.Login(ctx, "root-ops@example.com", knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials, "root team + admin role is not enough: the email must be the person's own")

	// ...and the genuine platform admin row still works, also via verified-email OAuth.
	adm := e.platformAdmin("root@example.com")
	e.setNativePassword(adm.Member.NativeUserID)
	_, _, err = e.auth.Login(ctx, "root@example.com", knownPW)
	require.NoError(t, err)
	_, _, err = e.auth.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "google", ProviderSubject: "admin-sub", Email: "root@example.com", EmailVerified: true})
	require.NoError(t, err)
}

func TestH1_SelectTeamUsesPlatformPredicate(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	authsvc.InstallGuard(e.st)
	adm := e.platformAdmin("root@example.com")
	e.settings.backend.Store(true)
	la := e.login("root@example.com", "")
	require.NoError(t, e.selErr(la.SessionToken, authsvc.SelectTeamInput{MemberID: adm.Member.ID}), "platform admin row is exempt from backend mode")
}

// ---- H2 ---------------------------------------------------------------------

func TestH2_RefusedOAuthPathsWriteNothing(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	bob := e.person("bob@example.com", acme.ID, domain.RoleTeamMember)
	e.setNativePassword(bob.Member.NativeUserID)
	native := e.nativeUser(bob.Member.NativeUserID)
	before := e.rowSnapshot(native.ID)
	same := func(what string) {
		t.Helper()
		require.Equal(t, before, e.rowSnapshot(native.ID), what+": users row changed")
		require.Equal(t, 0, e.count(`SELECT count(*) FROM auth_identities`), what+": identity linked")
	}

	_, _, err := e.auth.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "google", ProviderSubject: "attacker-sub-1", Email: native.Email, EmailVerified: true, Username: "attacker"})
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	same("verified-email oauth")

	_, _, err = e.auth.LoginOrRegisterOAuthWithTokenPair(ctx, native.Email, "attacker", "", "", "linuxdo")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	same("token-pair oauth")

	_, _, err = e.auth.LoginOrRegisterOAuth(ctx, native.Email, "attacker")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	same("oauth")

	_, err = e.auth.ValidatePasswordCredentials(ctx, native.Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	e.auth.RecordSuccessfulLogin(ctx, native.ID)
	same("record successful login")

	// helpers used by the pending-flow hooks
	require.ErrorIs(t, e.auth.GatexGuardUserID(ctx, native.ID), service.ErrInvalidCredentials)
	id := native.ID
	require.ErrorIs(t, e.auth.GatexGuardTargetUser(ctx, &id), service.ErrInvalidCredentials)
	require.NoError(t, e.auth.GatexGuardTargetUser(ctx, nil))
	require.NoError(t, e.auth.GatexGuardUserID(ctx, 987654))
	legacy := e.native("legacy@example.com", service.RoleUser)
	require.NoError(t, e.auth.GatexGuardUserID(ctx, legacy))

	// An unmapped (legacy) user still logs in through the same paths.
	_, _, err = e.auth.LoginOrRegisterVerifiedEmailOAuth(ctx, service.EmailOAuthIdentityInput{
		ProviderType: "google", ProviderSubject: "ok-sub", Email: "legacy@example.com", EmailVerified: true})
	require.NoError(t, err)
	require.Positive(t, e.count(`SELECT count(*) FROM auth_identities`), "the allowed path does link identities")
}

// ---- H3 / guard install -----------------------------------------------------

func TestH3_RequiredButUninstalledDeniesEverything(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	legacy := e.native("legacy@example.com", service.RoleUser)
	e.setNativePassword(legacy)
	adm := e.platformAdmin("root@example.com")
	e.setNativePassword(adm.Member.NativeUserID)

	service.SetGatexTokenGuard(nil)
	service.RequireGatexTokenGuard()
	t.Cleanup(func() { service.SetGatexTokenGuardRequired(false) })
	_, _, err := e.auth.Login(ctx, "legacy@example.com", knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	_, _, err = e.auth.Login(ctx, "root@example.com", knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	authsvc.MustInstallGuard(e.st)
	require.True(t, service.GatexTokenGuardInstalled())
	_, _, err = e.auth.Login(ctx, "legacy@example.com", knownPW)
	require.NoError(t, err)
	_, _, err = e.auth.Login(ctx, "root@example.com", knownPW)
	require.NoError(t, err)
}

// ---- M2 ---------------------------------------------------------------------

func (e *env) failAdminHashWrites(nativeID int64) {
	e.exec(`CREATE FUNCTION gx_fail_hash() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'injected failure'; END $$ LANGUAGE plpgsql`)
	e.exec(`CREATE TRIGGER gx_fail_hash BEFORE UPDATE OF password_hash ON gatex_gateway_users FOR EACH ROW WHEN (NEW.id = ` + itoa(nativeID) + `) EXECUTE FUNCTION gx_fail_hash()`)
}

func TestM2_ChangePasswordIsAtomicWithAdminRowSync(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	adm := e.platformAdmin("root@example.com")
	s1, s2 := e.login("root@example.com", "1.1.1.1"), e.login("root@example.com", "1.1.1.2")
	r2 := e.sel(s2.SessionToken, adm.Member.ID)
	gx, err := e.st.GetUserByIDRaw(ctx, adm.User.ID)
	require.NoError(t, err)
	adminHash := e.nativeHash(adm.Member.NativeUserID)

	e.failAdminHashWrites(adm.Member.NativeUserID)
	require.NoError(t, e.st.SetMustChangePassword(ctx, adm.User.ID, false))
	err = e.svc.ChangePassword(ctx, s1.SessionToken, goodPW, "brand-new-pass-1")
	require.Error(t, err)

	after, err := e.st.GetUserByIDRaw(ctx, adm.User.ID)
	require.NoError(t, err)
	require.Equal(t, gx.PasswordHash, after.PasswordHash, "GateX hash rolled back")
	require.Equal(t, adminHash, e.nativeHash(adm.Member.NativeUserID), "admin row untouched")
	_, err = e.svc.Me(ctx, s1.SessionToken)
	require.NoError(t, err)
	_, err = e.svc.Me(ctx, s2.SessionToken)
	require.NoError(t, err, "nothing was revoked either")
	require.True(t, e.refreshable(r2.Tokens.RefreshToken))
	require.NotNil(t, e.login("root@example.com", "1.1.1.3"), "old password still works")
}

func TestM2_AdminResetNeverCopiesTemporaryPasswordToAdminRow(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	adm := e.platformAdmin("root@example.com")
	acme := e.team(e.rootTeam.ID, "acme")
	mem := e.join(adm.User, acme.ID, domain.RoleTeamMember, "member")
	memHash := e.nativeHash(mem.NativeUserID)

	require.NoError(t, e.svc.AdminResetPassword(ctx, adm.User.ID, "temp-pass-123", true))
	_, _, err := e.auth.Login(ctx, "root@example.com", "temp-pass-123")
	require.ErrorIs(t, err, service.ErrInvalidCredentials, "temporary password does not work upstream")
	require.NotEqual(t, memHash, e.nativeHash(mem.NativeUserID), "member row rotated by ForceLogout")

	l, err := e.svc.Login(ctx, authsvc.LoginInput{Email: "root@example.com", Password: "temp-pass-123", ClientIP: "203.0.113.9"})
	require.NoError(t, err)
	require.NoError(t, e.svc.ChangePassword(ctx, l.SessionToken, "temp-pass-123", "chosen-pass-123"))
	_, _, err = e.auth.Login(ctx, "root@example.com", "chosen-pass-123")
	require.NoError(t, err, "direct upstream login is regained after the admin's own change")

	// a non-temporary reset is copied
	require.NoError(t, e.svc.AdminResetPassword(ctx, adm.User.ID, "plain-reset-123", false))
	_, _, err = e.auth.Login(ctx, "root@example.com", "plain-reset-123")
	require.NoError(t, err)

	// failure injection: nothing changes, sessions survive
	l2, err := e.svc.Login(ctx, authsvc.LoginInput{Email: "root@example.com", Password: "plain-reset-123", ClientIP: "203.0.113.9"})
	require.NoError(t, err)
	gx, err := e.st.GetUserByIDRaw(ctx, adm.User.ID)
	require.NoError(t, err)
	e.failAdminHashWrites(adm.Member.NativeUserID)
	require.Error(t, e.svc.AdminResetPassword(ctx, adm.User.ID, "another-pass-123", true))
	after, err := e.st.GetUserByIDRaw(ctx, adm.User.ID)
	require.NoError(t, err)
	require.Equal(t, gx.PasswordHash, after.PasswordHash)
	require.Equal(t, gx.MustChangePassword, after.MustChangePassword)
	_, err = e.svc.Me(ctx, l2.SessionToken)
	require.NoError(t, err)
}

// ---- M3 ---------------------------------------------------------------------

func TestM3_ForceLogoutLeavesPlatformAdminRowUntouched(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	adm := e.platformAdmin("root@example.com")
	acme := e.team(e.rootTeam.ID, "acme")
	mem := e.join(adm.User, acme.ID, domain.RoleTeamMember, "member")
	l := e.login("root@example.com", "")
	ra, rm := e.sel(l.SessionToken, adm.Member.ID), e.sel(l.SessionToken, mem.ID)
	adminHash, memHash := e.nativeHash(adm.Member.NativeUserID), e.nativeHash(mem.NativeUserID)

	holds, err := e.svc.HoldsPlatformAdminRow(ctx, adm.User.ID)
	require.NoError(t, err)
	require.True(t, holds)

	res, err := e.svc.ForceLogout(ctx, adm.User.ID)
	require.NoError(t, err)
	require.True(t, res.AdminRowUntouched)
	require.Equal(t, adminHash, e.nativeHash(adm.Member.NativeUserID), "admin row hash not rotated")
	require.NotEqual(t, memHash, e.nativeHash(mem.NativeUserID))
	_, err = e.svc.Me(ctx, l.SessionToken)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	require.False(t, e.refreshable(ra.Tokens.RefreshToken))
	require.False(t, e.refreshable(rm.Tokens.RefreshToken))
	code, _ := e.whoami(ra.Tokens.AccessToken)
	require.Equal(t, 200, code, "documented: platform admin access token lives until expiry")
	code, _ = e.whoami(rm.Tokens.AccessToken)
	require.Equal(t, 401, code)

	plain := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	res, err = e.svc.ForceLogout(ctx, plain.User.ID)
	require.NoError(t, err)
	require.False(t, res.AdminRowUntouched)
	holds, err = e.svc.HoldsPlatformAdminRow(ctx, plain.User.ID)
	require.NoError(t, err)
	require.False(t, holds)
}

// ---- L2 ---------------------------------------------------------------------

func TestL2_SessionCreatedWithStaleEpochIsRejected(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	p := e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	oldHash := p.User.PasswordHash
	l := e.login("p@example.com", "")
	require.NoError(t, e.svc.ChangePassword(ctx, l.SessionToken, goodPW, "brand-new-pass-1"))

	// A login that verified the old password and only now stores its session.
	tok, _, err := e.sessions.Create(ctx, p.User.ID, "", authsvc.PasswordEpoch(oldHash))
	require.NoError(t, err)
	_, err = e.svc.Me(ctx, tok)
	require.ErrorIs(t, err, authsvc.ErrSessionInvalid)
	_, err = e.svc.Me(ctx, l.SessionToken)
	require.NoError(t, err, "the changing session itself keeps working")
}

func TestL2_LoginsRacingAPasswordChangeLeaveNoOldPasswordSession(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{Window: time.Hour, PerPair: 1000, PerIP: 1000, EmailDelayAfter: 1000, EmailDelay: time.Millisecond})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	e.person("p@example.com", acme.ID, domain.RoleTeamMember)
	keeper := e.login("p@example.com", "")

	const n = 24
	toks := make([]string, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if r, err := e.svc.Login(ctx, authsvc.LoginInput{Email: "p@example.com", Password: goodPW, ClientIP: "203.0.113.9"}); err == nil {
				toks[i] = r.SessionToken
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		require.NoError(t, e.svc.ChangePassword(ctx, keeper.SessionToken, goodPW, "brand-new-pass-1"))
	}()
	close(start)
	wg.Wait()

	for i, tok := range toks {
		if tok == "" {
			continue
		}
		_, err := e.svc.Me(ctx, tok)
		require.ErrorIs(t, err, authsvc.ErrSessionInvalid, "session %d created by an old-password login survived the change", i)
	}
	_, err := e.svc.Me(ctx, keeper.SessionToken)
	require.NoError(t, err)
}
