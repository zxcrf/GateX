package store

import (
	"context"
	"slices"

	"github.com/lib/pq"
)

// Per-key model scopes (gatex_key_model_scopes, migration gatex_0031, #58): a
// row limits one API key to its member's callable models intersected with the
// row's catalog codes (and their aliases). No row: the key is not limited.

type keyScopeRow struct {
	id     int64
	models []string
}

func scanKeyScope(r scanner) (keyScopeRow, error) {
	var x keyScopeRow
	return x, r.Scan(&x.id, pq.Array(&x.models))
}

func keyScopeMap(rows []keyScopeRow) map[int64][]string {
	out := make(map[int64][]string, len(rows))
	for _, r := range rows {
		m := r.models
		if m == nil {
			m = []string{}
		}
		out[r.id] = m
	}
	return out
}

// KeyModelScopes reads the scopes of the keys: key id -> its codes. A key
// without a scope is not in the map.
func (s *Store) KeyModelScopes(ctx context.Context, keyIDs []int64) (map[int64][]string, error) {
	if len(keyIDs) == 0 {
		return map[int64][]string{}, nil
	}
	rows, err := queryAll(ctx, s.ex(ctx), scanKeyScope,
		`SELECT key_id, models FROM gatex_key_model_scopes WHERE key_id = ANY($1::bigint[])`, pq.Array(keyIDs))
	if err != nil {
		return nil, err
	}
	return keyScopeMap(rows), nil
}

// UserKeyModelScopes reads the scopes of an upstream user's live keys.
func (s *Store) UserKeyModelScopes(ctx context.Context, nativeUserID int64) (map[int64][]string, error) {
	rows, err := queryAll(ctx, s.ex(ctx), scanKeyScope, `SELECT s.key_id, s.models FROM gatex_key_model_scopes s
JOIN api_keys k ON k.id = s.key_id AND k.deleted_at IS NULL
WHERE k.user_id = $1`, nativeUserID)
	if err != nil {
		return nil, err
	}
	return keyScopeMap(rows), nil
}

// SetKeyModelScope writes a key's scope (the codes sorted, without repeats);
// an empty list removes it, so the key is no longer limited. by is the upstream
// user row of the administrator (0: not known).
func (s *Store) SetKeyModelScope(ctx context.Context, keyID int64, models []string, by int64) error {
	if len(models) == 0 {
		_, err := s.ex(ctx).ExecContext(ctx, `DELETE FROM gatex_key_model_scopes WHERE key_id = $1`, keyID)
		return mapErr(err)
	}
	codes := slices.Clone(models)
	slices.Sort(codes)
	codes = slices.Compact(codes)
	var actor any
	if by > 0 {
		actor = by
	}
	_, err := s.ex(ctx).ExecContext(ctx, `INSERT INTO gatex_key_model_scopes (key_id, models, updated_by) VALUES ($1, $2, $3)
ON CONFLICT (key_id) DO UPDATE SET models = EXCLUDED.models, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		keyID, pq.Array(codes), actor)
	return mapErr(err)
}

// CallableModelCodes lists the published catalog codes the member row behind
// an upstream user may call through the public groups: every code open to all,
// and every granted code the member row holds a grant for. The member's status
// is not judged here (the gateway does: a member that is not effective calls
// nothing).
func (s *Store) CallableModelCodes(ctx context.Context, nativeUserID int64) ([]string, error) {
	return queryAll(ctx, s.ex(ctx), func(r scanner) (string, error) {
		var code string
		return code, r.Scan(&code)
	}, `SELECT gm.code FROM gatex_models gm
WHERE gm.status = 'published' AND (gm.access = 'all' OR EXISTS (
  SELECT 1 FROM gatex_model_grants g JOIN gatex_members m ON m.id = g.member_id
  WHERE g.model_id = gm.id AND m.native_user_id = $1))
ORDER BY gm.code`, nativeUserID)
}
