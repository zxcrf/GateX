package middleware

// Tests of the GateX auto model router middleware (GateX-owned file).

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type autoRouterSeen struct {
	model      string
	requested  string
	autoWanted string
}

func installTestAutoRouter(t *testing.T, cfg autorouter.Config, deps autorouter.Deps) *autorouter.Router {
	t.Helper()
	router := autorouter.New(cfg, deps)
	SetGatexAutoRouter(router)
	t.Cleanup(func() { SetGatexAutoRouter(nil) })
	return router
}

func testAutoRouterConfig(mode autorouter.Mode) autorouter.Config {
	cfg := autorouter.DefaultConfig()
	cfg.Mode = mode
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	return cfg
}

func autoRouterKey(group *service.Group) *service.APIKey {
	return &service.APIKey{ID: 11, UserID: 5, GroupID: &group.ID, Group: group}
}

func autoRouterEngine(key *service.APIKey, seen *autoRouterSeen) *gin.Engine {
	return autoRouterEngineWithResolver(key, seen, nil)
}

func autoRouterEngineWithResolver(key *service.APIKey, seen *autoRouterSeen, resolver *service.CompositeRouteResolver) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), key)
		c.Next()
	})
	r.Use(GatexAutoRouter(resolver))
	h := func(c *gin.Context) {
		body, _ := c.GetRawData()
		seen.model = gjson.GetBytes(body, "model").String()
		seen.requested = service.GatexRequestedModelFromContext(c.Request.Context())
		seen.autoWanted = GatexAutoRequestedModelFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	}
	r.POST("/v1/chat/completions", h)
	r.POST("/v1/messages", h)
	r.POST("/v1/responses", h)
	r.POST("/v1/messages/count_tokens", h)
	return r
}

func TestGatexAutoRouterOffIsPassthrough(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeOff), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "auto", seen.model)
	require.Empty(t, w.Header().Get("X-GateX-Auto-Selected"))
}

func TestGatexAutoRouterNilRouterIsPassthrough(t *testing.T) {
	SetGatexAutoRouter(nil)
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "auto", seen.model)
}

func TestGatexAutoRouterActiveExplicitTier(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco","messages":[]}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)
	require.Equal(t, "eco-1", seen.requested, "the QoS context follows the rewrite")
	require.Equal(t, "auto:eco", seen.autoWanted)
	require.Equal(t, "auto:eco", w.Header().Get("X-GateX-Auto-Requested"))
	require.Equal(t, "eco-1", w.Header().Get("X-GateX-Auto-Selected"))
	require.Equal(t, "eco", w.Header().Get("X-GateX-Auto-Tier"))
}

func TestGatexAutoRouterActiveDynamicHeuristic(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)
	require.Contains(t, w.Header().Get("X-GateX-Auto-Reason"), "heuristic")
}

func TestGatexAutoRouterNoCandidateRejects(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{}
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:quality"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "No model is available")
	require.NotContains(t, w.Body.String(), "qual-1", "the refusal names no candidate")
}

func TestGatexAutoRouterShadowRewritesToFallback(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeShadow)
	cfg.ShadowFallbackModel = "bal-1"
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "bal-1", seen.model)
	require.Equal(t, "bal-1", w.Header().Get("X-GateX-Auto-Selected"))
	require.Contains(t, w.Header().Get("X-GateX-Auto-Reason"), "heuristic")
}

func TestGatexAutoRouterUnsupportedEndpointPasses(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/messages/count_tokens", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "auto:eco", seen.model)
}

func TestGatexAutoRouterNonAutoPasses(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"gpt-5"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "gpt-5", seen.model)
	require.Empty(t, w.Header().Get("X-GateX-Auto-Selected"))
}

func TestGatexAutoRouterPublicGroupExactAllowlist(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	group := &service.Group{
		ID: 8, Name: "gatex-public", Platform: service.PlatformComposite, Status: service.StatusActive,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}},
	}
	key := autoRouterKey(group)
	var seen autoRouterSeen
	engine := autoRouterEngine(key, &seen)

	w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)

	// auto:quality is not in the caller's exact projection: refused, not降级.
	w = doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto:quality"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestGatexAutoRouterMessagesPlatformCompatibility(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{autorouter.TierEco: {"gpt-5"}}
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	group := &service.Group{ID: 1, Platform: service.PlatformOpenAI}
	key := autoRouterKey(group)
	var seen autoRouterSeen
	engine := autoRouterEngine(key, &seen)
	w := doJSON(t, engine, http.MethodPost, "/v1/messages", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "OpenAI group without messages dispatch")

	group.AllowMessagesDispatch = true
	seen = autoRouterSeen{}
	w = doJSON(t, engine, http.MethodPost, "/v1/messages", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "gpt-5", seen.model)
}

func TestGatexAutoRouterUnknownPrefixIsNotKilled(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{autorouter.TierEco: {"qwen-max", "doubao-pro"}}
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformComposite})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "qwen-max", seen.model)
}

type fakeCompositeRepo struct {
	routes []service.CompositeModelRoute
}

func (f *fakeCompositeRepo) ListByGroup(context.Context, int64, bool) ([]service.CompositeModelRoute, error) {
	return f.routes, nil
}
func (f *fakeCompositeRepo) Create(context.Context, *service.CompositeModelRoute) error { return nil }
func (f *fakeCompositeRepo) Update(context.Context, *service.CompositeModelRoute) error { return nil }
func (f *fakeCompositeRepo) Delete(context.Context, int64) error                        { return nil }
func (f *fakeCompositeRepo) DeleteByGroup(context.Context, int64) error                 { return nil }

func TestGatexAutoRouterCompositeResolverExplicitRoute(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{autorouter.TierEco: {"eco-1"}}
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	repo := &fakeCompositeRepo{routes: []service.CompositeModelRoute{{
		GroupID: 1, PublicModel: "eco-1", MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: service.PlatformOpenAI, UpstreamModel: "eco-1",
		Endpoint: service.CompositeRouteEndpointAny, Enabled: true,
	}}}
	resolver := service.NewCompositeRouteResolver(repo)
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformComposite})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngineWithResolver(key, &seen, resolver), http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)
}

func TestGatexAutoRouterPublicGroupRequiresExplicitRoute(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{autorouter.TierQuality: {"gpt-5"}}
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	repo := &fakeCompositeRepo{} // no explicit route: Resolve falls back to the detector
	resolver := service.NewCompositeRouteResolver(repo)
	group := &service.Group{
		ID: 8, Name: "gatex-public", Platform: service.PlatformComposite, Status: service.StatusActive,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"gpt-5"}},
	}
	key := autoRouterKey(group)
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngineWithResolver(key, &seen, resolver), http.MethodPost, "/v1/chat/completions", `{"model":"auto:quality"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "a detector decision is not an explicit public route")
}
