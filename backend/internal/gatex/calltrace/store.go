package calltrace

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound is returned when no call trace exists for the given request_id.
var ErrNotFound = errors.New("calltrace: not found")

// SamplingSettingKey is the settings table key storing the global Call Trace sampling mode.
const SamplingSettingKey = "gatex_call_trace_sampling_mode"

// Store persists and queries gatex_call_traces rows in PostgreSQL.
type Store struct {
	db *sql.DB
}

// NewStore creates a PostgreSQL-backed Store.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func normalizeRequestID(id string) string {
	return strings.TrimPrefix(strings.TrimSpace(id), "client:")
}

func normalizeScopePath(scopePath string) string {
	sp := strings.TrimSpace(scopePath)
	if sp == "" || !strings.HasPrefix(sp, "/") {
		return ""
	}
	if !strings.HasSuffix(sp, "/") {
		sp += "/"
	}
	return sp
}

// BatchInsert inserts a batch of trace records using ON CONFLICT DO NOTHING
// so duplicate flushes are idempotent.
func (s *Store) BatchInsert(ctx context.Context, records []*TraceRecord) error {
	if s == nil || s.db == nil || len(records) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString(`INSERT INTO gatex_call_traces
		(request_id, native_user_id, api_key_id, group_id, requested_model, routing_mode, status_code, total_ms, trace_json, created_at)
		VALUES `)
	args := make([]any, 0, len(records)*10)
	valid := 0
	for _, r := range records {
		if r == nil {
			continue
		}
		reqID := normalizeRequestID(r.RequestID)
		if reqID == "" {
			continue
		}
		recCopy := *r
		recCopy.RequestID = reqID
		payload, err := json.Marshal(&recCopy)
		if err != nil {
			continue
		}
		createdAt := r.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now().UTC()
		}
		if valid > 0 {
			b.WriteByte(',')
		}
		base := valid*10 + 1
		fmt.Fprintf(&b, "($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d)",
			base, base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9)
		args = append(args,
			reqID,
			r.NativeUserID,
			r.APIKeyID,
			r.GroupID,
			r.RequestedModel,
			r.RoutingMode,
			r.StatusCode,
			r.TotalMs,
			payload,
			createdAt,
		)
		valid++
	}
	if valid == 0 {
		return nil
	}
	b.WriteString(" ON CONFLICT (request_id) DO NOTHING")
	_, err := s.db.ExecContext(ctx, b.String(), args...)
	return err
}

// GetByRequestID loads a single trace record by its request_id.
func (s *Store) GetByRequestID(ctx context.Context, requestID string) (*TraceRecord, error) {
	if s == nil || s.db == nil {
		return nil, ErrNotFound
	}
	id := normalizeRequestID(requestID)
	if id == "" {
		return nil, ErrNotFound
	}
	var raw []byte
	var createdAt time.Time
	err := s.db.QueryRowContext(ctx,
		`SELECT trace_json, created_at FROM gatex_call_traces WHERE request_id = $1`, id,
	).Scan(&raw, &createdAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var rec TraceRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("calltrace: decode trace_json: %w", err)
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = createdAt
	}
	return &rec, nil
}

// IsNativeUserInScope reports whether nativeUserID belongs to a team within
// scopePath (the caller's team subtree path prefix, e.g. "/1/5/").
// Aligned with gatex/usage/body.go: historical records remain readable after
// member removal/team deletion, while excluding upstream admin accounts.
// Note: when merged into the shared-DB portal branch (gatex_0032_gateway_tables.sql),
// `users` maps to `gatex_gateway_users`.
func (s *Store) IsNativeUserInScope(ctx context.Context, nativeUserID int64, scopePath string) (bool, error) {
	sp := normalizeScopePath(scopePath)
	if s == nil || s.db == nil || nativeUserID <= 0 || sp == "" {
		return false, nil
	}
	var ok bool
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM gatex_members m
			JOIN gatex_teams t ON t.id = m.team_id
			WHERE m.native_user_id = $1
			  AND t.path LIKE $2 || '%'
			  AND NOT EXISTS (SELECT 1 FROM users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')
		)
	`, nativeUserID, sp).Scan(&ok)
	return ok, err
}

// GetSamplingMode reads the persisted Call Trace sampling mode from the settings table.
func (s *Store) GetSamplingMode(ctx context.Context) (SamplingMode, bool, error) {
	if s == nil || s.db == nil {
		return "", false, nil
	}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SamplingSettingKey).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	return SamplingMode(strings.TrimSpace(raw)), true, nil
}

// SetSamplingMode upserts the Call Trace sampling mode in the settings table.
func (s *Store) SetSamplingMode(ctx context.Context, mode SamplingMode) error {
	if s == nil || s.db == nil {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO settings (key, value, updated_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()
	`, SamplingSettingKey, string(mode))
	return err
}

// DeleteExpiredBefore deletes traces older than cutoff in bounded chunks to avoid long table locks.
func (s *Store) DeleteExpiredBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = 2000
	}
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM gatex_call_traces
		WHERE request_id IN (
			SELECT request_id FROM gatex_call_traces
			WHERE created_at < $1
			LIMIT $2
		)
	`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
