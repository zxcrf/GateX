package guard

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

const policyCols = `id, enabled, fail_mode, sensitive_level_threshold, sensitive_default_action,
       recalculate_level_after_mask, header_level_enabled, header_level_name, pii_enabled,
       attachment_enabled, attachment_config, block_http_status, block_message, audit_sample_rate,
       audit_retention_days, audit_excerpt_mode, policy_version, active_snapshot_version, updated_at,
       updated_by`

// headerLevelNameRe mirrors the CHECK on gatex_guard_policy.header_level_name,
// so a bad name is rejected before it reaches the database.

var headerLevelNameRe = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

func scanPolicy(r scanner) (Policy, error) {
	var (
		p   Policy
		id  int16
		raw []byte
		by  sql.NullInt64
	)
	if err := r.Scan(&id, &p.Enabled, &p.FailMode, &p.SensitiveLevelThreshold, &p.SensitiveDefaultAction,
		&p.RecalculateLevelAfterMask, &p.HeaderLevelEnabled, &p.HeaderLevelName, &p.PIIEnabled,
		&p.AttachmentEnabled, &raw, &p.BlockHTTPStatus, &p.BlockMessage, &p.AuditSampleRate,
		&p.AuditRetentionDays, &p.AuditExcerptMode, &p.PolicyVersion, &p.ActiveSnapshotVersion,
		&p.UpdatedAt, &by); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal(raw, &p.Attachment); err != nil {
		return Policy{}, fmt.Errorf("guard: decode attachment_config: %w", err)
	}
	if by.Valid {
		p.UpdatedBy = &by.Int64
	}
	p.UpdatedAt = p.UpdatedAt.UTC()
	return p, nil
}

// GetPolicy reads the single policy row.

func (s *Store) GetPolicy(ctx context.Context) (Policy, error) {
	p, err := queryOne(ctx, s.ex(ctx), scanPolicy, `SELECT `+policyCols+` FROM gatex_guard_policy WHERE id = 1`)
	if errors.Is(err, ErrNotFound) {
		return Policy{}, fmt.Errorf("guard: the policy row is missing (migration gatex_0017 not applied): %w", ErrNotFound)
	}
	return p, err
}

func validatePolicy(p Policy) error {
	switch {
	case !p.FailMode.valid():
		return fmt.Errorf("%w: fail_mode %q", ErrInvalidInput, p.FailMode)
	case p.SensitiveDefaultAction != ActionBlock &&
		p.SensitiveDefaultAction != ActionHardFilter &&
		p.SensitiveDefaultAction != ActionWarn:
		return fmt.Errorf("%w: sensitive_default_action %q", ErrInvalidInput, p.SensitiveDefaultAction)
	case p.SensitiveLevelThreshold < 1 || p.SensitiveLevelThreshold > 7:
		return fmt.Errorf("%w: sensitive_level_threshold %d is not in 1..7", ErrInvalidInput, p.SensitiveLevelThreshold)
	case p.BlockHTTPStatus < 400 || p.BlockHTTPStatus > 499:
		return fmt.Errorf("%w: block_http_status %d is not in 400..499", ErrInvalidInput, p.BlockHTTPStatus)
	case p.AuditSampleRate < 0 || p.AuditSampleRate > 100:
		return fmt.Errorf("%w: audit_sample_rate %d is not in 0..100", ErrInvalidInput, p.AuditSampleRate)
	case p.AuditRetentionDays < 1 || p.AuditRetentionDays > 3650:
		return fmt.Errorf("%w: audit_retention_days %d is not in 1..3650", ErrInvalidInput, p.AuditRetentionDays)
	case !ValidExcerptMode(p.AuditExcerptMode):
		return fmt.Errorf("%w: audit_excerpt_mode %q", ErrInvalidInput, p.AuditExcerptMode)
	case !headerLevelNameRe.MatchString(p.HeaderLevelName):
		return fmt.Errorf("%w: header_level_name %q is not a header name", ErrInvalidInput, p.HeaderLevelName)
	case !p.Attachment.Action.valid():
		return fmt.Errorf("%w: attachment action %q", ErrInvalidInput, p.Attachment.Action)
	case p.Attachment.DataLevel < 1 || p.Attachment.DataLevel > 7:
		return fmt.Errorf("%w: attachment data_level %d is not in 1..7", ErrInvalidInput, p.Attachment.DataLevel)
	}
	return nil
}

// UpdatePolicy writes the policy under the optimistic lock expectedVersion and
// returns the row as stored. active_snapshot_version is not in the SET list: it
// belongs to PublishSnapshot, and a console edit must not move it.

func (s *Store) UpdatePolicy(ctx context.Context, p Policy, expectedVersion int64) (Policy, error) {
	if err := validatePolicy(p); err != nil {
		return Policy{}, err
	}
	attachment, err := json.Marshal(p.Attachment)
	if err != nil {
		return Policy{}, fmt.Errorf("guard: encode attachment_config: %w", err)
	}
	var actor any
	if p.UpdatedBy != nil {
		actor = *p.UpdatedBy
	}
	out, err := queryOne(ctx, s.ex(ctx), scanPolicy, `UPDATE gatex_guard_policy
SET enabled = $1, fail_mode = $2, sensitive_level_threshold = $3, sensitive_default_action = $4,
    recalculate_level_after_mask = $5, header_level_enabled = $6, header_level_name = $7,
    pii_enabled = $8, attachment_enabled = $9, attachment_config = $10::jsonb,
    block_http_status = $11, block_message = $12, audit_sample_rate = $13, audit_retention_days = $14,
    audit_excerpt_mode = $15, policy_version = policy_version + 1, updated_at = NOW(), updated_by = $16
WHERE id = 1 AND policy_version = $17
RETURNING `+policyCols,
		p.Enabled, string(p.FailMode), p.SensitiveLevelThreshold, string(p.SensitiveDefaultAction),
		p.RecalculateLevelAfterMask, p.HeaderLevelEnabled, p.HeaderLevelName, p.PIIEnabled,
		p.AttachmentEnabled, attachment, p.BlockHTTPStatus, p.BlockMessage, p.AuditSampleRate,
		p.AuditRetentionDays, string(p.AuditExcerptMode), actor, expectedVersion)
	if errors.Is(err, ErrNotFound) {
		return Policy{}, ErrVersionConflict
	}
	return out, err
}
