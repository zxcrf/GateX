package middleware

// GateX auto model router (GateX-owned file; docs/gatex/auto-router §2 and §4).
// The GateX module installs the router after startup; routes/gateway.go mounts
// the middleware on the supported text endpoints with the composite resolver it
// already builds. The middleware is a no-op unless the router is installed and
// its mode is not off, and only a request whose every model candidate is a
// legal auto* name is routed.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requestmodel"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// gatexAutoRouter is the installed router; nil until the GateX module installs
// it (and in unit tests that do not need it).
var gatexAutoRouter atomic.Pointer[autorouter.Router]

// SetGatexAutoRouter installs the router (nil removes it). It is read per
// request, so it may be set after the routes are built.
func SetGatexAutoRouter(router *autorouter.Router) {
	if router == nil {
		gatexAutoRouter.Store(nil)
		return
	}
	gatexAutoRouter.Store(router)
}

// GatexAutoRouterInstalled reports whether a router is installed.
func GatexAutoRouterInstalled() bool { return gatexAutoRouter.Load() != nil }

// gatexAutoRouteCapabilities is the in-memory catalog capability snapshot the
// candidate evaluator reads; nil until the GateX module installs it.
var gatexAutoRouteCapabilities atomic.Pointer[autorouter.CapabilityFunc]

// gatexAutoRouteHealth is the upstream health predicate the candidate
// evaluator reads; nil until the GateX module installs it.
var gatexAutoRouteHealth atomic.Pointer[autorouter.HealthPredicate]

// SetGatexAutoRouteCapabilities installs the in-memory catalog capability
// snapshot used by the candidate evaluator (nil clears it).
func SetGatexAutoRouteCapabilities(fn autorouter.CapabilityFunc) {
	if fn == nil {
		gatexAutoRouteCapabilities.Store(nil)
		return
	}
	gatexAutoRouteCapabilities.Store(&fn)
}

// SetGatexAutoRouteHealth installs the upstream health predicate (nil clears it).
func SetGatexAutoRouteHealth(fn autorouter.HealthPredicate) {
	if fn == nil {
		gatexAutoRouteHealth.Store(nil)
		return
	}
	gatexAutoRouteHealth.Store(&fn)
}

// GatexAutoRouteCapabilitiesInstalled reports whether a capability snapshot is set.
func GatexAutoRouteCapabilitiesInstalled() bool { return gatexAutoRouteCapabilities.Load() != nil }

// gatexAutoRouteCapability resolves one model code from the installed
// capability snapshot. ok=false when no snapshot is installed or it has no
// record: callers fail open.
func gatexAutoRouteCapability(code string) (autorouter.Capability, bool) {
	fn := gatexAutoRouteCapabilities.Load()
	if fn == nil || *fn == nil {
		return autorouter.Capability{}, false
	}
	return (*fn)(code)
}

// gatexAutoRouteUnhealthy reports whether every account of the model looks
// unhealthy. A nil predicate or an empty account list says nothing.
func gatexAutoRouteUnhealthy(ctx context.Context, cap autorouter.Capability) bool {
	fn := gatexAutoRouteHealth.Load()
	if fn == nil || *fn == nil || len(cap.AccountIDs) == 0 {
		return false
	}
	return (*fn)(ctx, cap.AccountIDs)
}

// gatexAutoRequestedKey stores the original auto* name of the request.
type gatexAutoRequestedKey struct{}

// GatexAutoRequestedModelFromContext returns the auto* name the client wrote,
// or "" when the request was not routed by the auto router.
func GatexAutoRequestedModelFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	model, _ := ctx.Value(gatexAutoRequestedKey{}).(string)
	return model
}

// gatexAutoRouterSkipsAllowlist reports whether the group model allowlist must
// let the request reach the auto router: the router snapshot is active, the
// route is one of the supported text endpoints, and every model candidate is
// an existing, enabled profile in the auto namespace (no non-auto mixed in).
// The allowlist itself never contains "auto".
func gatexAutoRouterSkipsAllowlist(router *autorouter.Router, c *gin.Context, candidates []string) bool {
	if router == nil || router.Config().Mode == autorouter.ModeOff {
		return false
	}
	if c == nil || c.Request == nil || !autorouter.SupportedEndpoint(c.FullPath()) {
		return false
	}
	if len(candidates) == 0 {
		return false
	}
	for _, candidate := range candidates {
		m := strings.TrimSpace(candidate)
		if !autorouter.IsAutoNamespace(m) || !router.HasEnabledProfile(m) {
			return false
		}
	}
	return true
}

// GatexAutoRouter routes auto* requests to a concrete published model. resolver
// is the composite route resolver of the gateway chain (nil: no composite
// resolution).
func GatexAutoRouter(resolver *service.CompositeRouteResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		router := gatexAutoRouter.Load()
		if c.Request == nil || c.Request.Method != http.MethodPost || !autorouter.SupportedEndpoint(c.FullPath()) {
			c.Next()
			return
		}
		body, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
		if err != nil {
			if RejectRequestBodyReadError(c, "middleware.gatex_autorouter", err) {
				return
			}
			AbortWithRequestBodyReadFailure(c, "middleware.gatex_autorouter", err)
			return
		}
		requestmodel.ResetRequestBody(c.Request, body)
		candidates := requestmodel.FromBodyCandidates(c.FullPath(), c.GetHeader("Content-Type"), body)
		if len(candidates) == 0 {
			if model := strings.TrimSpace(c.Query("model")); model != "" {
				candidates = []string{model}
			}
		}
		if len(candidates) == 0 {
			c.Next()
			return
		}
		// The auto namespace is reserved even when the router is off or not
		// installed: an auto* request is refused instead of being passed
		// upstream as a literal model name.
		if router == nil || router.Config().Mode == autorouter.ModeOff || router.Config().ForceOff {
			for _, candidate := range candidates {
				if autorouter.IsAutoNamespace(strings.TrimSpace(candidate)) {
					gatexAutoRouterReject(c, autorouter.ErrNoCandidate)
					return
				}
			}
			c.Next()
			return
		}
		// The whole auto:* namespace is reserved: an auto-namespace candidate
		// that is not an enabled profile is refused even when the request also
		// names a concrete model, so it can never reach upstream as a literal
		// model name.
		for _, candidate := range candidates {
			m := strings.TrimSpace(candidate)
			if autorouter.IsAutoNamespace(m) && !router.HasEnabledProfile(m) {
				gatexAutoRouterReject(c, autorouter.ErrProfileUnavailable)
				return
			}
		}
		allAuto := true
		for _, candidate := range candidates {
			if !autorouter.IsAutoNamespace(strings.TrimSpace(candidate)) {
				allAuto = false
				break
			}
		}
		if !allAuto {
			c.Next()
			return
		}
		apiKey, ok := GetAPIKeyFromContext(c)
		if !ok || apiKey == nil || apiKey.Group == nil {
			c.Next()
			return
		}

		signals := autorouter.ExtractSignals(c.FullPath(), c.Request.Header, body)
		decision, err := router.Decide(c.Request.Context(), autorouter.Input{
			RequestedModel:  candidates[0],
			ClientRequestID: gatexClientRequestID(c),
			APIKeyID:        apiKey.ID,
			GroupID:         apiKey.Group.ID,
			PublicGroup:     gatexIsPublicGroup(loadGatexModelGrantSource(), apiKey.Group),
			Signals:         signals,
			Allowlist:       autorouter.AllowlistFromEvaluator(NewAutoRouteCandidateEvaluator(apiKey, resolver, c.FullPath(), signals.EstimatedInputTokens)),
		})
		if err != nil {
			gatexAutoRouterReject(c, err)
			return
		}
		rewritten, ok := gatexAutoRewriteModel(c, body, decision.SelectedModel)
		if !ok {
			gatexAutoRouterReject(c, autorouter.ErrNoCandidate)
			return
		}
		for name, value := range decision.ResponseHeaders(router.Config()) {
			c.Header(name, value)
		}
		requestmodel.ResetRequestBody(c.Request, rewritten)
		ctx := context.WithValue(c.Request.Context(), gatexAutoRequestedKey{}, decision.RequestedModel)
		ctx = service.WithGatexRequestedModel(ctx, decision.SelectedModel)
		ctx = service.WithGatexAutoFallbackModels(ctx, decision.FallbackModels)
		// The attribution recorded next to the response row (gatex_0042).
		// Outside shadow mode Reason is the real tiering reason; in shadow mode
		// decision.Reason is only the path, so ShadowReason keeps the real
		// answer and SuggestedModel the candidate shadow mode would have
		// served. The served model is already in WithGatexRequestedModel.
		meta := service.GatexAutoDecision{Profile: decision.Profile, Tier: string(decision.Tier),
			Reason: decision.Reason, Shadow: decision.Shadow, DegradedReason: decision.DegradedReason}
		if decision.Shadow {
			meta.Reason = decision.ShadowReason
			meta.SuggestedModel = decision.ShadowCandidate
		}
		ctx = service.WithGatexAutoDecision(ctx, meta)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// GatexAutoModelsForGroup returns the auto* entry names the group may call on
// endpoint: the builtin "auto" plus every enabled profile whose
// AllowedGroupIDs allows groupID and that has at least one legal candidate.
// It returns nil when the router is not installed, the mode is off/force_off,
// or cfg.ExposeInModelsList is false.
func GatexAutoModelsForGroup(groupID int64, endpoint string, apiKey *service.APIKey, resolver *service.CompositeRouteResolver) []string {
	router := gatexAutoRouter.Load()
	if router == nil {
		return nil
	}
	cfg := router.Config()
	if cfg.Mode == autorouter.ModeOff || cfg.ForceOff || !cfg.ExposeInModelsList {
		return nil
	}
	ev := NewAutoRouteCandidateEvaluator(apiKey, resolver, endpoint, 0)
	ctx := context.Background()
	var out []string
	seen := make(map[string]struct{}, len(cfg.Profiles))
	for _, profile := range cfg.Profiles {
		if !profile.Enabled || !profile.AllowsGroup(groupID) {
			continue
		}
		if !profileHasLegalCandidate(ctx, ev, cfg, profile) {
			continue
		}
		name := strings.TrimSpace(profile.ModelName)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i] == "auto" {
			return true
		}
		if out[j] == "auto" {
			return false
		}
		return out[i] < out[j]
	})
	return out
}

// profileHasLegalCandidate reports whether any tier pool of the profile holds
// at least one candidate the evaluator allows.
func profileHasLegalCandidate(ctx context.Context, ev autorouter.CandidateEvaluator, cfg autorouter.Config, profile autorouter.Profile) bool {
	for _, tier := range profileTiers(profile) {
		pool := cfg.TierPools[tier]
		if override, ok := profile.TierOverrides[tier]; ok && len(override) > 0 {
			pool = override
		}
		for _, code := range pool {
			if ok, _ := ev.Evaluate(ctx, code); ok {
				return true
			}
		}
	}
	return false
}

// profileTiers returns the tiers a profile may select: the fixed tier for a
// fixed profile, the [min_tier, max_tier] range for a dynamic one.
func profileTiers(profile autorouter.Profile) []autorouter.Tier {
	if profile.RoutingMode == autorouter.RoutingModeFixed {
		return []autorouter.Tier{profile.FixedTier}
	}
	minRank, maxRank := profile.MinTier.Rank(), profile.MaxTier.Rank()
	if minRank < 0 || maxRank < 0 || minRank > maxRank {
		minRank, maxRank = 0, 2
	}
	tiers := make([]autorouter.Tier, 0, maxRank-minRank+1)
	for rank := minRank; rank <= maxRank; rank++ {
		if tier, ok := autorouter.TierByRank(rank); ok {
			tiers = append(tiers, tier)
		}
	}
	return tiers
}

// gatexAutoRewriteModel writes target into the model path of body and verifies
// the result. ok=false means the body has no model path or the rewrite did not
// take effect.
func gatexAutoRewriteModel(c *gin.Context, body []byte, target string) ([]byte, bool) {
	target = strings.TrimSpace(target)
	if target == "" || !gjson.ValidBytes(body) {
		return nil, false
	}
	_, modelPath := requestmodel.JSONModelPathForRoute(c.FullPath(), body)
	if modelPath == "" {
		return nil, false
	}
	rewritten := service.RewriteCompositeRequestModel(body, modelPath, target)
	if strings.TrimSpace(gjson.GetBytes(rewritten, modelPath).String()) != target {
		return nil, false
	}
	return rewritten, true
}

// gatexAutoRouterReject answers with the endpoint's protocol error shape. The
// message names no candidate model, so a refusal says nothing about which
// models exist.
func gatexAutoRouterReject(c *gin.Context, err error) {
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalModelConfiguration)
	MarkIngressRejected(c, IngressRejectModelNotAllowed)
	message := "No model is available for this request"
	if errors.Is(err, autorouter.ErrNoCandidate) {
		message = "No model is available for this request"
	}
	groupModelAllowlistErrorWriter(c)(c, http.StatusNotFound, message)
	c.Abort()
}

func gatexClientRequestID(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	if id, ok := c.Request.Context().Value(ctxkey.ClientRequestID).(string); ok {
		return id
	}
	return ""
}

// autoRouteCandidateEvaluator answers whether one candidate model may serve a
// request: the caller's model grants plus endpoint/platform compatibility.
// GatexAutoRouter and the dry-run service share it through
// autorouter.CandidateEvaluator, so a simulation cannot disagree with the
// gateway about what a candidate is.
type autoRouteCandidateEvaluator struct {
	apiKey               *service.APIKey
	resolver             *service.CompositeRouteResolver
	routePath            string
	estimatedInputTokens int
}

// NewAutoRouteCandidateEvaluator returns the candidate evaluator the gateway
// and the dry-run service use. A nil apiKey denies every candidate.
func NewAutoRouteCandidateEvaluator(apiKey *service.APIKey, resolver *service.CompositeRouteResolver, routePath string, estimatedInputTokens int) autorouter.CandidateEvaluator {
	return &autoRouteCandidateEvaluator{apiKey: apiKey, resolver: resolver, routePath: routePath, estimatedInputTokens: estimatedInputTokens}
}

// Evaluate implements autorouter.CandidateEvaluator.
func (e *autoRouteCandidateEvaluator) Evaluate(ctx context.Context, code string) (bool, autorouter.RejectReason) {
	code = strings.TrimSpace(code)
	if !e.authorized(code) {
		return false, autorouter.ReasonNotInAllowlist
	}
	if ok, reason := e.protocol(ctx, code); !ok {
		return false, reason
	}
	cap, hasCap := gatexAutoRouteCapability(code)
	if hasCap {
		if reason, refused := e.capabilityRefused(cap); refused {
			return false, reason
		}
		if gatexAutoRouteUnhealthy(ctx, cap) {
			return true, autorouter.ReasonUpstreamUnhealthy
		}
	}
	return true, autorouter.ReasonOK
}

// SoftReject implements autorouter.SoftRejector: a candidate whose accounts
// all look unhealthy is still legal, but the router tries the other candidates
// first. It repeats the same authorization and protocol preconditions as
// Evaluate so a candidate that is not legal is never reported as a soft skip.
func (e *autoRouteCandidateEvaluator) SoftReject(ctx context.Context, code string) bool {
	code = strings.TrimSpace(code)
	if !e.authorized(code) {
		return false
	}
	if ok, _ := e.protocol(ctx, code); !ok {
		return false
	}
	cap, hasCap := gatexAutoRouteCapability(code)
	if !hasCap {
		return false
	}
	if _, refused := e.capabilityRefused(cap); refused {
		return false
	}
	return gatexAutoRouteUnhealthy(ctx, cap)
}

// authorized applies the caller's model allowlist.
func (e *autoRouteCandidateEvaluator) authorized(code string) bool {
	if e == nil || e.apiKey == nil || e.apiKey.Group == nil || code == "" {
		return false
	}
	return gatexAutoModelAllowed(e.apiKey.Group, code)
}

// protocol applies the endpoint/platform compatibility gate.
func (e *autoRouteCandidateEvaluator) protocol(ctx context.Context, code string) (bool, autorouter.RejectReason) {
	group := e.apiKey.Group
	platform, known, refused := e.targetPlatform(ctx, group, code)
	if refused {
		if gatexIsPublicGroup(loadGatexModelGrantSource(), group) {
			return false, autorouter.ReasonMissingExplicitCompositeRoute
		}
		return false, autorouter.ReasonEndpointIncompatible
	}
	if !known {
		// An unknown prefix or an unresolvable route is not proof of an
		// incompatible platform: only a confirmed mismatch is refused.
		return true, autorouter.ReasonOK
	}
	if !gatexAutoEndpointCompatible(group, platform, e.routePath) {
		if e.routePath == "/v1/messages" && platform == service.PlatformOpenAI && !group.AllowMessagesDispatch {
			return false, autorouter.ReasonMessagesDispatchDisabled
		}
		return false, autorouter.ReasonEndpointIncompatible
	}
	return true, autorouter.ReasonOK
}

// capabilityRefused applies the catalog capability gate: a non-chat model or a
// prompt that does not fit the context window is refused. Unknown fields are
// never refused.
func (e *autoRouteCandidateEvaluator) capabilityRefused(cap autorouter.Capability) (autorouter.RejectReason, bool) {
	if cap.ModelType != "" && cap.ModelType != "chat" {
		return autorouter.ReasonModelTypeMismatch, true
	}
	if cap.ContextWindow > 0 && e.estimatedInputTokens > int(float64(cap.ContextWindow)*0.9) {
		return autorouter.ReasonContextWindowExceeded, true
	}
	return autorouter.ReasonOK, false
}

// gatexAutoModelAllowed applies the caller's allowlist: the public group's
// projection is an exact list (catalog codes and aliases), every other group
// keeps upstream semantics (wildcards, disabled = unrestricted).
func gatexAutoModelAllowed(group *service.Group, code string) bool {
	if group == nil {
		return false
	}
	if gatexIsPublicGroup(loadGatexModelGrantSource(), group) {
		return slices.Contains(group.ModelAllowlist.Models, code)
	}
	return group.ModelAllowlist.Allows(code)
}

// targetPlatform resolves the concrete platform a candidate would be served
// by. known=false when nothing resolves it (no resolver, unknown model name):
// callers must not treat that as incompatible. refused=true when the route
// resolution proves the candidate cannot be served (a public group without an
// explicit composite route would be refused downstream anyway).
func (e *autoRouteCandidateEvaluator) targetPlatform(ctx context.Context, group *service.Group, code string) (platform string, known, refused bool) {
	if group.Platform == service.PlatformComposite && e.resolver != nil {
		decision, err := e.resolver.Resolve(ctx, group.ID, code, compositeEndpointForRoute(e.routePath))
		public := gatexIsPublicGroup(loadGatexModelGrantSource(), group)
		if err != nil || !decision.Matched {
			if public {
				// The public group is served only through an explicit route;
				// selecting a model without one would be refused downstream.
				return "", false, true
			}
			return "", false, false
		}
		platform = strings.TrimSpace(decision.TargetPlatform)
		if platform == "" {
			return "", false, false
		}
		if public && decision.Source != service.CompositeRouteSourceExplicit {
			// The public group is served only through an explicit route; a
			// detector/account decision would be refused downstream (404).
			return "", false, true
		}
		return platform, true, false
	}
	if detected, ok := service.DetectModelPlatform(code); ok {
		return detected, true, false
	}
	return "", false, false
}

// gatexAutoEndpointCompatible refuses only confirmed mismatches.
func gatexAutoEndpointCompatible(group *service.Group, platform, routePath string) bool {
	if group == nil {
		return false
	}
	if group.Platform != service.PlatformComposite && group.Platform != "" && group.Platform != platform {
		return false
	}
	if routePath == "/v1/messages" && platform == service.PlatformOpenAI && !group.AllowMessagesDispatch {
		return false
	}
	return true
}

func compositeEndpointForRoute(routePath string) string {
	switch routePath {
	case "/v1/messages":
		return service.CompositeRouteEndpointMessages
	case "/v1/chat/completions", "/chat/completions":
		return service.CompositeRouteEndpointChatCompletions
	case "/v1/responses", "/responses", "/backend-api/codex/responses":
		return service.CompositeRouteEndpointResponses
	default:
		return service.CompositeRouteEndpointAny
	}
}
