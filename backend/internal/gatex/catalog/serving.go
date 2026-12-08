package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/lib/pq"
)

// What the public group serves now, read only: the models of the ops page's
// 并发 / 排队 card (运维监控), below the public group of the platform -> group
// drill-down.
//
// In service means applied upstream: a model whose status is published, with
// its published version and that version's sources. This is loadTarget's
// fallback reading, not its target: a pending publish is served only once a
// reconciliation applied it (a first publication still pending is not listed;
// a new version still pending shows the version that serves meanwhile). A
// pending delist is listed with PendingAction delist: the delist is not
// complete yet, and it is no promise of service either (loadTarget leaves the
// model out of the target, so a reconciliation takes it off the allowlist
// first thing). Drafts and delisted models are not listed. Aliases are not
// models (they have no row in gatex_models), so they never appear.
//
// A source counts as applied when the last reconciliation's summary relies on
// it (applied_summary.accounts[id].uses[code] is its upstream model): a source
// a reconciliation dropped (settle: not a provider account, or its mapping does
// not send the code there) is not, nor is a disabled one.

// Serving is the public group and the models it serves.
type Serving struct {
	// GroupID is the public group (nil until the first publication made it).
	GroupID *int64
	Models  []ServingModel
}

// ServingModel is one model in service.
type ServingModel struct {
	ID          int64
	Code        string
	Platform    string
	DisplayName string
	Status      string
	// PendingAction is an intent not yet applied ("" none, publish: a newer
	// version is queued, delist: a delist not complete yet).
	PendingAction string
	// LastPublishError is why the pending intent did not converge yet ("" none).
	LastPublishError string
	Sources          []ServingSource
	// PendingAccountIDs are the accounts of the queued version's enabled
	// sources (PendingAction publish), in the order they were added: what the
	// model will be served by once the publication is applied.
	PendingAccountIDs []int64
}

// Reasons a source is not applied, as the source and its account read now
// (the checks of planAccount).
const (
	// UnappliedNotProvider: the account is no longer a model provider.
	UnappliedNotProvider = "not_provider"
	// UnappliedNotInMapping: the provider's mapping does not send the code to
	// the source's upstream model.
	UnappliedNotInMapping = "not_in_mapping"
)

// ServingSource is one source of the published version: the account (a model
// provider) and the model it is asked for upstream.
type ServingSource struct {
	AccountID int64
	// AccountName is "" when the account no longer exists.
	AccountName string
	// ProviderKind (self_hosted, vendor) and VendorName come from the provider
	// record; both are "" when the account is no longer a provider.
	ProviderKind  string
	VendorName    string
	UpstreamModel string
	Enabled       bool
	// Applied: the last reconciliation relies on this source.
	Applied bool
	// UnappliedReason says why an enabled source of an existing account is not
	// applied, when the account shows it now (UnappliedNotProvider,
	// UnappliedNotInMapping); "" otherwise (applied, disabled, the account gone,
	// or nothing wrong with it now: the next reconciliation takes it).
	UnappliedReason string
}

// Serving reads the public group and every model in service, by code, with
// the sources of its published version in the order they were added.
func (s *Service) Serving(ctx context.Context) (*Serving, error) {
	out := &Serving{Models: []ServingModel{}}
	var gid sql.NullInt64
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT group_id, applied_summary FROM gatex_public_gateway WHERE id = 1`).Scan(&gid, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("gatex catalog: serving: public gateway: %w", err)
	}
	out.GroupID = nullID(gid)
	var applied Summary
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &applied); err != nil {
			return nil, fmt.Errorf("gatex catalog: serving: applied summary: %w", err)
		}
	}

	rows, err := s.db.QueryContext(ctx, `SELECT m.id, m.code, m.platform, m.status, COALESCE(m.pending_action, ''), COALESCE(m.last_publish_error, ''),
  CASE WHEN m.pending_action = 'publish' THEN m.pending_version_id END, v.id, v.display_name
FROM gatex_models m JOIN gatex_model_versions v ON v.id = m.published_version_id
WHERE m.status = 'published' ORDER BY m.code`)
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: serving: models: %w", err)
	}
	// The published versions (the sources that serve) and the queued ones (only
	// their accounts), each to its model.
	byVersion, byPending := map[int64]int{}, map[int64]int{}
	var vids []int64
	for rows.Next() {
		var m ServingModel
		var vid int64
		var pending sql.NullInt64
		if err := rows.Scan(&m.ID, &m.Code, &m.Platform, &m.Status, &m.PendingAction, &m.LastPublishError, &pending, &vid, &m.DisplayName); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("gatex catalog: serving: models: %w", err)
		}
		m.Sources, m.PendingAccountIDs = []ServingSource{}, []int64{}
		byVersion[vid] = len(out.Models)
		vids = append(vids, vid)
		if pending.Valid {
			byPending[pending.Int64] = len(out.Models)
			vids = append(vids, pending.Int64)
		}
		out.Models = append(out.Models, m)
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("gatex catalog: serving: models: %w", err)
	}
	if len(vids) == 0 {
		return out, nil
	}

	rows, err = s.db.QueryContext(ctx, `SELECT s.version_id, s.account_id, s.upstream_model, s.enabled, COALESCE(p.kind, ''), COALESCE(p.vendor_name, '')
FROM gatex_model_sources s LEFT JOIN gatex_providers p ON p.account_id = s.account_id
WHERE s.version_id = ANY($1) ORDER BY s.version_id, s.id`, pq.Array(vids))
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: serving: sources: %w", err)
	}
	seen := map[int64]bool{}
	var ids []int64
	for rows.Next() {
		var vid int64
		var src ServingSource
		if err := rows.Scan(&vid, &src.AccountID, &src.UpstreamModel, &src.Enabled, &src.ProviderKind, &src.VendorName); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("gatex catalog: serving: sources: %w", err)
		}
		if i, ok := byPending[vid]; ok {
			if src.Enabled {
				out.Models[i].PendingAccountIDs = append(out.Models[i].PendingAccountIDs, src.AccountID)
			}
			continue
		}
		m := &out.Models[byVersion[vid]]
		if up, ok := applied.Accounts[accountKey(src.AccountID)].Uses[m.Code]; ok && src.Enabled && up == src.UpstreamModel {
			src.Applied = true
		}
		m.Sources = append(m.Sources, src)
		if !seen[src.AccountID] {
			seen[src.AccountID] = true
			ids = append(ids, src.AccountID)
		}
	}
	if err := firstErr(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("gatex catalog: serving: sources: %w", err)
	}
	if len(ids) == 0 {
		return out, nil
	}

	// The accounts (names, and the mappings of the sources not applied),
	// through upstream's admin service like every other catalog read
	// (decorate): one read for every source.
	accs, err := s.accounts.GetAccountsByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("gatex catalog: serving: read accounts: %w", err)
	}
	names := make(map[int64]string, len(accs))
	mappings := make(map[int64]map[string]string, len(accs))
	for _, a := range accs {
		if a != nil {
			names[a.ID] = a.Name
			mappings[a.ID] = mappingOf(a.Credentials)
		}
	}
	for i := range out.Models {
		m := &out.Models[i]
		for j := range m.Sources {
			src := &m.Sources[j]
			src.AccountName = names[src.AccountID]
			if src.Applied || !src.Enabled || src.AccountName == "" {
				continue
			}
			if src.ProviderKind == "" {
				src.UnappliedReason = UnappliedNotProvider
			} else if up, ok := mappings[src.AccountID][m.Code]; !ok || up != src.UpstreamModel {
				src.UnappliedReason = UnappliedNotInMapping
			}
		}
	}
	return out, nil
}
