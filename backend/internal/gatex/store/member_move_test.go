//go:build integration

package store_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

func TestMoveMemberSuccessAndImmutability(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	src := e.team(r.ID, "aistack")
	dst := e.team(r.ID, "aic")
	u, m := e.human(src.ID, "move@x.com", domain.RoleTeamMember)

	// Direct UPDATE without the transaction-local guard still fails (23001).
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_members SET team_id = $2 WHERE id = $1`, m.ID, dst.ID)
	require.Equal(t, "23001", pqCode(err))

	// Move via MoveMember updates gatex_team_id, public.team_memberships.team_id,
	// role, gateway synthetic email and enqueues projection.
	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         src.ID,
		ToTeamID:           dst.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamMember,
		ExpectUpdatedAt:    m.UpdatedAt,
		NextRole:           domain.RoleTeamAdmin,
		NextSyntheticEmail: "aic-move@x.com",
	})
	require.NoError(t, err)

	got, err := e.st.GetMemberByIDRaw(ctx, m.ID)
	require.NoError(t, err)
	require.Equal(t, dst.ID, got.TeamID)
	require.Equal(t, domain.RoleTeamAdmin, got.Role)
	require.Equal(t, m.NativeUserID, got.NativeUserID)

	var email string
	require.NoError(t, e.db.QueryRowContext(ctx, `SELECT email FROM gatex_gateway_users WHERE id = $1`, m.NativeUserID).Scan(&email))
	require.Equal(t, "aic-move@x.com", email)

	var syncedMatch bool
	require.NoError(t, e.db.QueryRowContext(ctx, `
SELECT tm.team_id = dt.id
FROM public.team_memberships tm
JOIN public.teams dt ON dt.gatex_id = $2
WHERE tm.gatex_id = $1`, m.ID, dst.ID).Scan(&syncedMatch))
	require.True(t, syncedMatch, "public.team_memberships.team_id must stay in sync with gatex_team_id")

	// Stale ExpectUpdatedAt / ExpectTeamID fails with ErrConflict.
	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         src.ID,
		ToTeamID:           dst.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamMember,
		ExpectUpdatedAt:    m.UpdatedAt,
		NextRole:           domain.RoleTeamMember,
		NextSyntheticEmail: "aic2-move@x.com",
	})
	require.ErrorIs(t, err, domain.ErrConflict)

	// Target team with an existing member row for the same user fails with ErrConflict.
	otherTeam := e.team(r.ID, "tsg")
	_ = e.addMember(otherTeam.ID, u, domain.RoleTeamMember)
	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         dst.ID,
		ToTeamID:           otherTeam.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamAdmin,
		ExpectUpdatedAt:    got.UpdatedAt,
		NextRole:           domain.RoleTeamAdmin,
		NextSyntheticEmail: "tsg-move@x.com",
	})
	require.ErrorIs(t, err, domain.ErrConflict)

	// Disabled or root target teams are rejected.
	disabledTeam := e.team(r.ID, "off")
	require.NoError(t, e.st.SetTeamStatus(ctx, disabledTeam.ID, domain.StatusDisabled))
	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         dst.ID,
		ToTeamID:           disabledTeam.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamAdmin,
		ExpectUpdatedAt:    got.UpdatedAt,
		NextRole:           domain.RoleTeamAdmin,
		NextSyntheticEmail: "off-move@x.com",
	})
	require.ErrorIs(t, err, domain.ErrTeamDisabled)

	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         dst.ID,
		ToTeamID:           r.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamAdmin,
		ExpectUpdatedAt:    got.UpdatedAt,
		NextRole:           domain.RoleTeamAdmin,
		NextSyntheticEmail: "root-move@x.com",
	})
	require.ErrorIs(t, err, domain.ErrRootImmutable)
}

func TestMoveMemberRetiresAIStackShellRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	src := e.team(r.ID, "src")
	dst := e.team(r.ID, "dst")
	u, m := e.human(src.ID, "shell@x.com", domain.RoleTeamMember)

	// Insert an AIStack-only shell row (gateway_user_id IS NULL) in dst.
	_, err := e.db.ExecContext(ctx, `
INSERT INTO public.team_memberships (team_id, user_id, role, gatex_role, gatex_status, gateway_user_id)
SELECT t.id, u.id, 'team_member', 'team_member', 'active', NULL
FROM public.teams t, public.users u
WHERE t.gatex_id = $1 AND u.gatex_id = $2`, dst.ID, u.ID)
	require.NoError(t, err)

	err = e.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           m.ID,
		NativeUserID:       m.NativeUserID,
		FromTeamID:         src.ID,
		ToTeamID:           dst.ID,
		ExpectStatus:       domain.StatusActive,
		ExpectRole:         domain.RoleTeamMember,
		ExpectUpdatedAt:    m.UpdatedAt,
		NextRole:           domain.RoleTeamMember,
		NextSyntheticEmail: "dst-shell@x.com",
	})
	require.NoError(t, err)

	var activeShells int
	require.NoError(t, e.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM public.team_memberships tm
JOIN public.teams t ON t.id = tm.team_id
WHERE t.gatex_id = $1 AND tm.gatex_user_id = $2 AND tm.gateway_user_id IS NULL AND tm.deleted_at IS NULL`,
		dst.ID, u.ID).Scan(&activeShells))
	require.Zero(t, activeShells)
}
