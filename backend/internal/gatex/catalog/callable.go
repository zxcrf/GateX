package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// CallableModel is the member-safe view of a published catalog model that a
// team member is allowed to invoke through the public gateway.
type CallableModel struct {
	ID             int64    `json:"id"`
	Code           string   `json:"code"`
	Platform       string   `json:"platform"`
	Access         string   `json:"access"`
	DisplayName    string   `json:"display_name"`
	Vendor         string   `json:"vendor"`
	ModelType      string   `json:"model_type"`
	ContextWindow  int      `json:"context_window"`
	Description    string   `json:"description"`
	BillingMode    string   `json:"billing_mode"`
	Prices         Prices   `json:"prices"`
	Aliases        []string `json:"aliases"`
	Available      bool     `json:"available"`
	RateMultiplier float64  `json:"rate_multiplier"`
}

// isVersionAvailable reports whether a published version currently has at least
// one enabled, healthy source.
func isVersionAvailable(v *Version) bool {
	if v == nil {
		return false
	}
	for _, src := range v.Sources {
		if src.Enabled && src.Health == HealthHealthy {
			return true
		}
	}
	return false
}

// filterAppliedAliases keeps only the model's aliases that are currently
// applied onto the public gateway for code (always returns a non-nil slice).
func filterAppliedAliases(aliases []string, code string, applied map[string]string) []string {
	out := make([]string, 0, len(aliases))
	if len(applied) == 0 {
		return out
	}
	for _, a := range aliases {
		if applied[a] == code {
			out = append(out, a)
		}
	}
	return out
}

// ListCallable returns every published model callable by memberID (public
// access = 'all' or explicitly granted via gatex_model_grants), sorted by code,
// together with the caller's effective billing rate multiplier on the public
// group (falling back to 1.0 when the public group does not exist yet).
func (s *Service) ListCallable(ctx context.Context, memberID, nativeUserID int64) ([]CallableModel, float64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.id
FROM gatex_models m
WHERE m.status = 'published'
  AND m.published_version_id IS NOT NULL
  AND (
    m.access = 'all'
    OR (m.access = 'granted' AND $1 > 0 AND EXISTS (
      SELECT 1 FROM gatex_model_grants g
      WHERE g.model_id = m.id AND g.member_id = $1
    ))
  )
ORDER BY m.code`, memberID)
	if err != nil {
		return nil, 1.0, fmt.Errorf("gatex catalog: callable models: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, 1.0, fmt.Errorf("gatex catalog: callable models scan: %w", err)
		}
		ids = append(ids, id)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, 1.0, err
	}

	rateMultiplier := 1.0
	var groupID sql.NullInt64
	var appliedRaw []byte
	err = s.db.QueryRowContext(ctx, `SELECT group_id, COALESCE(applied_summary->'aliases', '{}'::jsonb) FROM gatex_public_gateway WHERE id = 1`).Scan(&groupID, &appliedRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 1.0, fmt.Errorf("gatex catalog: read public gateway: %w", err)
	}
	if groupID.Valid && groupID.Int64 > 0 {
		var rm sql.NullFloat64
		err := s.db.QueryRowContext(ctx, `SELECT COALESCE(u.rate_multiplier, g.rate_multiplier, 1.0)
FROM groups g
LEFT JOIN user_group_rate_multipliers u ON u.group_id = g.id AND u.user_id = $2
WHERE g.id = $1`, groupID.Int64, nativeUserID).Scan(&rm)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, 1.0, fmt.Errorf("gatex catalog: read public group rate: %w", err)
		}
		if rm.Valid {
			rateMultiplier = rm.Float64
		}
	}

	if len(ids) == 0 {
		return []CallableModel{}, rateMultiplier, nil
	}

	appliedAliases := map[string]string{}
	if len(appliedRaw) > 0 {
		if err := json.Unmarshal(appliedRaw, &appliedAliases); err != nil {
			return nil, 1.0, fmt.Errorf("gatex catalog: applied aliases: %w", err)
		}
	}

	models, err := s.listModels(ctx, ids)
	if err != nil {
		return nil, 1.0, err
	}

	out := make([]CallableModel, 0, len(ids))
	for _, id := range ids {
		it := models[id]
		if it == nil {
			continue
		}
		v := it.Version
		cm := CallableModel{
			ID:             it.ID,
			Code:           it.Code,
			Platform:       it.Platform,
			Access:         it.Access,
			Aliases:        filterAppliedAliases(it.Aliases, it.Code, appliedAliases),
			Available:      isVersionAvailable(v),
			RateMultiplier: rateMultiplier,
		}
		if v != nil {
			cm.DisplayName = v.DisplayName
			cm.Vendor = v.Vendor
			cm.ModelType = v.ModelType
			cm.ContextWindow = v.ContextWindow
			cm.Description = v.Description
			cm.BillingMode = v.BillingMode
			cm.Prices = v.Prices
		}
		out = append(out, cm)
	}
	return out, rateMultiplier, nil
}
