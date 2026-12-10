//go:build integration

package bootstrap_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// upstream returns upstream's own setting service and repository over db, the
// readers of the acknowledgement.
func upstream(t *testing.T, db *testharness.DB) (*service.SettingService, service.SettingRepository) {
	t.Helper()
	ent := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db.DB)))
	t.Cleanup(func() { _ = ent.Close() })
	repo := repository.NewSettingRepository(ent)
	return service.NewSettingService(repo, &config.Config{}), repo
}

// assertAck reads the acknowledgement of adminID back through upstream and
// checks every field of what initialization wrote.
func assertAck(t *testing.T, db *testharness.DB, adminID int64, before time.Time) {
	t.Helper()
	svc, repo := upstream(t, db)
	ctx := context.Background()

	// Upstream's reader finds the row under the key we wrote: the key format is verified by it.
	st, err := svc.GetAdminComplianceStatus(ctx, adminID)
	require.NoError(t, err)
	require.False(t, st.Required, "upstream considers the admin acknowledged")
	require.NotNil(t, st.Acknowledgement)
	ok, err := svc.IsAdminComplianceAcknowledged(ctx, adminID)
	require.NoError(t, err)
	require.True(t, ok)

	raw, err := repo.GetValue(ctx, bootstrap.ComplianceKey(adminID))
	require.NoError(t, err)
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields() // no key outside upstream's struct
	var ack service.AdminComplianceAcknowledgement
	require.NoError(t, dec.Decode(&ack))
	require.Equal(t, service.AdminComplianceVersion, ack.Version)
	require.Equal(t, service.AdminComplianceDocumentPathZH, ack.DocumentZH)
	require.Equal(t, service.AdminComplianceDocumentPathEN, ack.DocumentEN)
	require.Equal(t, adminID, ack.AdminUserID)
	require.Equal(t, "gatex-initialization", ack.UserAgent)
	require.Empty(t, ack.IPAddress)
	require.WithinDuration(t, time.Now(), ack.AcceptedAt, time.Minute)
	require.False(t, ack.AcceptedAt.Before(before.Add(-time.Second)))
	require.Equal(t, ack, *st.Acknowledgement, "the status view and the raw row agree")
}

func ackCount(t *testing.T, db *testharness.DB) int {
	return count(t, db.DB, `SELECT COUNT(*) FROM settings WHERE key LIKE 'admin_compliance_acknowledgement%'`)
}

func TestComplianceAckWrittenByCreateRoot(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	before := time.Now()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var id int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('root@corp.com','h','admin') RETURNING id`).Scan(&id))
	_, err = bootstrap.CreateRoot(ctx, tx, bootstrap.RootInput{NativeUserID: id, Email: "root@corp.com", PasswordHash: "h"})
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	assertAck(t, db, id, before)
	require.Equal(t, 1, ackCount(t, db))
}

// A rolled-back creation leaves no acknowledgement either.
func TestComplianceAckRolledBackWithCreateRoot(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	var id int64
	require.NoError(t, tx.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('root@corp.com','h','admin') RETURNING id`).Scan(&id))
	_, err = bootstrap.CreateRoot(ctx, tx, bootstrap.RootInput{NativeUserID: id, Email: "root@corp.com", PasswordHash: "h"})
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	require.Equal(t, 0, ackCount(t, db))
}

func TestComplianceAckOnlyForMappedBackfillAdmins(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	seedOrphanPerson(t, db, "boss@corp.com")
	taken := addUser(t, db.DB, "Boss@Corp.com", "admin", false)  // GateX person exists: skipped
	invalid := addUser(t, db.DB, "not-an-email", "admin", false) // invalid email: skipped
	good1 := addUser(t, db.DB, "one@corp.com", "admin", false)
	good2 := addUser(t, db.DB, "two@corp.com", "admin", false)
	before := time.Now()
	res, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.Len(t, res.SkippedInvalid, 2)
	assertAck(t, db, good1, before)
	assertAck(t, db, good2, before)
	require.Equal(t, 2, ackCount(t, db))
	for _, id := range []int64{taken, invalid} {
		require.Equal(t, 0, count(t, db.DB, `SELECT COUNT(*) FROM settings WHERE key = $1`, bootstrap.ComplianceKey(id)), "skipped admin %d gets no ack", id)
		svc, _ := upstream(t, db)
		ok, err := svc.IsAdminComplianceAcknowledged(ctx, id)
		require.NoError(t, err)
		require.False(t, ok)
	}
}

func TestComplianceAckRolledBackOnNoUsableAdmin(t *testing.T) {
	db := testharness.New(t)
	seedOrphanPerson(t, db, "boss@corp.com")
	addUser(t, db.DB, "Boss@Corp.com", "admin", false)
	addUser(t, db.DB, "not-an-email", "admin", false)
	_, err := bootstrap.EnsureBackfill(context.Background(), db.DB)
	require.ErrorIs(t, err, bootstrap.ErrNoUsableAdmin)
	require.Equal(t, 0, ackCount(t, db), "the rollback leaves no acknowledgement")
}

func TestComplianceAckReportOnlyPathWritesNothing(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	addUser(t, db.DB, "first@corp.com", "admin", false)
	_, err := bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)
	require.Equal(t, 1, ackCount(t, db))
	_, err = db.Exec(`DELETE FROM settings WHERE key LIKE 'admin_compliance_acknowledgement%'`)
	require.NoError(t, err)
	addUser(t, db.DB, "late@corp.com", "admin", false)
	res, err := bootstrap.EnsureBackfill(ctx, db.DB) // root exists: report only
	require.NoError(t, err)
	require.False(t, res.RootCreated)
	require.Equal(t, 0, ackCount(t, db))
}

// An existing acknowledgement of an older version is kept as is (DO NOTHING)
// and upstream still demands a new one.
func TestComplianceExistingOlderAckKept(t *testing.T) {
	db := testharness.New(t)
	ctx := context.Background()
	id := addUser(t, db.DB, "root@corp.com", "admin", false)
	old := `{"version":"v1999.01.01","document_zh":"old-zh","document_en":"old-en","admin_user_id":` + itoa(id) + `,"user_agent":"a real click","accepted_at":"2020-01-01T00:00:00Z"}`
	_, err := db.Exec(`INSERT INTO settings (key, value) VALUES ($1,$2)`, bootstrap.ComplianceKey(id), old)
	require.NoError(t, err)

	_, err = bootstrap.EnsureBackfill(ctx, db.DB)
	require.NoError(t, err)

	var got string
	require.NoError(t, db.QueryRow(`SELECT value FROM settings WHERE key=$1`, bootstrap.ComplianceKey(id)).Scan(&got))
	require.Equal(t, old, got, "the existing row is untouched")
	svc, _ := upstream(t, db)
	st, err := svc.GetAdminComplianceStatus(ctx, id)
	require.NoError(t, err)
	require.True(t, st.Required, "an older version still has to be re-accepted")
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
