//go:build integration

package setup

// The shared GateX harness lives under internal/gatex/internal and cannot be
// imported from here, so this file carries a minimal copy of its model: one
// migrated template database per test run, cloned per test, only databases
// named gx_setup_* are ever created or dropped.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

const testDSNEnv = "GATEX_TEST_DATABASE_URL"

var (
	pgAdmin  *sql.DB
	pgBase   string
	pgTplate string
)

func TestMain(m *testing.M) {
	cleanup := func() {}
	if dsn := strings.TrimSpace(os.Getenv(testDSNEnv)); dsn != "" {
		var err error
		if pgAdmin, err = sql.Open("postgres", dsn); err != nil {
			log.Fatal(err)
		}
		pgBase = dsn
		pgTplate = "gx_setup_tpl_" + randHex()
		ctx := context.Background()
		if _, err = pgAdmin.ExecContext(ctx, `CREATE DATABASE "`+pgTplate+`"`); err != nil {
			log.Fatal(err)
		}
		tpl := openDB(pgTplate)
		if err = repository.ApplyMigrations(ctx, tpl); err != nil {
			log.Fatal(err)
		}
		_ = tpl.Close()
		cleanup = func() {
			_, _ = pgAdmin.Exec(`DROP DATABASE IF EXISTS "` + pgTplate + `" WITH (FORCE)`)
			_ = pgAdmin.Close()
		}
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func randHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openDB(name string) *sql.DB {
	u, err := url.Parse(pgBase)
	if err != nil {
		log.Fatal(err)
	}
	u.Path = "/" + name
	db, err := sql.Open("postgres", u.String())
	if err != nil {
		log.Fatal(err)
	}
	return db
}

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if pgAdmin == nil {
		t.Skipf("%s not set", testDSNEnv)
	}
	name := "gx_setup_" + randHex()
	_, err := pgAdmin.Exec(`CREATE DATABASE "` + name + `" TEMPLATE "` + pgTplate + `"`)
	require.NoError(t, err)
	db := openDB(name)
	t.Cleanup(func() {
		_ = db.Close()
		_, _ = pgAdmin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`)
	})
	return db
}

func countRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM `+table).Scan(&n))
	return n
}

func TestGatexBootstrapAdminCreatesRootAndMembership(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	cfg := &SetupConfig{}
	created, _, err := bootstrapAdminUser(ctx, db, cfg)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, "admin@aistack.gatex", cfg.Admin.Email)

	require.Equal(t, 1, countRows(t, db, "gatex_gateway_users"))
	require.Equal(t, 1, countRows(t, db, "gatex_teams"))
	require.Equal(t, 1, countRows(t, db, "gatex_users"))
	require.Equal(t, 1, countRows(t, db, "gatex_members"))

	var adminID int64
	var nativeHash string
	require.NoError(t, db.QueryRow(`SELECT id, password_hash FROM gatex_gateway_users`).Scan(&adminID, &nativeHash))
	d, err := store.New(db).GetActiveScopeByNativeUserID(ctx, adminID)
	require.NoError(t, err)
	require.Equal(t, "root", d.Team.Code)
	require.Equal(t, "root", d.Team.Kind)
	require.Equal(t, "team_admin", d.Role)
	require.Equal(t, nativeHash, d.User.PasswordHash)
	require.Equal(t, "admin@aistack.gatex", d.User.Email)
}

func TestGatexBootstrapAdminExplicitEmailNormalisedInGatex(t *testing.T) {
	db := newTestDB(t)
	cfg := &SetupConfig{Admin: AdminConfig{Email: "Boss@Corp.com", Password: "12345678"}}
	created, _, err := bootstrapAdminUser(context.Background(), db, cfg)
	require.NoError(t, err)
	require.True(t, created)
	var native, gx string
	require.NoError(t, db.QueryRow(`SELECT email FROM gatex_gateway_users`).Scan(&native))
	require.NoError(t, db.QueryRow(`SELECT email FROM gatex_users`).Scan(&gx))
	require.Equal(t, "Boss@Corp.com", native)
	require.Equal(t, "boss@corp.com", gx)
}

func assertNothingWritten(t *testing.T, db *sql.DB) {
	t.Helper()
	require.Equal(t, 0, countRows(t, db, "gatex_gateway_users"), "upstream admin row must be rolled back")
	require.Equal(t, 0, countRows(t, db, "gatex_teams"))
	require.Equal(t, 0, countRows(t, db, "gatex_members"))
}

func TestGatexBootstrapAdminRollsBackOnUserConflict(t *testing.T) {
	db := newTestDB(t)
	// Conflicting GateX email (disabled so its own has-team check passes).
	_, err := db.Exec(`INSERT INTO gatex_users (email, password_hash, status, disabled_reason) VALUES ('admin@aistack.gatex','x','disabled','admin')`)
	require.NoError(t, err)
	created, _, err := bootstrapAdminUser(context.Background(), db, &SetupConfig{})
	require.Error(t, err)
	require.False(t, created)
	assertNothingWritten(t, db)
	require.Equal(t, 1, countRows(t, db, "gatex_users"), "only the pre-seeded row remains")
}

func TestGatexBootstrapAdminRollsBackOnRootConflict(t *testing.T) {
	// Fails after the users insert, at the root team insert.
	db := newTestDB(t)
	_, err := db.Exec(`INSERT INTO gatex_teams (id, code, name, kind, path, depth) VALUES (9000, 'root', 'x', 'root', '/9000/', 0)`)
	require.NoError(t, err)
	created, _, err := bootstrapAdminUser(context.Background(), db, &SetupConfig{})
	require.Error(t, err)
	require.False(t, created)
	require.Equal(t, 0, countRows(t, db, "gatex_gateway_users"))
	require.Equal(t, 0, countRows(t, db, "gatex_users"))
	require.Equal(t, 1, countRows(t, db, "gatex_teams"), "only the pre-seeded root remains")
}

func TestGatexBootstrapAdminCancelledContext(t *testing.T) {
	db := newTestDB(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	created, _, err := bootstrapAdminUser(ctx, db, &SetupConfig{})
	require.Error(t, err)
	require.False(t, created)
	assertNothingWritten(t, db)
}

func TestGatexBootstrapAdminTimeoutDoesNotLeaveRows(t *testing.T) {
	db := newTestDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	_, _, err := bootstrapAdminUser(ctx, db, &SetupConfig{})
	require.Error(t, err)
	assertNothingWritten(t, db)
}

func TestGatexBootstrapAdminInvalidEmailMessageAndAtomic(t *testing.T) {
	db := newTestDB(t)
	// Accepted by the setup wizard but rejected by the GateX email rules.
	email := `"a b"@x.io`
	require.True(t, validateEmail(email), "precondition: wizard accepts it")
	cfg := &SetupConfig{Admin: AdminConfig{Email: email, Password: "12345678"}}
	created, _, err := bootstrapAdminUser(context.Background(), db, cfg)
	require.Error(t, err)
	require.False(t, created)
	require.Contains(t, err.Error(), "cannot be used for the GateX team system")
	require.Contains(t, err.Error(), "invisible or control character")
	assertNothingWritten(t, db)
}
