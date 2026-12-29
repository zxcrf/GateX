package qos

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
)

// PostgreSQL transaction-scoped advisory lock synchronizing all QoS quota writes
// so sum(min_pct) across enabled queues always equals 100 and per-model overrides
// remain conserved across concurrent queue create/disable/delete/update operations.
const qosWriteLock int64 = 0x4741544558000010

var ErrModelChanged = errors.New("gatex qos: catalog model was modified concurrently")

const maskedKeyExpr = `CASE WHEN length(btrim(k.key)) >= 24 THEN left(btrim(k.key), 4) || '****' || right(btrim(k.key), 4)
     WHEN length(btrim(k.key)) >= 12 THEN left(btrim(k.key), 4) || '****'
     ELSE '****' END`

type pgStore struct {
	db *sql.DB
}

func newPGStore(db *sql.DB) *pgStore { return &pgStore{db: db} }

func nullableID(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}

func nullableStr(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func nullableIDPtr(p *int64) any {
	if p == nil || *p <= 0 {
		return nil
	}
	return *p
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func mapQoSPG(err error) error {
	var pe *pq.Error
	if err == nil || !errors.As(err, &pe) {
		return err
	}
	switch {
	case pe.Code == "23505" && pe.Constraint == "gatex_qos_queues_code_uidx":
		return fmt.Errorf("%w: %w", ErrQueueCodeTaken, err)
	case pe.Code == "23505" && pe.Constraint == "gatex_qos_queues_name_uidx":
		return fmt.Errorf("%w: %w", ErrQueueNameTaken, err)
	case pe.Code == "23505" && pe.Constraint == "gatex_qos_templates_code_uidx":
		return fmt.Errorf("%w: %w", ErrTemplateCodeTaken, err)
	case pe.Code == "23505" && pe.Constraint == "gatex_qos_templates_name_uidx":
		return fmt.Errorf("%w: %w", ErrTemplateNameTaken, err)
	case pe.Code == "23503":
		switch pe.Constraint {
		case "gatex_qos_queues_routing_policy_id_fkey",
			"gatex_qos_templates_default_routing_policy_id_fkey",
			"gatex_api_key_qos_bindings_routing_policy_id_fkey":
			return fmt.Errorf("%w: %w", ErrPolicyNotFound, err)
		case "gatex_qos_queues_template_id_fkey":
			return fmt.Errorf("%w: %w", ErrTemplateNotFound, err)
		case "gatex_api_key_qos_bindings_queue_id_fkey",
			"gatex_user_qos_bindings_queue_id_fkey",
			"gatex_qos_model_overrides_queue_id_fkey":
			return fmt.Errorf("%w: %w", ErrQueueNotFound, err)
		case "gatex_qos_model_overrides_model_id_fkey":
			return fmt.Errorf("%w: %w", ErrModelNotFound, err)
		}
	}
	return err
}

func lockQoSTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, qosWriteLock); err != nil {
		return fmt.Errorf("gatex qos: advisory lock: %w", err)
	}
	return nil
}

/* ---------------- Settings ---------------- */

func (s *pgStore) getSettings(ctx context.Context) (Settings, error) {
	var st Settings
	err := s.db.QueryRowContext(ctx, `SELECT global_mode, updated_at FROM gatex_qos_settings WHERE id = 1`).Scan(&st.GlobalMode, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Settings{GlobalMode: ModeOff}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("gatex qos: get settings: %w", err)
	}
	return st, nil
}

func (s *pgStore) setGlobalMode(ctx context.Context, actorMemberID int64, mode string) (Settings, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !ValidGlobalMode(mode) {
		return Settings{}, invalid("global_mode", "must be off, shadow, or enforce")
	}
	var st Settings
	err := s.db.QueryRowContext(ctx, `
INSERT INTO gatex_qos_settings (id, global_mode, updated_by_member_id, updated_at)
VALUES (1, $1, $2, NOW())
ON CONFLICT (id) DO UPDATE
SET global_mode = EXCLUDED.global_mode,
    updated_by_member_id = EXCLUDED.updated_by_member_id,
    updated_at = NOW()
RETURNING global_mode, updated_at`,
		mode, nullableID(actorMemberID),
	).Scan(&st.GlobalMode, &st.UpdatedAt)
	if err != nil {
		return Settings{}, mapQoSPG(err)
	}
	return st, nil
}

/* ---------------- Templates ---------------- */

const templateSelectCols = `t.id, t.code, t.name, t.description, t.default_priority, t.default_max_wait_seconds,
  t.default_wait_depth_mode, t.default_wait_depth_value, t.default_per_user_max,
  t.default_overflow_mode, t.default_routing_policy_id, COALESCE(p.code, ''), COALESCE(p.name, ''),
  t.default_profile_isl, t.default_profile_osl, t.default_profile_cache_hit_pct,
  t.default_min_pct, t.default_max_pct, t.is_builtin, t.created_at, t.updated_at`

func scanTemplate(r interface{ Scan(...any) error }) (Template, error) {
	var t Template
	var polID sql.NullInt64
	err := r.Scan(
		&t.ID, &t.Code, &t.Name, &t.Description,
		&t.DefaultPriority, &t.DefaultMaxWaitSeconds,
		&t.DefaultWaitDepthMode, &t.DefaultWaitDepthValue, &t.DefaultPerUserMax,
		&t.DefaultOverflowMode,
		&polID, &t.DefaultRoutingPolicyCode, &t.DefaultRoutingPolicyName,
		&t.DefaultProfileISL, &t.DefaultProfileOSL, &t.DefaultProfileCacheHit,
		&t.DefaultMinPct, &t.DefaultMaxPct, &t.IsBuiltin, &t.CreatedAt, &t.UpdatedAt,
	)
	if polID.Valid {
		v := polID.Int64
		t.DefaultRoutingPolicyID = &v
	}
	return t, err
}

func (s *pgStore) listTemplates(ctx context.Context) ([]Template, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+templateSelectCols+`
FROM gatex_qos_templates t
LEFT JOIN gatex_routing_policies p ON p.id = t.default_routing_policy_id
ORDER BY t.is_builtin DESC, t.default_priority ASC, t.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: list templates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Template, 0)
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, fmt.Errorf("gatex qos: scan template: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *pgStore) getTemplate(ctx context.Context, id int64) (*Template, error) {
	t, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateSelectCols+`
FROM gatex_qos_templates t
LEFT JOIN gatex_routing_policies p ON p.id = t.default_routing_policy_id
WHERE t.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTemplateNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: get template: %w", err)
	}
	return &t, nil
}

func ensurePolicyExistsTx(ctx context.Context, tx *sql.Tx, policyID *int64) error {
	if policyID == nil || *policyID <= 0 {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gatex_routing_policies WHERE id = $1)`, *policyID).Scan(&exists); err != nil {
		return fmt.Errorf("gatex qos: check policy: %w", err)
	}
	if !exists {
		return ErrPolicyNotFound
	}
	return nil
}

func (s *pgStore) createTemplate(ctx context.Context, actorMemberID int64, in CreateTemplateInput) (*Template, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin createTemplate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensurePolicyExistsTx(ctx, tx, in.DefaultRoutingPolicyID); err != nil {
		return nil, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `
INSERT INTO gatex_qos_templates (
  code, name, description, default_priority, default_max_wait_seconds,
  default_wait_depth_mode, default_wait_depth_value, default_per_user_max, default_overflow_mode,
  default_routing_policy_id, default_profile_isl, default_profile_osl, default_profile_cache_hit_pct,
  default_min_pct, default_max_pct, is_builtin, created_by_member_id, updated_by_member_id
)
VALUES ($1,$2,$3,$4,$5,COALESCE($6,'pct'),COALESCE($7,50),$8,$9,$10,$11,$12,$13,$14,$15,FALSE,$16,$16)
RETURNING id`,
		in.Code, in.Name, in.Description, in.DefaultPriority, in.DefaultMaxWaitSeconds,
		nullableStr(in.DefaultWaitDepthMode), in.DefaultWaitDepthValue, in.DefaultPerUserMax, in.DefaultOverflowMode,
		nullableIDPtr(in.DefaultRoutingPolicyID), in.DefaultProfileISL, in.DefaultProfileOSL, in.DefaultProfileCacheHit,
		in.DefaultMinPct, in.DefaultMaxPct, nullableID(actorMemberID),
	).Scan(&id)
	if err != nil {
		return nil, mapQoSPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getTemplate(ctx, id)
}

func (s *pgStore) updateTemplate(ctx context.Context, actorMemberID, id int64, in UpdateTemplateInput) (*Template, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin updateTemplate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var curCode string
	err = tx.QueryRowContext(ctx, `SELECT code FROM gatex_qos_templates WHERE id = $1 FOR UPDATE`, id).Scan(&curCode)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTemplateNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: lock template: %w", err)
	}
	if err := ValidateUpdateTemplate(&in); err != nil {
		return nil, err
	}
	if err := ensurePolicyExistsTx(ctx, tx, in.DefaultRoutingPolicyID); err != nil {
		return nil, err
	}
	nextCode := curCode
	if in.Code != nil {
		nextCode = *in.Code
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE gatex_qos_templates SET
  code = $2, name = $3, description = $4,
  default_priority = $5, default_max_wait_seconds = $6,
  default_wait_depth_mode = COALESCE($7, default_wait_depth_mode),
  default_wait_depth_value = COALESCE($8, default_wait_depth_value),
  default_per_user_max = $9, default_overflow_mode = $10,
  default_routing_policy_id = $11, default_profile_isl = $12, default_profile_osl = $13,
  default_profile_cache_hit_pct = $14, default_min_pct = $15, default_max_pct = $16,
  updated_by_member_id = $17, updated_at = NOW()
WHERE id = $1`,
		id, nextCode, in.Name, in.Description,
		in.DefaultPriority, in.DefaultMaxWaitSeconds,
		in.DefaultWaitDepthMode, in.DefaultWaitDepthValue, in.DefaultPerUserMax, in.DefaultOverflowMode,
		nullableIDPtr(in.DefaultRoutingPolicyID), in.DefaultProfileISL, in.DefaultProfileOSL,
		in.DefaultProfileCacheHit, in.DefaultMinPct, in.DefaultMaxPct,
		nullableID(actorMemberID),
	); err != nil {
		return nil, mapQoSPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getTemplate(ctx, id)
}

func (s *pgStore) deleteTemplate(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex qos: begin deleteTemplate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM gatex_qos_templates WHERE id = $1 FOR UPDATE`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrTemplateNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex qos: lock template: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_qos_templates WHERE id = $1`, id); err != nil {
		return mapQoSPG(err)
	}
	return mapQoSPG(tx.Commit())
}

/* ---------------- Queues & Balance Invariants ---------------- */

const queueSelectCols = `q.id, q.code, q.name, q.description, q.template_id, COALESCE(t.code, ''), COALESCE(t.name, ''),
  q.priority, q.max_wait_seconds, q.wait_depth_mode, q.wait_depth_value, q.overflow_mode, q.min_pct, q.max_pct, q.hard_reserve, q.per_key_max, q.per_user_max, q.group_tag,
  q.routing_policy_id, COALESCE(p.code, ''), COALESCE(p.name, ''),
  q.profile_isl, q.profile_osl, q.profile_cache_hit_pct, q.billing_multiplier::float8, q.enabled, q.is_default,
  CASE WHEN q.is_default THEN (
    SELECT COUNT(*)
    FROM api_keys k
    JOIN gatex_members m ON m.native_user_id = k.user_id AND m.deleted_at IS NULL
    JOIN gatex_teams tm ON tm.id = m.team_id AND tm.deleted_at IS NULL
    LEFT JOIN gatex_api_key_qos_bindings b ON b.api_key_id = k.id
    LEFT JOIN gatex_qos_queues bq ON bq.id = b.queue_id AND bq.enabled
    LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = m.gatex_user_id
    LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
    WHERE k.deleted_at IS NULL AND COALESCE(bq.id, uq.id, q.id) = q.id
  ) ELSE (
    SELECT COUNT(*)
    FROM api_keys k
    JOIN gatex_members m ON m.native_user_id = k.user_id AND m.deleted_at IS NULL
    JOIN gatex_teams tm ON tm.id = m.team_id AND tm.deleted_at IS NULL
    LEFT JOIN gatex_api_key_qos_bindings b ON b.api_key_id = k.id
    LEFT JOIN gatex_qos_queues bq ON bq.id = b.queue_id AND bq.enabled
    LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = m.gatex_user_id
    LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
    WHERE k.deleted_at IS NULL AND (
      (b.queue_id = q.id) OR (bq.id IS NULL AND q.enabled AND uq.id = q.id)
    )
  ) END AS bound_key_count,
  CASE WHEN q.is_default THEN (
    SELECT COUNT(*)
    FROM gatex_users u
    LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = u.id
    LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id
    WHERE u.deleted_at IS NULL AND (ub.queue_id IS NULL OR ub.queue_id = q.id OR uq.enabled = FALSE)
  ) ELSE (
    SELECT COUNT(*)
    FROM gatex_users u
    JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = u.id
    WHERE u.deleted_at IS NULL AND ub.queue_id = q.id
  ) END AS bound_user_count,
  q.created_at, q.updated_at`

func scanQueue(r interface{ Scan(...any) error }) (Queue, error) {
	var q Queue
	var tplID, polID sql.NullInt64
	err := r.Scan(
		&q.ID, &q.Code, &q.Name, &q.Description, &tplID, &q.TemplateCode, &q.TemplateName,
		&q.Priority, &q.MaxWaitSeconds, &q.WaitDepthMode, &q.WaitDepthValue, &q.OverflowMode, &q.MinPct, &q.MaxPct, &q.HardReserve, &q.PerKeyMax, &q.PerUserMax, &q.GroupTag,
		&polID, &q.RoutingPolicyCode, &q.RoutingPolicyName,
		&q.ProfileISL, &q.ProfileOSL, &q.ProfileCacheHit, &q.BillingMultiplier, &q.Enabled, &q.IsDefault,
		&q.BoundKeyCount, &q.BoundUserCount, &q.CreatedAt, &q.UpdatedAt,
	)
	if tplID.Valid {
		v := tplID.Int64
		q.TemplateID = &v
	}
	if polID.Valid {
		v := polID.Int64
		q.RoutingPolicyID = &v
	}
	return q, err
}

func (s *pgStore) listQueues(ctx context.Context) ([]Queue, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+queueSelectCols+`
FROM gatex_qos_queues q
LEFT JOIN gatex_qos_templates t ON t.id = q.template_id
LEFT JOIN gatex_routing_policies p ON p.id = q.routing_policy_id
ORDER BY q.is_default ASC, q.priority ASC, q.id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: list queues: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Queue, 0)
	for rows.Next() {
		q, err := scanQueue(rows)
		if err != nil {
			return nil, fmt.Errorf("gatex qos: scan queue: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *pgStore) getQueue(ctx context.Context, id int64) (*Queue, error) {
	q, err := scanQueue(s.db.QueryRowContext(ctx, `SELECT `+queueSelectCols+`
FROM gatex_qos_queues q
LEFT JOIN gatex_qos_templates t ON t.id = q.template_id
LEFT JOIN gatex_routing_policies p ON p.id = q.routing_policy_id
WHERE q.id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrQueueNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: get queue: %w", err)
	}
	return &q, nil
}

// rebalanceDefaultTx guarantees sum(min_pct) across all enabled queues === 100
// and enforces default.max_pct >= default.min_pct so default can never invert.
func rebalanceDefaultTx(ctx context.Context, tx *sql.Tx) error {
	var used int
	if err := tx.QueryRowContext(ctx, `
SELECT COALESCE(SUM(min_pct), 0)
FROM gatex_qos_queues
WHERE enabled AND NOT is_default`).Scan(&used); err != nil {
		return fmt.Errorf("gatex qos: sum min_pct: %w", err)
	}
	if used > 100 {
		return ErrMinPctExceeded
	}
	rem := 100 - used
	if _, err := tx.ExecContext(ctx, `
UPDATE gatex_qos_queues
SET min_pct = $1,
    max_pct = GREATEST(max_pct, $1),
    updated_at = NOW()
WHERE is_default`, rem); err != nil {
		return mapQoSPG(err)
	}
	return nil
}

func defaultQueueIDTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM gatex_qos_queues WHERE is_default`).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("gatex qos: find default queue: %w", err)
	}
	return id, nil
}

// syncModelOverridesOnCreateTx ensures models with qos_override_enabled=TRUE gain
// a (model_id, queue_id, 0, max_pct) row (and a default row if missing).
func syncModelOverridesOnCreateTx(ctx context.Context, tx *sql.Tx, queueID int64, maxPct int) error {
	defaultID, err := defaultQueueIDTx(ctx, tx)
	if err != nil {
		return err
	}
	mrows, err := tx.QueryContext(ctx, `SELECT id FROM gatex_models WHERE qos_override_enabled`)
	if err != nil {
		return fmt.Errorf("gatex qos: override models: %w", err)
	}
	var modelIDs []int64
	for mrows.Next() {
		var mid int64
		if err := mrows.Scan(&mid); err != nil {
			_ = mrows.Close()
			return err
		}
		modelIDs = append(modelIDs, mid)
	}
	if err := firstErr(mrows.Err(), mrows.Close()); err != nil {
		return err
	}
	for _, mid := range modelIDs {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_qos_model_overrides (model_id, queue_id, min_pct, max_pct, updated_at)
VALUES ($1, $2, 0, $3, NOW())
ON CONFLICT (model_id, queue_id) DO NOTHING`, mid, queueID, maxPct); err != nil {
			return mapQoSPG(err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_qos_model_overrides (model_id, queue_id, min_pct, max_pct, updated_at)
VALUES ($1, $2, 100, 100, NOW())
ON CONFLICT (model_id, queue_id) DO NOTHING`, mid, defaultID); err != nil {
			return mapQoSPG(err)
		}
	}
	return nil
}

// syncModelOverridesOnDisableOrDeleteTx refunds the target queue's min_pct back
// to each overridden model's default queue and bumps default.max_pct >= default.min_pct.
func syncModelOverridesOnDisableOrDeleteTx(ctx context.Context, tx *sql.Tx, queueID int64, deleteRow bool) error {
	defaultID, err := defaultQueueIDTx(ctx, tx)
	if err != nil || defaultID == queueID {
		return err
	}
	rows, err := tx.QueryContext(ctx, `
SELECT o.model_id, o.min_pct
FROM gatex_qos_model_overrides o
JOIN gatex_models m ON m.id = o.model_id AND m.qos_override_enabled
WHERE o.queue_id = $1`, queueID)
	if err != nil {
		return fmt.Errorf("gatex qos: query overrides for refund: %w", err)
	}
	type refund struct {
		modelID int64
		minPct  int
	}
	var list []refund
	for rows.Next() {
		var r refund
		if err := rows.Scan(&r.modelID, &r.minPct); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, r := range list {
		if r.minPct > 0 {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_qos_model_overrides (model_id, queue_id, min_pct, max_pct, updated_at)
VALUES ($1, $2, $3::smallint, GREATEST($3::smallint, 100::smallint), NOW())
ON CONFLICT (model_id, queue_id) DO UPDATE
SET min_pct = LEAST(100, gatex_qos_model_overrides.min_pct + EXCLUDED.min_pct),
    max_pct = GREATEST(gatex_qos_model_overrides.max_pct, LEAST(100, gatex_qos_model_overrides.min_pct + EXCLUDED.min_pct)),
    updated_at = NOW()`, r.modelID, defaultID, r.minPct); err != nil {
				return mapQoSPG(err)
			}
		}
		if deleteRow {
			if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_qos_model_overrides WHERE model_id = $1 AND queue_id = $2`, r.modelID, queueID); err != nil {
				return mapQoSPG(err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE gatex_qos_model_overrides SET min_pct = 0, updated_at = NOW() WHERE model_id = $1 AND queue_id = $2`, r.modelID, queueID); err != nil {
				return mapQoSPG(err)
			}
		}
	}
	return nil
}

// checkFallbackSourcesBoundedTx rejects overflow_mode='fallback' queues if any
// published (or queued-for-publish) catalog model has an enabled fallback source
// whose account allows unlimited concurrency (concurrency <= 0).
func checkFallbackSourcesBoundedTx(ctx context.Context, tx *sql.Tx) error {
	var hasUnlimited bool
	err := tx.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM gatex_model_sources s
  JOIN gatex_models m ON (m.published_version_id = s.version_id OR m.pending_version_id = s.version_id)
  JOIN accounts a ON a.id = s.account_id
  WHERE s.source_role = 'fallback'
    AND s.enabled
    AND a.deleted_at IS NULL
    AND a.concurrency <= 0
)`).Scan(&hasUnlimited)
	if err != nil {
		return fmt.Errorf("gatex qos: check fallback concurrency cost gate: %w", err)
	}
	if hasUnlimited {
		return ErrFallbackSourceUnlimited
	}
	return nil
}

func (s *pgStore) hasOverflowFallbackQueue(ctx context.Context) (bool, error) {
	var has bool
	err := s.db.QueryRowContext(ctx, `
SELECT EXISTS (
  SELECT 1 FROM gatex_qos_queues WHERE enabled AND overflow_mode = 'fallback'
)`).Scan(&has)
	if err != nil {
		return false, fmt.Errorf("gatex qos: check overflow fallback queue: %w", err)
	}
	return has, nil
}

func ensureTemplateExistsTx(ctx context.Context, tx *sql.Tx, templateID *int64) error {
	if templateID == nil || *templateID <= 0 {
		return nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gatex_qos_templates WHERE id = $1)`, *templateID).Scan(&exists); err != nil {
		return fmt.Errorf("gatex qos: check template: %w", err)
	}
	if !exists {
		return ErrTemplateNotFound
	}
	return nil
}

func verifyAPIKeysExistTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	dedup := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, invalid("api_key_ids", "must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedup = append(dedup, id)
	}
	var found int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM api_keys WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(dedup)).Scan(&found); err != nil {
		return nil, fmt.Errorf("gatex qos: verify api keys: %w", err)
	}
	if found != len(dedup) {
		return nil, ErrAPIKeyNotFound
	}
	return dedup, nil
}

func (s *pgStore) createQueue(ctx context.Context, actorMemberID int64, in CreateQueueInput) (*Queue, error) {
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin createQueue: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockQoSTx(ctx, tx); err != nil {
		return nil, err
	}
	if err := ensurePolicyExistsTx(ctx, tx, in.RoutingPolicyID); err != nil {
		return nil, err
	}
	if err := ensureTemplateExistsTx(ctx, tx, in.TemplateID); err != nil {
		return nil, err
	}
	if enabled && in.OverflowMode == OverflowFallback {
		if err := checkFallbackSourcesBoundedTx(ctx, tx); err != nil {
			return nil, err
		}
	}
	keys, err := verifyAPIKeysExistTx(ctx, tx, in.APIKeyIDs)
	if err != nil {
		return nil, err
	}
	if len(keys) > 0 && !enabled {
		return nil, invalid("enabled", "cannot assign API keys to a disabled queue")
	}

	var id int64
	err = tx.QueryRowContext(ctx, `
INSERT INTO gatex_qos_queues (
  code, name, description, template_id, priority, max_wait_seconds,
  wait_depth_mode, wait_depth_value, overflow_mode,
  min_pct, max_pct, hard_reserve, per_key_max, per_user_max, group_tag, routing_policy_id,
  profile_isl, profile_osl, profile_cache_hit_pct, enabled, is_default,
  created_by_member_id, updated_by_member_id, billing_multiplier
)
VALUES ($1,$2,$3,$4,$5,$6,COALESCE($7,'pct'),COALESCE($8,50),$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,FALSE,$21,$21,COALESCE($22::numeric, 1.00))
RETURNING id`,
		in.Code, in.Name, in.Description, nullableIDPtr(in.TemplateID),
		in.Priority, in.MaxWaitSeconds, nullableStr(in.WaitDepthMode), in.WaitDepthValue, in.OverflowMode,
		in.MinPct, in.MaxPct, in.HardReserve, in.PerKeyMax, in.PerUserMax, in.GroupTag, nullableIDPtr(in.RoutingPolicyID),
		in.ProfileISL, in.ProfileOSL, in.ProfileCacheHit, enabled,
		nullableID(actorMemberID), in.BillingMultiplier,
	).Scan(&id)
	if err != nil {
		return nil, mapQoSPG(err)
	}
	if err := rebalanceDefaultTx(ctx, tx); err != nil {
		return nil, err
	}
	if enabled {
		if err := syncModelOverridesOnCreateTx(ctx, tx, id, in.MaxPct); err != nil {
			return nil, err
		}
	}
	for _, kid := range keys {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_api_key_qos_bindings (api_key_id, queue_id, updated_by_member_id, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (api_key_id) DO UPDATE
SET queue_id = EXCLUDED.queue_id,
    updated_by_member_id = EXCLUDED.updated_by_member_id,
    updated_at = NOW()`, kid, id, nullableID(actorMemberID)); err != nil {
			return nil, mapQoSPG(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getQueue(ctx, id)
}

func (s *pgStore) updateQueue(ctx context.Context, actorMemberID, id int64, in UpdateQueueInput) (*Queue, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin updateQueue: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockQoSTx(ctx, tx); err != nil {
		return nil, err
	}
	var curCode string
	var curMin int
	var curEnabled, isDefault bool
	err = tx.QueryRowContext(ctx, `
SELECT code, min_pct, enabled, is_default
FROM gatex_qos_queues WHERE id = $1 FOR UPDATE`, id).Scan(&curCode, &curMin, &curEnabled, &isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrQueueNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: lock queue: %w", err)
	}
	if err := ValidateUpdateQueue(&in, isDefault); err != nil {
		return nil, err
	}
	if err := ensurePolicyExistsTx(ctx, tx, in.RoutingPolicyID); err != nil {
		return nil, err
	}
	if err := ensureTemplateExistsTx(ctx, tx, in.TemplateID); err != nil {
		return nil, err
	}
	if curEnabled && in.OverflowMode == OverflowFallback {
		if err := checkFallbackSourcesBoundedTx(ctx, tx); err != nil {
			return nil, err
		}
	}

	nextCode := curCode
	if in.Code != nil {
		nextCode = *in.Code
	}
	nextMin := curMin
	if in.MinPct != nil {
		nextMin = *in.MinPct
	}
	if in.MaxPct < nextMin {
		return nil, invalid("max_pct", "must be greater than or equal to min_pct")
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE gatex_qos_queues SET
  code = $2, name = $3, description = $4, template_id = $5,
  priority = $6, max_wait_seconds = $7,
  wait_depth_mode = COALESCE($8, wait_depth_mode),
  wait_depth_value = COALESCE($9, wait_depth_value),
  overflow_mode = $10,
  min_pct = $11, max_pct = $12, hard_reserve = $13, per_key_max = $14,
  per_user_max = $15, group_tag = $16,
  routing_policy_id = $17, profile_isl = $18, profile_osl = $19,
  profile_cache_hit_pct = $20, updated_by_member_id = $21,
  billing_multiplier = COALESCE($22::numeric, billing_multiplier), updated_at = NOW()
WHERE id = $1`,
		id, nextCode, in.Name, in.Description, nullableIDPtr(in.TemplateID),
		in.Priority, in.MaxWaitSeconds, in.WaitDepthMode, in.WaitDepthValue, in.OverflowMode,
		nextMin, in.MaxPct, in.HardReserve, in.PerKeyMax,
		in.PerUserMax, in.GroupTag,
		nullableIDPtr(in.RoutingPolicyID), in.ProfileISL, in.ProfileOSL,
		in.ProfileCacheHit, nullableID(actorMemberID), in.BillingMultiplier,
	); err != nil {
		return nil, mapQoSPG(err)
	}
	if err := rebalanceDefaultTx(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getQueue(ctx, id)
}

func (s *pgStore) setQueueEnabled(ctx context.Context, actorMemberID, id int64, enabled bool) (*Queue, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin setQueueEnabled: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockQoSTx(ctx, tx); err != nil {
		return nil, err
	}
	var curEnabled, isDefault bool
	var curOverflow string
	var curMaxPct int
	err = tx.QueryRowContext(ctx, `
SELECT enabled, is_default, overflow_mode, max_pct
FROM gatex_qos_queues WHERE id = $1 FOR UPDATE`, id).Scan(&curEnabled, &isDefault, &curOverflow, &curMaxPct)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrQueueNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: lock queue: %w", err)
	}
	if isDefault && !enabled {
		return nil, ErrDefaultQueueLocked
	}
	if enabled && curOverflow == OverflowFallback {
		if err := checkFallbackSourcesBoundedTx(ctx, tx); err != nil {
			return nil, err
		}
	}
	if curEnabled != enabled {
		if _, err := tx.ExecContext(ctx, `
UPDATE gatex_qos_queues SET enabled = $2, updated_by_member_id = $3, updated_at = NOW()
WHERE id = $1`, id, enabled, nullableID(actorMemberID)); err != nil {
			return nil, mapQoSPG(err)
		}
		if err := rebalanceDefaultTx(ctx, tx); err != nil {
			return nil, err
		}
		if !enabled {
			if err := syncModelOverridesOnDisableOrDeleteTx(ctx, tx, id, false); err != nil {
				return nil, err
			}
		} else {
			if err := syncModelOverridesOnCreateTx(ctx, tx, id, curMaxPct); err != nil {
				return nil, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getQueue(ctx, id)
}

func (s *pgStore) deleteQueue(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex qos: begin deleteQueue: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockQoSTx(ctx, tx); err != nil {
		return err
	}
	var isDefault bool
	err = tx.QueryRowContext(ctx, `SELECT is_default FROM gatex_qos_queues WHERE id = $1 FOR UPDATE`, id).Scan(&isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrQueueNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex qos: lock queue: %w", err)
	}
	if isDefault {
		return ErrDefaultQueueLocked
	}
	if err := syncModelOverridesOnDisableOrDeleteTx(ctx, tx, id, true); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_api_key_qos_bindings SET queue_id = NULL, updated_at = NOW() WHERE queue_id = $1`, id); err != nil {
		return mapQoSPG(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE gatex_user_qos_bindings SET queue_id = NULL, updated_at = NOW() WHERE queue_id = $1`, id); err != nil {
		return mapQoSPG(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_qos_queues WHERE id = $1`, id); err != nil {
		return mapQoSPG(err)
	}
	if err := rebalanceDefaultTx(ctx, tx); err != nil {
		return err
	}
	return mapQoSPG(tx.Commit())
}

/* ---------------- API Key Queue Bindings, VIP & Listing ---------------- */

func (s *pgStore) bindQueueKeys(ctx context.Context, actorMemberID, queueID int64, in BindKeysInput) error {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "add"
	}
	if mode != "add" && mode != "replace" {
		return invalid("mode", "must be add or replace")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex qos: begin bindQueueKeys: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var enabled, isDefault bool
	err = tx.QueryRowContext(ctx, `SELECT enabled, is_default FROM gatex_qos_queues WHERE id = $1 FOR UPDATE`, queueID).Scan(&enabled, &isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrQueueNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex qos: lock queue: %w", err)
	}
	if !enabled {
		return invalid("queue_id", "cannot assign keys to a disabled queue")
	}
	keys, err := verifyAPIKeysExistTx(ctx, tx, in.APIKeyIDs)
	if err != nil {
		return err
	}
	if mode == "replace" {
		if _, err := tx.ExecContext(ctx, `
UPDATE gatex_api_key_qos_bindings SET queue_id = NULL, updated_by_member_id = $2, updated_at = NOW()
WHERE queue_id = $1`, queueID, nullableID(actorMemberID)); err != nil {
			return mapQoSPG(err)
		}
	}
	var targetVal any = queueID
	if isDefault && mode == "add" {
		targetVal = queueID
	}
	for _, kid := range keys {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_api_key_qos_bindings (api_key_id, queue_id, updated_by_member_id, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (api_key_id) DO UPDATE
SET queue_id = EXCLUDED.queue_id,
    updated_by_member_id = EXCLUDED.updated_by_member_id,
    updated_at = NOW()`, kid, targetVal, nullableID(actorMemberID)); err != nil {
			return mapQoSPG(err)
		}
	}
	return mapQoSPG(tx.Commit())
}

func (s *pgStore) unbindQueueKey(ctx context.Context, actorMemberID, queueID, keyID int64) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gatex_qos_queues WHERE id = $1)`, queueID).Scan(&exists); err != nil {
		return fmt.Errorf("gatex qos: check queue: %w", err)
	}
	if !exists {
		return ErrQueueNotFound
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE gatex_api_key_qos_bindings
SET queue_id = NULL, updated_by_member_id = $3, updated_at = NOW()
WHERE api_key_id = $1 AND queue_id = $2`, keyID, queueID, nullableID(actorMemberID))
	if err != nil {
		return mapQoSPG(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var keyExists bool
		_ = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND deleted_at IS NULL)`, keyID).Scan(&keyExists)
		if !keyExists {
			return ErrAPIKeyNotFound
		}
	}
	return nil
}

const bindableKeySelectCols = `
SELECT k.id, k.name, ` + maskedKeyExpr + `, k.status,
  t.id, t.code, t.name, m.id, u.id, u.email, u.display_name, u.is_vip,
  COALESCE(q.id, uq.id, dq.id), COALESCE(q.code, uq.code, dq.code, 'default'), COALESCE(q.name, uq.name, dq.name, 'default 默认队列'),
  (q.id IS NULL AND uq.id IS NOT NULL), uq.id, COALESCE(uq.name, ''),
  COALESCE(b.is_vip, FALSE), b.vip_granted_at, b.per_key_max_override, b.routing_policy_id, COALESCE(rp.name, '')`

const bindableKeyFromJoin = `
FROM api_keys k
JOIN gatex_members m ON m.native_user_id = k.user_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_api_key_qos_bindings b ON b.api_key_id = k.id
LEFT JOIN gatex_qos_queues q ON q.id = b.queue_id AND q.enabled
LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = m.gatex_user_id
LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
LEFT JOIN gatex_qos_queues dq ON dq.is_default
LEFT JOIN gatex_routing_policies rp ON rp.id = b.routing_policy_id`

func scanBindableKey(r interface{ Scan(...any) error }) (BindableKey, error) {
	var item BindableKey
	var qid, uqid, perKeyMax, polID sql.NullInt64
	var vipAt sql.NullTime
	if err := r.Scan(
		&item.APIKeyID, &item.KeyName, &item.MaskedKey, &item.Status,
		&item.TeamID, &item.TeamCode, &item.TeamName, &item.MemberID,
		&item.GatexUserID, &item.UserEmail, &item.UserDisplayName, &item.UserIsVIP,
		&qid, &item.QueueCode, &item.QueueName,
		&item.InheritedFromUser, &uqid, &item.UserQueueName,
		&item.KeyIsVIP, &vipAt, &perKeyMax, &polID, &item.RoutingPolicyName,
	); err != nil {
		return BindableKey{}, err
	}
	if qid.Valid {
		v := qid.Int64
		item.QueueID = &v
	}
	if uqid.Valid {
		v := uqid.Int64
		item.UserQueueID = &v
	}
	if vipAt.Valid {
		v := vipAt.Time
		item.VIPGrantedAt = &v
	}
	if perKeyMax.Valid {
		v := int(perKeyMax.Int64)
		item.PerKeyMaxOverride = &v
	}
	if polID.Valid {
		v := polID.Int64
		item.RoutingPolicyID = &v
	}
	return item, nil
}

func (s *pgStore) getBindableKeyByID(ctx context.Context, keyID int64) (*BindableKey, error) {
	item, err := scanBindableKey(s.db.QueryRowContext(ctx,
		bindableKeySelectCols+bindableKeyFromJoin+
			` WHERE k.id = $1 AND k.deleted_at IS NULL AND m.deleted_at IS NULL AND t.deleted_at IS NULL`,
		keyID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrAPIKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("gatex qos: get bindable key: %w", err)
	}
	return &item, nil
}

func (s *pgStore) listBindableKeys(ctx context.Context, f KeyQuery) ([]BindableKey, int, error) {
	page, size := f.Page, f.PageSize
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	where := ` WHERE k.deleted_at IS NULL AND m.deleted_at IS NULL AND t.deleted_at IS NULL`
	args := make([]any, 0, 6)
	addArg := func(expr string, v any) {
		args = append(args, v)
		where += ` AND ` + expr + strconv.Itoa(len(args))
	}
	if f.TeamID > 0 {
		addArg(`m.team_id = $`, f.TeamID)
	}
	if f.Unbound && f.AssignableForQueueID > 0 {
		args = append(args, f.AssignableForQueueID)
		where += ` AND (b.queue_id IS NULL OR q.id IS NULL OR q.id <> $` + strconv.Itoa(len(args)) + `)`
	} else if f.Unbound {
		where += ` AND (b.queue_id IS NULL OR q.id IS NULL OR q.is_default) AND (uq.id IS NULL OR uq.is_default)`
	} else if f.QueueID != nil && *f.QueueID > 0 {
		args = append(args, *f.QueueID)
		p := strconv.Itoa(len(args))
		where += ` AND (b.queue_id = $` + p + ` OR (q.id IS NULL AND uq.id = $` + p + `))`
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + escapeLike(q) + "%"
		args = append(args, like)
		p := strconv.Itoa(len(args))
		where += ` AND (k.name ILIKE $` + p + ` ESCAPE '\' OR u.email ILIKE $` + p + ` ESCAPE '\' OR u.display_name ILIKE $` + p + ` ESCAPE '\' OR t.name ILIKE $` + p + ` ESCAPE '\')`
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+bindableKeyFromJoin+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("gatex qos: count bindable keys: %w", err)
	}

	limit, offset := size, (page-1)*size
	args = append(args, limit, offset)
	limP := strconv.Itoa(len(args) - 1)
	offP := strconv.Itoa(len(args))
	rows, err := s.db.QueryContext(ctx, bindableKeySelectCols+bindableKeyFromJoin+where+` ORDER BY k.id DESC LIMIT $`+limP+` OFFSET $`+offP, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("gatex qos: list bindable keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]BindableKey, 0)
	for rows.Next() {
		item, err := scanBindableKey(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("gatex qos: scan bindable key: %w", err)
		}
		out = append(out, item)
	}
	return out, total, rows.Err()
}

func (s *pgStore) setAPIKeyQoS(ctx context.Context, actorMemberID, keyID int64, in APIKeyQoSInput) (*BindableKey, error) {
	if in.PerKeyMaxOverride != nil && *in.PerKeyMaxOverride < 0 {
		return nil, invalid("per_key_max_override", "must be non-negative")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: begin setAPIKeyQoS: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM api_keys WHERE id = $1 AND deleted_at IS NULL)`, keyID).Scan(&exists); err != nil {
		return nil, fmt.Errorf("gatex qos: check key: %w", err)
	}
	if !exists {
		return nil, ErrAPIKeyNotFound
	}
	if in.QueueID != nil && *in.QueueID > 0 {
		var qEnabled bool
		err := tx.QueryRowContext(ctx, `SELECT enabled FROM gatex_qos_queues WHERE id = $1`, *in.QueueID).Scan(&qEnabled)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrQueueNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("gatex qos: check queue: %w", err)
		}
		if !qEnabled {
			return nil, invalid("queue_id", "cannot assign a key to a disabled queue")
		}
	}
	if err := ensurePolicyExistsTx(ctx, tx, in.RoutingPolicyID); err != nil {
		return nil, err
	}

	var curQueueID, curPerKey, curPol sql.NullInt64
	var curVIP bool
	var curVIPAt sql.NullTime
	err = tx.QueryRowContext(ctx, `
SELECT queue_id, is_vip, vip_granted_at, per_key_max_override, routing_policy_id
FROM gatex_api_key_qos_bindings WHERE api_key_id = $1 FOR UPDATE`, keyID).
		Scan(&curQueueID, &curVIP, &curVIPAt, &curPerKey, &curPol)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("gatex qos: lock key binding: %w", err)
	}

	nextQueue := curQueueID
	if in.QueueID != nil {
		if *in.QueueID <= 0 {
			nextQueue = sql.NullInt64{}
		} else {
			nextQueue = sql.NullInt64{Int64: *in.QueueID, Valid: true}
		}
	}
	nextVIP := curVIP
	nextVIPAt := curVIPAt
	if in.IsVIP != nil {
		nextVIP = *in.IsVIP
		if nextVIP {
			if !nextVIPAt.Valid {
				nextVIPAt = sql.NullTime{Time: time.Now(), Valid: true}
			}
		} else {
			nextVIPAt = sql.NullTime{}
		}
	}
	nextPerKey := curPerKey
	if in.ClearPerKeyMax {
		nextPerKey = sql.NullInt64{}
	} else if in.PerKeyMaxOverride != nil {
		nextPerKey = sql.NullInt64{Int64: int64(*in.PerKeyMaxOverride), Valid: true}
	}
	nextPol := curPol
	if in.RoutingPolicyID != nil {
		if *in.RoutingPolicyID <= 0 {
			nextPol = sql.NullInt64{}
		} else {
			nextPol = sql.NullInt64{Int64: *in.RoutingPolicyID, Valid: true}
		}
	}

	if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_api_key_qos_bindings (
  api_key_id, queue_id, is_vip, vip_granted_at, per_key_max_override, routing_policy_id, updated_by_member_id, updated_at
)
VALUES ($1,$2,$3,$4,$5,$6,$7,NOW())
ON CONFLICT (api_key_id) DO UPDATE
SET queue_id = EXCLUDED.queue_id,
    is_vip = EXCLUDED.is_vip,
    vip_granted_at = EXCLUDED.vip_granted_at,
    per_key_max_override = EXCLUDED.per_key_max_override,
    routing_policy_id = EXCLUDED.routing_policy_id,
    updated_by_member_id = EXCLUDED.updated_by_member_id,
    updated_at = NOW()`,
		keyID, nextQueue, nextVIP, nextVIPAt, nextPerKey, nextPol, nullableID(actorMemberID),
	); err != nil {
		return nil, mapQoSPG(err)
	}
	if err := tx.Commit(); err != nil {
		return nil, mapQoSPG(err)
	}
	return s.getBindableKeyByID(ctx, keyID)
}

func verifyUsersExistTx(ctx context.Context, tx *sql.Tx, ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	dedup := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, invalid("user_ids", "must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		dedup = append(dedup, id)
	}
	var found int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM gatex_users WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(dedup)).Scan(&found); err != nil {
		return nil, fmt.Errorf("gatex qos: verify users: %w", err)
	}
	if found != len(dedup) {
		return nil, ErrUserNotFound
	}
	return dedup, nil
}

func (s *pgStore) bindQueueUsers(ctx context.Context, actorMemberID, queueID int64, in BindUsersInput) error {
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "add"
	}
	if mode != "add" && mode != "replace" {
		return invalid("mode", "must be add or replace")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex qos: begin bindQueueUsers: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT enabled FROM gatex_qos_queues WHERE id = $1 FOR UPDATE`, queueID).Scan(&enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrQueueNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex qos: lock queue: %w", err)
	}
	if !enabled {
		return invalid("queue_id", "cannot assign users to a disabled queue")
	}
	users, err := verifyUsersExistTx(ctx, tx, in.UserIDs)
	if err != nil {
		return err
	}
	if mode == "replace" {
		if _, err := tx.ExecContext(ctx, `
UPDATE gatex_user_qos_bindings SET queue_id = NULL, updated_by_member_id = $2, updated_at = NOW()
WHERE queue_id = $1`, queueID, nullableID(actorMemberID)); err != nil {
			return mapQoSPG(err)
		}
	}
	for _, uid := range users {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_user_qos_bindings (gatex_user_id, queue_id, updated_by_member_id, updated_at)
VALUES ($1, $2, $3, NOW())
ON CONFLICT (gatex_user_id) DO UPDATE
SET queue_id = EXCLUDED.queue_id,
    updated_by_member_id = EXCLUDED.updated_by_member_id,
    updated_at = NOW()`, uid, queueID, nullableID(actorMemberID)); err != nil {
			return mapQoSPG(err)
		}
	}
	return mapQoSPG(tx.Commit())
}

func (s *pgStore) unbindQueueUser(ctx context.Context, actorMemberID, queueID, userID int64) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gatex_qos_queues WHERE id = $1)`, queueID).Scan(&exists); err != nil {
		return fmt.Errorf("gatex qos: check queue: %w", err)
	}
	if !exists {
		return ErrQueueNotFound
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE gatex_user_qos_bindings
SET queue_id = NULL, updated_by_member_id = $3, updated_at = NOW()
WHERE gatex_user_id = $1 AND queue_id = $2`, userID, queueID, nullableID(actorMemberID))
	if err != nil {
		return mapQoSPG(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var userExists bool
		_ = s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gatex_users WHERE id = $1 AND deleted_at IS NULL)`, userID).Scan(&userExists)
		if !userExists {
			return ErrUserNotFound
		}
	}
	return nil
}

func (s *pgStore) listBindableUsers(ctx context.Context, f UserQuery) ([]BindableUser, int, error) {
	page, size := f.Page, f.PageSize
	if page <= 0 {
		page = 1
	}
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	const fromJoin = `
FROM gatex_users u
LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = u.id
LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
LEFT JOIN gatex_qos_queues dq ON dq.is_default`
	where := ` WHERE u.deleted_at IS NULL`
	args := make([]any, 0, 4)
	if f.AssignableForQueueID > 0 {
		args = append(args, f.AssignableForQueueID)
		where += ` AND (ub.queue_id IS NULL OR ub.queue_id <> $` + strconv.Itoa(len(args)) + `)`
	} else if f.Unbound {
		where += ` AND (ub.queue_id IS NULL OR uq.id IS NULL OR uq.is_default)`
	} else if f.QueueID != nil && *f.QueueID > 0 {
		args = append(args, *f.QueueID)
		where += ` AND ub.queue_id = $` + strconv.Itoa(len(args))
	}
	if q := strings.TrimSpace(f.Search); q != "" {
		like := "%" + escapeLike(q) + "%"
		args = append(args, like)
		p := strconv.Itoa(len(args))
		where += ` AND (u.email ILIKE $` + p + ` ESCAPE '\' OR u.display_name ILIKE $` + p + ` ESCAPE '\' OR EXISTS (` +
			`SELECT 1 FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id AND t.deleted_at IS NULL ` +
			`WHERE m.gatex_user_id = u.id AND m.deleted_at IS NULL AND (t.name ILIKE $` + p + ` ESCAPE '\' OR t.code ILIKE $` + p + ` ESCAPE '\')))`
	}

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*)`+fromJoin+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("gatex qos: count bindable users: %w", err)
	}

	limit, offset := size, (page-1)*size
	args = append(args, limit, offset)
	limP := strconv.Itoa(len(args) - 1)
	offP := strconv.Itoa(len(args))
	rows, err := s.db.QueryContext(ctx, `
SELECT u.id, u.email, u.display_name, u.status, u.is_vip,
  COALESCE((
    SELECT array_agg(DISTINCT t.name ORDER BY t.name)
    FROM gatex_members m
    JOIN gatex_teams t ON t.id = m.team_id AND t.deleted_at IS NULL
    WHERE m.gatex_user_id = u.id AND m.deleted_at IS NULL
  ), '{}'),
  COALESCE((
    SELECT COUNT(*)
    FROM api_keys k
    JOIN gatex_members m ON m.native_user_id = k.user_id AND m.deleted_at IS NULL
    JOIN gatex_teams t ON t.id = m.team_id AND t.deleted_at IS NULL
    WHERE m.gatex_user_id = u.id AND k.deleted_at IS NULL
  ), 0),
  COALESCE(uq.id, dq.id),
  COALESCE(uq.code, dq.code, 'default'),
  COALESCE(uq.name, dq.name, 'default 默认队列'),
  (uq.id IS NULL OR COALESCE(uq.is_default, FALSE))`+
		fromJoin+where+` ORDER BY u.id DESC LIMIT $`+limP+` OFFSET $`+offP, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("gatex qos: list bindable users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]BindableUser, 0)
	for rows.Next() {
		var item BindableUser
		var teams pq.StringArray
		var qid sql.NullInt64
		if err := rows.Scan(
			&item.UserID, &item.Email, &item.DisplayName, &item.Status, &item.IsVIP,
			&teams, &item.KeyCount,
			&qid, &item.QueueCode, &item.QueueName, &item.IsDefault,
		); err != nil {
			return nil, 0, fmt.Errorf("gatex qos: scan bindable user: %w", err)
		}
		if teams == nil {
			teams = []string{}
		}
		item.Teams = []string(teams)
		if qid.Valid {
			v := qid.Int64
			item.QueueID = &v
		}
		out = append(out, item)
	}
	return out, total, rows.Err()
}

/* ---------------- VIP Management ---------------- */

func (s *pgStore) listVIPs(ctx context.Context) (VIPList, error) {
	out := VIPList{Users: make([]VIPUserItem, 0), Keys: make([]VIPKeyItem, 0)}

	urows, err := s.db.QueryContext(ctx, `
SELECT u.id, u.email, u.display_name, u.status, u.is_vip, u.vip_granted_at,
  COALESCE(array_agg(DISTINCT t.name) FILTER (WHERE m.id IS NOT NULL AND m.deleted_at IS NULL AND t.deleted_at IS NULL), '{}')
FROM gatex_users u
LEFT JOIN gatex_members m ON m.gatex_user_id = u.id
LEFT JOIN gatex_teams t ON t.id = m.team_id
WHERE u.deleted_at IS NULL AND u.is_vip
GROUP BY u.id, u.email, u.display_name, u.status, u.is_vip, u.vip_granted_at
ORDER BY u.vip_granted_at DESC NULLS LAST, u.id ASC`)
	if err != nil {
		return VIPList{}, fmt.Errorf("gatex qos: list vip users: %w", err)
	}
	defer func() { _ = urows.Close() }()
	for urows.Next() {
		var u VIPUserItem
		var vipAt sql.NullTime
		var teams pq.StringArray
		if err := urows.Scan(&u.UserID, &u.Email, &u.DisplayName, &u.Status, &u.IsVIP, &vipAt, &teams); err != nil {
			return VIPList{}, fmt.Errorf("gatex qos: scan vip user: %w", err)
		}
		if vipAt.Valid {
			v := vipAt.Time
			u.VIPGrantedAt = &v
		}
		if teams == nil {
			teams = []string{}
		}
		u.Teams = []string(teams)
		out.Users = append(out.Users, u)
	}
	if err := urows.Err(); err != nil {
		return VIPList{}, err
	}

	krows, err := s.db.QueryContext(ctx, `
SELECT k.id, k.name, `+maskedKeyExpr+`, k.status,
  t.id, t.name, u.email,
  COALESCE(q.id, uq.id, dq.id), COALESCE(q.name, uq.name, dq.name, 'default 默认队列'),
  b.is_vip, b.vip_granted_at
FROM gatex_api_key_qos_bindings b
JOIN api_keys k ON k.id = b.api_key_id AND k.deleted_at IS NULL
JOIN gatex_members m ON m.native_user_id = k.user_id AND m.deleted_at IS NULL
JOIN gatex_teams t ON t.id = m.team_id AND t.deleted_at IS NULL
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_qos_queues q ON q.id = b.queue_id AND q.enabled
LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = m.gatex_user_id
LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
LEFT JOIN gatex_qos_queues dq ON dq.is_default
WHERE b.is_vip
ORDER BY b.vip_granted_at DESC NULLS LAST, k.id ASC`)
	if err != nil {
		return VIPList{}, fmt.Errorf("gatex qos: list vip keys: %w", err)
	}
	defer func() { _ = krows.Close() }()
	for krows.Next() {
		var k VIPKeyItem
		var qid sql.NullInt64
		var vipAt sql.NullTime
		if err := krows.Scan(
			&k.APIKeyID, &k.KeyName, &k.MaskedKey, &k.Status,
			&k.TeamID, &k.TeamName, &k.UserEmail,
			&qid, &k.QueueName,
			&k.IsVIP, &vipAt,
		); err != nil {
			return VIPList{}, fmt.Errorf("gatex qos: scan vip key: %w", err)
		}
		if qid.Valid {
			v := qid.Int64
			k.QueueID = &v
		}
		if vipAt.Valid {
			v := vipAt.Time
			k.VIPGrantedAt = &v
		}
		out.Keys = append(out.Keys, k)
	}
	return out, krows.Err()
}

func (s *pgStore) setUserVIP(ctx context.Context, userID int64, isVIP bool) (UserVIPState, error) {
	var st UserVIPState
	var vipAt sql.NullTime
	err := s.db.QueryRowContext(ctx, `
UPDATE gatex_users
SET is_vip = $2,
    vip_granted_at = CASE WHEN $2 THEN COALESCE(vip_granted_at, NOW()) ELSE NULL END,
    updated_at = NOW()
WHERE id = $1 AND deleted_at IS NULL
RETURNING id, is_vip, vip_granted_at`, userID, isVIP).Scan(&st.UserID, &st.IsVIP, &vipAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserVIPState{}, ErrUserNotFound
	}
	if err != nil {
		return UserVIPState{}, mapQoSPG(err)
	}
	if vipAt.Valid {
		v := vipAt.Time
		st.VIPGrantedAt = &v
	}
	return st, nil
}

func (s *pgStore) userVIPMap(ctx context.Context, userIDs []int64) (map[int64]UserVIPState, error) {
	out := make(map[int64]UserVIPState, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, is_vip, vip_granted_at
FROM gatex_users
WHERE id = ANY($1) AND deleted_at IS NULL`, pq.Array(userIDs))
	if err != nil {
		return nil, fmt.Errorf("gatex qos: batch user vip: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var st UserVIPState
		var vipAt sql.NullTime
		if err := rows.Scan(&st.UserID, &st.IsVIP, &vipAt); err != nil {
			return nil, fmt.Errorf("gatex qos: scan batch user vip: %w", err)
		}
		if vipAt.Valid {
			v := vipAt.Time
			st.VIPGrantedAt = &v
		}
		out[st.UserID] = st
	}
	return out, rows.Err()
}

/* ---------------- Per-Model Quota Overrides ---------------- */

func (s *pgStore) setModelOverrides(ctx context.Context, modelID int64, in SetModelOverridesInput) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("gatex qos: begin setModelOverrides: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockQoSTx(ctx, tx); err != nil {
		return err
	}
	var curRowVer int64
	err = tx.QueryRowContext(ctx, `SELECT row_version FROM gatex_models WHERE id = $1 FOR UPDATE`, modelID).Scan(&curRowVer)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrModelNotFound
	}
	if err != nil {
		return fmt.Errorf("gatex qos: lock model: %w", err)
	}
	if curRowVer != in.RowVersion {
		return ErrModelChanged
	}

	// Load all enabled queues to enforce exact sum(min_pct) === 100 and max_pct >= min_pct.
	qrows, err := tx.QueryContext(ctx, `SELECT id, max_pct, is_default FROM gatex_qos_queues WHERE enabled`)
	if err != nil {
		return fmt.Errorf("gatex qos: load enabled queues: %w", err)
	}
	type qMeta struct {
		maxPct    int
		isDefault bool
	}
	enabled := make(map[int64]qMeta)
	var defaultID int64
	for qrows.Next() {
		var qid int64
		var mx int
		var isDef bool
		if err := qrows.Scan(&qid, &mx, &isDef); err != nil {
			_ = qrows.Close()
			return err
		}
		enabled[qid] = qMeta{maxPct: mx, isDefault: isDef}
		if isDef {
			defaultID = qid
		}
	}
	if err := firstErr(qrows.Err(), qrows.Close()); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE gatex_models
SET qos_override_enabled = $2,
    row_version = row_version + 1,
    updated_at = NOW()
WHERE id = $1`, modelID, in.QoSOverrideEnabled); err != nil {
		return mapQoSPG(err)
	}

	if !in.QoSOverrideEnabled {
		if err := tx.Commit(); err != nil {
			return mapQoSPG(err)
		}
		return nil
	}

	seen := make(map[int64]bool, len(in.Overrides))
	byQ := make(map[int64]ModelOverrideInput, len(enabled))
	nonDefaultMinSum := 0
	for _, ov := range in.Overrides {
		qm, ok := enabled[ov.QueueID]
		if !ok {
			return invalid("overrides", "references unknown or disabled queue")
		}
		if seen[ov.QueueID] {
			return invalid("overrides", "duplicate queue_id")
		}
		seen[ov.QueueID] = true
		if ov.MinPct < 0 || ov.MinPct > 100 {
			return invalid("min_pct", "must be between 0 and 100")
		}
		if ov.MaxPct < ov.MinPct || ov.MaxPct > 100 {
			return invalid("max_pct", "must be between min_pct and 100")
		}
		wdMode, wdVal, err := validateOptionalWaitDepth("wait_depth_mode", "wait_depth_value", ov.WaitDepthMode, ov.WaitDepthValue)
		if err != nil {
			return err
		}
		ov.WaitDepthMode = wdMode
		ov.WaitDepthValue = wdVal
		if !qm.isDefault {
			nonDefaultMinSum += ov.MinPct
		}
		byQ[ov.QueueID] = ov
	}
	if nonDefaultMinSum > 100 {
		return ErrMinPctExceeded
	}
	for qid, qm := range enabled {
		if _, ok := byQ[qid]; !ok {
			byQ[qid] = ModelOverrideInput{QueueID: qid, MinPct: 0, MaxPct: qm.maxPct}
		}
	}
	if defaultID > 0 {
		rem := 100 - nonDefaultMinSum
		d := byQ[defaultID]
		d.MinPct = rem
		if d.MaxPct < rem {
			d.MaxPct = rem
		}
		byQ[defaultID] = d
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM gatex_qos_model_overrides WHERE model_id = $1`, modelID); err != nil {
		return mapQoSPG(err)
	}
	for _, ov := range byQ {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gatex_qos_model_overrides (model_id, queue_id, min_pct, max_pct, wait_depth_mode, wait_depth_value, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, NOW())`, modelID, ov.QueueID, ov.MinPct, ov.MaxPct, ov.WaitDepthMode, ov.WaitDepthValue); err != nil {
			return mapQoSPG(err)
		}
	}
	return mapQoSPG(tx.Commit())
}

/* ---------------- Routing Policy Refs ---------------- */

func (s *pgStore) routingPolicyRefs(ctx context.Context, policyID int64) ([]routing.PolicyRef, error) {
	refs := make([]routing.PolicyRef, 0)
	qrows, err := s.db.QueryContext(ctx, `
SELECT id, code, name FROM gatex_qos_queues WHERE routing_policy_id = $1 ORDER BY id ASC`, policyID)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: queue policy refs: %w", err)
	}
	for qrows.Next() {
		var r routing.PolicyRef
		r.Kind = "queue"
		if err := qrows.Scan(&r.ID, &r.Code, &r.Name); err != nil {
			_ = qrows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	if err := firstErr(qrows.Err(), qrows.Close()); err != nil {
		return nil, err
	}

	trows, err := s.db.QueryContext(ctx, `
SELECT id, code, name FROM gatex_qos_templates WHERE default_routing_policy_id = $1 ORDER BY id ASC`, policyID)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: template policy refs: %w", err)
	}
	for trows.Next() {
		var r routing.PolicyRef
		r.Kind = "template"
		if err := trows.Scan(&r.ID, &r.Code, &r.Name); err != nil {
			_ = trows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	if err := firstErr(trows.Err(), trows.Close()); err != nil {
		return nil, err
	}

	krows, err := s.db.QueryContext(ctx, `
SELECT k.id, k.name
FROM gatex_api_key_qos_bindings b
JOIN api_keys k ON k.id = b.api_key_id AND k.deleted_at IS NULL
WHERE b.routing_policy_id = $1
ORDER BY k.id ASC`, policyID)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: key policy refs: %w", err)
	}
	for krows.Next() {
		var r routing.PolicyRef
		r.Kind = "api_key"
		if err := krows.Scan(&r.ID, &r.Name); err != nil {
			_ = krows.Close()
			return nil, err
		}
		r.Code = strconv.FormatInt(r.ID, 10)
		refs = append(refs, r)
	}
	return refs, firstErr(krows.Err(), krows.Close())
}

/* ---------------- Team Read-Only Summary ---------------- */

func (s *pgStore) listTeamKeysQoS(ctx context.Context, teamID int64) ([]TeamKeyQoSInfo, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT k.id, k.name, `+maskedKeyExpr+`, k.status,
  COALESCE(q.id, uq.id, dq.id), COALESCE(q.code, uq.code, dq.code, 'default'), COALESCE(q.name, uq.name, dq.name, 'default 默认队列'),
  COALESCE(q.priority, uq.priority, dq.priority, 3), (COALESCE(q.id, uq.id) IS NULL OR COALESCE(q.is_default, uq.is_default, FALSE)),
  (u.is_vip OR COALESCE(b.is_vip, FALSE)),
  COALESCE(b.per_key_max_override, q.per_key_max, uq.per_key_max, dq.per_key_max, 0),
  COALESCE(q.per_user_max, uq.per_user_max, dq.per_user_max, 0)
FROM api_keys k
JOIN gatex_members m ON m.native_user_id = k.user_id AND m.team_id = $1 AND m.deleted_at IS NULL
JOIN gatex_teams t ON t.id = m.team_id AND t.deleted_at IS NULL
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_api_key_qos_bindings b ON b.api_key_id = k.id
LEFT JOIN gatex_qos_queues q ON q.id = b.queue_id AND q.enabled
LEFT JOIN gatex_user_qos_bindings ub ON ub.gatex_user_id = m.gatex_user_id
LEFT JOIN gatex_qos_queues uq ON uq.id = ub.queue_id AND uq.enabled
LEFT JOIN gatex_qos_queues dq ON dq.is_default
WHERE k.deleted_at IS NULL
ORDER BY k.id DESC`, teamID)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: list team keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]TeamKeyQoSInfo, 0)
	for rows.Next() {
		var info TeamKeyQoSInfo
		var qid sql.NullInt64
		if err := rows.Scan(
			&info.APIKeyID, &info.KeyName, &info.MaskedKey, &info.Status,
			&qid, &info.QueueCode, &info.QueueName,
			&info.Priority, &info.IsDefault, &info.IsVIP, &info.PerKeyMax, &info.PerUserMax,
		); err != nil {
			return nil, fmt.Errorf("gatex qos: scan team key: %w", err)
		}
		if qid.Valid {
			info.QueueID = qid.Int64
		}
		out = append(out, info)
	}
	return out, rows.Err()
}

/* ---------------- Repeatable-Read Snapshot Loader ---------------- */

func (s *pgStore) loadSnapshot(ctx context.Context) (*Snapshot, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	snap := newEmptySnapshot()

	// 1. Settings
	var gm string
	err = tx.QueryRowContext(ctx, `SELECT global_mode FROM gatex_qos_settings WHERE id = 1`).Scan(&gm)
	if err == nil && ValidGlobalMode(gm) {
		snap.GlobalMode = gm
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("gatex qos: snapshot settings: %w", err)
	}

	// 2. Queues
	qrows, err := tx.QueryContext(ctx, `
SELECT id, code, name, description, template_id, priority, max_wait_seconds, overflow_mode,
  min_pct, max_pct, hard_reserve, per_key_max, per_user_max, wait_depth_mode, wait_depth_value, group_tag, routing_policy_id,
  profile_isl, profile_osl, profile_cache_hit_pct, billing_multiplier::float8, enabled, is_default, created_at, updated_at
FROM gatex_qos_queues
ORDER BY is_default ASC, priority ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot queues: %w", err)
	}
	for qrows.Next() {
		q := new(Queue)
		var tplID, polID sql.NullInt64
		if err := qrows.Scan(
			&q.ID, &q.Code, &q.Name, &q.Description, &tplID,
			&q.Priority, &q.MaxWaitSeconds, &q.OverflowMode,
			&q.MinPct, &q.MaxPct, &q.HardReserve, &q.PerKeyMax, &q.PerUserMax, &q.WaitDepthMode, &q.WaitDepthValue, &q.GroupTag, &polID,
			&q.ProfileISL, &q.ProfileOSL, &q.ProfileCacheHit, &q.BillingMultiplier, &q.Enabled, &q.IsDefault,
			&q.CreatedAt, &q.UpdatedAt,
		); err != nil {
			_ = qrows.Close()
			return nil, fmt.Errorf("gatex qos: snapshot scan queue: %w", err)
		}
		if !ValidBillingMultiplier(q.BillingMultiplier) {
			q.BillingMultiplier = BillingMultiplierStandard
		}
		if tplID.Valid {
			v := tplID.Int64
			q.TemplateID = &v
		}
		if polID.Valid {
			v := polID.Int64
			q.RoutingPolicyID = &v
		}
		snap.Queues[q.ID] = q
		if q.Enabled {
			snap.EnabledQueues = append(snap.EnabledQueues, q)
			if q.IsDefault {
				snap.DefaultQueueID = q.ID
			}
		}
	}
	if err := firstErr(qrows.Err(), qrows.Close()); err != nil {
		return nil, err
	}

	// 3. VIP users + native_user_id -> gatex_user_id/team_id
	urows, err := tx.QueryContext(ctx, `SELECT id FROM gatex_users WHERE deleted_at IS NULL AND is_vip`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot vips: %w", err)
	}
	for urows.Next() {
		var uid int64
		if err := urows.Scan(&uid); err != nil {
			_ = urows.Close()
			return nil, err
		}
		snap.UserVIPs[uid] = true
	}
	if err := firstErr(urows.Err(), urows.Close()); err != nil {
		return nil, err
	}

	mrows, err := tx.QueryContext(ctx, `SELECT native_user_id, gatex_user_id, team_id FROM gatex_members WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot members: %w", err)
	}
	for mrows.Next() {
		var nid, gid, tid int64
		if err := mrows.Scan(&nid, &gid, &tid); err != nil {
			_ = mrows.Close()
			return nil, err
		}
		snap.NativeToGatexUser[nid] = gid
		snap.NativeToTeam[nid] = tid
	}
	if err := firstErr(mrows.Err(), mrows.Close()); err != nil {
		return nil, err
	}

	// 4. API key bindings
	krows, err := tx.QueryContext(ctx, `
SELECT api_key_id, queue_id, is_vip, per_key_max_override, routing_policy_id
FROM gatex_api_key_qos_bindings`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot key bindings: %w", err)
	}
	for krows.Next() {
		var kid int64
		var qid, pkm, pol sql.NullInt64
		var vip bool
		if err := krows.Scan(&kid, &qid, &vip, &pkm, &pol); err != nil {
			_ = krows.Close()
			return nil, err
		}
		var b APIKeyBindingSnapshot
		b.IsVIP = vip
		if qid.Valid {
			v := qid.Int64
			b.QueueID = &v
		}
		if pkm.Valid {
			v := int(pkm.Int64)
			b.PerKeyMaxOverride = &v
		}
		if pol.Valid {
			v := pol.Int64
			b.RoutingPolicyID = &v
		}
		snap.KeyBindings[kid] = b
	}
	if err := firstErr(krows.Err(), krows.Close()); err != nil {
		return nil, err
	}

	// 4b. User default queue bindings
	ubrows, err := tx.QueryContext(ctx, `
SELECT gatex_user_id, queue_id
FROM gatex_user_qos_bindings
WHERE queue_id IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot user bindings: %w", err)
	}
	for ubrows.Next() {
		var uid, qid int64
		if err := ubrows.Scan(&uid, &qid); err != nil {
			_ = ubrows.Close()
			return nil, err
		}
		snap.UserBindings[uid] = qid
	}
	if err := firstErr(ubrows.Err(), ubrows.Close()); err != nil {
		return nil, err
	}

	// 5. Catalog models & primary source capacities (excludes fallback sources)
	modRows, err := tx.QueryContext(ctx, `
SELECT id, code, status, capped_cm, qos_mode, qos_override_enabled, row_version, published_version_id
FROM gatex_models
ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot models: %w", err)
	}
	byPubVer := make(map[int64]*ModelSnapshot)
	for modRows.Next() {
		var mid, rowVer int64
		var code, status, qosMode string
		var cappedCM int
		var ovEnabled bool
		var pubVer sql.NullInt64
		if err := modRows.Scan(&mid, &code, &status, &cappedCM, &qosMode, &ovEnabled, &rowVer, &pubVer); err != nil {
			_ = modRows.Close()
			return nil, err
		}
		canon := canonicalModelKeyPart(code)
		ms := &ModelSnapshot{
			ID:                 mid,
			Code:               canon,
			Status:             status,
			CappedCM:           cappedCM,
			QoSMode:            qosMode,
			QoSOverrideEnabled: ovEnabled,
			RowVersion:         rowVer,
			Overrides:          make(map[int64]OverrideQuota),
		}
		snap.Models[canon] = ms
		snap.ModelsByID[mid] = ms
		if pubVer.Valid {
			byPubVer[pubVer.Int64] = ms
		}
	}
	if err := firstErr(modRows.Err(), modRows.Close()); err != nil {
		return nil, err
	}

	if len(byPubVer) > 0 {
		vids := make([]int64, 0, len(byPubVer))
		for vid := range byPubVer {
			vids = append(vids, vid)
		}
		srows, err := tx.QueryContext(ctx, `
SELECT s.version_id, a.id, a.name, a.status, a.schedulable, a.concurrency,
  COALESCE(p.region, 'internal'), COALESCE(p.performance_tier, 'normal'),
  a.rate_limit_reset_at, a.overload_until, a.temp_unschedulable_until,
  s.upstream_model,
  CASE WHEN jsonb_typeof(a.extra -> 'model_rate_limits') = 'object' THEN a.extra -> 'model_rate_limits' ELSE '{}'::jsonb END
FROM gatex_model_sources s
JOIN accounts a ON a.id = s.account_id
LEFT JOIN gatex_providers p ON p.account_id = a.id
WHERE s.version_id = ANY($1)
  AND s.enabled
  AND COALESCE(s.source_role, 'primary') <> 'fallback'
  AND a.deleted_at IS NULL
ORDER BY s.id ASC`, pq.Array(vids))
		if err != nil {
			return nil, fmt.Errorf("gatex qos: snapshot primary sources: %w", err)
		}
		for srows.Next() {
			var vid int64
			var ps ModelPrimarySourceState
			var rlAt, ovAt, tuAt sql.NullTime
			var rawModelLimits []byte
			if err := srows.Scan(
				&vid, &ps.AccountID, &ps.AccountName, &ps.Status, &ps.Schedulable, &ps.Concurrency,
				&ps.Region, &ps.PerformanceTier,
				&rlAt, &ovAt, &tuAt, &ps.UpstreamModel, &rawModelLimits,
			); err != nil {
				_ = srows.Close()
				return nil, err
			}
			ps.ModelRateLimits = parseModelRateLimits(rawModelLimits)
			if rlAt.Valid {
				v := rlAt.Time
				ps.RateLimitResetAt = &v
			}
			if ovAt.Valid {
				v := ovAt.Time
				ps.OverloadUntil = &v
			}
			if tuAt.Valid {
				v := tuAt.Time
				ps.TempUnschedulableUntil = &v
			}
			if ms := byPubVer[vid]; ms != nil {
				ms.PrimarySources = append(ms.PrimarySources, ps)
			}
		}
		if err := firstErr(srows.Err(), srows.Close()); err != nil {
			return nil, err
		}
	}

	// 6. Per-model overrides
	ovRows, err := tx.QueryContext(ctx, `SELECT model_id, queue_id, min_pct, max_pct, wait_depth_mode, wait_depth_value FROM gatex_qos_model_overrides`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot model overrides: %w", err)
	}
	for ovRows.Next() {
		var mid, qid int64
		var mn, mx int
		var wdMode sql.NullString
		var wdVal sql.NullInt64
		if err := ovRows.Scan(&mid, &qid, &mn, &mx, &wdMode, &wdVal); err != nil {
			_ = ovRows.Close()
			return nil, err
		}
		if ms := snap.ModelsByID[mid]; ms != nil {
			oq := OverrideQuota{MinPct: mn, MaxPct: mx}
			if wdMode.Valid && wdVal.Valid {
				m := wdMode.String
				v := int(wdVal.Int64)
				oq.WaitDepthMode = &m
				oq.WaitDepthValue = &v
			}
			ms.Overrides[qid] = oq
		}
	}
	if err := firstErr(ovRows.Err(), ovRows.Close()); err != nil {
		return nil, err
	}

	// 7. Routing policy flags for mixed hard-isolation checks
	prows, err := tx.QueryContext(ctx, `
SELECT id, code, name, sensitive_hard_filter_enabled, vip_fast_tier_enabled,
  COALESCE(strategy_params ->> 'vip_fast_tier_action', 'prefer_only'), is_default
FROM gatex_routing_policies
WHERE enabled
ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot routing policies: %w", err)
	}
	for prows.Next() {
		var p RoutingPolicySummary
		if err := prows.Scan(&p.ID, &p.Code, &p.Name, &p.SensitiveHardFilter, &p.VIPFastTierEnabled, &p.VIPFastTierAction, &p.IsDefault); err != nil {
			_ = prows.Close()
			return nil, err
		}
		snap.RoutingPolicies[p.ID] = p
		if p.IsDefault {
			snap.DefaultRoutingPolicyID = p.ID
		}
	}
	if err := firstErr(prows.Err(), prows.Close()); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("gatex qos: snapshot commit: %w", err)
	}
	return snap, nil
}

func (s *pgStore) recordUsageMeta(ctx context.Context, rec UsageMetaRecord) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO gatex_qos_usage_meta (request_id, qos_queue_id, qos_queue_code, qos_billing_multiplier)
VALUES ($1, $2, $3, $4)
ON CONFLICT (request_id) DO NOTHING`,
		strings.TrimSpace(rec.RequestID), rec.QueueID, strings.TrimSpace(rec.QueueCode), rec.BillingMultiplier)
	return err
}

func (s *pgStore) pruneUsageMetaBatch(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = defaultUsageMetaCleanupBatch
	}
	res, err := s.db.ExecContext(ctx, `
DELETE FROM gatex_qos_usage_meta
WHERE request_id IN (
  SELECT request_id FROM gatex_qos_usage_meta
  WHERE created_at < $1
  LIMIT $2
  FOR UPDATE SKIP LOCKED
)`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
