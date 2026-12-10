//go:build integration

package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

func (e *env) user(id int64) *domain.User {
	e.t.Helper()
	u, err := e.st.GetUserByIDRaw(context.Background(), id)
	require.NoError(e.t, err)
	return u
}

func TestDisabledReasonTransitions(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	c := e.team(r.ID, "gamma")

	// last-member removal -> no_team; ReactivateMember -> active, reason cleared.
	u, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	require.Equal(t, domain.StatusActive, e.user(u.ID).Status)
	require.Empty(t, e.user(u.ID).DisabledReason)
	_, err := e.st.RemoveMember(ctx, m.ID)
	require.NoError(t, err)
	got := e.user(u.ID)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.Equal(t, domain.DisabledNoTeam, got.DisabledReason)
	require.NoError(t, e.st.ReactivateMember(ctx, m.ID, domain.RoleTeamMember))
	got = e.user(u.ID)
	require.Equal(t, domain.StatusActive, got.Status)
	require.Empty(t, got.DisabledReason)

	// no_team + CreateMember for the existing human in another team -> active.
	_, err = e.st.RemoveMember(ctx, m.ID)
	require.NoError(t, err)
	require.Equal(t, domain.DisabledNoTeam, e.user(u.ID).DisabledReason)
	e.addMember(b.ID, u, domain.RoleTeamMember)
	got = e.user(u.ID)
	require.Equal(t, domain.StatusActive, got.Status)
	require.Empty(t, got.DisabledReason)

	// admin disable on a user that is already no_team-disabled -> reason becomes admin.
	u2, m2 := e.human(a.ID, "u2@x.com", domain.RoleTeamMember)
	_, err = e.st.RemoveMember(ctx, m2.ID)
	require.NoError(t, err)
	require.Equal(t, domain.DisabledNoTeam, e.user(u2.ID).DisabledReason)
	require.NoError(t, e.st.SetUserStatus(ctx, u2.ID, domain.StatusDisabled))
	require.Equal(t, domain.DisabledAdmin, e.user(u2.ID).DisabledReason)

	// admin-disabled + re-add (both paths) -> membership live, user stays disabled/admin.
	require.NoError(t, e.st.ReactivateMember(ctx, m2.ID, domain.RoleTeamMember))
	got = e.user(u2.ID)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.Equal(t, domain.DisabledAdmin, got.DisabledReason)
	mm, err := e.st.GetMemberByIDRaw(ctx, m2.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, mm.Status)
	e.addMember(c.ID, u2, domain.RoleTeamMember)
	got = e.user(u2.ID)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.Equal(t, domain.DisabledAdmin, got.DisabledReason)
	_, err = e.st.GetActiveScopeByNativeUserID(ctx, m2.NativeUserID)
	require.ErrorIs(t, err, domain.ErrNotFound, "live membership, but the person cannot act")

	// admin enable with a team -> active, reason NULL.
	require.NoError(t, e.st.SetUserStatus(ctx, u2.ID, domain.StatusActive))
	got = e.user(u2.ID)
	require.Equal(t, domain.StatusActive, got.Status)
	require.Empty(t, got.DisabledReason)
	var isNull bool
	require.NoError(t, e.db.QueryRow(`SELECT disabled_reason IS NULL FROM gatex_users WHERE id = $1`, u2.ID).Scan(&isNull))
	require.True(t, isNull)
	_, err = e.st.GetActiveScopeByNativeUserID(ctx, m2.NativeUserID)
	require.NoError(t, err)

	// admin enable with no live membership -> ErrNoTeam, state unchanged.
	u3, m3 := e.human(a.ID, "u3@x.com", domain.RoleTeamMember)
	_, err = e.st.RemoveMember(ctx, m3.ID)
	require.NoError(t, err)
	require.ErrorIs(t, e.st.SetUserStatus(ctx, u3.ID, domain.StatusActive), domain.ErrNoTeam)
	got = e.user(u3.ID)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.Equal(t, domain.DisabledNoTeam, got.DisabledReason)

	// CreateUser with disabled status defaults the reason to admin.
	du := &domain.User{Email: "dis@x.com", PasswordHash: "h", Status: domain.StatusDisabled}
	require.NoError(t, e.st.CreateUser(ctx, du))
	require.Equal(t, domain.DisabledAdmin, du.DisabledReason)
	require.ErrorIs(t, e.st.CreateUser(ctx, &domain.User{Email: "bad@x.com", PasswordHash: "h", Status: domain.StatusDisabled, DisabledReason: "bogus"}), domain.ErrInvalidState)
}

func TestDisabledReasonCheckRejectsInconsistentPairs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u, _ := e.human(r.ID, "u@x.com", domain.RoleTeamAdmin)
	for _, q := range []string{
		`UPDATE gatex_users SET status='active', disabled_reason='admin' WHERE id = $1`,
		`UPDATE gatex_users SET status='active', disabled_reason='no_team' WHERE id = $1`,
		`UPDATE gatex_users SET status='disabled', disabled_reason='bogus' WHERE id = $1`,
		`UPDATE gatex_users SET disabled_reason='' WHERE id = $1`,
	} {
		_, err := e.db.ExecContext(ctx, q, u.ID)
		require.Equal(t, "23514", pqCode(err), q)
	}
	// AIStack disables people without a reason: that counts as an administrator's.
	_, err := e.db.ExecContext(ctx, `UPDATE users SET status = 'disabled' WHERE gatex_id = $1`, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.DisabledAdmin, e.user(u.ID).DisabledReason)
	_, err = e.db.ExecContext(ctx, `INSERT INTO gatex_users (email, password_hash, status, disabled_reason) VALUES ('x@x.com','h','disabled',NULL)`)
	require.Equal(t, "23514", pqCode(err))
}

func TestReactivateIntoDisabledTeamAllowedButNotActionable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	e.addMember(b.ID, u, domain.RoleTeamMember)
	_, err := e.st.RemoveMember(ctx, m1.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled))

	require.NoError(t, e.st.ReactivateMember(ctx, m1.ID, domain.RoleTeamAdmin))
	mm, err := e.st.GetMemberByIDRaw(ctx, m1.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, mm.Status)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND status = 'active'`, m1.ID))

	_, err = e.st.GetActiveScopeByNativeUserID(ctx, m1.NativeUserID)
	require.ErrorIs(t, err, domain.ErrNotFound)
	live, err := e.st.ListLiveMembershipsByUser(ctx, u.ID)
	require.NoError(t, err)
	require.Len(t, live, 1, "only the member in the enabled team")
	require.Equal(t, b.ID, live[0].Team.ID)

	require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusActive))
	d, err := e.st.GetActiveScopeByNativeUserID(ctx, m1.NativeUserID)
	require.NoError(t, err)
	require.Equal(t, a.ID, d.Team.ID)
}

// The has-team trigger fires only on UPDATE OF status, deleted_at. Build a
// state it would reject, then show other user updates ignore it while a
// status update trips it.
func TestUserUpdatesOutsideStatusDoNotFireHasTeamTrigger(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u, m := e.human(r.ID, "u@x.com", domain.RoleTeamAdmin)

	// Construct "active user with zero live memberships" by bypassing the triggers.
	for _, q := range []string{
		`ALTER TABLE team_memberships DISABLE TRIGGER gatex_members_keep_team`,
		`UPDATE gatex_members SET status = 'removed' WHERE id = ` + itoa64(m.ID),
		`ALTER TABLE team_memberships ENABLE TRIGGER gatex_members_keep_team`,
	} {
		_, err := e.db.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	require.Zero(t, e.liveCount(u.ID))
	require.Equal(t, domain.StatusActive, e.user(u.ID).Status)

	// None of these touch status/deleted_at, so none fire the trigger.
	require.NoError(t, e.st.SetUserLastLogin(ctx, u.ID, e.user(u.ID).CreatedAt))
	require.NoError(t, e.st.SetUserDisplayName(ctx, u.ID, "Name"))
	require.NoError(t, e.st.SetUserPassword(ctx, u.ID, "h2", true))
	require.NotNil(t, e.user(u.ID).LastLoginAt)

	// Touching status does fire it and is rejected at commit.
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_users SET status = 'active' WHERE id = $1`, u.ID)
	require.Equal(t, "gatex_user_has_team", constraintOf(err))
}

// The trigger's no-op write must not change updated_at nor recurse.
func TestHasTeamTriggerLeavesUserUpdatedAtAlone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	u, m1 := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	e.addMember(r.ID, u, domain.RoleTeamMember)
	before := e.user(u.ID).UpdatedAt
	// Raw member update fires the deferred trigger (which writes the user row).
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_members SET status = 'disabled' WHERE id = $1`, m1.ID)
	require.NoError(t, err)
	require.True(t, e.user(u.ID).UpdatedAt.Equal(before), "trigger write kept updated_at")
}
