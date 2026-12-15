//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.db.QueryRow(q, args...).Scan(&n))
	return n
}

func TestStoreJoinsEntTransactionFromContext(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	r := e.root()
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB)))

	run := func(commit bool) {
		tx, err := client.Tx(bg)
		require.NoError(t, err)
		ctx := dbent.NewTxContext(bg, tx)

		// Upstream-style Ent write and GateX writes share the same transaction.
		nu, err := tx.Client().User.Create().SetEmail("ent-" + uniq("u") + "@x.com").SetPasswordHash("x").Save(ctx)
		require.NoError(t, err)
		team, err := e.st.CreateChildTeam(ctx, r.ID, uniq("tx"), "tx")
		require.NoError(t, err)
		u := &domain.User{Email: uniq("tx") + "@x.com", PasswordHash: "h"}
		require.NoError(t, e.st.CreateUser(ctx, u))
		require.NoError(t, e.st.CreateMember(ctx, &domain.Member{GatexUserID: u.ID, TeamID: team.ID, Role: domain.RoleTeamAdmin, NativeUserID: int64(nu.ID)}))

		// Nested WithTx joins; it must not commit on its own.
		require.NoError(t, e.st.WithTx(ctx, func(ctx context.Context) error {
			return e.st.RenameTeam(ctx, team.ID, "renamed")
		}))
		// Uncommitted data is invisible to other connections.
		require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_teams WHERE id = $1`, team.ID))

		if commit {
			require.NoError(t, tx.Commit())
			require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1`, team.ID))
			require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1`, nu.ID))
			return
		}
		require.NoError(t, tx.Rollback())
		require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_teams WHERE id = $1`, team.ID))
		require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1`, u.ID))
		require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1`, team.ID))
		require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1`, nu.ID))
	}
	run(false)
	run(true)
}

func TestWithTxRollsBackOnErrorAndPanic(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	boom := context.DeadlineExceeded

	err := e.st.WithTx(ctx, func(ctx context.Context) error {
		if _, err := e.st.CreateChildTeam(ctx, r.ID, "acme", "a"); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	_, err = e.st.GetTeamByCode(ctx, "acme")
	require.ErrorIs(t, err, domain.ErrNotFound)

	require.Panics(t, func() {
		_ = e.st.WithTx(ctx, func(ctx context.Context) error {
			_, _ = e.st.CreateChildTeam(ctx, r.ID, "acme", "a")
			panic("x")
		})
	})
	_, err = e.st.GetTeamByCode(ctx, "acme")
	require.ErrorIs(t, err, domain.ErrNotFound)
	// The pool must still be usable (no leaked connection / open tx).
	e.team(r.ID, "acme")
}

func TestUsersCRUDAndList(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	u, _ := e.human(r.ID, "Alice@X.com", domain.RoleTeamAdmin)
	e.human(r.ID, "bob_x@x.com", domain.RoleTeamMember)
	e.human(r.ID, "carol@x.com", domain.RoleTeamMember)

	require.NoError(t, e.st.SetUserDisplayName(ctx, u.ID, "Alice A"))
	require.NoError(t, e.st.SetUserPassword(ctx, u.ID, "newhash", true))
	at := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, e.st.SetUserLastLogin(ctx, u.ID, at))
	got, err := e.st.GetUserByIDRaw(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, "Alice A", got.DisplayName)
	require.Equal(t, "newhash", got.PasswordHash)
	require.True(t, got.MustChangePassword)
	require.NotNil(t, got.LastLoginAt)
	require.True(t, got.LastLoginAt.Equal(at))
	require.NoError(t, e.st.SetMustChangePassword(ctx, u.ID, false))
	require.NoError(t, e.st.SetUserStatus(ctx, u.ID, domain.StatusDisabled))
	require.ErrorIs(t, e.st.SetUserStatus(ctx, u.ID, "x"), domain.ErrInvalidState)
	got, err = e.st.GetUserByEmail(ctx, "alice@x.com")
	require.NoError(t, err)
	require.Equal(t, domain.StatusDisabled, got.Status)
	require.False(t, got.MustChangePassword)
	require.ErrorIs(t, e.st.SetUserDisplayName(ctx, 9999, "x"), domain.ErrNotFound)

	all, total, err := e.st.ListUsers(ctx, store.ListUsersFilter{}, store.Page{Limit: 2})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, all, 2)
	// '_' is literal, not a wildcard.
	found, total, err := e.st.ListUsers(ctx, store.ListUsersFilter{Search: "bob_"}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, "bob_x@x.com", found[0].Email)
	_, total, err = e.st.ListUsers(ctx, store.ListUsersFilter{Search: "b_b"}, store.Page{})
	require.NoError(t, err)
	require.Zero(t, total)
	found, _, err = e.st.ListUsers(ctx, store.ListUsersFilter{Search: "alice a"}, store.Page{})
	require.NoError(t, err)
	require.Len(t, found, 1)
	found, _, err = e.st.ListUsers(ctx, store.ListUsersFilter{Status: domain.StatusDisabled}, store.Page{})
	require.NoError(t, err)
	require.Len(t, found, 1)

	// Constraint-level email normalisation is enforced too.
	_, err = e.db.ExecContext(ctx, `INSERT INTO gatex_users (email, password_hash) VALUES ('MixedCase@x.com','h')`)
	require.Equal(t, "23514", pqCode(err))
	require.ErrorIs(t, e.st.CreateUser(ctx, &domain.User{Email: "no-at", PasswordHash: "h"}), domain.ErrInvalidEmail)
}

func TestTeamGroups(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	_, m := e.human(a.ID, "u@x.com", domain.RoleTeamAdmin)
	var g1, g2, g3 int64
	for i, p := range []*int64{&g1, &g2, &g3} {
		require.NoError(t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ($1) RETURNING id`, uniq("g")+string(rune('a'+i))).Scan(p))
	}

	require.NoError(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g1, g2}, &m.ID))
	got, err := e.st.ListTeamGroups(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, g1, got[0].GroupID)
	require.Equal(t, m.ID, *got[0].GrantedByMemberID)

	require.NoError(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g2, g3, g3}, nil))
	got, err = e.st.ListTeamGroups(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, []int64{g2, g3}, []int64{got[0].GroupID, got[1].GroupID})
	require.Equal(t, m.ID, *got[0].GrantedByMemberID, "unchanged grant keeps metadata")
	require.Nil(t, got[1].GrantedByMemberID)

	require.ErrorIs(t, e.st.ReplaceTeamGroups(ctx, a.ID, []int64{g1, 987654}, nil), domain.ErrInvalidGroups)
	got, err = e.st.ListTeamGroups(ctx, a.ID)
	require.NoError(t, err)
	require.Len(t, got, 2, "failed replace is atomic")

	require.NoError(t, e.st.ReplaceTeamGroups(ctx, a.ID, nil, nil))
	got, err = e.st.ListTeamGroups(ctx, a.ID)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestBalanceTransfers(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	b := e.team(r.ID, "beta")
	_, admin := e.human(a.ID, "adm@x.com", domain.RoleTeamAdmin)
	_, mem := e.human(a.ID, "mem@x.com", domain.RoleTeamMember)
	_, outsider := e.human(b.ID, "out@x.com", domain.RoleTeamMember)

	tr := &domain.BalanceTransfer{
		ActorMemberID: &admin.ID, ActorNativeUserID: &admin.NativeUserID,
		FromNativeUserID: &admin.NativeUserID, ToNativeUserID: &mem.NativeUserID,
		Amount: 12.5, Kind: domain.TransferKindTransfer, Notes: "go",
	}
	require.NoError(t, e.st.InsertBalanceTransfer(ctx, tr))
	require.NotZero(t, tr.ID)
	require.False(t, tr.CreatedAt.IsZero())
	tr2 := &domain.BalanceTransfer{FromNativeUserID: &outsider.NativeUserID, ToNativeUserID: &admin.NativeUserID, Amount: 1, Kind: domain.TransferKindReclaim}
	require.NoError(t, e.st.InsertBalanceTransfer(ctx, tr2))
	tr3 := &domain.BalanceTransfer{FromNativeUserID: &outsider.NativeUserID, Amount: 3, Kind: domain.TransferKindMint}
	require.NoError(t, e.st.InsertBalanceTransfer(ctx, tr3))

	inA, total, err := e.st.ListBalanceTransfersByScope(ctx, a.Path, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, tr2.ID, inA[0].ID, "newest first")
	require.Equal(t, tr.ID, inA[1].ID)
	require.InDelta(t, 12.5, inA[1].Amount, 1e-9)
	inB, total, err := e.st.ListBalanceTransfersByScope(ctx, b.Path, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Len(t, inB, 2)
	inRoot, total, err := e.st.ListBalanceTransfersByScope(ctx, r.Path, store.TransferFilter{}, store.Page{Limit: 1})
	require.NoError(t, err)
	require.Equal(t, 3, total)
	require.Len(t, inRoot, 1)

	require.Error(t, e.st.InsertBalanceTransfer(ctx, &domain.BalanceTransfer{Amount: 0, Kind: domain.TransferKindMint}))
}

func TestMemberLookups(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	r := e.root()
	a := e.team(r.ID, "acme")
	u, m := e.human(a.ID, "u@x.com", domain.RoleTeamMember)

	by, err := e.st.GetMemberByNativeUserIDRaw(ctx, m.NativeUserID)
	require.NoError(t, err)
	require.Equal(t, m.ID, by.ID)
	by, err = e.st.GetMemberByTeamUserRaw(ctx, a.ID, u.ID)
	require.NoError(t, err)
	require.Equal(t, m.ID, by.ID)
	_, err = e.st.GetMemberByTeamUserRaw(ctx, r.ID, u.ID)
	require.ErrorIs(t, err, domain.ErrNotFound)
	d, err := e.st.GetMemberDetail(ctx, m.ID)
	require.NoError(t, err)
	require.Equal(t, "acme", d.Team.Code)
	require.Equal(t, "u@x.com", d.User.Email)

	require.ErrorIs(t, e.st.SetMemberRole(ctx, m.ID, "boss"), domain.ErrInvalidState)
	require.ErrorIs(t, e.st.SetMemberStatus(ctx, m.ID, "gone"), domain.ErrInvalidState)
	require.ErrorIs(t, e.st.CreateMember(ctx, &domain.Member{Role: "boss"}), domain.ErrInvalidState)
	require.ErrorIs(t, e.st.SetMemberRole(ctx, 424242, domain.RoleTeamAdmin), domain.ErrNotFound)
}
