package httpapi

import (
	"errors"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/routing"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// Scheduling policy templates (/admin/routing-policies), platform administrator only.

func (a *API) registerRouting(ad gin.IRouter) {
	if a.d.Routing == nil {
		return
	}
	g := ad.Group("/routing-policies")
	g.GET("", a.listRoutingPolicies)
	g.POST("", a.createRoutingPolicy)
	g.GET("/:id", a.getRoutingPolicy)
	g.PUT("/:id", a.updateRoutingPolicy)
	g.PATCH("/:id/status", a.setRoutingPolicyEnabled)
	g.PATCH("/:id/default", a.setRoutingPolicyDefault)
	g.DELETE("/:id", a.deleteRoutingPolicy)
}

/* ---------------- DTOs ---------------- */

type routingPolicyDTO struct {
	ID                     int64                  `json:"id"`
	Code                   string                 `json:"code"`
	Name                   string                 `json:"name"`
	Description            string                 `json:"description"`
	SelectionMode          string                 `json:"selection_mode"`
	StrategyParams         routing.StrategyParams `json:"strategy_params"`
	TTFTP99FallbackEnabled bool                   `json:"ttft_p99_fallback_enabled"`
	ModelFallbackEnabled   bool                   `json:"model_fallback_enabled"`
	VIPFastTierEnabled     bool                   `json:"vip_fast_tier_enabled"`
	SensitiveHardFilter    bool                   `json:"sensitive_hard_filter_enabled"`
	Enabled                bool                   `json:"enabled"`
	IsDefault              bool                   `json:"is_default"`
	IsBuiltin              bool                   `json:"is_builtin"`
	Refs                   []routing.PolicyRef    `json:"refs"`
	CreatedAt              time.Time              `json:"created_at"`
	UpdatedAt              time.Time              `json:"updated_at"`
}

func toRoutingPolicy(p routing.Policy) routingPolicyDTO {
	refs := p.Refs
	if refs == nil {
		refs = []routing.PolicyRef{}
	}
	return routingPolicyDTO{
		ID:                     p.ID,
		Code:                   p.Code,
		Name:                   p.Name,
		Description:            p.Description,
		SelectionMode:          p.SelectionMode,
		StrategyParams:         p.StrategyParams.Normalized(),
		TTFTP99FallbackEnabled: p.TTFTP99FallbackEnabled,
		ModelFallbackEnabled:   p.ModelFallbackEnabled,
		VIPFastTierEnabled:     p.VIPFastTierEnabled,
		SensitiveHardFilter:    p.SensitiveHardFilter,
		Enabled:                p.Enabled,
		IsDefault:              p.IsDefault,
		IsBuiltin:              p.IsBuiltin,
		Refs:                   refs,
		CreatedAt:              p.CreatedAt,
		UpdatedAt:              p.UpdatedAt,
	}
}

/* ---------------- requests ---------------- */

type routingPolicyCreateReq struct {
	Code                   string                 `json:"code" binding:"required"`
	Name                   string                 `json:"name" binding:"required"`
	Description            string                 `json:"description"`
	SelectionMode          string                 `json:"selection_mode"`
	StrategyParams         routing.StrategyParams `json:"strategy_params"`
	TTFTP99FallbackEnabled bool                   `json:"ttft_p99_fallback_enabled"`
	ModelFallbackEnabled   *bool                  `json:"model_fallback_enabled"`
	VIPFastTierEnabled     *bool                  `json:"vip_fast_tier_enabled"`
	SensitiveHardFilter    bool                   `json:"sensitive_hard_filter_enabled"`
	Enabled                *bool                  `json:"enabled"`
	IsDefault              bool                   `json:"is_default"`
}

func (r routingPolicyCreateReq) input() routing.CreateInput {
	return routing.CreateInput{
		Code:                   r.Code,
		Name:                   r.Name,
		Description:            r.Description,
		SelectionMode:          r.SelectionMode,
		StrategyParams:         r.StrategyParams,
		TTFTP99FallbackEnabled: r.TTFTP99FallbackEnabled,
		ModelFallbackEnabled:   r.ModelFallbackEnabled,
		VIPFastTierEnabled:     r.VIPFastTierEnabled,
		SensitiveHardFilter:    r.SensitiveHardFilter,
		Enabled:                r.Enabled,
		IsDefault:              r.IsDefault,
	}
}

type routingPolicyUpdateReq struct {
	Code                   *string                `json:"code"`
	Name                   string                 `json:"name" binding:"required"`
	Description            string                 `json:"description"`
	SelectionMode          string                 `json:"selection_mode" binding:"required"`
	StrategyParams         routing.StrategyParams `json:"strategy_params"`
	TTFTP99FallbackEnabled bool                   `json:"ttft_p99_fallback_enabled"`
	ModelFallbackEnabled   bool                   `json:"model_fallback_enabled"`
	VIPFastTierEnabled     bool                   `json:"vip_fast_tier_enabled"`
	SensitiveHardFilter    bool                   `json:"sensitive_hard_filter_enabled"`
}

func (r routingPolicyUpdateReq) input() routing.UpdateInput {
	return routing.UpdateInput{
		Code:                   r.Code,
		Name:                   r.Name,
		Description:            r.Description,
		SelectionMode:          r.SelectionMode,
		StrategyParams:         r.StrategyParams,
		TTFTP99FallbackEnabled: r.TTFTP99FallbackEnabled,
		ModelFallbackEnabled:   r.ModelFallbackEnabled,
		VIPFastTierEnabled:     r.VIPFastTierEnabled,
		SensitiveHardFilter:    r.SensitiveHardFilter,
	}
}

type routingPolicyStatusReq struct {
	Enabled *bool `json:"enabled" binding:"required"`
}

/* ---------------- handlers ---------------- */

func routingFail(c *gin.Context, err error) {
	data := gin.H{}
	var ie *routing.InputError
	if errors.As(err, &ie) {
		data["field"], data["reason"] = ie.Field, ie.Reason
	}
	var iue *routing.InUseError
	if errors.As(err, &iue) {
		data["policy_id"] = iue.PolicyID
		data["refs"] = iue.Refs
	}
	fail(c, err, data)
}

func (a *API) listRoutingPolicies(c *gin.Context) {
	ps, err := a.d.Routing.List(c.Request.Context())
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, mapSlice(ps, toRoutingPolicy))
}

func (a *API) getRoutingPolicy(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	p, err := a.d.Routing.Get(c.Request.Context(), id)
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, toRoutingPolicy(*p))
}

func (a *API) createRoutingPolicy(c *gin.Context) {
	var req routingPolicyCreateReq
	if !bindJSON(c, &req) {
		return
	}
	p, err := a.d.Routing.Create(c.Request.Context(), actorMemberID(c), req.input())
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Created(c, toRoutingPolicy(*p))
}

func (a *API) updateRoutingPolicy(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req routingPolicyUpdateReq
	if !bindJSON(c, &req) {
		return
	}
	p, err := a.d.Routing.Update(c.Request.Context(), actorMemberID(c), id, req.input())
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, toRoutingPolicy(*p))
}

func (a *API) setRoutingPolicyEnabled(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	var req routingPolicyStatusReq
	if !bindJSON(c, &req) {
		return
	}
	p, err := a.d.Routing.SetEnabled(c.Request.Context(), actorMemberID(c), id, *req.Enabled)
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, toRoutingPolicy(*p))
}

func (a *API) setRoutingPolicyDefault(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	p, err := a.d.Routing.SetDefault(c.Request.Context(), actorMemberID(c), id)
	if err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, toRoutingPolicy(*p))
}

func (a *API) deleteRoutingPolicy(c *gin.Context) {
	id, ok := pathID(c, "id")
	if !ok {
		return
	}
	if err := a.d.Routing.Delete(c.Request.Context(), id); err != nil {
		routingFail(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}
