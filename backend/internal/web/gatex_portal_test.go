//go:build embed

package web

import (
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const gxPortalHTML = `<html><head><title>Portal</title><script src="/__GATEX_BASE__/assets/portal-1.js"></script></head><body>portal</body></html>`

func gxAppWithPortal() fstest.MapFS {
	fsys := gxApp()
	fsys["portal/index.html"] = &fstest.MapFile{Data: []byte(gxPortalHTML)}
	return fsys
}

func gxPortalEngine(t *testing.T, appFS fstest.MapFS, contextPath string) (*gin.Engine, *bool) {
	t.Helper()
	s, err := newGateXFrontendServer(gxConsoleFS(), appFS, &mockSettingsProvider{}, t.TempDir(), false, contextPath)
	require.NoError(t, err)
	reached := false
	r := gin.New()
	r.Use(s.Middleware())
	r.NoRoute(func(c *gin.Context) { reached = true; c.String(http.StatusTeapot, "next") })
	return r, &reached
}

func TestGateXFrontend_PortalUnderContextPath(t *testing.T) {
	r, reached := gxPortalEngine(t, gxAppWithPortal(), "/gatex")

	// The Portal owns the site root and /app/*, deep links included.
	for _, p := range []string{"/", "/app", "/app/gatex/dashboard", "/app/aistack/admin/models?page=2"} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "portal", p)
		assert.Contains(t, w.Body.String(), `src="/gatex/assets/portal-1.js"`, p)
		assert.Contains(t, w.Header().Get("Cache-Control"), "no-cache", p)
	}
	assert.Equal(t, http.StatusOK, gxDo(r, http.MethodHead, "/app/gatex/keys").Code)

	// The GateX app keeps its context path; other old bookmarks still move under it.
	assert.Contains(t, gxGet(r, "/gatex/").Body.String(), "gatex-app")
	assert.Contains(t, gxGet(r, "/gatex/app/x").Body.String(), "gatex-app")
	w := gxGet(r, "/login")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/gatex/login", w.Header().Get("Location"))
	// A prefix look-alike is not the Portal.
	assert.Equal(t, "/gatex/application", gxGet(r, "/application").Header().Get("Location"))

	// Other methods and the APIs are left to the routes.
	*reached = false
	assert.Equal(t, http.StatusTeapot, gxDo(r, http.MethodPost, "/app/x").Code)
	assert.True(t, *reached)
	*reached = false
	assert.Equal(t, http.StatusTeapot, gxGet(r, "/api/v1/gatex/sso/jwks").Code)
	assert.True(t, *reached)
}

func TestGateXFrontend_PortalCSPOnlyOnPortal(t *testing.T) {
	s, err := newGateXFrontendServer(gxConsoleFS(), gxAppWithPortal(), &mockSettingsProvider{}, t.TempDir(), false, "/gatex")
	require.NoError(t, err)
	const policy = "default-src 'self'; script-src 'self' 'nonce-x'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'"
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Header("Content-Security-Policy", policy)
		c.Next()
	})
	r.Use(s.Middleware())
	assert.Equal(t, "default-src 'self'; script-src 'self' 'unsafe-inline' blob:; style-src 'self' 'unsafe-inline' blob:; frame-ancestors 'none'",
		gxGet(r, "/app/gatex/dashboard").Header().Get("Content-Security-Policy"))
	assert.Equal(t, policy, gxGet(r, "/gatex/dashboard").Header().Get("Content-Security-Policy"))
}

func TestPortalCSP(t *testing.T) {
	for in, want := range map[string]string{
		"script-src 'self' 'nonce-a' https://x.example": "script-src 'self' https://x.example 'unsafe-inline' blob:",
		"script-src 'self' blob: 'unsafe-inline'":       "script-src 'self' blob: 'unsafe-inline'",
		"default-src 'self'; style-src 'self'":          "default-src 'self'; style-src 'self' blob:",
		"default-src 'self'":                            "default-src 'self'",
	} {
		assert.Equal(t, want, portalCSP(in), in)
	}
}

func TestGateXFrontend_PortalAtRootContext(t *testing.T) {
	r, _ := gxPortalEngine(t, gxAppWithPortal(), "/")
	// The GateX app lives at the root: "/" is its, /app/* is the Portal's.
	assert.Contains(t, gxGet(r, "/").Body.String(), "gatex-app")
	assert.Contains(t, gxGet(r, "/app/gatex/dashboard").Body.String(), "portal")
}

func TestGateXFrontend_NoPortalKeepsOldRoutes(t *testing.T) {
	r, _ := gxPortalEngine(t, gxApp(), "/gatex")
	w := gxGet(r, "/")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/gatex/", w.Header().Get("Location"))
	assert.Equal(t, "/gatex/app/x", gxGet(r, "/app/x").Header().Get("Location"))
}
