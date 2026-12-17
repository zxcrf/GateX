package middleware

// End-to-end unit tests of the auto router inside the gateway admission chain:
// auth key -> member grants -> auto router -> handler.

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func autoRouterChain(t *testing.T, key *service.APIKey, seen *autoRouterSeen) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), key)
		c.Next()
	})
	r.Use(GatexModelGrants(GroupModelAllowlist()))
	r.Use(GatexAutoRouter(nil))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		body, _ := c.GetRawData()
		seen.model = gjsonModel(body)
		seen.requested = service.GatexRequestedModelFromContext(c.Request.Context())
		seen.autoWanted = GatexAutoRequestedModelFromContext(c.Request.Context())
		c.String(http.StatusOK, seen.model)
	})
	return r
}

func gjsonModel(body []byte) string {
	return gjson.GetBytes(body, "model").String()
}

func TestGatexAutoRouterE2EActive(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1", "bal-1")
	installGrantSource(t, src)
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})

	key := publicKey(8, 1)
	var seen autoRouterSeen
	w := doJSON(t, autoRouterChain(t, key, &seen), http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "eco-1", seen.model)
	require.Equal(t, "eco-1", seen.requested)
	require.Equal(t, "auto", seen.autoWanted)

	// A concrete request is untouched.
	w = doJSON(t, autoRouterChain(t, key, &seen), http.MethodPost, "/v1/chat/completions",
		`{"model":"eco-1"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)
	require.Empty(t, seen.autoWanted)
}

func TestGatexAutoRouterE2EShadow(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1", "bal-1")
	installGrantSource(t, src)
	cfg := testAutoRouterConfig(autorouter.ModeShadow)
	cfg.ShadowFallbackModel = "bal-1"
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	key := publicKey(8, 1)
	var seen autoRouterSeen
	w := doJSON(t, autoRouterChain(t, key, &seen), http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "bal-1", seen.model)
}

func TestGatexAutoRouterE2EOff(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1")
	installGrantSource(t, src)
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeOff), autorouter.Deps{})

	key := publicKey(8, 1)
	var seen autoRouterSeen
	// A concrete request keeps the ordinary allowlist path.
	w := doJSON(t, autoRouterChain(t, key, &seen), http.MethodPost, "/v1/chat/completions",
		`{"model":"eco-1"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "eco-1", seen.model)

	// auto* is not in the allowlist while the router is off: refused as before.
	w = doJSON(t, autoRouterChain(t, key, &seen), http.MethodPost, "/v1/chat/completions",
		`{"model":"auto"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}
