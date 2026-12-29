package externalsync

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

const syncLogTable = "gatex_external_sync_logs"

// LogEntry holds one request's summary and masked failure details for audit
// and troubleshooting. It never holds plaintext or encrypted API keys.
type LogEntry struct {
	RequestID string
	Source    string
	Mode      string
	Total     int
	Succeeded int
	Failed    int
	Errors    []FailedItem
	ElapsedMS int64
}

// LogStore records sync request summaries.
type LogStore interface {
	Write(ctx context.Context, e LogEntry) error
}

// LogPruner deletes expired sync log rows in bounded multi-node-safe batches.
type LogPruner interface {
	PruneBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

type pgLogStore struct {
	db *sql.DB
}

func (s pgLogStore) Write(ctx context.Context, e LogEntry) error {
	errs := e.Errors
	if errs == nil {
		errs = []FailedItem{}
	}
	rawErrors, err := json.Marshal(errs)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO `+syncLogTable+` (request_id, source, mode, total, succeeded, failed, errors, elapsed_ms)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8)`,
		e.RequestID, e.Source, e.Mode, e.Total, e.Succeeded, e.Failed, string(rawErrors), e.ElapsedMS,
	)
	return err
}

func (s pgLogStore) PruneBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = defaultLogCleanupBatch
	}
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM `+syncLogTable+`
		 WHERE id IN (
		   SELECT id FROM `+syncLogTable+`
		   WHERE created_at < $1
		   ORDER BY id
		   LIMIT $2
		   FOR UPDATE SKIP LOCKED
		 )`,
		cutoff, limit,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// KeyLockCleaner removes an administrative key lock row before deleting a
// synced API key that was previously disabled by the sync service.
type KeyLockCleaner interface {
	ClearKeyLock(ctx context.Context, apiKeyID int64) error
}

type pgKeyLockCleaner struct {
	db *sql.DB
}

func (c pgKeyLockCleaner) ClearKeyLock(ctx context.Context, apiKeyID int64) error {
	_, err := c.db.ExecContext(ctx, `DELETE FROM gatex_key_locks WHERE api_key_id = $1`, apiKeyID)
	return err
}
