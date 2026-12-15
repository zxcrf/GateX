//go:build integration

package bootstrap_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

func addUser(t *testing.T, db *sql.DB, email, role string, deleted bool) int64 {
	t.Helper()
	var id int64
	del := "NULL"
	if deleted {
		del = "NOW()"
	}
	require.NoError(t, db.QueryRow(
		`INSERT INTO gatex_gateway_users (email, password_hash, role, deleted_at) VALUES ($1, $2, $3, `+del+`) RETURNING id`,
		email, "hash-"+email, role).Scan(&id))
	return id
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(q, args...).Scan(&n))
	return n
}

func TestCreateRoot(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var adminID int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('Root@Corp.com','$2a$hash','admin') RETURNING id`).Scan(&adminID))
	got, err := bootstrap.CreateRoot(ctx, tx, bootstrap.RootInput{NativeUserID: adminID, Email: "Root@Corp.com", PasswordHash: "$2a$hash"})
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.Equal(t, "root@corp.com", got.Email)

	st := store.New(db.DB)
	d, err := st.GetActiveScopeByNativeUserID(ctx, adminID)
	require.NoError(t, err)
	require.Equal(t, "总部", d.Team.Name)
	require.Equal(t, "root", d.Team.Kind)
	require.Equal(t, fmt.Sprintf("/%d/", d.Team.ID), d.Team.Path)
	require.Equal(t, 0, d.Team.Depth)
	require.Equal(t, "team_admin", d.Role)
	require.Equal(t, "$2a$hash", d.User.PasswordHash)
	require.Equal(t, "root@corp.com", d.User.Email)
}

func TestCreateRootCustomNameAndInvalidEmail(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	adminID := int64(0)
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('a@b.co','h','admin') RETURNING id`).Scan(&adminID))
	_, err = bootstrap.CreateRoot(ctx, tx, bootstrap.RootInput{NativeUserID: adminID, Email: "not-an-email", PasswordHash: "h"})
	require.Error(t, err)
}

func setupBackfill(t *testing.T) (*testharness.DB, []int64) {
	db := testharness.New(t)
	a1 := addUser(t, db.DB, "admin-1@sub2api.local", "admin", false)
	a2 := addUser(t, db.DB, "Second@Corp.com", "admin", false)
	for i := 0; i < 5; i++ {
		addUser(t, db.DB, fmt.Sprintf("legacy%d@x.com", i), "user", false)
	}
	return db, []int64{a1, a2}
}

func TestBackfillTwoAdminsFiveLegacyIdempotent(t *testing.T) {
	db, admins := setupBackfill(t)
	ctx := context.Background()

	res, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.True(t, res.RootCreated)
	require.Len(t, res.UsersCreated, 2)
	require.Len(t, res.MembersCreated, 2)
	require.Empty(t, res.SkippedInvalid)
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_teams`))
	require.Equal(t, 2, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`))
	require.Equal(t, 2, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE role='team_admin'`))
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members m JOIN gatex_gateway_users u ON u.id=m.native_user_id WHERE u.role='user'`))

	st := store.New(db.DB)
	d, err := st.GetActiveScopeByNativeUserID(ctx, admins[1])
	require.NoError(t, err)
	require.Equal(t, "second@corp.com", d.User.Email)
	require.Equal(t, "hash-Second@Corp.com", d.User.PasswordHash)

	var before, after string
	snap := `SELECT COALESCE(string_agg(x, '|' ORDER BY x), '') FROM (
	  SELECT 'u'||id||updated_at::text AS x FROM gatex_users UNION ALL
	  SELECT 't'||id||updated_at::text FROM gatex_teams UNION ALL
	  SELECT 'm'||id||updated_at::text FROM gatex_members UNION ALL
	  SELECT 'n'||id||updated_at::text FROM gatex_gateway_users) s`
	require.NoError(t, db.QueryRow(snap).Scan(&before))
	res2, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.True(t, res2.NothingToChange)
	require.ElementsMatch(t, admins, res2.AlreadyMapped)
	require.NoError(t, db.QueryRow(snap).Scan(&after))
	require.Equal(t, before, after)
}

func TestBackfillConcurrent(t *testing.T) {
	db, _ := setupBackfill(t)
	db.SetMaxOpenConns(16)
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = bootstrap.EnsureBackfill(context.Background(), db.DB)
		}()
	}
	wg.Wait()
	for _, e := range errs {
		require.NoError(t, e)
	}
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_teams WHERE kind='root'`))
	require.Equal(t, 2, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members`))
	require.Equal(t, 2, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`))
}

func TestBackfillNoAdmin(t *testing.T) {
	db := testharness.New(t)
	addUser(t, db.DB, "legacy@x.com", "user", false)
	addUser(t, db.DB, "gone@x.com", "admin", true)
	_, err := bootstrap.EnsureBackfill(context.Background(), db.DB)
	require.ErrorIs(t, err, bootstrap.ErrNoAdmin)
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_teams`))
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`))
}

func TestBackfillSoftDeletedAdminIgnoredAndLateAdminOnlyReported(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	live := addUser(t, db.DB, "live@corp.com", "admin", false)
	addUser(t, db.DB, "deleted@corp.com", "admin", true)
	res, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.Len(t, res.MembersCreated, 1)
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, live))

	late := addUser(t, db.DB, "late@corp.com", "admin", false)
	res, err = bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.True(t, res.NothingToChange)
	require.False(t, res.RootCreated)
	require.Empty(t, res.MembersCreated)
	require.Len(t, res.UnmappedAdmins, 1)
	require.Equal(t, late, res.UnmappedAdmins[0].NativeUserID)
	require.Equal(t, "late@corp.com", res.UnmappedAdmins[0].Email)
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, late))
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members`))
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`))
}

// The reviewed attack: a team admin creates a person with the email of an
// upstream admin that is not mapped yet; a later restart must not tie them.
func TestBackfillDoesNotMapLateAdminToExistingPerson(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	addUser(t, db.DB, "root-admin@corp.com", "admin", false)
	_, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)

	st := store.New(db.DB)
	var rootID int64
	require.NoError(t, db.QueryRow(`SELECT id FROM gatex_teams WHERE kind='root'`).Scan(&rootID))
	biz, err := st.CreateChildTeam(ctx, rootID, "biz", "Biz")
	require.NoError(t, err)
	native := addUser(t, db.DB, "n-ops@x.co", "user", false)
	_, err = db.Exec(`WITH u AS (INSERT INTO gatex_users (email, password_hash) VALUES ('ops@corp.com','attacker') RETURNING id)
	  INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id) SELECT id, $1, 'team_member', $2 FROM u`, biz.ID, native)
	require.NoError(t, err)

	admin := addUser(t, db.DB, "Ops@Corp.com", "admin", false)
	var before string
	snap := `SELECT string_agg(id||':'||gatex_user_id||':'||team_id||':'||role||':'||native_user_id, '|' ORDER BY id) FROM gatex_members`
	require.NoError(t, db.QueryRow(snap).Scan(&before))

	res, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.True(t, res.NothingToChange)
	require.Len(t, res.UnmappedAdmins, 1)
	require.Equal(t, admin, res.UnmappedAdmins[0].NativeUserID)
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, admin))
	var after string
	require.NoError(t, db.QueryRow(snap).Scan(&after))
	require.Equal(t, before, after)
	_, err = st.GetActiveScopeByNativeUserID(ctx, admin)
	require.ErrorIs(t, err, domain.ErrNotFound)
}

func TestBackfillInvalidEmailSkipped(t *testing.T) {
	db := testharness.New(t)
	good := addUser(t, db.DB, "good@corp.com", "admin", false)
	bad := addUser(t, db.DB, "admin", "admin", false)
	res, err := bootstrap.EnsureBackfill(context.Background(), db.DB)
	require.NoError(t, err)
	require.Len(t, res.SkippedInvalid, 1)
	require.Equal(t, bad, res.SkippedInvalid[0].NativeUserID)
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, good))
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, bad))
}

// Constructs the impossible-by-invariant state "GateX user without a team, no
// root" with a disabled user to satisfy the has-team constraint.
func seedOrphanPerson(t *testing.T, db *testharness.DB, email string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO gatex_users (email, password_hash, status, disabled_reason) VALUES ($1,'keep','disabled','admin')`, email)
	require.NoError(t, err)
}

func TestInitialBackfillNeverReusesExistingPerson(t *testing.T) {
	db := testharness.New(t)
	seedOrphanPerson(t, db, "boss@corp.com")
	addUser(t, db.DB, "Boss@Corp.com", "admin", false)
	other := addUser(t, db.DB, "other@corp.com", "admin", false)
	res, err := bootstrap.EnsureBackfill(context.Background(), db.DB)
	require.NoError(t, err)
	require.True(t, res.RootCreated)
	require.Len(t, res.SkippedInvalid, 1)
	require.Equal(t, "email belongs to an existing GateX person", res.SkippedInvalid[0].Reason)
	require.Len(t, res.MembersCreated, 1)
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members WHERE native_user_id=$1`, other))
	require.Equal(t, 2, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`))
}

func TestInitialBackfillAllSkippedRollsBackRoot(t *testing.T) {
	db := testharness.New(t)
	seedOrphanPerson(t, db, "boss@corp.com")
	addUser(t, db.DB, "Boss@Corp.com", "admin", false)
	addUser(t, db.DB, "not-an-email", "admin", false)
	res, err := bootstrap.EnsureBackfill(context.Background(), db.DB)
	require.ErrorIs(t, err, bootstrap.ErrNoUsableAdmin)
	require.Len(t, res.SkippedInvalid, 2)
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_teams`))
	require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM gatex_members`))
	require.Equal(t, 1, count(t, db.DB, `SELECT COUNT(*) FROM gatex_users`), "only the pre-seeded person")
}

func TestCreateRootRefusesExistingPerson(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	seedOrphanPerson(t, db, "root@corp.com")
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	var id int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('Root@Corp.com','h','admin') RETURNING id`).Scan(&id))
	_, err = bootstrap.CreateRoot(ctx, tx, bootstrap.RootInput{NativeUserID: id, Email: "Root@Corp.com", PasswordHash: "h"})
	require.ErrorIs(t, err, bootstrap.ErrEmailTaken)
}
