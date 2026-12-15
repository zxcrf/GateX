//go:build integration

package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync/atomic"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

type env struct {
	t  *testing.T
	db *testharness.DB
	st *store.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := testharness.New(t)
	return &env{t: t, db: db, st: store.New(db.DB)}
}

var seq atomic.Int64

func uniq(prefix string) string { return fmt.Sprintf("%s%d", prefix, seq.Add(1)) }

// nativeUser inserts an upstream users row inside ctx's transaction.
func (e *env) nativeUser(ctx context.Context, email string) int64 {
	e.t.Helper()
	const q = `INSERT INTO gatex_gateway_users (email, password_hash) VALUES ($1, 'x') RETURNING id`
	var rows *sql.Rows
	var err error
	if tx := dbent.TxFromContext(ctx); tx != nil {
		rows, err = tx.Client().QueryContext(ctx, q, email)
	} else {
		rows, err = e.db.QueryContext(ctx, q, email)
	}
	require.NoError(e.t, err)
	defer func() { _ = rows.Close() }()
	require.True(e.t, rows.Next())
	var id int64
	require.NoError(e.t, rows.Scan(&id))
	return id
}

func (e *env) root() *domain.Team {
	e.t.Helper()
	r, err := e.st.CreateRootTeam(context.Background(), "Root")
	require.NoError(e.t, err)
	return r
}

func (e *env) team(parent int64, code string) *domain.Team {
	e.t.Helper()
	tm, err := e.st.CreateChildTeam(context.Background(), parent, code, code)
	require.NoError(e.t, err)
	return tm
}

// human creates a GateX user, its native row and a member in one transaction.
func (e *env) human(team int64, email, role string) (*domain.User, *domain.Member) {
	e.t.Helper()
	u := &domain.User{Email: email, PasswordHash: "h"}
	m := &domain.Member{TeamID: team, Role: role}
	err := e.st.WithTx(context.Background(), func(ctx context.Context) error {
		if err := e.st.CreateUser(ctx, u); err != nil {
			return err
		}
		m.GatexUserID = u.ID
		m.NativeUserID = e.nativeUser(ctx, fmt.Sprintf("n%d-t%d-%s", seq.Add(1), team, u.Email))
		return e.st.CreateMember(ctx, m)
	})
	require.NoError(e.t, err)
	return u, m
}

// addMember adds an existing human to another team.
func (e *env) addMember(team int64, u *domain.User, role string) *domain.Member {
	e.t.Helper()
	m := &domain.Member{TeamID: team, GatexUserID: u.ID, Role: role}
	require.NoError(e.t, e.st.WithTx(context.Background(), func(ctx context.Context) error {
		m.NativeUserID = e.nativeUser(ctx, fmt.Sprintf("n%d-t%d-%s", seq.Add(1), team, u.Email))
		return e.st.CreateMember(ctx, m)
	}))
	return m
}

func ids(ts []domain.Team) []int64 {
	out := make([]int64, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

func itoa64(n int64) string { return fmt.Sprint(n) }

func constraintOf(err error) string { return store.Constraint(err) }

func dbentClient(e *env) *dbent.Client {
	return dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB)))
}
