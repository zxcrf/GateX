package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// AuditEntry is one row of upstream's audit_logs table (migration
// 180_audit_logs.sql), the table behind upstream's audit log list.
//
// Upstream writes it through service.AuditLogService, whose middleware records
// mutating requests and a fixed list of sensitive reads only. GateX reads that
// must be audited (a stored request body) are not on that list and the service
// is not among the module's dependencies, so they are written here, into the
// same table with the same columns and limits as upstream's repository
// (repository/audit_log_repo.go), synchronously: the caller knows whether the
// entry exists before it answers.
type AuditEntry struct {
	CreatedAt        time.Time
	ActorUserID      int64 // 0 = unknown
	ActorEmail       string
	ActorRole        string
	AuthMethod       string
	CredentialMasked string
	Action           string
	Method           string
	Path             string
	RequestID        string
	ClientIP         string
	UserAgent        string
	StatusCode       int
	LatencyMs        int64
	// Extra is stored as JSON; it must hold nothing secret.
	Extra map[string]any
}

// InsertAuditLog writes e to audit_logs.
func (s *Store) InsertAuditLog(ctx context.Context, e *AuditEntry) error {
	if e == nil {
		return fmt.Errorf("gatex store: nil audit entry")
	}
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	extra := []byte("{}")
	if len(e.Extra) > 0 {
		b, err := json.Marshal(e.Extra)
		if err != nil {
			return fmt.Errorf("gatex store: audit extra: %w", err)
		}
		extra = b
	}
	var actor any
	if e.ActorUserID > 0 {
		actor = e.ActorUserID
	}
	_, err := s.ex(ctx).ExecContext(ctx, `
INSERT INTO gatex_audit_logs (created_at, actor_user_id, actor_email, actor_role, auth_method,
  credential_masked, action, method, path, request_id, client_ip, user_agent,
  request_body, status_code, latency_ms, extra)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'',$13,$14,$15)`,
		created.UTC(), actor, cutRunes(e.ActorEmail, 255), cutRunes(e.ActorRole, 32), cutRunes(e.AuthMethod, 32),
		cutRunes(e.CredentialMasked, 160), cutRunes(e.Action, 128), cutRunes(e.Method, 16), cutRunes(e.Path, 512),
		cutRunes(e.RequestID, 64), cutRunes(e.ClientIP, 64), cutRunes(e.UserAgent, 512),
		e.StatusCode, e.LatencyMs, string(extra))
	if err != nil {
		return fmt.Errorf("gatex store: insert audit log: %w", err)
	}
	return nil
}

// cutRunes bounds s to max characters (the columns are VARCHAR(max)) and drops
// what PostgreSQL text cannot hold (invalid UTF-8, NUL), so a client-chosen
// header can never make the insert fail.
func cutRunes(s string, max int) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
