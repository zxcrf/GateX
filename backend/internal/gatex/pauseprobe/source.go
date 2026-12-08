package pauseprobe

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Source lists the accounts under a running pause and the models the catalog
// routes to an account.
type Source interface {
	// PausedAccountIDs: active, schedulable accounts with a pause running at
	// now (overload, temporary pause, rate limit, or a model rate limit), at
	// most limit, by id.
	PausedAccountIDs(ctx context.Context, now time.Time, limit int) ([]int64, error)
	// CatalogModels: the published catalog models an enabled source of the
	// account serves (code, upstream model), by code.
	CatalogModels(ctx context.Context, accountID int64) ([]Candidate, error)
}

// SQLSource reads them from PostgreSQL.
type SQLSource struct{ DB *sql.DB }

// The model rate limits keep their reset as RFC 3339 text: the CASE guards
// keep a malformed entry from failing the scan.
const pausedAccountsSQL = `SELECT id FROM accounts
WHERE deleted_at IS NULL AND status = 'active' AND schedulable
  AND (overload_until > $1 OR temp_unschedulable_until > $1 OR rate_limit_reset_at > $1
    OR CASE WHEN jsonb_typeof(extra -> 'model_rate_limits') = 'object' THEN EXISTS (
      SELECT 1 FROM jsonb_each(extra -> 'model_rate_limits') e
      WHERE CASE WHEN jsonb_typeof(e.value) = 'object'
          AND (e.value ->> 'rate_limit_reset_at') ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T'
        THEN (e.value ->> 'rate_limit_reset_at')::timestamptz > $1 ELSE FALSE END)
    ELSE FALSE END)
ORDER BY id LIMIT $2`

const catalogModelsSQL = `SELECT m.code, s.upstream_model
FROM gatex_model_sources s JOIN gatex_models m ON m.published_version_id = s.version_id
WHERE s.account_id = $1 AND s.enabled AND m.status = 'published'
ORDER BY m.code, s.id`

// PausedAccountIDs implements Source.
func (s SQLSource) PausedAccountIDs(ctx context.Context, now time.Time, limit int) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, pausedAccountsSQL, now, limit)
	if err != nil {
		return nil, fmt.Errorf("pauseprobe: paused accounts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("pauseprobe: paused accounts: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CatalogModels implements Source.
func (s SQLSource) CatalogModels(ctx context.Context, accountID int64) ([]Candidate, error) {
	rows, err := s.DB.QueryContext(ctx, catalogModelsSQL, accountID)
	if err != nil {
		return nil, fmt.Errorf("pauseprobe: catalog models: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Candidate
	for rows.Next() {
		var c Candidate
		if err := rows.Scan(&c.Requested, &c.Upstream); err != nil {
			return nil, fmt.Errorf("pauseprobe: catalog models: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
