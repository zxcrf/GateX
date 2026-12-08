package middleware

// The public group's entries that bypass the composite route check: the
// platform-forced /antigravity routes and Gemini explicit caching (GateX-owned
// file). Security re-review S-b.

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// unservedRouter mirrors the gateway chains of /antigravity/v1,
// /antigravity/v1beta and /v1beta: ForcePlatform where upstream sets it, then
// auth, then the wrapped allowlist, then a handler that counts what got through.
func unservedRouter(key *service.APIKey, reached *int) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	auth := func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), key)
		setGroupContext(c, key.Group)
		c.Next()
	}
	allow := GatexModelGrants(GroupModelAllowlist())
	h := func(c *gin.Context) {
		*reached++
		c.Status(http.StatusOK)
	}
	ag := r.Group("/antigravity/v1", ForcePlatform(service.PlatformAntigravity), auth, allow)
	ag.POST("/messages", h)
	ag.GET("/models", h)
	agb := r.Group("/antigravity/v1beta", ForcePlatform(service.PlatformAntigravity), auth, allow)
	agb.POST("/models/*modelAction", h)
	gem := r.Group("/v1beta", auth, allow)
	gem.POST("/models/*modelAction", h)
	gem.POST("/cachedContents", h)
	gem.GET("/cachedContents", h)
	gem.GET("/cachedContents/:cacheID", h)
	gem.PATCH("/cachedContents/:cacheID", h)
	gem.DELETE("/cachedContents/:cacheID", h)
	return r
}

func TestGatexPublicGroupRefusesTheEntriesWithoutTheRouteCheck(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a", "granted-x") // the holder: even its own code is refused there
	installGrantSource(t, src)
	reached := 0
	r := unservedRouter(publicKey(8, 1), &reached)

	for _, c := range []struct{ method, path, body, shape string }{
		{http.MethodPost, "/antigravity/v1/messages", `{"model":"granted-x"}`, `"type":"not_found_error"`},
		{http.MethodGet, "/antigravity/v1/models", ``, `"code":"model_not_found"`},
		{http.MethodPost, "/antigravity/v1beta/models/granted-x:generateContent", `{}`, `"status":"NOT_FOUND"`},
		{http.MethodPost, "/v1beta/cachedContents", `{"model":"models/granted-x","contents":[]}`, `"status":"NOT_FOUND"`},
		{http.MethodPost, "/v1beta/cachedContents", `{"model":"models/pub-a"}`, `"status":"NOT_FOUND"`},
		{http.MethodGet, "/v1beta/cachedContents", ``, `"status":"NOT_FOUND"`},
		{http.MethodGet, "/v1beta/cachedContents/abc", ``, `"status":"NOT_FOUND"`},
		{http.MethodPatch, "/v1beta/cachedContents/abc", `{"ttl":"60s"}`, `"status":"NOT_FOUND"`},
		{http.MethodDelete, "/v1beta/cachedContents/abc", ``, `"status":"NOT_FOUND"`},
	} {
		w := doJSON(t, r, c.method, c.path, c.body)
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s", c.method, c.path)
		require.Contains(t, w.Body.String(), c.shape, "%s %s", c.method, c.path)
		require.Contains(t, w.Body.String(), "Model is not available for this group")
	}
	require.Zero(t, reached, "nothing reached a handler")

	// The ordinary Gemini route of the same group still goes through the
	// projection.
	w := doJSON(t, r, http.MethodPost, "/v1beta/models/granted-x:generateContent", `{}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, 1, reached)

	// Fail closed: the same refusals while the snapshot is not loaded and
	// without a source (the public group known by its name).
	src.mu.Lock()
	src.ready = false
	src.mu.Unlock()
	w = doJSON(t, r, http.MethodPost, "/antigravity/v1/messages", `{"model":"granted-x"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	SetGatexModelGrantSource(nil)
	w = doJSON(t, r, http.MethodPost, "/v1beta/cachedContents", `{"model":"models/pub-a"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Equal(t, 1, reached)
}

func TestGatexUnservedEntriesStayOpenToOtherGroups(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	installGrantSource(t, src)
	other := publicKey(3, 1)
	other.Group.Name = "team-group"
	other.Group.ModelAllowlist = service.GroupModelAllowlist{}
	reached := 0
	r := unservedRouter(other, &reached)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/antigravity/v1/messages", `{"model":"claude-x"}`},
		{http.MethodPost, "/antigravity/v1beta/models/gemini-x:generateContent", `{}`},
		{http.MethodPost, "/v1beta/cachedContents", `{"model":"models/gemini-x"}`},
		{http.MethodGet, "/v1beta/cachedContents/abc", ``},
	} {
		w := doJSON(t, r, c.method, c.path, c.body)
		require.Equal(t, http.StatusOK, w.Code, "%s %s", c.method, c.path)
	}
	require.Equal(t, 4, reached)
}
