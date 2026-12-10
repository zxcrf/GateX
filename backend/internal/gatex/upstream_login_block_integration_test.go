//go:build integration

package gatex_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// requireWrongPassword: a blocked sign-in answers exactly like a wrong password
// (same type, status, reason and message), so it cannot be told apart.
func requireWrongPassword(t *testing.T, err error, what string) {
	t.Helper()
	require.ErrorIs(t, err, service.ErrInvalidCredentials, what)
	want, got := infraerrors.FromError(service.ErrInvalidCredentials), infraerrors.FromError(err)
	require.Equal(t, []any{want.Code, want.Reason, want.Message}, []any{got.Code, got.Reason, got.Message}, what)
}

// gatexAdminSession signs the platform admin in through GateX the way the mode
// demands (with a solved CAPTCHA in math mode) and selects the root team.
func gatexAdminSession(t *testing.T, e *env, mode gatex.LoginCaptchaMode) *session {
	t.Helper()
	var r *reply
	if mode == gatex.LoginCaptchaMath {
		r = e.solvedLogin(adminEmail, adminPW)
	} else {
		r = e.login(adminEmail, adminPW)
	}
	require.Equal(t, 200, r.Status, r.raw)
	var d struct {
		SessionToken string `json:"session_token"`
	}
	r.into(t, &d)
	s := &session{gxs: d.SessionToken}
	ms := e.memberships(s)
	require.Len(t, ms, 1)
	e.selectOK(s, int64(ms[0]["member_id"].(float64)))
	return s
}

// With GateX in front, the platform admin cannot sign in through upstream's own
// paths in ANY login CAPTCHA mode; GateX login, the session it mints and that
// session's refresh keep working.
func TestUpstreamLoginIsClosedForThePlatformAdmin(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []gatex.LoginCaptchaMode{gatex.LoginCaptchaOff, gatex.LoginCaptchaChallenge, gatex.LoginCaptchaMath} {
		t.Run(string(mode), func(t *testing.T) {
			e := newEnv(t, envOpts{opt: gatex.Options{LoginCaptcha: mode}})
			admin, err := e.users.GetByEmail(ctx, adminEmail)
			require.NoError(t, err)
			require.Equal(t, service.RoleAdmin, admin.Role)

			// Every upstream issuing path runs the token guard on the resolved user.
			requireWrongPassword(t, service.CheckGatexTokenGuard(ctx, admin), "the login handlers (password, 2FA)")
			_, err = e.auth.GenerateTokenPair(ctx, admin, "")
			requireWrongPassword(t, err, "GenerateTokenPair without a session family (password, OAuth, passkey)")
			_, err = e.auth.GenerateToken(ctx, admin)
			requireWrongPassword(t, err, "GenerateToken (the access-token fallback, legacy login)")
			requireWrongPassword(t, e.auth.GatexGuardUserID(ctx, admin.ID), "OAuth bind/pending flows by user id")
			target := admin.ID
			requireWrongPassword(t, e.auth.GatexGuardTargetUser(ctx, &target), "OAuth pending sessions")

			// The password sign-in itself (upstream's /auth/login service call): the
			// right password and a wrong one get the very same answer, so the upstream
			// path is no password oracle for the administrator.
			_, _, errRight := e.auth.Login(ctx, adminEmail, adminPW)
			_, _, errWrong := e.auth.Login(ctx, adminEmail, "wrong-password-1")
			requireWrongPassword(t, errRight, "Login with the right password")
			requireWrongPassword(t, errWrong, "Login with a wrong password")
			require.Equal(t, infraerrors.FromError(errWrong), infraerrors.FromError(errRight), "identical responses")

			// GateX login still works, and so does what it mints.
			s := gatexAdminSession(t, e, mode)
			require.NotEmpty(t, s.jwt)
			require.Equal(t, 200, e.do("GET", base+"/admin/preflight", s.jwt, nil).Status,
				"the admin token of a GateX session reaches the admin API (what the console uses)")
			// Its refresh goes through the session family and is not a login.
			pair, err := e.auth.RefreshTokenPair(ctx, s.refresh)
			require.NoError(t, err, "refresh of a GateX session")
			require.NotEmpty(t, pair.AccessToken)
			require.NotEqual(t, s.refresh, pair.RefreshToken, "the refresh token rotated")
			require.Equal(t, 200, e.do("GET", base+"/admin/preflight", pair.AccessToken, nil).Status)
		})
	}
}

// What the guard does to every other kind of row is unchanged.
func TestUpstreamLoginGuardForOtherRows(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, envOpts{})
	admin := e.admin()
	alpha := e.createTeam(admin, admin.teamID, "alpha")
	member := e.createMember(admin, alpha, "alice@example.com", "team_admin")

	// A team member's synthetic row: the same error as a wrong password.
	row, err := e.users.GetByID(ctx, member.NativeUserID)
	require.NoError(t, err)
	require.ErrorIs(t, service.CheckGatexTokenGuard(ctx, row), service.ErrInvalidCredentials)
	_, err = e.auth.GenerateTokenPair(ctx, row, "")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	// A role=user row GateX does not manage (no member record) is upstream's business, as before.
	var id int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('legacy@upstream.test', 'x', 'user') RETURNING id`).Scan(&id))
	legacy, err := e.users.GetByID(ctx, id)
	require.NoError(t, err)
	require.NoError(t, service.CheckGatexTokenGuard(ctx, legacy))
	_, err = e.auth.GenerateTokenPair(ctx, legacy, "")
	require.NoError(t, err)

	// A role=admin row with no member record (made or promoted through the upstream
	// admin user API) is not let in: it would sign in upstream without the GateX CAPTCHA.
	var stray int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('stray-admin@upstream.test', 'x', 'admin') RETURNING id`).Scan(&stray))
	strayRow, err := e.users.GetByID(ctx, stray)
	require.NoError(t, err)
	requireWrongPassword(t, service.CheckGatexTokenGuard(ctx, strayRow), "unmapped admin row")
	_, err = e.auth.GenerateTokenPair(ctx, strayRow, "")
	requireWrongPassword(t, err, "unmapped admin row, token pair")
	requireWrongPassword(t, e.auth.GatexGuardUserID(ctx, stray), "unmapped admin row, by id")
	// A promotion of the legacy user does it too.
	_, err = e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, id)
	require.NoError(t, err)
	promoted, err := e.users.GetByID(ctx, id)
	require.NoError(t, err)
	requireWrongPassword(t, service.CheckGatexTokenGuard(ctx, promoted), "promoted unmapped row")
	// A session family (what GateX mints and what a refresh carries) exempts them: the guard only sees logins.
	_, err = e.auth.GenerateTokenPair(ctx, strayRow, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)

	// A session family exempts GateX's own mint, whoever the row is (the platform admin too).
	adminRow, err := e.users.GetByEmail(ctx, adminEmail)
	require.NoError(t, err)
	_, err = e.auth.GenerateTokenPair(ctx, adminRow, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
}
