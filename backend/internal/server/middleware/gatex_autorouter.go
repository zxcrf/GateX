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
		if router == nil || router.Config().Mode == autorouter.ModeOff {
			c.Next()
			return
		}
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
			Allowlist:       autorouter.AllowlistFromEvaluator(NewAutoRouteCandidateEvaluator(apiKey, resolver, c.FullPath())),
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
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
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
	apiKey    *service.APIKey
	resolver  *service.CompositeRouteResolver
	routePath string
}

// NewAutoRouteCandidateEvaluator returns the candidate evaluator the gateway
// and the dry-run service use. A nil apiKey denies every candidate.
func NewAutoRouteCandidateEvaluator(apiKey *service.APIKey, resolver *service.CompositeRouteResolver, routePath string) autorouter.CandidateEvaluator {
	return &autoRouteCandidateEvaluator{apiKey: apiKey, resolver: resolver, routePath: routePath}
}

// Evaluate implements autorouter.CandidateEvaluator.
func (e *autoRouteCandidateEvaluator) Evaluate(ctx context.Context, code string) (bool, autorouter.RejectReason) {
	code = strings.TrimSpace(code)
	if e == nil || e.apiKey == nil || e.apiKey.Group == nil || code == "" {
		return false, autorouter.ReasonNotInAllowlist
	}
	group := e.apiKey.Group
	if !gatexAutoModelAllowed(group, code) {
		return false, autorouter.ReasonNotInAllowlist
	}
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
