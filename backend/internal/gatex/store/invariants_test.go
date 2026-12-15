//go:build integration

package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
)

const raceIterations = 30

// both runs a and b concurrently, released by one barrier.
func both(a, b func() error) (error, error) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	var ea, eb error
	wg.Add(2)
	go func() { defer wg.Done(); <-start; ea = a() }()
	go func() { defer wg.Done(); <-start; eb = b() }()
	close(start)
	wg.Wait()
	return ea, eb
}

func (e *env) liveCount(userID int64) int {
	return e.count(`SELECT COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE m.gatex_user_id = $1 AND m.deleted_at IS NULL AND m.status <> 'removed' AND t.deleted_at IS NULL`, userID)
}

func (e *env) userStatus(userID int64) string {
	var s string
	require.NoError(e.t, e.db.QueryRow(`SELECT status FROM gatex_users WHERE id = $1`, userID).Scan(&s))
	return s
}

// B-1: write skew between two sessions removing a user's last two memberships.
func TestRaceRawRemovalOfLastTwoMembershipsNeverLeavesZero(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	rejected := 0
	for i := 0; i < raceIterations; i++ {
		u, m1 := e.human(a.ID, fmt.Sprintf("race%d@x.com", i), domain.RoleTeamMember)
		m2 := e.addMember(b.ID, u, domain.RoleTeamMember)
		tx1, err := e.db.BeginTx(ctx, nil)
		require.NoError(t, err)
		tx2, err := e.db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx1.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id=$1`, m1.ID)
		require.NoError(t, err)
		_, err = tx2.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id=$1`, m2.ID)
		require.NoError(t, err)
		e1, e2 := both(tx1.Commit, tx2.Commit)
		require.False(t, e1 != nil && e2 != nil, "at least one commit must win: %v / %v", e1, e2)
		require.False(t, e1 == nil && e2 == nil, "both commits succeeded: write skew (iteration %d)", i)
		for _, err := range []error{e1, e2} {
			if err != nil {
				require.ErrorIs(t, store.MapErr(err), domain.ErrNoTeam)
				rejected++
			}
		}
		require.Equal(t, 1, e.liveCount(u.ID))
	}
	require.Equal(t, raceIterations, rejected)
}

func TestRaceRemoveMemberKeepsInvariant(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	for i := 0; i < raceIterations; i++ {
		u, m1 := e.human(a.ID, fmt.Sprintf("race%d@x.com", i), domain.RoleTeamMember)
		m2 := e.addMember(b.ID, u, domain.RoleTeamMember)
		var d1, d2 bool
		e1, e2 := both(
			func() (err error) { d1, err = e.st.RemoveMember(ctx, m1.ID); return },
			func() (err error) { d2, err = e.st.RemoveMember(ctx, m2.ID); return },
		)
		require.NoError(t, e1)
		require.NoError(t, e2)
		require.NotEqual(t, d1, d2, "exactly one remover disables the user")
		require.Zero(t, e.liveCount(u.ID))
		require.Equal(t, domain.StatusDisabled, e.userStatus(u.ID), "never active with zero live memberships")
	}
}

func TestRepeatableReadConflictIsRetryable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "rr@x.com", domain.RoleTeamMember)
	m2 := e.addMember(b.ID, u, domain.RoleTeamMember)
	opts := &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	tx1, err := e.db.BeginTx(ctx, opts)
	require.NoError(t, err)
	tx2, err := e.db.BeginTx(ctx, opts)
	require.NoError(t, err)
	_, err = tx1.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id=$1`, m1.ID)
	require.NoError(t, err)
	_, err = tx2.ExecContext(ctx, `UPDATE gatex_members SET status='removed' WHERE id=$1`, m2.ID)
	require.NoError(t, err)
	e1, e2 := both(tx1.Commit, tx2.Commit)
	require.False(t, e1 == nil && e2 == nil, "write skew under REPEATABLE READ")
	for _, err := range []error{e1, e2} {
		if err != nil {
			require.ErrorIs(t, store.MapErr(err), domain.ErrRetryable)
		}
	}
	require.Equal(t, 1, e.liveCount(u.ID))
}

// B-2 (1): plain UPDATE of deleted_at.
func TestTeamSoftDeleteGuardedInDatabase(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	a1 := e.team(a.ID, "a1")
	_, m := e.human(a1.ID, "u@x.com", domain.RoleTeamMember)

	_, err := e.db.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, a1.ID)
	require.Equal(t, "gatex_team_has_live_members", store.Constraint(err))
	require.ErrorIs(t, store.MapErr(err), domain.ErrHasMembers)
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, a.ID)
	require.Equal(t, "gatex_team_has_children", store.Constraint(err))
	require.ErrorIs(t, store.MapErr(err), domain.ErrHasChildren)

	_, err = e.st.RemoveMember(ctx, m.ID)
	require.NoError(t, err)
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, a1.ID)
	require.NoError(t, err)
}

// B-2 (2): SoftDeleteTeam vs concurrent CreateMember.
func TestRaceSoftDeleteTeamVsCreateMember(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u, _ := e.human(r.ID, "keeper@x.com", domain.RoleTeamAdmin)
	deleted, created := 0, 0
	for i := 0; i < raceIterations; i++ {
		tm := e.team(r.ID, fmt.Sprintf("race%d", i))
		nid := e.nativeUser(ctx, fmt.Sprintf("race-%d-%d@x.com", i, seq.Add(1)))
		e1, e2 := both(
			func() error { return e.st.SoftDeleteTeam(ctx, tm.ID) },
			func() error {
				return e.st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: tm.ID, Role: domain.RoleTeamMember, NativeUserID: nid})
			},
		)
		live := e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1 AND deleted_at IS NULL AND status <> 'removed'`, tm.ID)
		got, err := e.st.GetTeamByIDRaw(ctx, tm.ID)
		require.NoError(t, err)
		require.False(t, got.DeletedAt != nil && live > 0, "soft-deleted team has a live member (iteration %d: %v / %v)", i, e1, e2)
		if e1 == nil {
			deleted++
			require.ErrorIs(t, e2, domain.ErrTeamDeleted)
		} else {
			created++
			require.ErrorIs(t, e1, domain.ErrHasMembers)
			require.NoError(t, e2)
		}
	}
	t.Logf("delete won %d, create won %d", deleted, created)
}

// B-2 (3) and (4).
func TestMemberNotAllowedInDeletedTeam(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	m2 := e.addMember(b.ID, u, domain.RoleTeamMember)

	_, err := e.st.RemoveMember(ctx, m.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.SoftDeleteTeam(ctx, a.ID))

	// (3) CreateMember into a deleted team, through the store and around it.
	nat := e.nativeUser(ctx, "extra@x.com")
	require.ErrorIs(t, e.st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: a.ID, Role: domain.RoleTeamMember, NativeUserID: nat}), domain.ErrTeamDeleted)
	_, err = e.db.ExecContext(ctx, `INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) VALUES ($1,$2,'team_member',$3)`, u.ID, a.ID, nat)
	require.Equal(t, "gatex_member_team_live", store.Constraint(err))
	require.ErrorIs(t, store.MapErr(err), domain.ErrTeamDeleted)

	// (4) ReactivateMember into a deleted team, through the store and around it.
	require.ErrorIs(t, e.st.ReactivateMember(ctx, m.ID, domain.RoleTeamMember), domain.ErrTeamDeleted)
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_members SET status='active' WHERE id = $1`, m.ID)
	require.Equal(t, "gatex_member_team_live", store.Constraint(err))

	// Plain deletion of the user's only effective team is caught at commit too.
	_, err = e.st.RemoveMember(ctx, m2.ID)
	require.NoError(t, err)
	got, err := e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, got.Status)
}

func TestUserWithOnlyDeletedTeamMembershipFailsAtCommit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	u, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	// A removed member in a deleted team never counts as live, even if forced
	// back to non-removed in the same tx as a team un-delete attempt; here we
	// just assert the team cannot be soft-deleted from under the user.
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, a.ID)
	require.ErrorIs(t, store.MapErr(err), domain.ErrHasMembers)
	require.Equal(t, 1, e.liveCount(u.ID))
	require.NotZero(t, m.ID)
}

// M-1.
func TestMigrationFailsFastBehindOpenUsersTransaction(t *testing.T) {
	sqlText, err := migrations.FS.ReadFile("gatex_0001_core.sql")
	require.NoError(t, err)
	var first string
	for _, line := range strings.Split(string(sqlText), "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "--") {
			first = l
			break
		}
	}
	require.Equal(t, "SET LOCAL lock_timeout = '5s';", first)

	e := newEnv(t)
	ctx := context.Background()
	// Simulate a pre-GateX database: drop GateX objects and the migration record.
	_, err = e.db.ExecContext(ctx, `DROP TABLE gatex_balance_transfers, gatex_team_groups, team_memberships, teams, users CASCADE;
ALTER TABLE gatex_gateway_users RENAME TO users;
DELETE FROM schema_migrations WHERE filename = 'gatex_0001_core.sql'`)
	require.NoError(t, err)

	blocker, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = blocker.Rollback() }()
	_, err = blocker.ExecContext(ctx, `INSERT INTO users (email, password_hash) VALUES ('blocker@x.com','x')`)
	require.NoError(t, err)

	start := time.Now()
	err = repository.ApplyMigrations(ctx, e.db.DB)
	require.Error(t, err)
	require.Contains(t, err.Error(), "lock timeout")
	require.Equal(t, "55P03", pqCode(err))
	require.Less(t, time.Since(start), 20*time.Second)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM schema_migrations WHERE filename = 'gatex_0001_core.sql'`))
	require.NoError(t, blocker.Rollback())
	// Nothing was left behind: the same file applies once the blocker is gone.
	_, err = e.db.ExecContext(ctx, string(sqlText))
	require.NoError(t, err)
}

// M-2.
func TestTreeConsistencyEnforcedInDatabase(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	a1 := e.team(a.ID, "a1")

	cases := []struct {
		name, q string
		args    []any
	}{
		{"leading zero", `UPDATE gatex_teams SET path = '/1/0' || $1::text || '/' WHERE id = $1`, []any{a.ID}},
		{"zero segment", `UPDATE gatex_teams SET path = '/0/' WHERE id = $1`, []any{a.ID}},
		{"path not ending in own id", `UPDATE gatex_teams SET path = '/1/999/' WHERE id = $1`, []any{a.ID}},
		{"depth mismatch", `UPDATE gatex_teams SET depth = 5 WHERE id = $1`, []any{a.ID}},
		{"depth over 8", `UPDATE gatex_teams SET depth = 9, path = '/1/2/3/4/5/6/7/8/9/' || id || '/' WHERE id = $1`, []any{a.ID}},
		{"business at depth 0", `UPDATE gatex_teams SET depth = 0, path = '/' || id || '/' WHERE id = $1`, []any{a.ID}},
	}
	for _, c := range cases {
		_, err := e.db.ExecContext(ctx, c.q, c.args...)
		require.Equal(t, "23514", pqCode(err), c.name)
	}

	// Cross-row: re-parenting without rewriting the path (as AIStack does) rewrites it.
	_, err := e.db.ExecContext(ctx, `UPDATE gatex_teams SET parent_id = $2 WHERE id = $1`, a1.ID, b.ID)
	require.NoError(t, err)
	moved, err := e.st.GetTeamByIDRaw(ctx, a1.ID)
	require.NoError(t, err)
	require.Equal(t, domain.ChildPath(b.Path, a1.ID), moved.Path)
	require.NoError(t, e.st.MoveTeam(ctx, a1.ID, a.ID))
	// Wrong depth for the parent, with a path that is self-consistent.
	_, err = e.db.ExecContext(ctx, `UPDATE gatex_teams SET path = '/1/' || id || '/', depth = 1 WHERE id = $1`, a1.ID)
	require.Equal(t, "gatex_teams_path_consistent", store.Constraint(err))
	// A live child cannot hang under a soft-deleted parent.
	require.NoError(t, e.st.SoftDeleteTeam(ctx, b.ID))
	_, err = e.db.ExecContext(ctx, `INSERT INTO gatex_teams (id, code, name, parent_id, kind, path, depth)
VALUES (nextval('teams_gatex_id_seq'), 'orphan', 'o', $1, 'business', $2 || currval('teams_gatex_id_seq') || '/', 2)`, b.ID, b.Path)
	require.Equal(t, "gatex_team_parent_live", store.Constraint(err))

	// Moves still work (one statement, deferred cross-row check).
	require.NoError(t, e.st.MoveTeam(ctx, a1.ID, r.ID))
	got, err := e.st.GetTeamByIDRaw(ctx, a1.ID)
	require.NoError(t, err)
	require.Equal(t, 1, got.Depth)
}

func TestMoveIgnoresSoftDeletedDescendantsForDepthLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	top := e.team(r.ID, "top")
	deep := chain(t, e, top.ID, 5, "x") // depths 2..6
	for i := len(deep) - 1; i >= 0; i-- {
		require.NoError(t, e.st.SoftDeleteTeam(ctx, deep[i].ID))
	}
	target := chain(t, e, r.ID, 6, "t") // depths 1..6
	// top (+ deleted chain 5 deep) under depth-6 parent would put deleted rows at depth 12.
	require.NoError(t, e.st.MoveTeam(ctx, top.ID, target[5].ID))
	got, err := e.st.GetTeamByIDRaw(ctx, deep[4].ID)
	require.NoError(t, err)
	require.Equal(t, 12, got.Depth)
	require.NotNil(t, got.DeletedAt)
}

// M-3, M-4.
func TestGroupsDeletedAndLockedReplace(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	var g [4]int64
	for i := range g {
		require.NoError(t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ($1) RETURNING id`, uniq("grp")).Scan(&g[i]))
	}
	require.NoError(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[0], g[1]}, nil))
	_, err := e.db.ExecContext(ctx, `UPDATE groups SET deleted_at = NOW() WHERE id = $1`, g[1])
	require.NoError(t, err)
	got, err := e.st.ListTeamGroups(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, g[0], got[0].GroupID)

	err = e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[0], g[1], 555555}, nil)
	require.ErrorIs(t, err, domain.ErrInvalidGroups)
	var ge *domain.GroupsError
	require.True(t, errors.As(err, &ge))
	require.Equal(t, []int64{g[1], 555555}, ge.IDs)

	// Replacing with a clean set drops the stale deleted-group row too.
	require.NoError(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[0]}, nil))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_team_groups WHERE team_id = $1`, a.ID))

	require.NoError(t, e.st.SoftDeleteTeam(ctx, a.ID))
	require.ErrorIs(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[0]}, nil), domain.ErrTeamDeleted)
	require.ErrorIs(t, e.st.ReplaceTeamGroups(ctx, 777777, nil, nil), domain.ErrNotFound)
}

func TestRaceReplaceTeamGroupsNoLostUpdate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	var g [3]int64
	for i := range g {
		require.NoError(t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ($1) RETURNING id`, uniq("grp")).Scan(&g[i]))
	}
	for i := 0; i < raceIterations; i++ {
		e1, e2 := both(
			func() error { return e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[0], g[1]}, nil) },
			func() error { return e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g[2]}, nil) },
		)
		require.NoError(t, e1)
		require.NoError(t, e2)
		got, err := e.st.ListTeamGroups(ctx, a.ID)
		require.NoError(t, err)
		var gs []int64
		for _, x := range got {
			gs = append(gs, x.GroupID)
		}
		if len(gs) == 1 {
			require.Equal(t, []int64{g[2]}, gs, "iteration %d", i)
		} else {
			require.Equal(t, []int64{g[0], g[1]}, gs, "iteration %d: no union of the two writes", i)
		}
	}
}

// M-5.
func TestSetMemberStatusCannotBypassRemoveAndReactivate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	u, m1 := e.human(a.ID, "u@x.com", domain.RoleTeamMember)
	e.addMember(b.ID, u, domain.RoleTeamMember)
	require.ErrorIs(t, e.st.SetMemberStatus(ctx, m1.ID, domain.StatusRemoved), domain.ErrInvalidState)
	_, err := e.st.RemoveMember(ctx, m1.ID)
	require.NoError(t, err)
	require.ErrorIs(t, e.st.SetMemberStatus(ctx, m1.ID, domain.StatusActive), domain.ErrInvalidState)
	require.ErrorIs(t, e.st.SetMemberStatus(ctx, m1.ID, domain.StatusDisabled), domain.ErrInvalidState)
}

// M-6: the real upstream user repository inside Store.WithTx.
func TestUpstreamUserRepositoryJoinsStoreTransaction(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB)))
	repo := repository.NewUserRepository(client, e.db.DB)

	build := func(ctx context.Context, tag string) (nativeID int64, gatexID int64, err error) {
		native := &service.User{Email: "up-" + tag + "@x.com", PasswordHash: "h", Role: service.RoleUser, Status: service.StatusActive, Concurrency: 1}
		if err = repo.Create(ctx, native); err != nil {
			return
		}
		if _, err = repo.AdjustBalance(ctx, native.ID, 5); err != nil {
			return
		}
		gu := &domain.User{Email: tag + "@x.com", PasswordHash: "h"}
		if err = e.st.CreateUser(ctx, gu); err != nil {
			return
		}
		err = e.st.CreateMember(ctx, &domain.Member{GatexUserID: gu.ID, TeamID: a.ID, Role: domain.RoleTeamMember, NativeUserID: native.ID})
		return native.ID, gu.ID, err
	}

	// Rollback: a failure after both writes removes the upstream row, the
	// balance and every GateX row.
	boom := errors.New("boom")
	var nid, gid int64
	err := e.st.WithTx(bg, func(ctx context.Context) error {
		var err error
		if nid, gid, err = build(ctx, "rolledback"); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.NotZero(t, nid)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1`, nid))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1`, gid))
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_members WHERE native_user_id = $1`, nid))

	// Commit: everything lands together, including the balance adjustment.
	err = e.st.WithTx(bg, func(ctx context.Context) error {
		var err error
		nid, gid, err = build(ctx, "committed")
		return err
	})
	require.NoError(t, err)
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND balance = 5`, nid))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE native_user_id = $1 AND gatex_user_id = $2`, nid, gid))
}

func TestOuterTransactionOwnerCanMapCommitError(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	e.root()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB)))
	tx, err := client.Tx(bg)
	require.NoError(t, err)
	ctx := dbent.NewTxContext(bg, tx)
	require.NoError(t, e.st.CreateUser(ctx, &domain.User{Email: "lonely@x.com", PasswordHash: "h"}))
	err = tx.Commit()
	require.ErrorIs(t, store.MapErr(err), domain.ErrNoTeam)
}

// Minor 1.
func TestTruncateAndRootDeleteRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	for _, tbl := range []string{"users", "teams", "team_memberships", "gatex_team_groups", "gatex_balance_transfers"} {
		_, err := e.db.ExecContext(ctx, `TRUNCATE `+tbl+` CASCADE`)
		require.Equal(t, "23001", pqCode(err), tbl)
	}
	_, err := e.db.ExecContext(ctx, `DELETE FROM gatex_teams WHERE id = $1`, r.ID)
	require.Equal(t, "23001", pqCode(err))
	require.ErrorIs(t, store.MapErr(err), domain.ErrImmutable)
}

// Minor 4: every negative case of the auth-safe getters.
func TestActiveScopeNegativeCases(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(a.ID, "beta")
	spare := e.team(r.ID, "spare")

	good, gm := e.human(b.ID, "good@x.com", domain.RoleTeamAdmin)
	d, err := e.st.GetActiveScopeByNativeUserID(ctx, gm.NativeUserID)
	require.NoError(t, err)
	require.Equal(t, gm.ID, d.ID)
	require.Equal(t, b.ID, d.Team.ID)
	require.Equal(t, good.Email, d.User.Email)
	live, err := e.st.ListLiveMembershipsByUser(ctx, good.ID)
	require.NoError(t, err)
	require.Len(t, live, 1)

	// Each case gets its own person (with a second, healthy membership in spare
	// so the has-team invariant allows the mutation) and one broken condition.
	cases := []struct {
		name   string
		break_ func(u *domain.User, m *domain.Member)
	}{
		{"member disabled", func(_ *domain.User, m *domain.Member) {
			require.NoError(t, e.st.SetMemberStatus(ctx, m.ID, domain.StatusDisabled))
		}},
		{"member removed", func(_ *domain.User, m *domain.Member) {
			_, err := e.st.RemoveMember(ctx, m.ID)
			require.NoError(t, err)
		}},
		{"member soft-deleted", func(_ *domain.User, m *domain.Member) {
			_, err := e.db.ExecContext(ctx, `UPDATE gatex_members SET deleted_at = NOW() WHERE id = $1`, m.ID)
			require.NoError(t, err)
		}},
		{"gatex user disabled", func(u *domain.User, _ *domain.Member) {
			require.NoError(t, e.st.SetUserStatus(ctx, u.ID, domain.StatusDisabled))
		}},
		{"gatex user soft-deleted", func(u *domain.User, _ *domain.Member) {
			require.NoError(t, e.st.SoftDeleteUser(ctx, u.ID))
		}},
		{"upstream row disabled", func(_ *domain.User, m *domain.Member) {
			_, err := e.db.ExecContext(ctx, `UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, m.NativeUserID)
			require.NoError(t, err)
		}},
		{"upstream row soft-deleted", func(_ *domain.User, m *domain.Member) {
			_, err := e.db.ExecContext(ctx, `UPDATE gatex_gateway_users SET deleted_at = NOW() WHERE id = $1`, m.NativeUserID)
			require.NoError(t, err)
		}},
		{"team disabled", nil},
		{"ancestor disabled", nil},
	}
	for i, c := range cases {
		u, m := e.human(b.ID, fmt.Sprintf("neg%d@x.com", i), domain.RoleTeamMember)
		e.addMember(spare.ID, u, domain.RoleTeamMember)
		_, err := e.st.GetActiveScopeByNativeUserID(ctx, m.NativeUserID)
		require.NoError(t, err, c.name+" (baseline)")
		switch c.name {
		case "team disabled":
			require.NoError(t, e.st.SetTeamStatus(ctx, b.ID, domain.StatusDisabled))
		case "ancestor disabled":
			require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled))
		default:
			c.break_(u, m)
		}
		_, err = e.st.GetActiveScopeByNativeUserID(ctx, m.NativeUserID)
		require.ErrorIs(t, err, domain.ErrNotFound, c.name)
		ms, err := e.st.ListLiveMembershipsByUser(ctx, u.ID)
		require.NoError(t, err)
		for _, x := range ms {
			require.NotEqual(t, m.ID, x.ID, c.name+": broken membership must not be listed")
		}
		if c.name == "team disabled" || c.name == "ancestor disabled" {
			// restore for the following cases
			require.NoError(t, e.st.SetTeamStatus(ctx, b.ID, domain.StatusActive))
			require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusActive))
		}
	}

	// Deleted team: a member row of a soft-deleted team is never resolvable.
	gone := e.team(r.ID, "gone")
	u, m := e.human(gone.ID, "tdel@x.com", domain.RoleTeamMember)
	e.addMember(b.ID, u, domain.RoleTeamMember)
	_, err = e.st.RemoveMember(ctx, m.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.SoftDeleteTeam(ctx, gone.ID))
	_, err = e.st.GetActiveScopeByNativeUserID(ctx, m.NativeUserID)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.st.GetActiveScopeByNativeUserID(ctx, 987654321)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

// Minor 5.
func TestStatusFilters(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	_, act := e.human(a.ID, "act@x.com", domain.RoleTeamMember)
	_, dis := e.human(a.ID, "dis@x.com", domain.RoleTeamMember)
	u3, rem := e.human(a.ID, "rem@x.com", domain.RoleTeamMember)
	e.addMember(b.ID, u3, domain.RoleTeamMember)
	require.NoError(t, e.st.SetMemberStatus(ctx, dis.ID, domain.StatusDisabled))
	_, err := e.st.RemoveMember(ctx, rem.ID)
	require.NoError(t, err)

	idsOf := func(f store.StatusFilter) []int64 {
		got, _, err := e.st.ListMembersByTeam(ctx, a.ID, f, store.Page{})
		require.NoError(t, err)
		var out []int64
		for _, d := range got {
			out = append(out, d.ID)
		}
		return out
	}
	require.Equal(t, []int64{act.ID, dis.ID}, idsOf(store.NonRemoved))
	require.Equal(t, []int64{act.ID, dis.ID}, idsOf(store.StatusFilter{}), "zero value is NonRemoved")
	require.Equal(t, []int64{act.ID, dis.ID, rem.ID}, idsOf(store.AllStatuses))
	require.Equal(t, []int64{act.ID}, idsOf(store.ActiveOnly))
	require.Equal(t, []int64{rem.ID}, idsOf(store.OnlyStatus(domain.StatusRemoved)))
	require.Equal(t, []int64{dis.ID}, idsOf(store.OnlyStatus(domain.StatusDisabled)))
	require.Empty(t, idsOf(store.OnlyStatus("bogus")))
}

// Minor 12.
func TestEffectiveListingIteratorAndCounts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(a.ID, "beta")
	_, m1 := e.human(b.ID, "m1@x.com", domain.RoleTeamMember)
	u2, m2 := e.human(b.ID, "m2@x.com", domain.RoleTeamMember)
	_, m3 := e.human(b.ID, "m3@x.com", domain.RoleTeamMember)
	e.human(a.ID, "m4@x.com", domain.RoleTeamAdmin)
	require.NoError(t, e.st.SetMemberStatus(ctx, m2.ID, domain.StatusDisabled))
	require.NoError(t, e.st.SetUserStatus(ctx, u2.ID, domain.StatusDisabled))
	var err error

	byID := func(scope string) map[int64]bool {
		got, total, err := e.st.ListMembersByScopeEffective(ctx, scope, store.AllStatuses, store.Page{})
		require.NoError(t, err)
		require.Equal(t, len(got), total)
		out := map[int64]bool{}
		for _, x := range got {
			out[x.ID] = x.Effective
		}
		return out
	}
	eff := byID(a.Path)
	require.Len(t, eff, 4)
	require.True(t, eff[m1.ID])
	require.False(t, eff[m2.ID])
	require.True(t, eff[m3.ID])

	// An ancestor going inactive switches the whole subtree off.
	require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusDisabled))
	eff = byID(b.Path)
	require.Len(t, eff, 3)
	for id, on := range eff {
		require.False(t, on, id)
	}
	require.NoError(t, e.st.SetTeamStatus(ctx, a.ID, domain.StatusActive))

	// Unpaged keyset iterator over live members of a team, in id order.
	for i := 0; i < 5; i++ {
		e.human(b.ID, fmt.Sprintf("bulk%d@x.com", i), domain.RoleTeamMember)
	}
	var seen []int64
	batches := 0
	require.NoError(t, e.st.IterLiveMembersByTeam(ctx, b.ID, 3, func(ms []domain.Member) error {
		batches++
		require.LessOrEqual(t, len(ms), 3)
		for _, m := range ms {
			seen = append(seen, m.ID)
		}
		return nil
	}))
	require.Equal(t, 8, len(seen))
	require.Equal(t, 3, batches)
	require.IsIncreasing(t, seen)
	stop := errors.New("stop")
	require.ErrorIs(t, e.st.IterLiveMembersByTeam(ctx, b.ID, 3, func([]domain.Member) error { return stop }), stop)

	counts, err := e.st.CountMembersByStatus(ctx, b.ID)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"active": 7, "disabled": 1, "removed": 0}, counts)
	_, err = e.st.RemoveMember(ctx, m3.ID)
	require.NoError(t, err)
	counts, err = e.st.CountMembersByStatusInScope(ctx, a.Path)
	require.NoError(t, err)
	require.Equal(t, map[string]int{"active": 7, "disabled": 1, "removed": 1}, counts)
}

// Minor 6, 8, 9.
func TestTransferFiltersAndValidation(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	_, m1 := e.human(a.ID, "m1@x.com", domain.RoleTeamAdmin)
	_, m2 := e.human(a.ID, "m2@x.com", domain.RoleTeamMember)
	mk := func(from, to *int64, amt float64) *domain.BalanceTransfer {
		tr := &domain.BalanceTransfer{FromNativeUserID: from, ToNativeUserID: to, Amount: amt, Kind: domain.TransferKindTransfer}
		require.NoError(t, e.st.InsertBalanceTransfer(ctx, tr))
		return tr
	}
	t1 := mk(&m1.NativeUserID, &m2.NativeUserID, 1)
	time.Sleep(20 * time.Millisecond)
	t2 := mk(&m2.NativeUserID, &m1.NativeUserID, 2)

	got, total, err := e.st.ListBalanceTransfersByMember(ctx, m2.NativeUserID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, got, 2)
	from := t2.CreatedAt
	got, total, err = e.st.ListBalanceTransfersByScope(ctx, a.Path, store.TransferFilter{From: &from}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, t2.ID, got[0].ID)
	to := t2.CreatedAt
	got, _, err = e.st.ListBalanceTransfersByScope(ctx, a.Path, store.TransferFilter{To: &to}, store.Page{})
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, t1.ID, got[0].ID)
	got, total, err = e.st.ListBalanceTransfersByMember(ctx, 99999999, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Zero(t, total)
	require.Empty(t, got)

	for _, amt := range []float64{0, -1, 1e9 + 1, 1.123456789} {
		require.ErrorIs(t, e.st.InsertBalanceTransfer(ctx, &domain.BalanceTransfer{Amount: amt, Kind: domain.TransferKindMint}), domain.ErrInvalidAmount, amt)
	}
	require.ErrorIs(t, e.st.InsertBalanceTransfer(ctx, &domain.BalanceTransfer{Amount: 1, Kind: "gift"}), domain.ErrInvalidKind)

	long := strings.Repeat("x", 101)
	_, err = e.st.CreateChildTeam(ctx, r.ID, "longname", long)
	require.ErrorIs(t, err, domain.ErrInvalidName)
	_, err = e.st.CreateChildTeam(ctx, r.ID, "blankname", "   ")
	require.ErrorIs(t, err, domain.ErrInvalidName)
	require.ErrorIs(t, e.st.RenameTeam(ctx, a.ID, ""), domain.ErrInvalidName)
	require.ErrorIs(t, e.st.CreateUser(ctx, &domain.User{Email: "d@x.com", PasswordHash: "h", DisplayName: long}), domain.ErrInvalidName)
	require.ErrorIs(t, e.st.SetUserDisplayName(ctx, 1, long), domain.ErrInvalidName)
	require.ErrorIs(t, e.st.CreateUser(ctx, &domain.User{Email: "zero\u200bwidth@x.com", PasswordHash: "h"}), domain.ErrInvalidEmail)
}
