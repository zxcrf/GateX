package store

import (
	"context"

	"github.com/lib/pq"
)

// KeyApps answers the application names of the keys that have one
// (gatex_api_key_apps); keys without a name are absent from the map.
func (s *Store) KeyApps(ctx context.Context, keyIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(keyIDs))
	if len(keyIDs) == 0 {
		return out, nil
	}
	type row struct {
		id   int64
		name string
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.name)
	}, `SELECT api_key_id, app_name FROM gatex_api_key_apps WHERE api_key_id = ANY($1::bigint[])`, pq.Array(keyIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.name
	}
	return out, nil
}

// OwnKeyApps answers the application names of the keys of one upstream user.
func (s *Store) OwnKeyApps(ctx context.Context, nativeUserID int64) (map[int64]string, error) {
	out := map[int64]string{}
	type row struct {
		id   int64
		name string
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.name)
	}, `SELECT a.api_key_id, a.app_name FROM gatex_api_key_apps a JOIN api_keys k ON k.id = a.api_key_id
WHERE k.user_id = $1 AND k.deleted_at IS NULL`, nativeUserID)
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.name
	}
	return out, nil
}

// SetKeyApp writes the application name of a key; "" deletes it. by is the
// GateX member who wrote it (0 for the platform administrator).
func (s *Store) SetKeyApp(ctx context.Context, keyID int64, name string, by int64) error {
	if name == "" {
		_, err := s.ex(ctx).ExecContext(ctx, `DELETE FROM gatex_api_key_apps WHERE api_key_id = $1`, keyID)
		return err
	}
	var member any
	if by > 0 {
		member = by
	}
	_, err := s.ex(ctx).ExecContext(ctx, `INSERT INTO gatex_api_key_apps (api_key_id, app_name, updated_by_member_id, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (api_key_id) DO UPDATE SET app_name = EXCLUDED.app_name, updated_by_member_id = EXCLUDED.updated_by_member_id, updated_at = NOW()`,
		keyID, name, member)
	return err
}
