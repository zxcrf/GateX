package routes

// GateX: the public group serves a composite call only through an explicit
// route whose target code is one of the caller's own names (the marked lines
// of compositeTargetPlatformMiddleware and compositeGeminiTargetPlatformMiddleware;
// middleware.GatexResolvedAllowed).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func gatexRoute(id int64, public, platform, upstream string) service.CompositeModelRoute {
	return service.CompositeModelRoute{ID: id, GroupID: grantsPublicGroupID, PublicModel: public, MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: platform, UpstreamModel: upstream, Endpoint: service.CompositeRouteEndpointAny, Enabled: true}
}

// gatexRoutesRouter: auth (the key's user from X-Test-User, on the public
// group, composite), the wrapped allowlist and the two composite route
// middlewares, as RegisterGatewayRoutes chains them, before a handler that
// answers with the code the call was rewritten to.
func gatexRoutesRouter(routes ...service.CompositeModelRoute) *gin.Engine {
	gin.SetMode(gin.TestMode)
	resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: routes})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		uid, _ := strconv.ParseInt(c.GetHeader("X-Test-User"), 10, 64)
		gid := grantsPublicGroupID
		group := &service.Group{ID: gid, Name: "gatex-public", Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true,
			ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"glm-5.3"}}}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 5, UserID: uid, GroupID: &gid, Group: group})
		c.Next()
	})
	r.Use(servermiddleware.GatexModelGrants(servermiddleware.GroupModelAllowlist()))
	served := func(c *gin.Context) {
		up, _ := service.ResolvedUpstreamModelFromContext(c.Request.Context())
		c.String(http.StatusOK, "served:"+up)
	}
	r.POST("/v1/chat/completions", compositeTargetPlatformMiddleware(resolver), served)
	r.POST("/v1/messages", compositeTargetPlatformMiddleware(resolver), served)
	r.POST("/v1beta/models/*modelAction", compositeGeminiTargetPlatformMiddleware(resolver), served)
	return r
}

func gatexRouteCall(r *gin.Engine, user int64, path, model string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	body := `{"model":"` + model + `","messages":[]}`
	if strings.HasPrefix(path, "/v1beta") {
		body = `{"contents":[]}`
	}
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Test-User", strconv.FormatInt(user, 10))
	r.ServeHTTP(w, req)
	return w
}

func TestGatexPublicGroupServesOnlyTheCallersRoutes(t *testing.T) {
	// glm-5.3 is held by user 1 only, glm-5.3-pro (alias GLM-5.3-thinking) by
	// user 2 only; claude-opus-4-1 is open with the alias Opus-Old; Qwen-Old
	// still routes to glm-5.3-pro (an alias moved, its route not rewritten yet).
	src := &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{
		1: {"claude-opus-4-1", "Opus-Old", "glm-5.3", "Qwen-Old"},
		2: {"claude-opus-4-1", "Opus-Old", "glm-5.3-pro", "GLM-5.3-thinking"},
	}}
	installRoutesGrants(t, src)
	r := gatexRoutesRouter(
		gatexRoute(1, "glm-5.3", service.PlatformOpenAI, "glm-5.3"),
		gatexRoute(2, "glm-5.3-pro", service.PlatformOpenAI, "glm-5.3-pro"),
		gatexRoute(3, "GLM-5.3-thinking", service.PlatformOpenAI, "glm-5.3-pro"),
		gatexRoute(4, "claude-opus-4-1", service.PlatformAnthropic, "claude-opus-4-1"),
		gatexRoute(5, "Opus-Old", service.PlatformAnthropic, "claude-opus-4-1"),
		gatexRoute(6, "Qwen-Old", service.PlatformOpenAI, "glm-5.3-pro"),
	)
	refused := func(w *httptest.ResponseRecorder, model string) {
		t.Helper()
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), `Model \"`+model+`\" is not available for this group`)
	}
	served := func(w *httptest.ResponseRecorder, code string) {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, "served:"+code, w.Body.String())
	}

	// Own codes and aliases are served, rewritten to the code.
	served(gatexRouteCall(r, 1, "/v1/chat/completions", "glm-5.3"), "glm-5.3")
	served(gatexRouteCall(r, 2, "/v1/chat/completions", "GLM-5.3-thinking"), "glm-5.3-pro")
	served(gatexRouteCall(r, 1, "/v1/messages", "Opus-Old"), "claude-opus-4-1")

	// User 1's admission takes GLM-5.3-thinking for a -thinking variant of
	// glm-5.3, but its route is user 2's model: refused, with the same answer
	// as an unknown model.
	w := gatexRouteCall(r, 1, "/v1/chat/completions", "GLM-5.3-thinking")
	refused(w, "GLM-5.3-thinking")
	require.Contains(t, w.Body.String(), `"code":"model_not_found"`)
	// An alias admitted under its own name whose route still names another model.
	refused(gatexRouteCall(r, 1, "/v1/chat/completions", "Qwen-Old"), "Qwen-Old")

	// Variant spellings have no explicit route: they used to reach the
	// fallbacks (the model-name detector, or no decision at all) and are
	// refused now, as is a name only its case tells apart from a code.
	for _, c := range []struct{ path, model string }{
		{"/v1/messages", "claude-opus-4-1-thinking"},
		{"/v1/chat/completions", "glm-5.3-thinking"},
		{"/v1/chat/completions", "glm-5.3-high"},
		{"/v1/chat/completions", "Glm-5.3"},
	} {
		refused(gatexRouteCall(r, 1, c.path, c.model), c.model)
	}

	// Gemini paths: the model of the URL.
	refused(gatexRouteCall(r, 1, "/v1beta/models/GLM-5.3-thinking:generateContent", ""), "GLM-5.3-thinking")
	served(gatexRouteCall(r, 2, "/v1beta/models/GLM-5.3-thinking:generateContent", ""), "glm-5.3-pro")

	// The check reads the snapshot of the moment: a revoke applies at once.
	src.mu.Lock()
	src.users[2] = []string{"claude-opus-4-1", "Opus-Old", "GLM-5.3-thinking"}
	src.mu.Unlock()
	refused(gatexRouteCall(r, 2, "/v1/chat/completions", "GLM-5.3-thinking"), "GLM-5.3-thinking")
}

func TestGatexPublicGroupRefusesBeforeTheAmbiguityError(t *testing.T) {
	// A name of the caller's projection that has no explicit route and that
	// accounts of several platforms (one with OAuth) claim: upstream answers
	// 400 naming the group's account setup; the public group answers the 404
	// every refusal gets. Another group keeps upstream's 400.
	installRoutesGrants(t, &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{1: {"gpt-5"}}})
	gin.SetMode(gin.TestMode)
	resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{})
	resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (service.CompositeModelOwnership, error) {
		return service.CompositeModelOwnership{Ambiguous: true, OpenAIGatewayOAuthClaimed: true}, nil
	})
	call := func(gid int64, name string) *httptest.ResponseRecorder {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 5, UserID: 1, GroupID: &gid,
				Group: &service.Group{ID: gid, Name: name, Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true}})
			c.Next()
		})
		r.Use(servermiddleware.GatexModelGrants(servermiddleware.GroupModelAllowlist()))
		r.POST("/v1/chat/completions", compositeTargetPlatformMiddleware(resolver), func(c *gin.Context) { c.String(http.StatusOK, "served") })
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5","messages":[]}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		return w
	}
	w := call(grantsPublicGroupID, "gatex-public")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `Model \"gpt-5\" is not available for this group`)
	require.NotContains(t, w.Body.String(), "platforms")
	w = call(7, "team-composite")
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "multiple provider platforms")
}

func TestGatexRouteCheckLeavesOtherGroupsAlone(t *testing.T) {
	installRoutesGrants(t, &routesGrantSource{group: 999, ready: true, users: map[int64][]string{}})
	gin.SetMode(gin.TestMode)
	resolver := service.NewCompositeRouteResolver(compositeRouteRepoStub{routes: []service.CompositeModelRoute{{
		ID: 1, GroupID: 7, PublicModel: "alias-a", MatchType: service.CompositeRouteMatchExact, TargetPlatform: service.PlatformOpenAI,
		UpstreamModel: "gpt-5", Endpoint: service.CompositeRouteEndpointAny, Enabled: true}}})
	r := gin.New()
	r.Use(func(c *gin.Context) {
		gid := int64(7)
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 5, UserID: 1, GroupID: &gid,
			Group: &service.Group{ID: gid, Name: "team-composite", Platform: service.PlatformComposite}})
		c.Next()
	})
	r.POST("/v1/chat/completions", compositeTargetPlatformMiddleware(resolver), func(c *gin.Context) {
		up, _ := service.ResolvedUpstreamModelFromContext(c.Request.Context())
		c.String(http.StatusOK, "served:"+up)
	})
	for model, want := range map[string]string{"alias-a": "served:gpt-5", "gpt-5-high": "served:gpt-5-high"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`"}`))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.Equal(t, want, w.Body.String(), "a detector decision on another group is upstream's")
	}
}
