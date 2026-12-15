//go:build integration

package authsvc_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const knownPW = "known-pass-123"

func sameAppError(t *testing.T, want, got error) {
	t.Helper()
	w, g := infraerrors.FromError(want), infraerrors.FromError(got)
	require.Equal(t, w.Code, g.Code)
	require.Equal(t, w.Reason, g.Reason)
	require.Equal(t, w.Message, g.Message)
}

func (e *env) nativeUser(id int64) *service.User {
	e.t.Helper()
	u, err := e.users.GetByID(context.Background(), id)
	require.NoError(e.t, err)
	return u
}

func (e *env) setNativePassword(id int64) {
	e.exec(`UPDATE gatex_gateway_users SET password_hash=$1 WHERE id=$2`, e.hash(knownPW), id)
}

func TestGuard_MemberRowCannotLogInUpstream(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	acme := e.team(e.rootTeam.ID, "acme")
	bob := e.person("bob@example.com", acme.ID, domain.RoleTeamMember)
	e.setNativePassword(bob.Member.NativeUserID) // an upstream admin set a known password on the member row
	native := e.nativeUser(bob.Member.NativeUserID)

	legacyID := e.native("legacy@example.com", service.RoleUser)
	e.setNativePassword(legacyID)

	// Without the guard (GateX not wired) upstream behaviour is unchanged: the
	// known password works. This proves the guard is what blocks it below.
	service.SetGatexTokenGuard(nil)
	_, _, err := e.auth.Login(ctx, native.Email, knownPW)
	require.NoError(t, err, "guard unset: upstream behaviour unchanged")

	authsvc.InstallGuard(e.st)

	_, _, wrong := e.auth.Login(ctx, "legacy@example.com", "wrong-password")
	require.ErrorIs(t, wrong, service.ErrInvalidCredentials)

	_, _, err = e.auth.Login(ctx, native.Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	sameAppError(t, wrong, err)

	_, err = e.auth.GenerateToken(ctx, native)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	_, err = e.auth.GenerateTokenPair(ctx, native, "")
	require.ErrorIs(t, err, service.ErrInvalidCredentials)

	// GateX-minted pair: the legacy access-token refresh (GenerateToken) is
	// denied, the real refresh-token path works and keeps the family.
	pair, err := e.auth.GenerateTokenPair(ctx, native, "0123456789abcdef0123456789abcdef")
	require.NoError(t, err)
	_, err = e.auth.RefreshToken(ctx, pair.AccessToken)
	require.ErrorIs(t, err, service.ErrInvalidCredentials)
	rotated, err := e.auth.RefreshTokenPair(ctx, pair.RefreshToken)
	require.NoError(t, err)
	code, uid := e.whoami(rotated.AccessToken)
	require.Equal(t, 200, code)
	require.Equal(t, native.ID, uid)
	_, err = e.auth.RefreshTokenPair(ctx, rotated.RefreshToken)
	require.NoError(t, err)

	// Legacy non-member user: unaffected.
	_, _, err = e.auth.Login(ctx, "legacy@example.com", knownPW)
	require.NoError(t, err)

	// Upstream admin row (even a member of root) can still log in.
	admin := e.platformAdmin("root-admin@example.com")
	e.setNativePassword(admin.Member.NativeUserID)
	adm := e.nativeUser(admin.Member.NativeUserID)
	_, _, err = e.auth.Login(ctx, adm.Email, knownPW)
	require.NoError(t, err)
}

func TestGuard_RemovedAndDeletedMembersStayDenied(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	authsvc.InstallGuard(e.st)
	acme := e.team(e.rootTeam.ID, "acme")
	beta := e.team(e.rootTeam.ID, "beta")
	p := e.person("carol@example.com", acme.ID, domain.RoleTeamMember)
	second := e.join(p.User, beta.ID, domain.RoleTeamMember, "member")
	e.setNativePassword(p.Member.NativeUserID)
	e.setNativePassword(second.NativeUserID)

	_, err := e.st.RemoveMember(ctx, p.Member.ID) // not the last live membership
	require.NoError(t, err)
	_, _, err = e.auth.Login(ctx, e.nativeUser(p.Member.NativeUserID).Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials, "removed member row")

	require.NoError(t, e.st.MarkMemberDeleted(ctx, p.Member.ID))
	_, _, err = e.auth.Login(ctx, e.nativeUser(p.Member.NativeUserID).Email, knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials, "deleted member row")
}

func TestGuard_DatabaseErrorDenies(t *testing.T) {
	e := newEnv(t, authsvc.ThrottleConfig{})
	ctx := context.Background()
	legacyID := e.native("legacy@example.com", service.RoleUser)
	e.setNativePassword(legacyID)

	broken, err := sql.Open("postgres", e.db.DSN)
	require.NoError(t, err)
	require.NoError(t, broken.Close())
	authsvc.InstallGuard(store.New(broken))

	_, _, err = e.auth.Login(ctx, "legacy@example.com", knownPW)
	require.ErrorIs(t, err, service.ErrInvalidCredentials, "guard lookup failure must fail closed")
	_, err = e.auth.GenerateTokenPair(ctx, e.nativeUser(legacyID), "")
	require.Error(t, err)
}
