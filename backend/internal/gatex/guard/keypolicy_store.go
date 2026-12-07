package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

const keyPolicyCols = `api_key_id, default_data_level, exempt_mode, exempt_categories, remark,
       updated_at, updated_by`

func scanKeyPolicy(r scanner) (KeyPolicy, error) {
	var (
		kp   KeyPolicy
		raw  []byte
		by   sql.NullInt64
		cats []string
	)
	if err := r.Scan(&kp.APIKeyID, &kp.DefaultDataLevel, &kp.ExemptMode, &raw, &kp.Remark,
		&kp.UpdatedAt, &by); err != nil {
		return KeyPolicy{}, err
	}
	if err := json.Unmarshal(raw, &cats); err != nil {
		return KeyPolicy{}, fmt.Errorf("guard: decode exempt_categories: %w", err)
	}
	kp.ExemptCategories = cats
	if by.Valid {
		kp.UpdatedBy = &by.Int64
	}
	kp.UpdatedAt = kp.UpdatedAt.UTC()
	return kp, nil
}

// ListKeyPolicies returns one page of the per-key overrides and the total count.

func (s *Store) ListKeyPolicies(ctx context.Context, page Page) ([]KeyPolicy, int, error) {
	ex := s.ex(ctx)
	total, err := queryCount(ctx, ex, `SELECT COUNT(*) FROM gatex_guard_key_policies`)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := page.norm()
	rows, err := queryAll(ctx, ex, scanKeyPolicy, `SELECT `+keyPolicyCols+` FROM gatex_guard_key_policies
ORDER BY updated_at DESC, api_key_id LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// ListAllKeyPolicies returns every override, ordered by key so a caller that
// builds a lookup table gets a stable pass.

func (s *Store) ListAllKeyPolicies(ctx context.Context) ([]KeyPolicy, error) {
	return queryAll(ctx, s.ex(ctx), scanKeyPolicy,
		`SELECT `+keyPolicyCols+` FROM gatex_guard_key_policies ORDER BY api_key_id`)
}

// UpsertKeyPolicy writes the override of one API key.

func (s *Store) UpsertKeyPolicy(ctx context.Context, kp KeyPolicy) (KeyPolicy, error) {
	if !kp.ExemptMode.valid() {
		return KeyPolicy{}, fmt.Errorf("%w: exempt_mode %q", ErrInvalidInput, kp.ExemptMode)
	}
	if kp.DefaultDataLevel < 1 || kp.DefaultDataLevel > 7 {
		return KeyPolicy{}, fmt.Errorf("%w: default_data_level %d is not in 1..7", ErrInvalidInput, kp.DefaultDataLevel)
	}
	if kp.ExemptMode == ExemptModeCategoryExempt && len(kp.ExemptCategories) == 0 {
		return KeyPolicy{}, fmt.Errorf("%w: category_exempt needs at least one category", ErrInvalidInput)
	}
	cats := kp.ExemptCategories
	if cats == nil {
		// json.Marshal would write null, which the column's array check rejects.
		cats = []string{}
	}
	raw, err := json.Marshal(cats)
	if err != nil {
		return KeyPolicy{}, fmt.Errorf("guard: encode exempt_categories: %w", err)
	}
	return queryOne(ctx, s.ex(ctx), scanKeyPolicy, `INSERT INTO gatex_guard_key_policies
  (api_key_id, default_data_level, exempt_mode, exempt_categories, remark, updated_by)
VALUES ($1, $2, $3, $4::jsonb, $5, $6)
ON CONFLICT (api_key_id) DO UPDATE SET
  default_data_level = EXCLUDED.default_data_level,
  exempt_mode = EXCLUDED.exempt_mode,
  exempt_categories = EXCLUDED.exempt_categories,
  remark = EXCLUDED.remark,
  updated_at = NOW(),
  updated_by = EXCLUDED.updated_by
RETURNING `+keyPolicyCols,
		kp.APIKeyID, kp.DefaultDataLevel, string(kp.ExemptMode), raw, kp.Remark, nullableInt64(kp.UpdatedBy))
}

// DeleteKeyPolicy removes the override of one API key.

func (s *Store) DeleteKeyPolicy(ctx context.Context, apiKeyID int64) error {
	res, err := s.ex(ctx).ExecContext(ctx, `DELETE FROM gatex_guard_key_policies WHERE api_key_id = $1`, apiKeyID)
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return mapErr(err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
