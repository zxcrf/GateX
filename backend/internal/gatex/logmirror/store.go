package logmirror

import (
	"context"
	"database/sql"
	"errors"
)

// SQLStore keeps the runtime setting in upstream's settings table, under
// SettingKey, like AIStack (its key there is gateway_body_log_mirror). Every
// instance reads the same row.
type SQLStore struct{ db *sql.DB }

// NewSQLStore is the PostgreSQL Store.
func NewSQLStore(db *sql.DB) *SQLStore { return &SQLStore{db: db} }

func (s *SQLStore) Get(ctx context.Context) (string, bool, error) {
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = $1`, SettingKey).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

func (s *SQLStore) Set(ctx context.Context, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, NOW())
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`, SettingKey, value)
	return err
}

func (s *SQLStore) Delete(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, SettingKey)
	return err
}
