//go:build integration

package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// N-1: the tree check also verifies the children of a changed row.
func TestTreeCheckCoversChildrenOfChangedRow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	tm := e.team(a.ID, "mid")
	c1 := e.team(tm.ID, "kid1")
	c2 := e.team(tm.ID, "kid2")

	// The reviewer's statement: re-parent + rewrite only the row itself.
	q := `UPDATE gatex_teams SET parent_id = $2, path = $3 || id || '/', depth = 2 WHERE id = $1`
	// The database carries the descendants along, soft-deleted ones too.
	require.NoError(t, e.st.SoftDeleteTeam(ctx, c1.ID))
	_, err := e.db.ExecContext(ctx, q, tm.ID, b.ID, b.Path)
	require.NoError(t, err)
	for _, c := range []int64{c1.ID, c2.ID} {
		got, err := e.st.GetTeamByIDRaw(ctx, c)
		require.NoError(t, err)
		require.Equal(t, domain.ChildPath(domain.ChildPath(b.Path, tm.ID), c), got.Path)
	}
	require.NoError(t, e.st.MoveTeam(ctx, tm.ID, a.ID))

	// A raw rewrite of the whole subtree in one statement is consistent and passes
	// (mid keeps depth 2: both parents sit at depth 1).
	_, err = e.db.ExecContext(ctx, `
UPDATE gatex_teams SET path = $2 || substr(path, length($3) + 1),
  parent_id = CASE WHEN id = $1 THEN $4 ELSE parent_id END
WHERE path LIKE $3 || '%'`, tm.ID, domain.ChildPath(b.Path, tm.ID), tm.Path, b.ID)
	require.NoError(t, err)
}

func TestMoveThreeLevelsThereAndBack(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	a1 := e.team(a.ID, "a1")
	a11 := e.team(a1.ID, "a11")
	dead := e.team(a11.ID, "dead")
	require.NoError(t, e.st.SoftDeleteTeam(ctx, dead.ID))
	b := e.team(r.ID, "beta")

	snapshot := func() map[int64]string {
		ts, err := e.st.ListSubtree(ctx, a.Path, true)
		require.NoError(t, err)
		out := map[int64]string{}
		for _, x := range ts {
			out[x.ID] = x.Path
		}
		return out
	}
	before := snapshot()
	require.NoError(t, e.st.MoveTeam(ctx, a.ID, b.ID))
	moved, err := e.st.ListSubtree(ctx, domain.ChildPath(b.Path, a.ID), true)
	require.NoError(t, err)
	require.Len(t, moved, 4)
	for _, x := range moved {
		require.Equal(t, domain.PathDepth(x.Path), x.Depth)
	}
	require.NoError(t, e.st.MoveTeam(ctx, a.ID, r.ID))
	require.Equal(t, before, snapshot())
}

// N-2 repro 1: REPEATABLE READ soft delete vs a member committed after the snapshot.
func TestRepeatableReadSoftDeleteCannotSlipPastNewMember(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u, _ := e.human(r.ID, "keeper@x.com", domain.RoleTeamAdmin)
	rr := &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	for i := 0; i < raceIterations; i++ {
		tm := e.team(r.ID, fmt.Sprintf("rr%d", i))
		nid := e.nativeUser(ctx, fmt.Sprintf("rr-%d-%d@x.com", i, seq.Add(1)))

		txA, err := e.db.BeginTx(ctx, rr)
		require.NoError(t, err)
		_, err = txA.ExecContext(ctx, `SELECT count(*) FROM gatex_teams`) // takes the snapshot
		require.NoError(t, err)

		require.NoError(t, e.st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: tm.ID, Role: domain.RoleTeamMember, NativeUserID: nid}))

		_, err = txA.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, tm.ID)
		if err == nil {
			err = txA.Commit()
		} else {
			_ = txA.Rollback()
		}
		require.Error(t, err, "iteration %d: stale-snapshot delete must not succeed", i)
		require.ErrorIs(t, store.MapErr(err), domain.ErrRetryable)
		got, gerr := e.st.GetTeamByIDRaw(ctx, tm.ID)
		require.NoError(t, gerr)
		require.Nil(t, got.DeletedAt)
	}
}

// N-2 repro 2: REPEATABLE READ soft delete of a parent vs a child committed after the snapshot.
func TestRepeatableReadParentDeleteCannotSlipPastNewChild(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	rr := &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	for i := 0; i < raceIterations; i++ {
		p := e.team(r.ID, fmt.Sprintf("par%d", i))

		txA, err := e.db.BeginTx(ctx, rr)
		require.NoError(t, err)
		_, err = txA.ExecContext(ctx, `SELECT count(*) FROM gatex_teams`)
		require.NoError(t, err)

		child := e.team(p.ID, fmt.Sprintf("kid%d", i))

		_, err = txA.ExecContext(ctx, `UPDATE gatex_teams SET deleted_at = now() WHERE id = $1`, p.ID)
		if err == nil {
			err = txA.Commit()
		} else {
			_ = txA.Rollback()
		}
		require.Error(t, err, "iteration %d: stale-snapshot delete must not succeed", i)
		require.ErrorIs(t, store.MapErr(err), domain.ErrRetryable)
		got, gerr := e.st.GetTeamByIDRaw(ctx, p.ID)
		require.NoError(t, gerr)
		require.Nil(t, got.DeletedAt)
		require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_teams WHERE id = $1 AND deleted_at IS NULL`, child.ID))
	}
}

// The trigger-side no-op updates must not change updated_at.
func TestTeamLookupTriggersLeaveUpdatedAtAlone(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	before, err := e.st.GetTeamByIDRaw(ctx, a.ID)
	require.NoError(t, err)
	e.human(a.ID, "u@x.com", domain.RoleTeamMember) // member insert trigger reads the team
	e.team(a.ID, "kid")                             // tree trigger reads the parent
	after, err := e.st.GetTeamByIDRaw(ctx, a.ID)
	require.NoError(t, err)
	require.True(t, after.UpdatedAt.Equal(before.UpdatedAt))
}

// N-3: real deadlock -> 40P01 -> ErrRetryable, and WithTxRetry recovers.
func lockUserRaw(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `SELECT id FROM gatex_users WHERE id = $1 FOR UPDATE`, id)
	return err
}

func TestDeadlockMapsToRetryable(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u1, _ := e.human(r.ID, "u1@x.com", domain.RoleTeamMember)
	u2, _ := e.human(r.ID, "u2@x.com", domain.RoleTeamMember)
	tx1, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	tx2, err := e.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, lockUserRaw(ctx, tx1, u1.ID))
	require.NoError(t, lockUserRaw(ctx, tx2, u2.ID))
	e1, e2 := both(
		func() error { return lockUserRaw(ctx, tx1, u2.ID) },
		func() error { return lockUserRaw(ctx, tx2, u1.ID) },
	)
	defer func() { _ = tx1.Rollback(); _ = tx2.Rollback() }()
	require.False(t, e1 == nil && e2 == nil, "one side must be aborted as the deadlock victim")
	for _, err := range []error{e1, e2} {
		if err != nil {
			require.Equal(t, "40P01", pqCode(err))
			require.ErrorIs(t, store.MapErr(err), domain.ErrRetryable)
		}
	}
}

func TestWithTxRetryRecoversFromDeadlock(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u1, _ := e.human(r.ID, "u1@x.com", domain.RoleTeamMember)
	u2, _ := e.human(r.ID, "u2@x.com", domain.RoleTeamMember)
	lock := func(ctx context.Context, id int64) error {
		rows, err := dbent.TxFromContext(ctx).Client().QueryContext(ctx, `SELECT id FROM gatex_users WHERE id = $1 FOR UPDATE`, id)
		if err != nil {
			return store.MapErr(err)
		}
		return rows.Close()
	}
	order := func(first, second int64) func() error {
		return func() error {
			return e.st.WithTxRetry(ctx, 6, func(ctx context.Context) error {
				if err := lock(ctx, first); err != nil {
					return err
				}
				time.Sleep(150 * time.Millisecond) // let the other side take its first lock
				return lock(ctx, second)
			})
		}
	}
	e1, e2 := both(order(u1.ID, u2.ID), order(u2.ID, u1.ID))
	require.NoError(t, e1)
	require.NoError(t, e2)
}

func TestWithTxRetryJoinsOuterTransactionWithoutRetrying(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	e.root()
	client := dbentClient(e)
	etx, err := client.Tx(bg)
	require.NoError(t, err)
	defer func() { _ = etx.Rollback() }()
	calls := 0
	err = e.st.WithTxRetry(dbent.NewTxContext(bg, etx), 5, func(context.Context) error {
		calls++
		return domain.ErrRetryable
	})
	require.ErrorIs(t, err, domain.ErrRetryable)
	require.Equal(t, 1, calls)
}

func TestListNativeUserIDsByTeam(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	kid := e.team(a.ID, "kid")
	u1, act := e.human(a.ID, "act@x.com", domain.RoleTeamMember)
	_, dis := e.human(a.ID, "dis@x.com", domain.RoleTeamMember)
	_, rem := e.human(a.ID, "rem@x.com", domain.RoleTeamMember)
	_, del := e.human(a.ID, "del@x.com", domain.RoleTeamMember)
	_, other := e.human(kid.ID, "kid@x.com", domain.RoleTeamMember)
	e.addMember(r.ID, u1, domain.RoleTeamMember) // same human elsewhere: separate native row
	require.NoError(t, e.st.SetMemberStatus(ctx, dis.ID, domain.StatusDisabled))
	_, err := e.st.RemoveMember(ctx, rem.ID)
	require.NoError(t, err)
	_, err = e.st.RemoveMember(ctx, del.ID)
	require.NoError(t, err)
	require.NoError(t, e.st.MarkMemberDeleted(ctx, del.ID))

	got, err := e.st.ListNativeUserIDsByTeam(ctx, a.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{act.NativeUserID, dis.NativeUserID, rem.NativeUserID, del.NativeUserID}, got)
	require.NotContains(t, got, other.NativeUserID, "descendant teams are not included")
	got, err = e.st.ListNativeUserIDsByTeam(ctx, 987654)
	require.NoError(t, err)
	require.Empty(t, got)
}
