package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/pauseprobe"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Model providers (slice S4), platform administrator only: the /admin group's
// guards apply and its audit middleware records every write. The connection
// test is upstream's (POST /api/v1/admin/accounts/:id/test, SSE); a failed test
// can leave the account in error and out of scheduling, which needs_recovery
// reports and POST /providers/:id/recover undoes.

// AccountLoad reads the accounts' current concurrency (service.ConcurrencyService).
type AccountLoad interface {
	GetAccountConcurrencyBatch(ctx context.Context, accountIDs []int64) (map[int64]int, error)
}

// PauseProbes reads what the pause probe last did to accounts and plans next
// (pauseprobe.Store).
type PauseProbes interface {
	Statuses(ctx context.Context, ids []int64) (map[int64]pauseprobe.Status, error)
}

func (a *API) registerProviders(ad gin.IRouter) {
	if a.d.Providers == nil {
		return
	}
	g := ad.Group("/providers")
	// Reads every provider with its credentials (redacted on the way out). An
	// account without a provider row is no provider: not listed, 404 by id.
	g.GET("", a.d.Heavy, a.listProviders)
	g.POST("", a.createProvider)
	// Reads the models an upstream offers (a connection not saved yet, or a
	// saved provider); nothing is stored.
	g.POST("/discover-models", a.d.Heavy, a.discoverProviderModels)
	g.GET("/:id", a.getProvider)
	g.PUT("/:id", a.updateProvider)
	g.POST("/:id/recover", a.recoverProvider)
}

/* ---------------- DTOs ---------------- */

type providerModelDTO struct {
	Code          string `json:"code"`
	Upstream      string `json:"upstream"`
	ModelType     string `json:"model_type"`
	ContextWindow int    `json:"context_window"`
}

type providerInfoDTO struct {
	// Kind: self_hosted or vendor.
	Kind               string             `json:"kind"`
	Vendor             string             `json:"vendor"`
	VendorName         string             `json:"vendor_name"`
	MetricsURL         string             `json:"metrics_url"`
	Region             string             `json:"region"`
	PerformanceTier    string             `json:"performance_tier"`
	TTFTP99ThresholdMs int                `json:"ttft_p99_threshold_ms"`
	MaxDataLevel       int                `json:"max_data_level"`
	Models             []providerModelDTO `json:"models"`
	// NeedsRecovery: the account is in error (a failed test leaves it so) or in
	// a temporary state; POST /providers/:id/recover clears it. A manual pause
	// or a disabled account is not.
	NeedsRecovery bool `json:"needs_recovery"`
	// Version: sent back by a full edit (409 GATEX_PROVIDER_CHANGED when stale).
	Version string `json:"version"`
	// OpenAIProtocol: chat_completions or responses ("" off openai).
	OpenAIProtocol string `json:"openai_protocol"`
	// FillMissingUser: Chat Completions requests without a user message are
	// sent with an empty one.
	FillMissingUser bool `json:"fill_missing_user"`
	// ReasoningMappings maps upstream chat model IDs to per-condition outbound
	// reasoning parameter rewrite rules.
	ReasoningMappings map[string]reasoning.Config `json:"reasoning_mappings,omitempty"`
	// PublishedCodes: code -> upstream model of the catalog codes published
	// from the account; an edit cannot remove them or change their upstream.
	PublishedCodes map[string]string `json:"published_codes"`
	// Probe: the pause probe's last probe of the account and its next one
	// (null: never probed and none planned).
	Probe *providerProbeDTO `json:"probe"`
}

// providerProbeDTO: the pause probe (pauseprobe) on one account. A pause
// written for a transient upstream failure is probed 30 s in; a success ends
// it, a failure leaves it and retries 30 s later.
type providerProbeDTO struct {
	// LastAt: when the last probe ended (null: none yet).
	LastAt *time.Time `json:"last_at"`
	LastOK bool       `json:"last_ok"`
	// LastReason: why it failed, shortened ("" on success).
	LastReason string `json:"last_reason"`
	LastModel  string `json:"last_model"`
	// NextAt: when the next probe is due (null: none planned).
	NextAt *time.Time `json:"next_at"`
}

// providerDTO is upstream's account object (credentials redacted, as upstream's
// own admin API renders it) with the provider fields beside it.
type providerDTO struct {
	*dto.Account
	CurrentConcurrency int             `json:"current_concurrency"`
	Provider           providerInfoDTO `json:"provider"`
}

type providerDraftDTO struct {
	Code    string `json:"code"`
	ModelID int64  `json:"model_id,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

type providerCreatedDTO struct {
	providerDTO
	// Drafts: one per model when create_drafts was asked for.
	Drafts []providerDraftDTO `json:"drafts,omitempty"`
}

func toProvider(p *providers.Provider, load map[int64]int) providerDTO {
	out := providerDTO{Account: dto.AccountFromService(p.Account), CurrentConcurrency: load[p.Account.ID],
		Provider: providerInfoDTO{Kind: p.Kind, Models: make([]providerModelDTO, 0, len(p.Models)), NeedsRecovery: p.NeedsRecovery(),
			Version: p.Version(), OpenAIProtocol: p.Protocol, FillMissingUser: p.FillMissingUser, ReasoningMappings: p.ReasoningMappings, PublishedCodes: p.Published}}
	if out.Provider.PublishedCodes == nil {
		out.Provider.PublishedCodes = map[string]string{}
	}
	out.Provider.Vendor, out.Provider.VendorName, out.Provider.MetricsURL = p.Row.Vendor, p.Row.VendorName, p.Row.MetricsURL
	out.Provider.Region = p.Row.Region
	if out.Provider.Region == "" {
		out.Provider.Region = providers.RegionInternal
	}
	out.Provider.PerformanceTier = p.Row.PerformanceTier
	if out.Provider.PerformanceTier == "" {
		out.Provider.PerformanceTier = providers.TierNormal
	}
	out.Provider.TTFTP99ThresholdMs = p.Row.TTFTP99ThresholdMs
	out.Provider.MaxDataLevel = p.Row.MaxDataLevel
	for _, m := range p.Models {
		out.Provider.Models = append(out.Provider.Models, providerModelDTO{Code: m.Code, Upstream: m.Upstream, ModelType: m.ModelType, ContextWindow: m.ContextWindow})
	}
	return out
}

func (a *API) loadOf(ctx context.Context, ps []*providers.Provider) map[int64]int {
	if a.d.AccountLoad == nil || len(ps) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.Account.ID)
	}
	load, err := a.d.AccountLoad.GetAccountConcurrencyBatch(ctx, ids)
	if err != nil {
		return nil // a display figure: Redis trouble shows 0
	}
	return load
}

// withProbes sets the pause probe's status on the providers in out (in the
// order of ps). Redis trouble leaves it null: a display figure.
func (a *API) withProbes(ctx context.Context, ps []*providers.Provider, out []providerDTO) {
	if a.d.PauseProbes == nil || len(ps) == 0 {
		return
	}
	ids := make([]int64, 0, len(ps))
	for _, p := range ps {
		ids = append(ids, p.Account.ID)
	}
	sts, err := a.d.PauseProbes.Statuses(ctx, ids)
	if err != nil {
		return
	}
	now := time.Now()
	for i, p := range ps {
		st, ok := sts[p.Account.ID]
		if !ok {
			continue
		}
		v := st.View(now)
		if v.LastAt == nil && v.NextAt == nil {
			continue
		}
		out[i].Provider.Probe = &providerProbeDTO{LastAt: v.LastAt, LastOK: v.LastOK, LastReason: v.LastReason,
			LastModel: v.LastModel, NextAt: v.NextAt}
	}
}

/* ---------------- requests ---------------- */

type providerModelReq struct {
	Code          string `json:"code"`
	Upstream      string `json:"upstream"`
	ModelType     string `json:"model_type"`
	ContextWindow int    `json:"context_window"`
}

func modelInputs(rs []providerModelReq) []providers.ModelInput {
	out := make([]providers.ModelInput, 0, len(rs))
	for _, r := range rs {
		out = append(out, providers.ModelInput{Code: r.Code, Upstream: r.Upstream, ModelType: r.ModelType, ContextWindow: r.ContextWindow})
	}
	return out
}

type providerScheduleReq struct {
	Priority    *int `json:"priority"`
	Concurrency *int `json:"concurrency"`
	// LoadFactor 0 clears it.
	LoadFactor *int `json:"load_factor"`
	// ProxyID is an upstream proxy (GET /admin/proxies/all); 0 clears it.
	ProxyID *int64 `json:"proxy_id"`
}

func (r providerScheduleReq) input() providers.Schedule {
	return providers.Schedule{Priority: r.Priority, Concurrency: r.Concurrency, LoadFactor: r.LoadFactor, ProxyID: r.ProxyID}
}

type providerCreateReq struct {
	Kind        string `json:"kind" binding:"required"`
	Name        string `json:"name"`
	Platform    string `json:"platform"`
	AccountMode string `json:"account_mode"`
	// OpenAIProtocol (openai only): chat_completions or responses; absent picks
	// responses for api.openai.com and chat_completions otherwise.
	OpenAIProtocol string `json:"openai_protocol"`
	// FillMissingUser (openai only): send Chat Completions requests without a
	// user message with an empty one (Qwen 3.5+ templates refuse them).
	FillMissingUser    bool                        `json:"fill_missing_user"`
	ReasoningMappings  map[string]reasoning.Config `json:"reasoning_mappings"`
	Vendor             string                      `json:"vendor"`
	VendorName         string                      `json:"vendor_name"`
	BaseURL            string                      `json:"base_url"`
	APIKey             string                      `json:"api_key"`
	MetricsURL         string                      `json:"metrics_url"`
	Region             string                      `json:"region"`
	PerformanceTier    string                      `json:"performance_tier"`
	TTFTP99ThresholdMs int                         `json:"ttft_p99_threshold_ms"`
	MaxDataLevel       int                         `json:"max_data_level"`
	Models             []providerModelReq          `json:"models"`
	providerScheduleReq
	CreateDrafts bool `json:"create_drafts"`
	// AIStack takes base_url and api_key from a GPUStack deployment in
	// AIStack instead of the body (applyAIStackSource).
	AIStack *providerAIStackReq `json:"aistack"`
}

// providerUpdateReq: the scheduling/routing fields alone are a non-credential edit; any of
// the other fields makes it a full edit, which then needs
// version and all of them except api_key (absent or empty keeps the stored
// key), account_mode and openai_protocol (absent or empty keep the stored ones)
// and fill_missing_user (absent keeps the stored switch).
type providerUpdateReq struct {
	Version            *string                      `json:"version"`
	Name               *string                      `json:"name"`
	AccountMode        *string                      `json:"account_mode"`
	OpenAIProtocol     *string                      `json:"openai_protocol"`
	FillMissingUser    *bool                        `json:"fill_missing_user"`
	ReasoningMappings  *map[string]reasoning.Config `json:"reasoning_mappings"`
	Vendor             *string                      `json:"vendor"`
	VendorName         *string                      `json:"vendor_name"`
	BaseURL            *string                      `json:"base_url"`
	APIKey             *string                      `json:"api_key"`
	MetricsURL         *string                      `json:"metrics_url"`
	Region             *string                      `json:"region"`
	PerformanceTier    *string                      `json:"performance_tier"`
	TTFTP99ThresholdMs *int                         `json:"ttft_p99_threshold_ms"`
	MaxDataLevel       *int                         `json:"max_data_level"`
	Models             *[]providerModelReq          `json:"models"`
	providerScheduleReq
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func (r providerUpdateReq) input() providers.UpdateInput {
	in := providers.UpdateInput{Schedule: r.providerScheduleReq.input(),
		Credentials: r.Name != nil || r.AccountMode != nil || r.OpenAIProtocol != nil || r.FillMissingUser != nil || r.ReasoningMappings != nil || r.Vendor != nil || r.VendorName != nil ||
			r.BaseURL != nil || r.APIKey != nil || r.MetricsURL != nil || r.Models != nil,
		Version: str(r.Version), Name: str(r.Name), AccountMode: str(r.AccountMode), OpenAIProtocol: str(r.OpenAIProtocol), FillMissingUser: r.FillMissingUser, ReasoningMappings: r.ReasoningMappings,
		Vendor: str(r.Vendor), VendorName: str(r.VendorName), BaseURL: str(r.BaseURL), APIKey: str(r.APIKey), MetricsURL: str(r.MetricsURL),
		Region: r.Region, PerformanceTier: r.PerformanceTier, TTFTP99ThresholdMs: r.TTFTP99ThresholdMs, MaxDataLevel: r.MaxDataLevel}
	if r.Models != nil {
		in.Models = modelInputs(*r.Models)
	}
	return in
}

/* ---------------- handlers ---------------- */

// providerFail renders a providers error; data.field names an invalid field,
// data.codes the published codes an edit would remove or change.
func providerFail(c *gin.Context, err error) {
	data := gin.H{}
	var ie *providers.InputError
	if errors.As(err, &ie) {
		data["field"], data["reason"] = ie.Field, ie.Reason
	}
	var pe *providers.PublishedError
	if errors.As(err, &pe) {
		data["codes"] = pe.Codes
	}
	fail(c, err, data)
}

func (a *API) listProviders(c *gin.Context) {
	pg, ok := parsePage(c)
	if !ok {
		return
	}
	search, ok := queryText(c, "search", 100)
	if !ok {
		return
	}
	f := providers.ListFilter{Kind: strings.TrimSpace(c.Query("kind")), Platform: strings.TrimSpace(c.Query("platform")),
		Type: strings.TrimSpace(c.Query("type")), Status: strings.TrimSpace(c.Query("status")), Search: search,
		SortBy: strings.TrimSpace(c.Query("sort_by")), SortDesc: c.Query("sort_order") == "desc"}
	switch g := strings.TrimSpace(c.Query("group")); g {
	case "":
	case "ungrouped":
		f.GroupID = service.AccountListGroupUngrouped
	default:
		id, ok := parseID(g)
		if !ok {
			failReason(c, http.StatusBadRequest, ReasonInvalidRequest, "invalid group")
			return
		}
		f.GroupID = id
	}
	ps, total, err := a.d.Providers.List(c.Request.Context(), f, pg.Size, (pg.Page-1)*pg.Size)
	if err != nil {
		providerFail(c, err)
		return
	}
	load := a.loadOf(c.Request.Context(), ps)
	out := make([]providerDTO, 0, len(ps))
	for _, p := range ps {
		out = append(out, toProvider(p, load))
	}
	a.withProbes(c.Request.Context(), ps, out)
	response.Paginated(c, out, int64(total), pg.Page, pg.Size)
}

func (a *API) providerReply(c *gin.Context, p *providers.Provider, err error) {
	if err != nil {
		providerFail(c, err)
		return
	}
	ps := []*providers.Provider{p}
	out := []providerDTO{toProvider(p, a.loadOf(c.Request.Context(), ps))}
	a.withProbes(c.Request.Context(), ps, out)
	response.Success(c, out[0])
}

func (a *API) getProvider(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	p, err := a.d.Providers.Get(c.Request.Context(), id)
	a.providerReply(c, p, err)
}

func (a *API) createProvider(c *gin.Context) {
	var req providerCreateReq
	if !bindJSON(c, &req) {
		return
	}
	if req.AIStack != nil && !a.applyAIStackSource(c, &req) {
		return
	}
	p, drafts, err := a.d.Providers.Create(c.Request.Context(), actorMemberID(c), providers.CreateInput{Kind: req.Kind, Name: req.Name,
		Platform: req.Platform, AccountMode: req.AccountMode, OpenAIProtocol: req.OpenAIProtocol, FillMissingUser: req.FillMissingUser, ReasoningMappings: req.ReasoningMappings, Vendor: req.Vendor, VendorName: req.VendorName, BaseURL: req.BaseURL,
		APIKey: req.APIKey, MetricsURL: req.MetricsURL, Region: req.Region, PerformanceTier: req.PerformanceTier,
		TTFTP99ThresholdMs: req.TTFTP99ThresholdMs, MaxDataLevel: req.MaxDataLevel,
		Models: modelInputs(req.Models), Schedule: req.input(),
		CreateDrafts: req.CreateDrafts})
	if err != nil {
		providerFail(c, err)
		return
	}
	out := providerCreatedDTO{providerDTO: toProvider(p, nil)}
	for _, d := range drafts {
		r := providerDraftDTO{Code: d.Code, ModelID: d.ModelID}
		if d.Err != nil {
			m := MapError(d.Err)
			r.Reason, r.Message = m.Reason, m.Message
			if errors.Is(d.Err, catalog.ErrCodeTaken) {
				r.Message = "another catalog model already uses this code"
			}
		}
		out.Drafts = append(out.Drafts, r)
	}
	response.Created(c, out)
}

// providerDiscoverReq: account_id alone (a saved provider) or platform,
// base_url and api_key (+ openai_protocol) of a connection not saved yet.
type providerDiscoverReq struct {
	AccountID      int64  `json:"account_id"`
	Platform       string `json:"platform"`
	BaseURL        string `json:"base_url"`
	APIKey         string `json:"api_key"`
	OpenAIProtocol string `json:"openai_protocol"`
}

func (a *API) discoverProviderModels(c *gin.Context) {
	var req providerDiscoverReq
	if !bindJSON(c, &req) {
		return
	}
	ids, err := a.d.Providers.DiscoverModels(c.Request.Context(), providers.DiscoverInput{AccountID: req.AccountID, Platform: req.Platform,
		BaseURL: req.BaseURL, APIKey: req.APIKey, OpenAIProtocol: req.OpenAIProtocol})
	if err != nil {
		providerFail(c, err)
		return
	}
	response.Success(c, gin.H{"models": ids})
}

func (a *API) updateProvider(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req providerUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	p, err := a.d.Providers.Update(c.Request.Context(), actorMemberID(c), id, req.input())
	a.providerReply(c, p, err)
}

func (a *API) recoverProvider(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	p, err := a.d.Providers.Recover(c.Request.Context(), id)
	a.providerReply(c, p, err)
}
