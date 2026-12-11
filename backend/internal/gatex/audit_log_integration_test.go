//go:build integration

package gatex_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GateX and AIStack keep one audit log: each reads what the other wrote, and GateX clears only its own entries.
func TestSharedAuditLog(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	ctx := context.Background()
	repo := repository.NewAuditLogRepository(b.db.DB)
	actor := b.mAlice.NativeUserID
	now := time.Now().UTC()

	// As AIStack writes it.
	_, err := b.db.Exec(`INSERT INTO audit_logs (id, actor_type, actor_user_id, actor_username, action, category, result, http_status, client_ip)
SELECT gen_random_uuid(), 'user', u.id, u.username, 'deployment.create', 'infrastructure', 'failure', 409, '198.51.100.7' FROM users u WHERE u.email = 'alice@example.com'`)
	require.NoError(t, err)

	entry := func(e service.AuditLog) *service.AuditLog {
		e.CreatedAt, e.Method = now, "POST"
		return &e
	}
	n, err := repo.BatchInsert(ctx, []*service.AuditLog{
		entry(service.AuditLog{ActorUserID: &actor, ActorEmail: "alpha-alice@example.com", Action: "keys.create", Path: "/api/v1/keys", ClientIP: "192.0.2.1",
			RequestBody: `{"name":"k"}`, StatusCode: 200, Extra: map[string]any{"query": "a=1"}}),
		nil,
		// Whatever a client makes up must not lose the batch.
		entry(service.AuditLog{Action: "Weird Action!", ClientIP: "not an address", UserAgent: "a\x00b\xff", StatusCode: 0}),
		entry(service.AuditLog{Action: "auth.login.2fa", StatusCode: 401}),
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, n)

	list := func(f service.AuditLogFilter) []*service.AuditLog {
		t.Helper()
		got, err := repo.List(ctx, &f)
		require.NoError(t, err)
		require.Len(t, got.Logs, got.Total)
		return got.Logs
	}
	mine := list(service.AuditLogFilter{ActorUserID: &actor, ClientIP: "192.0.2.1"})
	require.Len(t, mine, 1)
	one, err := repo.GetByID(ctx, mine[0].ID)
	require.NoError(t, err)
	require.Equal(t, actor, *one.ActorUserID)
	require.Equal(t, []any{"keys.create", "alpha-alice@example.com", `{"name":"k"}`, 200, map[string]any{"query": "a=1"}},
		[]any{one.Action, one.ActorEmail, one.RequestBody, one.StatusCode, one.Extra})

	// AIStack's entry, with the person's e-mail.
	failed := false
	theirs := list(service.AuditLogFilter{Action: "deployment", ActorEmail: "alice@", Success: &failed})
	require.Len(t, theirs, 1)
	require.Equal(t, []any{"alice@example.com", "198.51.100.7", 409}, []any{theirs[0].ActorEmail, theirs[0].ClientIP, theirs[0].StatusCode})
	require.Len(t, list(service.AuditLogFilter{Query: "alice@example.com"}), 2)
	require.Len(t, list(service.AuditLogFilter{Action: "auth.login_2fa"}), 1)

	// GateX's, as AIStack reads it.
	require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM audit_logs a JOIN users u ON u.id = a.actor_user_id JOIN teams t ON t.id = a.team_id
WHERE a.action = 'keys.create' AND a.category = 'credential' AND a.result = 'success' AND a.actor_type = 'user' AND u.email = 'alice@example.com' AND t.code = 'alpha'`))

	deleted, err := repo.DeleteBefore(ctx, now.Add(time.Hour), 2)
	require.NoError(t, err)
	require.EqualValues(t, 2, deleted)
	require.NoError(t, repo.TruncateAll(ctx))
	left, err := repo.Count(ctx)
	require.NoError(t, err)
	require.Zero(t, left)
	require.Len(t, list(service.AuditLogFilter{}), 1, "AIStack's entry stays")
}
