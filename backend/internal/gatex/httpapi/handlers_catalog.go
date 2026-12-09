package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Model catalog management (slice S1), platform administrator only: the /admin
// group's guards apply and its audit middleware records every write. Every
// write carries the row_version it was based on (409 GATEX_MODEL_CHANGED when
// another write came first).

func (a *API) registerCatalog(ad gin.IRouter) {
	if a.d.Catalog == nil {
		return
	}
	g := ad.Group("/catalog")
	g.GET("/models", a.listCatalogModels)
	g.POST("/models", a.createCatalogModel)
	g.GET("/models/:id", a.getCatalogModel)
	g.PUT("/models/:id", a.updateCatalogModel)
	g.DELETE("/models/:id", a.deleteCatalogModel)
	g.POST("/models/:id/sources", a.addCatalogSource)
	g.DELETE("/models/:id/sources/:account_id", a.removeCatalogSource)
	// Publication (S2): publish (also relists a delisted model) and delist record
	// the intent and reconcile the public gateway; reconcile retries; gateway
	// reads its state and the drift from upstream (several upstream reads).
	g.POST("/models/:id/publish", a.publishCatalogModel(false))
	g.POST("/models/:id/delist", a.publishCatalogModel(true))
	g.POST("/models/:id/access", a.setCatalogAccess)
	g.PATCH("/models/:id/qos", a.updateCatalogModelQoS)
	g.PUT("/models/:id/fallback-models", a.setCatalogFallbackModels)
	// Aliases (映射): other public names of a standard model; a write on a
	// served model reconciles like a publication.
	g.POST("/aliases", a.createCatalogAliases)
	g.PUT("/aliases/:id", a.updateCatalogAlias)
	g.DELETE("/aliases/:id", a.deleteCatalogAlias)
	g.POST("/reconcile", a.reconcileCatalog)
	g.GET("/gateway", a.d.Heavy, a.catalogGateway)
	// What the public group serves now (handlers_catalog_serving.go): several
	// catalog reads and every source account's credentials, polled by the ops
	// page, so rate-limited like the other heavy admin reads.
	g.GET("/serving", a.d.Heavy, a.catalogServing)
	// Reads the platform's accounts with their credentials: rate-limited like
	// the other heavy admin reads, and only one platform at a time.
	g.GET("/source-candidates", a.d.Heavy, a.catalogCandidates)
}

/* ---------------- DTOs ---------------- */

type catalogSourceDTO struct {
	AccountID        int64  `json:"account_id"`
	AccountName      string `json:"account_name"`
	AccountPlatform  string `json:"account_platform"`
	AccountStatus    string `json:"account_status"`
	UpstreamModel    string `json:"upstream_model"`
	Enabled          bool   `json:"enabled"`
	SourceRole       string `json:"source_role"`
	FallbackPriority int    `json:"fallback_priority"`
	Concurrency      int    `json:"concurrency"`
	Health           string `json:"health"`
}

type catalogFallbackModelDTO struct {
	ModelID     int64  `json:"model_id"`
	Code        string `json:"code"`
	DisplayName string `json:"display_name"`
	Platform    string `json:"platform"`
	Status      string `json:"status"`
	Priority    int    `json:"priority"`
}

type catalogVersionDTO struct {
	ID            int64              `json:"id"`
	VersionNo     int                `json:"version_no"`
	DisplayName   string             `json:"display_name"`
	Vendor        string             `json:"vendor"`
	ModelType     string             `json:"model_type"`
	ContextWindow int                `json:"context_window"`
	Description   string             `json:"description"`
	BillingMode   string             `json:"billing_mode"`
	Prices        catalog.Prices     `json:"prices"`
	Frozen        bool               `json:"frozen"`
	UpdatedAt     time.Time          `json:"updated_at"`
	Sources       []catalogSourceDTO `json:"sources"`
}

type catalogModelDTO struct {
	ID               int64  `json:"id"`
	Code             string `json:"code"`
	Platform         string `json:"platform"`
	Status           string `json:"status"`
	Access           string `json:"access"`
	RowVersion       int64  `json:"row_version"`
	LastPublishError string `json:"last_publish_error"`
	// CodeLocked: the model was published once; code and platform are fixed.
	CodeLocked   bool `json:"code_locked"`
	PendingDraft bool `json:"pending_draft"`
	// GrantCount: member grants kept for the model (they apply again whenever
	// its access is granted).
	GrantCount int `json:"grant_count"`
	// PendingAction: a publication not yet applied upstream ("" none, publish,
	// delist); last_publish_error says why when a reconciliation failed.
	PendingAction      string                    `json:"pending_action"`
	PublishedAt        *time.Time                `json:"published_at"`
	CappedCM           int                       `json:"capped_cm"`
	QoSMode            string                    `json:"qos_mode"`
	QoSOverrideEnabled bool                      `json:"qos_override_enabled"`
	PrimaryCM          int                       `json:"primary_cm"`
	Passthrough        bool                      `json:"passthrough"`
	FallbackModels     []catalogFallbackModelDTO `json:"fallback_models"`
	CreatedAt          time.Time                 `json:"created_at"`
	UpdatedAt          time.Time                 `json:"updated_at"`
	// Aliases: the model's other public names (映射), sorted.
	Aliases []string `json:"aliases"`
}

// catalogAliasTargetDTO is the model an alias names.
type catalogAliasTargetDTO struct {
	ID            int64  `json:"id"`
	Code          string `json:"code"`
	Platform      string `json:"platform"`
	Status        string `json:"status"`
	Access        string `json:"access"`
	PendingAction string `json:"pending_action"`
	DisplayName   string `json:"display_name"`
}

// catalogAliasDTO is one alias. State: active (served), pending (its model is
// served, the alias waits for a reconciliation), target_draft or
// target_delisted (not served: it answers like an unknown model).
type catalogAliasDTO struct {
	Kind       string                `json:"kind"` // always "alias"
	ID         int64                 `json:"id"`
	Alias      string                `json:"alias"`
	RowVersion int64                 `json:"row_version"`
	State      string                `json:"state"`
	Target     catalogAliasTargetDTO `json:"target"`
	CreatedAt  time.Time             `json:"created_at"`
	UpdatedAt  time.Time             `json:"updated_at"`
}

func toCatalogAlias(x *catalog.Alias) catalogAliasDTO {
	return catalogAliasDTO{Kind: catalog.KindAlias, ID: x.ID, Alias: x.Alias, RowVersion: x.RowVersion, State: x.State,
		Target: catalogAliasTargetDTO{ID: x.ModelID, Code: x.TargetCode, Platform: x.TargetPlatform, Status: x.TargetStatus,
			Access: x.TargetAccess, PendingAction: x.TargetPendingAction, DisplayName: x.TargetDisplayName},
		CreatedAt: x.CreatedAt, UpdatedAt: x.UpdatedAt}
}

func toCatalogAliases(xs []catalog.Alias) []catalogAliasDTO {
	out := make([]catalogAliasDTO, 0, len(xs))
	for i := range xs {
		out = append(out, toCatalogAlias(&xs[i]))
	}
	return out
}

type catalogDriftDTO struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	Detail string `json:"detail"`
}

type catalogGatewayDTO struct {
	// Available: publication is wired on this server.
	Available        bool              `json:"available"`
	GroupID          *int64            `json:"group_id"`
	ChannelID        *int64            `json:"channel_id"`
	DesiredRev       int64             `json:"desired_rev"`
	AppliedRev       int64             `json:"applied_rev"`
	PendingModels    int               `json:"pending_models"`
	LastError        string            `json:"last_error"`
	LastReconciledAt *time.Time        `json:"last_reconciled_at"`
	Drift            []catalogDriftDTO `json:"drift"`
}

// catalogListItemDTO is a standard model row of the list (kind "standard");
// alias rows are catalogAliasDTO (kind "alias").
type catalogListItemDTO struct {
	Kind string `json:"kind"`
	catalogModelDTO
	Version *catalogVersionDTO `json:"version"`
}

type catalogDetailDTO struct {
	catalogModelDTO
	Draft     *catalogVersionDTO `json:"draft"`
	Published *catalogVersionDTO `json:"published"`
}

type catalogCandidateModelDTO struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream"`
}

type catalogCandidateDTO struct {
	AccountID   int64                      `json:"account_id"`
	Name        string                     `json:"name"`
	Platform    string                     `json:"platform"`
	Status      string                     `json:"status"`
	Schedulable bool                       `json:"schedulable"`
	Health      string                     `json:"health"`
	Models      []catalogCandidateModelDTO `json:"models"`
}

func toCatalogModel(m *catalog.Model) catalogModelDTO {
	fbs := make([]catalogFallbackModelDTO, 0, len(m.FallbackModels))
	for _, fb := range m.FallbackModels {
		fbs = append(fbs, catalogFallbackModelDTO{
			ModelID:     fb.ModelID,
			Code:        fb.Code,
			DisplayName: fb.DisplayName,
			Platform:    fb.Platform,
			Status:      fb.Status,
			Priority:    fb.Priority,
		})
	}
	qosMode := m.QoSMode
	if qosMode == "" {
		qosMode = catalog.QoSModeInherit
	}
	return catalogModelDTO{
		ID:                 m.ID,
		Code:               m.Code,
		Platform:           m.Platform,
		Status:             m.Status,
		Access:             m.Access,
		RowVersion:         m.RowVersion,
		LastPublishError:   m.LastPublishError,
		CodeLocked:         m.PublishedVersionID != nil,
		PendingDraft:       catalog.PendingDraft(m),
		GrantCount:         m.GrantCount,
		PendingAction:      m.PendingAction,
		PublishedAt:        m.PublishedAt,
		CappedCM:           m.CappedCM,
		QoSMode:            qosMode,
		QoSOverrideEnabled: m.QoSOverrideEnabled,
		PrimaryCM:          m.PrimaryCM,
		Passthrough:        m.Passthrough,
		FallbackModels:     fbs,
		CreatedAt:          m.CreatedAt,
		UpdatedAt:          m.UpdatedAt,
		Aliases:            stringsOrEmpty(m.Aliases),
	}
}

func stringsOrEmpty(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

func toCatalogVersion(v *catalog.Version) *catalogVersionDTO {
	if v == nil {
		return nil
	}
	out := &catalogVersionDTO{ID: v.ID, VersionNo: v.No, DisplayName: v.DisplayName, Vendor: v.Vendor, ModelType: v.ModelType,
		ContextWindow: v.ContextWindow, Description: v.Description, BillingMode: v.BillingMode, Prices: v.Prices,
		Frozen: v.FrozenAt != nil, UpdatedAt: v.UpdatedAt, Sources: make([]catalogSourceDTO, 0, len(v.Sources))}
	for _, s := range v.Sources {
		role := s.SourceRole
		if role == "" {
			role = catalog.RolePrimary
		}
		out.Sources = append(out.Sources, catalogSourceDTO{AccountID: s.AccountID, AccountName: s.AccountName,
			AccountPlatform: s.AccountPlatform, AccountStatus: s.AccountStatus, UpstreamModel: s.UpstreamModel,
			Enabled: s.Enabled, SourceRole: role, FallbackPriority: s.FallbackPriority, Concurrency: s.Concurrency, Health: s.Health})
	}
	return out
}

func toCatalogDetail(d *catalog.Detail) catalogDetailDTO {
	return catalogDetailDTO{catalogModelDTO: toCatalogModel(&d.Model), Draft: toCatalogVersion(d.Draft), Published: toCatalogVersion(d.Published)}
}

/* ---------------- requests ---------------- */

type catalogVersionReq struct {
	DisplayName   string `json:"display_name"`
	Vendor        string `json:"vendor"`
	ModelType     string `json:"model_type"`
	ContextWindow int    `json:"context_window"`
	Description   string `json:"description"`
	BillingMode   string `json:"billing_mode"`
	// Prices is parsed by catalog.ParsePrices: an unknown key is a 400 naming it.
	Prices json.RawMessage `json:"prices"`
}

func (r catalogVersionReq) input() (catalog.VersionInput, error) {
	p, err := catalog.ParsePrices(r.Prices)
	if err != nil {
		return catalog.VersionInput{}, err
	}
	return catalog.VersionInput{DisplayName: r.DisplayName, Vendor: r.Vendor, ModelType: r.ModelType,
		ContextWindow: r.ContextWindow, Description: r.Description, BillingMode: r.BillingMode, Prices: p}, nil
}

type catalogSourceReq struct {
	AccountID     int64  `json:"account_id"`
	UpstreamModel string `json:"upstream_model"`
	// Enabled defaults to true.
	Enabled          *bool  `json:"enabled"`
	SourceRole       string `json:"source_role"`
	FallbackPriority int    `json:"fallback_priority"`
}

func (r catalogSourceReq) input() catalog.SourceInput {
	return catalog.SourceInput{
		AccountID:        r.AccountID,
		UpstreamModel:    r.UpstreamModel,
		Enabled:          r.Enabled == nil || *r.Enabled,
		SourceRole:       r.SourceRole,
		FallbackPriority: r.FallbackPriority,
	}
}

func sourceInputs(rs []catalogSourceReq) []catalog.SourceInput {
	out := make([]catalog.SourceInput, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.input())
	}
	return out
}

type catalogCreateReq struct {
	Code     string `json:"code" binding:"required"`
	Platform string `json:"platform" binding:"required"`
	Access   string `json:"access"`
	catalogVersionReq
	Sources []catalogSourceReq `json:"sources"`
}

// catalogUpdateReq replaces the draft. Access is not part of it (POST
// /models/:id/access): it is the model's and applies at once.
type catalogUpdateReq struct {
	RowVersion int64  `json:"row_version" binding:"required,gt=0"`
	Code       string `json:"code" binding:"required"`
	Platform   string `json:"platform" binding:"required"`
	catalogVersionReq
	// Absent keeps the draft's sources; an array (possibly empty) replaces them.
	Sources *[]catalogSourceReq `json:"sources"`
}

type catalogRowVersionReq struct {
	RowVersion int64 `json:"row_version" binding:"required,gt=0"`
}

type catalogAccessReq struct {
	RowVersion int64  `json:"row_version" binding:"required,gt=0"`
	Access     string `json:"access" binding:"required"`
}

type catalogAddSourceReq struct {
	RowVersion int64 `json:"row_version" binding:"required,gt=0"`
	catalogSourceReq
}

type catalogQoSReq struct {
	RowVersion         int64   `json:"row_version" binding:"required,gt=0"`
	CappedCM           *int    `json:"capped_cm"`
	QoSMode            *string `json:"qos_mode"`
	QoSOverrideEnabled *bool   `json:"qos_override_enabled"`
}

type catalogFallbackModelsReq struct {
	RowVersion       int64   `json:"row_version" binding:"required,gt=0"`
	FallbackModelIDs []int64 `json:"fallback_model_ids"`
}

// catalogAliasCreateReq adds one or more old names to a standard model, all
// or none.
type catalogAliasCreateReq struct {
	ModelID int64    `json:"model_id" binding:"required,gt=0"`
	Aliases []string `json:"aliases" binding:"required"`
}

// catalogAliasUpdateReq points an alias at another standard model.
type catalogAliasUpdateReq struct {
	RowVersion int64 `json:"row_version" binding:"required,gt=0"`
	ModelID    int64 `json:"model_id" binding:"required,gt=0"`
}

/* ---------------- handlers ---------------- */

// catalogFail renders a catalog error. data.field names an invalid field (code
// for a taken code), data.account_id the source an error is about.
func catalogFail(c *gin.Context, err error) {
	data := gin.H{}
	var ie *catalog.InputError
	if errors.As(err, &ie) {
		data["field"], data["reason"] = ie.Field, ie.Reason
	}
	if errors.Is(err, catalog.ErrCodeTaken) {
		data["field"] = "code"
	}
	var se *catalog.SourceError
	if errors.As(err, &se) {
		data["account_id"] = se.AccountID
	}
	if errors.Is(err, catalog.ErrAccountNotProvider) {
		data["field"], data["reason"] = "sources.account_id", "not a model provider account"
	}
	// A variant collision names both sides: data.name is this model's name
	// (its code or one of its aliases), data.conflict_code the other model's.
	var ac *catalog.AccessConflictError
	if errors.As(err, &ac) {
		data["name"], data["conflict_code"] = ac.Code, ac.Other
	}
	// A code that shares its price key with another code (claude-x.1, claude-x-1).
	var ke *catalog.CodeKeyError
	if errors.As(err, &ke) {
		data["conflict_code"] = ke.Other
	}
	// An alias error names the alias (data.alias), why (data.reason) and, for a
	// conflict, the name it collides with (data.conflict_with). A code taken
	// by an alias stays a code error (field code) naming the alias.
	var ae *catalog.AliasError
	if errors.As(err, &ae) {
		if errors.Is(err, catalog.ErrCodeTaken) {
			data["conflict_alias"] = ae.Alias
		} else {
			data["field"], data["reason"], data["alias"] = "aliases", ae.Reason, ae.Alias
			if ae.With != "" {
				data["conflict_with"] = ae.With
			}
		}
	}
	if errors.Is(err, catalog.ErrAliasTargetInvalid) {
		data["field"] = "model_id"
	}
	fail(c, err, data)
}

func actorMemberID(c *gin.Context) int64 {
	if d := scopeOf(c).Detail; d != nil {
		return d.ID
	}
	return 0
}

// queryRowVersion reads the row_version query parameter of a DELETE.
func queryRowVersion(c *gin.Context) (int64, bool) {
	v, ok := parseID(c.Query("row_version"))
	if !ok {
		failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid row_version")
	}
	return v, ok
}

func (a *API) listCatalogModels(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	search, ok := queryText(c, "search", 100)
	if !ok {
		return
	}
	f := catalog.ListFilter{Search: search, Platform: strings.TrimSpace(c.Query("platform")), Status: strings.TrimSpace(c.Query("status")),
		Kind: strings.TrimSpace(c.Query("kind"))}
	items, total, err := a.d.Catalog.List(c.Request.Context(), f, catalog.Page{Limit: pg.Size, Offset: (pg.Page - 1) * pg.Size})
	if err != nil {
		catalogFail(c, err)
		return
	}
	out := make([]any, 0, len(items))
	for i := range items {
		if items[i].Alias != nil {
			out = append(out, toCatalogAlias(items[i].Alias))
			continue
		}
		out = append(out, catalogListItemDTO{Kind: catalog.KindStandard, catalogModelDTO: toCatalogModel(&items[i].Model),
			Version: toCatalogVersion(items[i].Version)})
	}
	response.Paginated(c, out, int64(total), pg.Page, pg.Size)
}

// createCatalogAliases adds old names to a model (201 with the aliases). When
// the model is served the reconciliation runs; its failure is a 502 whose
// data carries the aliases (kept) so the page can show them and retry.
func (a *API) createCatalogAliases(c *gin.Context) {
	var req catalogAliasCreateReq
	if !bindJSON(c, &req) {
		return
	}
	xs, err := a.d.Catalog.CreateAliases(c.Request.Context(), actorMemberID(c), req.ModelID, req.Aliases)
	if err != nil && errors.Is(err, catalog.ErrReconcileFailed) && xs != nil {
		fail(c, err, gin.H{"aliases": toCatalogAliases(xs)})
		return
	}
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Created(c, toCatalogAliases(xs))
}

func (a *API) updateCatalogAlias(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogAliasUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	x, err := a.d.Catalog.UpdateAlias(c.Request.Context(), actorMemberID(c), id, req.RowVersion, req.ModelID)
	if err != nil && errors.Is(err, catalog.ErrReconcileFailed) && x != nil {
		fail(c, err, gin.H{"alias": toCatalogAlias(x)})
		return
	}
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogAlias(x))
}

func (a *API) deleteCatalogAlias(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	rv, ok := queryRowVersion(c)
	if !ok {
		return
	}
	if err := a.d.Catalog.DeleteAlias(c.Request.Context(), id, rv); err != nil {
		if errors.Is(err, catalog.ErrReconcileFailed) {
			fail(c, err, gin.H{})
			return
		}
		catalogFail(c, err)
		return
	}
	response.Success(c, gin.H{})
}

func (a *API) getCatalogModel(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	d, err := a.d.Catalog.Get(c.Request.Context(), id)
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

func (a *API) createCatalogModel(c *gin.Context) {
	var req catalogCreateReq
	if !bindJSON(c, &req) {
		return
	}
	v, err := req.input()
	if err != nil {
		catalogFail(c, err)
		return
	}
	d, err := a.d.Catalog.Create(c.Request.Context(), actorMemberID(c), catalog.CreateInput{Code: req.Code, Platform: req.Platform,
		Access: req.Access, Version: v, Sources: sourceInputs(req.Sources)})
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Created(c, toCatalogDetail(d))
}

func (a *API) updateCatalogModel(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	v, err := req.input()
	if err != nil {
		catalogFail(c, err)
		return
	}
	in := catalog.UpdateInput{RowVersion: req.RowVersion, Code: req.Code, Platform: req.Platform, Version: v}
	if req.Sources != nil {
		s := sourceInputs(*req.Sources)
		in.Sources = &s
	}
	d, err := a.d.Catalog.Update(c.Request.Context(), actorMemberID(c), id, in)
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

func (a *API) deleteCatalogModel(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	rv, ok := queryRowVersion(c)
	if !ok {
		return
	}
	if err := a.d.Catalog.Delete(c.Request.Context(), id, rv); err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, gin.H{})
}

func (a *API) addCatalogSource(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogAddSourceReq
	if !bindJSON(c, &req) {
		return
	}
	d, err := a.d.Catalog.AddSource(c.Request.Context(), actorMemberID(c), id, req.RowVersion, req.input())
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

func (a *API) removeCatalogSource(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	accountID, ok := pathID(c, "account_id")
	if !ok {
		return
	}
	rv, ok := queryRowVersion(c)
	if !ok {
		return
	}
	d, err := a.d.Catalog.RemoveSource(c.Request.Context(), actorMemberID(c), id, rv, accountID)
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

// publishCatalogModel publishes (or delists) a model. A reconciliation failure
// is a 502 whose data carries the model as it now is (the intent kept, with
// last_publish_error) so the page can show it and retry.
func (a *API) publishCatalogModel(delist bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := pathID(c, "id")
		if !ok {
			return
		}
		var req catalogRowVersionReq
		if !bindJSON(c, &req) {
			return
		}
		run := a.d.Catalog.Publish
		if delist {
			run = a.d.Catalog.Delist
		}
		d, err := run(c.Request.Context(), actorMemberID(c), id, req.RowVersion)
		catalogDone(c, d, err)
	}
}

// catalogDone renders a write that may have been kept with a failed
// reconciliation behind it.
func catalogDone(c *gin.Context, d *catalog.Detail, err error) {
	if err != nil && errors.Is(err, catalog.ErrReconcileFailed) && d != nil {
		data := gin.H{"model": toCatalogDetail(d)}
		var se *catalog.SourceError
		if errors.As(err, &se) {
			data["account_id"] = se.AccountID
		}
		fail(c, err, data)
		return
	}
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

func (a *API) setCatalogAccess(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogAccessReq
	if !bindJSON(c, &req) {
		return
	}
	d, err := a.d.Catalog.SetAccess(c.Request.Context(), actorMemberID(c), id, req.RowVersion, strings.TrimSpace(req.Access))
	catalogDone(c, d, err)
}

func (a *API) updateCatalogModelQoS(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogQoSReq
	if !bindJSON(c, &req) {
		return
	}
	d, err := a.d.Catalog.UpdateQoS(c.Request.Context(), actorMemberID(c), id, catalog.UpdateQoSInput{
		RowVersion:         req.RowVersion,
		CappedCM:           req.CappedCM,
		QoSMode:            req.QoSMode,
		QoSOverrideEnabled: req.QoSOverrideEnabled,
	})
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

func (a *API) setCatalogFallbackModels(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req catalogFallbackModelsReq
	if !bindJSON(c, &req) {
		return
	}
	d, err := a.d.Catalog.SetFallbackModels(c.Request.Context(), actorMemberID(c), id, req.RowVersion, req.FallbackModelIDs)
	if err != nil {
		catalogFail(c, err)
		return
	}
	response.Success(c, toCatalogDetail(d))
}

// reconcileCatalog (重新对账) writes the whole target state again. When some
// models could not be applied (the others converged) it is a 502 whose data
// carries the run and, per failed model, the reason it shows.
func (a *API) reconcileCatalog(c *gin.Context) {
	res, err := a.d.Catalog.Reconcile(c.Request.Context())
	var mf *catalog.ModelFailures
	if err != nil && !errors.As(err, &mf) {
		catalogFail(c, err)
		return
	}
	changes := res.Changes
	if changes == nil {
		changes = []string{}
	}
	out := gin.H{"changes": changes, "published": idsOrEmpty(res.Published), "delisted": idsOrEmpty(res.Delisted)}
	if mf != nil {
		failed := make([]gin.H, 0, len(res.Failed))
		for _, id := range sortedIDs(res.Failed) {
			failed = append(failed, gin.H{"model_id": id, "error": res.Failed[id]})
		}
		out["failed"] = failed
		fail(c, err, out)
		return
	}
	response.Success(c, out)
}

func sortedIDs(m map[int64]string) []int64 {
	out := make([]int64, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func idsOrEmpty(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// catalogGateway reports the public gateway and its drift from upstream.
func (a *API) catalogGateway(c *gin.Context) {
	ctx := c.Request.Context()
	st, err := a.d.Catalog.Gateway(ctx)
	if err != nil {
		catalogFail(c, err)
		return
	}
	out := catalogGatewayDTO{Available: true, GroupID: st.GroupID, ChannelID: st.ChannelID, DesiredRev: st.DesiredRev,
		AppliedRev: st.AppliedRev, PendingModels: st.PendingModels, LastError: st.LastError,
		LastReconciledAt: st.LastReconciledAt, Drift: []catalogDriftDTO{}}
	ds, err := a.d.Catalog.Drift(ctx)
	switch {
	case errors.Is(err, catalog.ErrNoUpstream):
		out.Available = false
	case err != nil:
		catalogFail(c, err)
		return
	}
	for _, x := range ds {
		out.Drift = append(out.Drift, catalogDriftDTO{Kind: x.Kind, Ref: x.Ref, Detail: x.Detail})
	}
	response.Success(c, out)
}

func (a *API) catalogCandidates(c *gin.Context) {
	cs, err := a.d.Catalog.Candidates(c.Request.Context(), strings.TrimSpace(c.Query("platform")))
	if err != nil {
		catalogFail(c, err)
		return
	}
	out := make([]catalogCandidateDTO, 0, len(cs))
	for _, x := range cs {
		dto := catalogCandidateDTO{AccountID: x.AccountID, Name: x.Name, Platform: x.Platform, Status: x.Status,
			Schedulable: x.Schedulable, Health: x.Health, Models: make([]catalogCandidateModelDTO, 0, len(x.Models))}
		for _, m := range x.Models {
			dto.Models = append(dto.Models, catalogCandidateModelDTO{Name: m.Name, Upstream: m.Upstream})
		}
		out = append(out, dto)
	}
	response.Success(c, out)
}
