package routing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/lib/pq"
)

const routingPolicyWriteLock int64 = 0x4741544558000011

type pgStore struct {
	db *sql.DB
}

func newPGStore(db *sql.DB) *pgStore {
	return &pgStore{db: db}
}

const policyCols = `id, code, name, description, selection_mode, strategy_params,
  ttft_p99_fallback_enabled, model_fallback_enabled, vip_fast_tier_enabled,
  sensitive_hard_filter_enabled, enabled, is_default, is_builtin,
  COALESCE(created_by_member_id, 0), COALESCE(updated_by_member_id, 0),
  created_at, updated_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPolicy(r rowScanner) (*Policy, error) {
	var p Policy
	var paramsRaw []byte
	if err := r.Scan(
		&p.ID, &p.Code, &p.Name, &p.Description, &p.SelectionMode, &paramsRaw,
		&p.TTFTP99FallbackEnabled, &p.ModelFallbackEnabled, &p.VIPFastTierEnabled,
		&p.SensitiveHardFilter, &p.Enabled, &p.IsDefault, &p.IsBuiltin,
		&p.CreatedByMemberID, &p.UpdatedByMemberID,
		&p.CreatedAt, &p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	params, err := unmarshalStrategyParams(paramsRaw)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: policy %d strategy_params: %w", p.ID, err)
	}
	p.StrategyParams = params.Normalized()
	return &p, nil
}

func (s *pgStore) listPolicies(ctx context.Context) ([]Policy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies ORDER BY is_default DESC, is_builtin DESC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: list policies: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Policy
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, fmt.Errorf("gatex routing: scan policy: %w", err)
		}
		out = append(out, *p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *pgStore) getPolicy(ctx context.Context, id int64) (*Policy, error) {
	p, err := scanPolicy(s.db.QueryRowContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex routing: get policy: %w", err)
	}
	return p, nil
}

func (s *pgStore) createPolicy(ctx context.Context, actorMemberID int64, in CreateInput) (*Policy, error) {
	paramsJSON, err := marshalStrategyParams(in.StrategyParams.Normalized())
	if err != nil {
		return nil, err
	}
	modelFallback := in.ModelFallbackEnabled == nil || *in.ModelFallbackEnabled
	vipFastTier := in.VIPFastTierEnabled != nil && *in.VIPFastTierEnabled
	enabled := in.Enabled == nil || *in.Enabled

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: begin create: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, routingPolicyWriteLock); err != nil {
		return nil, fmt.Errorf("gatex routing: lock: %w", err)
	}
	if in.IsDefault {
		if _, err := tx.ExecContext(ctx, `UPDATE gatex_routing_policies SET is_default = FALSE WHERE is_default`); err != nil {
			return nil, mapPolicyPG(err)
		}
	}
	p, err := scanPolicy(tx.QueryRowContext(ctx, `
INSERT INTO gatex_routing_policies (
  code, name, description, selection_mode, strategy_params,
  ttft_p99_fallback_enabled, model_fallback_enabled, vip_fast_tier_enabled,
  sensitive_hard_filter_enabled, enabled, is_default, is_builtin,
  created_by_member_id, updated_by_member_id
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,FALSE,$12,$12)
RETURNING `+policyCols,
		in.Code, in.Name, in.Description, in.SelectionMode, paramsJSON,
		in.TTFTP99FallbackEnabled, modelFallback, vipFastTier,
		in.SensitiveHardFilter, enabled, in.IsDefault, nullableID(actorMemberID),
	))
	if err != nil {
		return nil, mapPolicyPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPolicyPG(err)
	}
	return p, nil
}

func (s *pgStore) updatePolicy(ctx context.Context, actorMemberID, id int64, in UpdateInput) (*Policy, error) {
	paramsJSON, err := marshalStrategyParams(in.StrategyParams.Normalized())
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: begin update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, routingPolicyWriteLock); err != nil {
		return nil, fmt.Errorf("gatex routing: lock: %w", err)
	}
	cur, err := scanPolicy(tx.QueryRowContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex routing: lock policy: %w", err)
	}
	nextCode := cur.Code
	if in.Code != nil && *in.Code != cur.Code {
		if cur.IsBuiltin {
			return nil, ErrPolicyBuiltinLocked
		}
		nextCode = *in.Code
	}
	p, err := scanPolicy(tx.QueryRowContext(ctx, `
UPDATE gatex_routing_policies SET
  code = $2, name = $3, description = $4, selection_mode = $5, strategy_params = $6,
  ttft_p99_fallback_enabled = $7, model_fallback_enabled = $8, vip_fast_tier_enabled = $9,
  sensitive_hard_filter_enabled = $10, updated_by_member_id = $11, updated_at = NOW()
WHERE id = $1
RETURNING `+policyCols,
		id, nextCode, in.Name, in.Description, in.SelectionMode, paramsJSON,
		in.TTFTP99FallbackEnabled, in.ModelFallbackEnabled, in.VIPFastTierEnabled,
		in.SensitiveHardFilter, nullableID(actorMemberID),
	))
	if err != nil {
		return nil, mapPolicyPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPolicyPG(err)
	}
	return p, nil
}

func (s *pgStore) setEnabled(ctx context.Context, actorMemberID, id int64, enabled bool, refs ReferenceChecker) (*Policy, error) {
	if !enabled && refs != nil {
		used, err := refs(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(used) > 0 {
			return nil, &InUseError{PolicyID: id, Refs: used}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: begin setEnabled: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, routingPolicyWriteLock); err != nil {
		return nil, fmt.Errorf("gatex routing: lock: %w", err)
	}
	cur, err := scanPolicy(tx.QueryRowContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex routing: lock policy: %w", err)
	}
	if !enabled && cur.IsDefault {
		return nil, ErrDefaultCannotDisable
	}
	p, err := scanPolicy(tx.QueryRowContext(ctx, `
UPDATE gatex_routing_policies SET enabled = $2, updated_by_member_id = $3, updated_at = NOW()
WHERE id = $1
RETURNING `+policyCols, id, enabled, nullableID(actorMemberID)))
	if err != nil {
		return nil, mapPolicyPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPolicyPG(err)
	}
	return p, nil
}

func (s *pgStore) setDefault(ctx context.Context, actorMemberID, id int64) (*Policy, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: begin setDefault: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, routingPolicyWriteLock); err != nil {
		return nil, fmt.Errorf("gatex routing: lock: %w", err)
	}
	cur, err := scanPolicy(tx.QueryRowContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrPolicyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex routing: lock policy: %w", err)
	}
	_ = cur
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_routing_policies SET is_default = FALSE WHERE is_default AND id <> $1`, id); err != nil {
		return nil, mapPolicyPG(err)
	}
	p, err := scanPolicy(tx.QueryRowContext(ctx, `
UPDATE gatex_routing_policies SET is_default = TRUE, enabled = TRUE, updated_by_member_id = $2, updated_at = NOW()
WHERE id = $1
RETURNING `+policyCols, id, nullableID(actorMemberID)))
	if err != nil {
		return nil, mapPolicyPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapPolicyPG(err)
	}
	return p, nil
}

func (s *pgStore) deletePolicy(ctx context.Context, id int64, refs ReferenceChecker) error {
	if refs != nil {
		used, err := refs(ctx, id)
		if err != nil {
			return err
		}
		if len(used) > 0 {
			return &InUseError{PolicyID: id, Refs: used}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex routing: begin delete: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, routingPolicyWriteLock); err != nil {
		return fmt.Errorf("gatex routing: lock: %w", err)
	}
	cur, err := scanPolicy(tx.QueryRowContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPolicyNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex routing: lock policy: %w", err)
	}
	if cur.IsBuiltin {
		return ErrPolicyBuiltinLocked
	}
	if cur.IsDefault {
		return ErrDefaultCannotDisable
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_routing_policies WHERE id = $1`, id); err != nil {
		return mapPolicyPG(err)
	}
	return mapPolicyPG(tx.Commit())
}

// loadSnapshot builds a repeatable-read snapshot of all policies, provider
// attributes, and published catalog model primary/fallback mappings.
func (s *pgStore) loadSnapshot(ctx context.Context) (*Snapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("gatex routing: snapshot begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	snap := newEmptySnapshot()

	// 1. Policies
	rows, err := tx.QueryContext(ctx, `SELECT `+policyCols+` FROM gatex_routing_policies`)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: snapshot policies: %w", err)
	}
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("gatex routing: snapshot scan policy: %w", err)
		}
		snap.Policies[p.ID] = p
		if p.IsDefault && p.Enabled {
			snap.DefaultPolicyID = p.ID
		}
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}

	// 2. Provider routing attributes
	prows, err := tx.QueryContext(ctx, `SELECT account_id, region, performance_tier, ttft_p99_threshold_ms, max_data_level FROM gatex_providers`)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: snapshot providers: %w", err)
	}
	for prows.Next() {
		var a ProviderAttr
		if err := prows.Scan(&a.AccountID, &a.Region, &a.PerformanceTier, &a.TTFTP99ThresholdMs, &a.MaxDataLevel); err != nil {
			_ = prows.Close()
			return nil, fmt.Errorf("gatex routing: snapshot scan provider: %w", err)
		}
		snap.Providers[a.AccountID] = a
	}
	if err := firstErr(prows.Err(), prows.Close()); err != nil {
		return nil, err
	}

	// 3. Published catalog models + primary/fallback sources
	mrows, err := tx.QueryContext(ctx, `SELECT id, code, platform, published_version_id
FROM gatex_models WHERE status = 'published' AND published_version_id IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("gatex routing: snapshot models: %w", err)
	}
	byModelID := make(map[int64]*ModelRoutingView)
	byVerID := make(map[int64]*ModelRoutingView)
	for mrows.Next() {
		var mid, vid int64
		var code, platform string
		if err := mrows.Scan(&mid, &code, &platform, &vid); err != nil {
			_ = mrows.Close()
			return nil, fmt.Errorf("gatex routing: snapshot scan model: %w", err)
		}
		mv := &ModelRoutingView{
			ModelID:           mid,
			Code:              strings.ToLower(strings.TrimSpace(code)),
			Platform:          platform,
			PrimaryAccountIDs: make(map[int64]struct{}),
		}
		snap.Models[mv.Code] = mv
		byModelID[mid] = mv
		byVerID[vid] = mv
	}
	if err := firstErr(mrows.Err(), mrows.Close()); err != nil {
		return nil, err
	}

	if len(byVerID) > 0 {
		vids := make([]int64, 0, len(byVerID))
		for vid := range byVerID {
			vids = append(vids, vid)
		}
		srows, err := tx.QueryContext(ctx, `SELECT version_id, account_id, source_role
FROM gatex_model_sources WHERE version_id = ANY($1) AND enabled
ORDER BY version_id, fallback_priority ASC, id ASC`, pq.Array(vids))
		if err != nil {
			return nil, fmt.Errorf("gatex routing: snapshot sources: %w", err)
		}
		for srows.Next() {
			var vid, aid int64
			var role string
			if err := srows.Scan(&vid, &aid, &role); err != nil {
				_ = srows.Close()
				return nil, fmt.Errorf("gatex routing: snapshot scan source: %w", err)
			}
			mv := byVerID[vid]
			if mv == nil {
				continue
			}
			if role == RoleFallback {
				mv.FallbackAccountOrder = append(mv.FallbackAccountOrder, aid)
			} else {
				mv.PrimaryAccountIDs[aid] = struct{}{}
			}
		}
		if err := firstErr(srows.Err(), srows.Close()); err != nil {
			return nil, err
		}

		// 4. Cross-model fallback targets (published targets only)
		frows, err := tx.QueryContext(ctx, `SELECT f.model_id, tm.code
FROM gatex_model_fallback_models f
JOIN gatex_models tm ON tm.id = f.fallback_model_id AND tm.status = 'published'
ORDER BY f.model_id, f.priority ASC, f.fallback_model_id ASC`)
		if err != nil {
			return nil, fmt.Errorf("gatex routing: snapshot fallback models: %w", err)
		}
		for frows.Next() {
			var mid int64
			var targetCode string
			if err := frows.Scan(&mid, &targetCode); err != nil {
				_ = frows.Close()
				return nil, fmt.Errorf("gatex routing: snapshot scan fallback model: %w", err)
			}
			if mv := byModelID[mid]; mv != nil {
				mv.FallbackModelCodes = append(mv.FallbackModelCodes, strings.ToLower(strings.TrimSpace(targetCode)))
			}
		}
		if err := firstErr(frows.Err(), frows.Close()); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("gatex routing: snapshot commit: %w", err)
	}
	return snap, nil
}

func mapPolicyPG(err error) error {
	var pe *pq.Error
	if err == nil || !errors.As(err, &pe) {
		return err
	}
	switch {
	case pe.Code == "23505" && pe.Constraint == "gatex_routing_policies_code_uidx":
		return fmt.Errorf("%w: %w", ErrPolicyCodeTaken, err)
	case pe.Code == "23505" && pe.Constraint == "gatex_routing_policies_name_uidx":
		return fmt.Errorf("%w: %w", ErrPolicyNameTaken, err)
	case pe.Code == "23503":
		return fmt.Errorf("%w: %w", ErrPolicyInUse, err)
	}
	return err
}

func nullableID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
