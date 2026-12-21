//go:build unit

package middleware

// Unit tests of the auto router's capability gate, health soft signal, off-mode
// interception, fallback-model context and /v1/models entry enumeration.

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func installTestCapabilities(t *testing.T, fn autorouter.CapabilityFunc) {
	t.Helper()
	SetGatexAutoRouteCapabilities(fn)
	t.Cleanup(func() { SetGatexAutoRouteCapabilities(nil) })
}

func installTestHealth(t *testing.T, fn autorouter.HealthPredicate) {
	t.Helper()
	SetGatexAutoRouteHealth(fn)
	t.Cleanup(func() { SetGatexAutoRouteHealth(nil) })
}

func TestGatexAutoEvaluatorCapabilityGate(t *testing.T) {
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	ctx := context.Background()

	installTestCapabilities(t, func(code string) (autorouter.Capability, bool) {
		switch code {
		case "embed-1":
			return autorouter.Capability{ModelType: "embedding"}, true
		case "small-1":
			return autorouter.Capability{ModelType: "chat", ContextWindow: 1000}, true
		}
		return autorouter.Capability{}, false
	})

	ev := NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 0)
	ok, reason := ev.Evaluate(ctx, "embed-1")
	require.False(t, ok)
	require.Equal(t, autorouter.ReasonModelTypeMismatch, reason)

	ev = NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 901)
	ok, reason = ev.Evaluate(ctx, "small-1")
	require.False(t, ok)
	require.Equal(t, autorouter.ReasonContextWindowExceeded, reason)

	ev = NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 900)
	ok, reason = ev.Evaluate(ctx, "small-1")
	require.True(t, ok)
	require.Equal(t, autorouter.ReasonOK, reason)

	// A code missing from the snapshot fails open.
	ok, reason = ev.Evaluate(ctx, "unknown-1")
	require.True(t, ok)
	require.Equal(t, autorouter.ReasonOK, reason)
}

func TestGatexAutoEvaluatorHealthSoftSkip(t *testing.T) {
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	ctx := context.Background()

	installTestCapabilities(t, func(code string) (autorouter.Capability, bool) {
		if code == "eco-1" {
			return autorouter.Capability{ModelType: "chat", AccountIDs: []int64{1, 2}}, true
		}
		return autorouter.Capability{}, false
	})
	installTestHealth(t, func(_ context.Context, ids []int64) bool {
		return len(ids) == 2 && ids[0] == 1 && ids[1] == 2
	})

	ev := NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 0)
	ok, reason := ev.Evaluate(ctx, "eco-1")
	require.True(t, ok, "an unhealthy candidate is still legal")
	require.Equal(t, autorouter.ReasonUpstreamUnhealthy, reason)

	pref, ok := autorouter.AllowlistFromEvaluator(ev).(autorouter.Preferencer)
	require.True(t, ok)
	require.True(t, pref.Penalized(ctx, "eco-1"))

	// A nil health predicate says nothing.
	SetGatexAutoRouteHealth(nil)
	ok, reason = ev.Evaluate(ctx, "eco-1")
	require.True(t, ok)
	require.Equal(t, autorouter.ReasonOK, reason)
	require.False(t, pref.Penalized(ctx, "eco-1"))
}

func TestGatexAutoModelsForGroup(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.Profiles = append(autorouter.DefaultProfiles(), autorouter.Profile{
		ID: "team", ModelName: "auto:team", Enabled: true,
		RoutingMode: autorouter.RoutingModeFixed, FixedTier: autorouter.TierEco,
		AllowedGroupIDs: []int64{2},
	})
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	group := &service.Group{
		ID: 1, Platform: service.PlatformOpenAI,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}},
	}
	key := autoRouterKey(group)
	require.Equal(t, []string{"auto", "auto:eco"}, GatexAutoModelsForGroup(1, "/v1/chat/completions", key, nil))

	// The group-restricted entry is exposed only to its allowed group.
	group2 := &service.Group{
		ID: 2, Platform: service.PlatformOpenAI,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}},
	}
	key2 := autoRouterKey(group2)
	require.Equal(t, []string{"auto", "auto:eco", "auto:team"}, GatexAutoModelsForGroup(2, "/v1/chat/completions", key2, nil))

	// ExposeInModelsList=false hides every entry.
	cfgHidden := testAutoRouterConfig(autorouter.ModeActive)
	cfgHidden.ExposeInModelsList = false
	installTestAutoRouter(t, cfgHidden, autorouter.Deps{})
	require.Nil(t, GatexAutoModelsForGroup(1, "/v1/chat/completions", key, nil))

	// mode=off hides every entry.
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeOff), autorouter.Deps{})
	require.Nil(t, GatexAutoModelsForGroup(1, "/v1/chat/completions", key, nil))

	// No router installed hides every entry.
	SetGatexAutoRouter(nil)
	require.Nil(t, GatexAutoModelsForGroup(1, "/v1/chat/completions", key, nil))
}

func TestGatexAutoRouterOffRejectsAutoNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := false
	r := gin.New()
	r.Use(GatexAutoRouter(nil))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		called = true
		c.Status(http.StatusOK)
	})

	// No router installed: an auto* request is refused, never passed upstream.
	SetGatexAutoRouter(nil)
	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.False(t, called)

	// A concrete model still passes through.
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, called)

	// mode=off with an installed router refuses auto* the same way.
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeOff), autorouter.Deps{})
	called = false
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.False(t, called)
}

func TestGatexAutoRouterSetsFallbackModelsContext(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"eco-1", "eco-2"},
	}
	installTestAutoRouter(t, cfg, autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), key)
		c.Next()
	})
	r.Use(GatexAutoRouter(nil))
	var fallbacks []string
	var selected string
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		fallbacks = service.GatexAutoFallbackModelsFromContext(c.Request.Context())
		selected = service.GatexRequestedModelFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "eco-1", selected)
	require.Contains(t, fallbacks, "eco-2")
}

// TestGatexAutoRouterWritesDecisionMeta: the router records its attribution on
// the request context (gatex_response_ids.auto_*), so the tap can write it with
// the response row.
func TestGatexAutoRouterWritesDecisionMeta(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"eco-1", "eco-2"},
	}
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI}))
		c.Next()
	})
	r.Use(GatexAutoRouter(nil))
	var meta service.GatexAutoDecision
	var known bool
	var selected string
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		meta, known = service.GatexAutoDecisionFromContext(c.Request.Context())
		selected = service.GatexRequestedModelFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, known)
	require.Equal(t, "auto", meta.Profile)
	require.Equal(t, string(autorouter.TierEco), meta.Tier)
	require.Equal(t, "heuristic:simple", meta.Reason)
	require.False(t, meta.Shadow)
	require.Empty(t, meta.SuggestedModel)
	require.Empty(t, meta.DegradedReason)
	require.Equal(t, "eco-1", selected, "the served model keeps its own context key")
}

// TestGatexAutoRouterWritesShadowMeta: in shadow mode Reason keeps the
// pre-shadow routing answer (the decision's own Reason is only the path) and
// SuggestedModel carries the candidate shadow mode replaced.
func TestGatexAutoRouterWritesShadowMeta(t *testing.T) {
	cfg := testAutoRouterConfig(autorouter.ModeShadow)
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"eco-1", "eco-2"},
	}
	cfg.ShadowFallbackModels = []string{"fb-1"}
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI}))
		c.Next()
	})
	r.Use(GatexAutoRouter(nil))
	var meta service.GatexAutoDecision
	var known bool
	var selected string
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		meta, known = service.GatexAutoDecisionFromContext(c.Request.Context())
		selected = service.GatexRequestedModelFromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, known)
	require.Equal(t, "auto", meta.Profile)
	require.True(t, meta.Shadow)
	require.Equal(t, "fb-1", selected, "shadow mode serves the configured fallback")
	require.Equal(t, "eco-1", meta.SuggestedModel, "the pre-shadow candidate")
	require.Equal(t, "heuristic:simple", meta.Reason, "the pre-shadow routing reason, not the path")
	require.NotContains(t, meta.Reason, "shadow")
}
