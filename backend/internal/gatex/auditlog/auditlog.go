// Package auditlog writes GateX's entries into the audit table GateX and AIStack share (audit_logs, see
// docs/gatex/shared-database-plan.md). It says what GateX knows; the table's trigger sync_gatex_audit adds what
// AIStack reads (person, team, category, result), so both sides list the same rows.
package auditlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode/utf8"
)

// Source marks the rows GateX wrote. Only those may be cleared or expired by GateX.
const Source = "gatex"

// Entry is one operation. Extra and RequestBody must hold nothing secret.
type Entry struct {
	CreatedAt time.Time
	// ActorUserID is the gateway account that acted; 0 = unknown.
	ActorUserID      int64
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
	RequestBody      string
	StatusCode       int
	LatencyMs        int64
	Extra            map[string]any
}

// Execer is a database or a transaction.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

const insert = `
INSERT INTO audit_logs (source, occurred_at, gateway_user_id, actor_email, actor_role, auth_method,
  credential_masked, action, method, path, request_id, client_ip, user_agent,
  request_body, http_status, latency_ms, metadata)
VALUES ('` + Source + `',$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)`

// Insert writes e.
func Insert(ctx context.Context, ex Execer, e *Entry) error {
	created := e.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	extra := []byte("{}")
	if len(e.Extra) > 0 {
		b, err := json.Marshal(e.Extra)
		if err != nil {
			return fmt.Errorf("audit extra: %w", err)
		}
		extra = b
	}
	var actor, ip any
	if e.ActorUserID > 0 {
		actor = e.ActorUserID
	}
	if v := net.ParseIP(strings.TrimSpace(e.ClientIP)); v != nil {
		ip = v.String()
	}
	_, err := ex.ExecContext(ctx, insert, created.UTC(), actor, cut(e.ActorEmail, 255), cut(e.ActorRole, 32),
		cut(e.AuthMethod, 32), cut(e.CredentialMasked, 160), cut(e.Action, 128), cut(e.Method, 16), cut(e.Path, 512),
		cut(e.RequestID, 64), ip, cut(e.UserAgent, 512), clean(e.RequestBody),
		// smallint; the trigger keeps it a status.
		min(max(e.StatusCode, 0), 999), e.LatencyMs, string(extra))
	return err
}

// clean drops what PostgreSQL text cannot hold (invalid UTF-8, NUL), so a client-chosen header can never make the
// insert fail.
func clean(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}

// cut bounds s to max characters.
func cut(s string, max int) string {
	s = strings.TrimSpace(clean(s))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}
