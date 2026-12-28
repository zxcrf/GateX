//go:build integration

package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

func countMigrations(t *testing.T, e *testharness.DB) int {
	t.Helper()
	var n int
	require.NoError(t, e.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n))
	return n
}

func TestMigrationsApplyOnEmptyDatabaseAndRerunIsNoop(t *testing.T) {
	ctx := context.Background()
	db := testharness.NewEmpty(t)

	require.NoError(t, repository.ApplyMigrations(ctx, db.DB))
	first := countMigrations(t, db)
	require.Greater(t, first, 100)

	var applied bool
	require.NoError(t, db.QueryRow(`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE filename = 'gatex_0001_core.sql')`).Scan(&applied))
	require.True(t, applied, "gatex_0001_core.sql must be picked up by the embedded FS")

	require.NoError(t, repository.ApplyMigrations(ctx, db.DB), "re-run must be a no-op")
	require.Equal(t, first, countMigrations(t, db))

	for _, tbl := range []string{"gatex_users", "gatex_teams", "gatex_members", "gatex_team_groups", "gatex_balance_transfers"} {
		var reg *string
		require.NoError(t, db.QueryRow(`SELECT to_regclass($1)::text`, tbl).Scan(&reg))
		require.NotNil(t, reg, tbl)
	}
}

func TestMigratedCloneRerunIsNoop(t *testing.T) {
	e := newEnv(t)
	before := countMigrations(t, e.db)
	require.NoError(t, repository.ApplyMigrations(context.Background(), e.db.DB))
	require.Equal(t, before, countMigrations(t, e.db))
}

// GATEX-HOOK: River OSS 的 5 张表与 gatex_job_schedules 必须随 testharness 模板库一起克隆。
func TestRiverSchemaIsClonedIntoHarnessDatabases(t *testing.T) {
	db := testharness.New(t)

	for _, table := range []string{
		"river_job",
		"river_leader",
		"river_queue",
		"river_notification",
		"river_migration",
		"gatex_job_schedules",
	} {
		var reg *string
		require.NoError(t, db.QueryRow(`SELECT to_regclass($1)::text`, table).Scan(&reg))
		require.NotNilf(t, reg, "cloned test databases must contain %s", table)
	}

	var versions int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM river_migration`).Scan(&versions))
	require.Equal(t, 8, versions)
}

func pqCode(err error) string {
	var pe *pq.Error
	if errors.As(err, &pe) {
		return string(pe.Code)
	}
	return ""
}

func TestSecondRootRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.root()
	_, err := e.st.CreateRootTeam(ctx, "Another")
	require.ErrorIs(t, err, domain.ErrConflict)

	// Bypassing the store with a different code still hits the single-root index.
	_, err = e.db.ExecContext(ctx, `INSERT INTO gatex_teams (id, code, name, kind, path, depth) VALUES (999,'other','o','root','/999/',0)`)
	require.Equal(t, "23505", pqCode(err))
	var pe *pq.Error
	require.True(t, errors.As(err, &pe))
	require.Equal(t, "teams_single_root_uidx", pe.Constraint)
}

func TestRootCannotBeDisabledOrDeleted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	require.ErrorIs(t, e.st.SetTeamStatus(ctx, r.ID, domain.StatusDisabled), domain.ErrRootImmutable)
	require.ErrorIs(t, e.st.SoftDeleteTeam(ctx, r.ID), domain.ErrRootImmutable)
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_teams SET status='disabled' WHERE id=$1`, r.ID)
	require.Equal(t, "23514", pqCode(err))
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at=NOW() WHERE id=$1`, r.ID)
	require.Equal(t, "23514", pqCode(err))
}

func TestImmutableColumns(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	child := e.team(r.ID, "acme")
	u, m := e.human(child.ID, "a@x.com", domain.RoleTeamAdmin)
	other := e.team(r.ID, "beta")
	nat := e.nativeUser(ctx, "spare@x.com")
	u2, _ := e.human(other.ID, "b@x.com", domain.RoleTeamMember)

	stmts := []struct {
		name string
		q    string
		args []any
	}{
		{"team code", `UPDATE gatex_teams SET code='renamed' WHERE id=$1`, []any{child.ID}},
		{"team kind", `UPDATE gatex_teams SET kind='root', parent_id=NULL WHERE id=$1`, []any{child.ID}},
		{"member user", `UPDATE gatex_members SET gatex_user_id=$2 WHERE id=$1`, []any{m.ID, u2.ID}},
		{"member team", `UPDATE gatex_members SET team_id=$2 WHERE id=$1`, []any{m.ID, other.ID}},
		{"member native", `UPDATE gatex_members SET native_user_id=$2 WHERE id=$1`, []any{m.ID, nat}},
	}
	for _, s := range stmts {
		_, err := e.db.ExecContext(ctx, s.q, s.args...)
		require.Equal(t, "23001", pqCode(err), s.name)
	}
	require.NotZero(t, u.ID)

	// Mutable columns still update.
	require.NoError(t, e.st.RenameTeam(ctx, child.ID, "Acme Inc"))
	require.NoError(t, e.st.SetMemberRole(ctx, m.ID, domain.RoleTeamMember))
}

func TestDuplicateActiveCodeAndReuseAfterSoftDelete(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	_, err := e.st.CreateChildTeam(ctx, r.ID, "acme", "dup")
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, "teams_code_active_uidx", store.Constraint(err))

	_, err = e.st.CreateChildTeam(ctx, r.ID, "root", "x")
	require.ErrorIs(t, err, domain.ErrReservedTeamCode)
	_, err = e.st.CreateChildTeam(ctx, r.ID, "Bad Code", "x")
	require.ErrorIs(t, err, domain.ErrInvalidTeamCode)

	require.NoError(t, e.st.SoftDeleteTeam(ctx, a.ID))
	_, err = e.st.GetTeamByCode(ctx, "acme")
	require.ErrorIs(t, err, domain.ErrNotFound)
	b := e.team(r.ID, "acme")
	require.NotEqual(t, a.ID, b.ID)
	got, err := e.st.GetTeamByCode(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, b.ID, got.ID)
}

func TestNativeUserIDCannotBeReused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	_, m1 := e.human(a.ID, "a@x.com", domain.RoleTeamAdmin)
	u2, _ := e.human(b.ID, "b@x.com", domain.RoleTeamAdmin)

	err := e.st.WithTx(ctx, func(ctx context.Context) error {
		return e.st.CreateMember(ctx, &domain.Member{GatexUserID: u2.ID, TeamID: a.ID, Role: domain.RoleTeamMember, NativeUserID: m1.NativeUserID})
	})
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, "gatex_members_native_uidx", store.Constraint(err))

	// Same human twice in one team also conflicts.
	err = e.st.WithTx(ctx, func(ctx context.Context) error {
		return e.st.CreateMember(ctx, &domain.Member{GatexUserID: u2.ID, TeamID: b.ID, Role: domain.RoleTeamMember, NativeUserID: e.nativeUser(ctx, "dup@x.com")})
	})
	require.ErrorIs(t, err, domain.ErrConflict)
	require.Equal(t, "team_memberships_active_uidx", store.Constraint(err))
}

func TestUserWithoutTeamFailsAtCommit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.root()
	err := e.st.WithTx(ctx, func(ctx context.Context) error {
		return e.st.CreateUser(ctx, &domain.User{Email: "lonely@x.com", PasswordHash: "h"})
	})
	require.ErrorIs(t, err, domain.ErrNoTeam)
	_, err = e.st.GetUserByEmail(ctx, "lonely@x.com")
	require.ErrorIs(t, err, domain.ErrNotFound, "rolled back")
}

func TestRawRemovalOfLastMembershipFailsAtCommit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "a@x.com", domain.RoleTeamAdmin)
	m2 := e.addMember(b.ID, u, domain.RoleTeamMember)

	// Bypassing the store: the deferred trigger rejects dropping the last live membership.
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id = $1`, m1.ID)
	require.NoError(t, err)
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id = $1`, m2.ID)
	require.Equal(t, "23514", pqCode(err))
	require.Equal(t, "gatex_user_has_team", store.Constraint(err))
	require.ErrorIs(t, store.MapErr(err), domain.ErrNoTeam)

	// Disabled still counts as a team.
	got, err := e.st.GetMemberByIDRaw(ctx, m2.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, got.Status)
	require.NoError(t, e.st.SetMemberStatus(ctx, m2.ID, domain.StatusDisabled))
}

func TestRemoveMemberDisablesUserOnLastMembership(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "a@x.com", domain.RoleTeamAdmin)
	m2 := e.addMember(b.ID, u, domain.RoleTeamMember)

	disabled, err := e.st.RemoveMember(ctx, m1.ID)
	require.NoError(t, err)
	require.False(t, disabled)
	got, err := e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, got.Status)

	disabled, err = e.st.RemoveMember(ctx, m2.ID)
	require.NoError(t, err)
	require.True(t, disabled)
	got, err = e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.Nil(t, got.DeletedAt, "users are not soft-deleted when they lose their last team")

	_, err = e.st.RemoveMember(ctx, m2.ID)
	require.ErrorIs(t, err, domain.ErrInvalidState)

	// Enabling a user with no live membership fails at commit.
	require.ErrorIs(t, e.st.SetUserStatus(ctx, u.ID, domain.StatusActive), domain.ErrNoTeam)

	// Re-adding reactivates the old row and re-enables the user.
	require.NoError(t, e.st.ReactivateMember(ctx, m1.ID, domain.RoleTeamMember))
	got, err = e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, got.Status)
}

func TestDisabledTeamStillCountsAsLiveMembership(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	u, m := e.human(a.ID, "a@x.com", domain.RoleTeamAdmin)
	require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled))
	got, err := e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusActive, got.Status)
	// Invariant still satisfied: touching the user commits fine.
	require.NoError(t, e.st.SetUserStatus(ctx, u.ID, domain.StatusActive))
	// But the member cannot act: effective status is off.
	_, err = e.st.GetActiveScopeByNativeUserID(ctx, m.NativeUserID)
	require.ErrorIs(t, err, domain.ErrNotFound)
	// New members cannot be added to a disabled team.
	require.ErrorIs(t, e.st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: a.ID, Role: domain.RoleTeamMember}), domain.ErrTeamDisabled)
}

func TestCreateUserAndMemberInOneTx(t *testing.T) {
	e := newEnv(t)
	r := e.root()
	u, m := e.human(r.ID, "Bob@Example.com ", domain.RoleTeamAdmin)
	require.Equal(t, "bob@example.com", u.Email)
	got, err := e.st.GetUserByEmail(context.Background(), " BOB@example.com")
	require.NoError(t, err)
	require.Equal(t, u.ID, got.ID)
	require.Equal(t, u.ID, m.GatexUserID)
}

func TestRemoveMemberAndSoftDeleteUserInOneTx(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	u, m := e.human(a.ID, "a@x.com", domain.RoleTeamMember)

	require.NoError(t, e.st.WithTx(ctx, func(ctx context.Context) error {
		if _, err := e.st.RemoveMember(ctx, m.ID); err != nil {
			return err
		}
		return e.st.SoftDeleteUser(ctx, u.ID)
	}))
	_, err := e.st.GetUserByEmail(ctx, "a@x.com")
	require.ErrorIs(t, err, domain.ErrNotFound)

	// Email is free again for a new person.
	e.human(a.ID, "a@x.com", domain.RoleTeamMember)
}

func TestReactivateRemovedMemberReusesRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "a@x.com", domain.RoleTeamMember)
	e.addMember(b.ID, u, domain.RoleTeamMember)
	_, err := e.st.RemoveMember(ctx, m1.ID)
	require.NoError(t, err)

	require.ErrorIs(t, e.st.ReactivateMember(ctx, m1.ID+1000, domain.RoleTeamAdmin), domain.ErrNotFound)
	require.NoError(t, e.st.ReactivateMember(ctx, m1.ID, domain.RoleTeamAdmin))
	got, err := e.st.GetMemberByTeamUserRaw(ctx, a.ID, u.ID)
	require.NoError(t, err)
	require.Equal(t, m1.ID, got.ID)
	require.Equal(t, m1.NativeUserID, got.NativeUserID)
	require.Equal(t, domain.StatusActive, got.Status)
	require.Equal(t, domain.RoleTeamAdmin, got.Role)
	require.ErrorIs(t, e.st.ReactivateMember(ctx, m1.ID, domain.RoleTeamMember), domain.ErrInvalidState)
}
