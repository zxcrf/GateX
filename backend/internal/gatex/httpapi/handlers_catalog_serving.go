package httpapi

import (
	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// GET /admin/catalog/serving: the public group and the models it serves now,
// with the sources of each (catalog.Service.Serving says what "now" means).
// Platform administrator only (the /admin group's guards); read only, so the
// audit middleware has nothing to record. The ops page's 并发 / 排队 card
// lists these models under the public group and their sources as providers.

type catalogServingSourceDTO struct {
	AccountID int64 `json:"account_id"`
	// AccountName is "" when the account no longer exists.
	AccountName string `json:"account_name"`
	// ProviderKind is self_hosted or vendor; "" (with VendorName "") when the
	// account is no longer a model provider.
	ProviderKind  string `json:"provider_kind"`
	VendorName    string `json:"vendor_name"`
	UpstreamModel string `json:"upstream_model"`
	Enabled       bool   `json:"enabled"`
	// Applied: the last reconciliation relies on this source (a source it
	// dropped, or a disabled one, is not).
	Applied bool `json:"applied"`
	// UnappliedReason: why an enabled source of an existing account is not
	// applied, as the account reads now: not_provider, not_in_mapping, or ""
	// (nothing wrong with it now; the next reconciliation takes it).
	UnappliedReason string `json:"unapplied_reason"`
}

type catalogServingModelDTO struct {
	ID          int64  `json:"id"`
	Code        string `json:"code"`
	Platform    string `json:"platform"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	// PendingAction: "" none, publish (a newer version is queued; the sources
	// are the version serving meanwhile), delist (a delist not complete yet; a
	// reconciliation takes the model off the allowlist first thing, so it may
	// no longer take requests).
	PendingAction string `json:"pending_action"`
	// LastPublishError: why the pending intent has not converged yet ("" none).
	LastPublishError string                    `json:"last_publish_error"`
	Sources          []catalogServingSourceDTO `json:"sources"`
	// PendingAccountIDs: the accounts of the queued version's enabled sources
	// (pending publish; empty otherwise).
	PendingAccountIDs []int64 `json:"pending_account_ids"`
}

type catalogServingDTO struct {
	// GroupID is the public group, null before the first publication.
	GroupID *int64                   `json:"group_id"`
	Models  []catalogServingModelDTO `json:"models"`
}

func toCatalogServing(s *catalog.Serving) catalogServingDTO {
	out := catalogServingDTO{GroupID: s.GroupID, Models: make([]catalogServingModelDTO, 0, len(s.Models))}
	for _, m := range s.Models {
		dto := catalogServingModelDTO{ID: m.ID, Code: m.Code, Platform: m.Platform, DisplayName: m.DisplayName, Status: m.Status,
			PendingAction: m.PendingAction, LastPublishError: m.LastPublishError, Sources: make([]catalogServingSourceDTO, 0, len(m.Sources)),
			PendingAccountIDs: append([]int64{}, m.PendingAccountIDs...)}
		for _, x := range m.Sources {
			dto.Sources = append(dto.Sources, catalogServingSourceDTO{AccountID: x.AccountID, AccountName: x.AccountName,
				ProviderKind: x.ProviderKind, VendorName: x.VendorName, UpstreamModel: x.UpstreamModel, Enabled: x.Enabled,
				Applied: x.Applied, UnappliedReason: x.UnappliedReason})
		}
		out.Models = append(out.Models, dto)
	}
	return out
}

func (a *API) catalogServing(c *gin.Context) {
	s, err := a.d.Catalog.Serving(c.Request.Context())
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogServing(s))
}
