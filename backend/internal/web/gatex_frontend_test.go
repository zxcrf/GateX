//go:build embed

package web

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	gxConsoleHTML = `<html><head><title>Console</title></head><body>console</body></html>`
	gxAppHTML     = `<html><head><title>App</title></head><body>gatex-app</body></html>`
	// The tests below run the app at the root (gatex.context_path "/"); TestGateXFrontend_ContextPath* cover "/gatex".
	gxGuard = `<script src="/console-guard.js"></script>`
)

type gxPanicSettings struct{}

func (gxPanicSettings) GetPublicSettingsForInjection(context.Context) (any, error) {
	panic("boom")
}

func gxConsoleFS() fstest.MapFS {
	return fstest.MapFS{
		"index.html":             {Data: []byte(gxConsoleHTML)},
		"assets/app-1a2b3c4d.js": {Data: []byte("console-js")},
		"logo.svg":               {Data: []byte("<svg/>")},
	}
}

func gxApp() fstest.MapFS {
	return fstest.MapFS{
		"index.html":             {Data: []byte(gxAppHTML)},
		"console-guard.js":       {Data: []byte("guard()")},
		"assets/app-9f8e7d6c.js": {Data: []byte(`import("/__GATEX_BASE__/assets/x.js")`)},
		"logo.svg":               {Data: []byte("<svg app/>")},
		".keep":                  {},
	}
}

// gxEngine returns an engine (console enabled) whose NoRoute handler records whether the chain after the middleware ran.
func gxEngine(t *testing.T, appFS fstest.MapFS, overrideRoot string, settings PublicSettingsProvider) (*gin.Engine, *bool) {
	t.Helper()
	return gxEngineConsole(t, appFS, overrideRoot, settings, true)
}

func gxEngineConsole(t *testing.T, appFS fstest.MapFS, overrideRoot string, settings PublicSettingsProvider, consoleEnabled bool) (*gin.Engine, *bool) {
	t.Helper()
	if settings == nil {
		settings = &mockSettingsProvider{}
	}
	s, err := newGateXFrontendServer(gxConsoleFS(), appFS, settings, overrideRoot, consoleEnabled, "/")
	require.NoError(t, err)
	reached := false
	r := gin.New()
	r.Use(s.Middleware())
	r.NoRoute(func(c *gin.Context) { reached = true; c.String(http.StatusTeapot, "next") })
	return r, &reached
}

func gxDo(r http.Handler, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, target, nil))
	return w
}

func gxGet(r http.Handler, target string) *httptest.ResponseRecorder {
	return gxDo(r, http.MethodGet, target)
}

func TestGateXFrontend_Routing(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)

	w := gxGet(r, "/console")
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/console/", w.Header().Get("Location"))

	for _, p := range []string{"/console/", "/console/admin/accounts"} {
		w = gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "console</body>")
		assert.Contains(t, w.Body.String(), gxGuard)
		assertNoStoreHTMLHeaders(t, w.Header())
	}

	w = gxGet(r, "/console/assets/app-1a2b3c4d.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "console-js", w.Body.String())
	assert.Contains(t, w.Header().Get("Cache-Control"), "immutable")

	for _, p := range []string{"/keys", "/"} {
		w = gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "gatex-app")
		assert.NotContains(t, w.Body.String(), "console-guard.js")
	}

	w = gxGet(r, "/payment/result?x=1")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/console/payment/result?x=1", w.Header().Get("Location"))

	w = gxGet(r, "/setup")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/console/setup", w.Header().Get("Location"))

	for _, p := range []string{"/setup/status", "/api/v1/anything", "/v1/messages"} {
		assert.Equal(t, http.StatusTeapot, gxGet(r, p).Code, p)
	}
}

func TestGateXFrontend_ConsoleOffByDefault(t *testing.T) {
	r, reached := gxEngineConsole(t, gxApp(), t.TempDir(), nil, false)

	for _, p := range []string{
		"/console", "/console?q=1", "/console/", "/console/admin/settings", "/console/setup",
		"/console/assets/app-1a2b3c4d.js", "/console/api/v1/x", "/console/setup/status",
	} {
		*reached = false
		w := gxGet(r, p)
		assert.Equal(t, http.StatusNotFound, w.Code, p)
		assert.Empty(t, w.Header().Get("Location"), p)
		assert.NotContains(t, w.Body.String(), "console</body>", p)
		assert.False(t, *reached, p)
	}
	assert.Equal(t, http.StatusNotFound, gxDo(r, http.MethodPost, "/console/admin/settings").Code)

	// The upstream-only routes are not forwarded into the closed console; the GateX app answers.
	for _, p := range []string{"/admin/settings", "/payment/result?x=1", "/setup", "/auth/callback", "/model-plaza"} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Empty(t, w.Header().Get("Location"), p)
		assert.Contains(t, w.Body.String(), "gatex-app", p)
	}

	// The app, its assets and the API bypass are unaffected.
	assert.Contains(t, gxGet(r, "/").Body.String(), "gatex-app")
	assert.Equal(t, "guard()", gxGet(r, "/console-guard.js").Body.String())
	for _, p := range []string{"/setup/status", "/api/v1/admin/settings", "/v1/messages"} {
		assert.Equal(t, http.StatusTeapot, gxGet(r, p).Code, p)
	}
}

// Spellings of the console path that must not reach the closed console: an
// encoded slash is decoded before the check (404), a doubled leading slash and
// another letter case are not the console path at all (the GateX app answers,
// never the console and never a redirect into it), and HEAD is closed like GET.
func TestGateXFrontend_ConsoleOffPathVariants(t *testing.T) {
	r, reached := gxEngineConsole(t, gxApp(), t.TempDir(), nil, false)

	for _, p := range []string{"/console%2Fadmin", "/console%2Fadmin%2Fsettings", "/console/%2E%2E/admin"} {
		*reached = false
		w := gxGet(r, p)
		assert.Equal(t, http.StatusNotFound, w.Code, p)
		assert.False(t, *reached, p)
	}
	for _, p := range []string{"//console/", "//console/admin/settings", "/Console/", "/CONSOLE/admin"} {
		w := gxGet(r, p)
		assert.NotContains(t, w.Body.String(), "console</body>", p)
		assert.NotContains(t, w.Header().Get("Location"), "/console", p)
		assert.Contains(t, w.Body.String(), "gatex-app", p)
	}
	for _, p := range []string{"/console", "/console/", "/console/admin/settings"} {
		w := gxDo(r, http.MethodHead, p)
		assert.Equal(t, http.StatusNotFound, w.Code, p)
		assert.Empty(t, w.Header().Get("Location"), p)
	}
}

func TestGateXFrontend_DegradedServesConsoleWhenOff(t *testing.T) {
	r, _ := gxEngineConsole(t, fstest.MapFS{".keep": {}}, t.TempDir(), nil, false)
	w := gxGet(r, "/")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/console/", w.Header().Get("Location"))
	assert.Equal(t, http.StatusOK, gxGet(r, "/console/admin").Code)
}

func TestGateXFrontend_ConsoleQueryRedirectEncoded(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)
	w := gxGet(r, "/console?q=1")
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/console/?q=1", w.Header().Get("Location"))

	req := httptest.NewRequest(http.MethodGet, "/console", nil)
	req.URL.RawQuery = "a=1%0d%0aSet-Cookie:x"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/console/?a=1%0d%0aSet-Cookie:x", w.Header().Get("Location"))
	assert.NotContains(t, w.Header().Get("Location"), "\r")
	assert.NotContains(t, w.Header().Get("Location"), "\n")
}

func TestGateXFrontend_ForwardDotSegmentsDoNotEscape(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)
	for _, p := range []string{
		"/auth/..%2f..%2fapi/v1/x",
		"/admin/..%2F..%2F..%2Fkeys",
		"/auth/..%2f..%2f%2fevil.com",
		"/auth/%2e%2e/x",
		"/auth/./x",
	} {
		w := gxGet(r, p)
		loc := w.Header().Get("Location")
		if w.Code == http.StatusFound {
			assert.Regexp(t, `^/console/`, loc, p)
		} else {
			assert.Empty(t, loc, p)
		}
	}
}

func TestGateXFrontend_ForwardOnlyGetHead(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)
	assert.Equal(t, http.StatusFound, gxDo(r, http.MethodHead, "/auth/callback").Code)
	w := gxDo(r, http.MethodPost, "/auth/callback")
	assert.NotEqual(t, http.StatusFound, w.Code)
	assert.Empty(t, w.Header().Get("Location"))
}

func TestGateXFrontend_ConsoleBypassLookalikesServeIndex(t *testing.T) {
	r, reached := gxEngine(t, gxApp(), t.TempDir(), nil)
	for _, p := range []string{
		"/console/v1/models", "/console/models", "/console/images/x.png",
		"/console/setup/status", "/console/api/v1/x",
	} {
		*reached = false
		w := gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), gxGuard, p)
		assert.Contains(t, w.Body.String(), "console</body>", p)
		assertNoStoreHTMLHeaders(t, w.Header())
		assert.False(t, *reached, p)
	}
}

func TestGateXFrontend_RequestPathRestored(t *testing.T) {
	s, err := newGateXFrontendServer(gxConsoleFS(), gxApp(), &mockSettingsProvider{}, t.TempDir(), true, "/")
	require.NoError(t, err)
	var after string
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Next(); after = c.Request.URL.Path })
	r.Use(s.Middleware())
	gxGet(r, "/console/admin/accounts")
	assert.Equal(t, "/console/admin/accounts", after)

	ps, err := newGateXFrontendServer(gxConsoleFS(), gxApp(), gxPanicSettings{}, t.TempDir(), true, "/")
	require.NoError(t, err)
	after = ""
	pr := gin.New()
	pr.Use(func(c *gin.Context) {
		defer func() {
			_ = recover()
			after = c.Request.URL.Path
		}()
		c.Next()
	})
	pr.Use(ps.Middleware())
	gxGet(pr, "/console/admin/accounts")
	assert.Equal(t, "/console/admin/accounts", after)
}

func TestGateXFrontend_ConsoleOverride(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "console", "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "console", "assets", "app-1a2b3c4d.js"), []byte("override-js"), 0o644))

	r, _ := gxEngine(t, gxApp(), root, nil)
	w := gxGet(r, "/console/assets/app-1a2b3c4d.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "override-js", w.Body.String())
}

func TestGateXFrontend_AppOverride(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "logo.svg"), []byte("<svg override/>"), 0o644))
	r, _ := gxEngine(t, gxApp(), root, nil)
	w := gxGet(r, "/logo.svg")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "<svg override/>", w.Body.String())
}

func TestGateXFrontend_SettingsErrorStillHasGuard(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), &mockSettingsProvider{err: errors.New("db down")})
	w := gxGet(r, "/console/admin")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), gxGuard)
}

func TestGateXFrontend_GatexAssets(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)
	w := gxGet(r, "/console-guard.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "guard()", w.Body.String())
	assert.Contains(t, w.Header().Get("Content-Type"), "javascript")

	w = gxGet(r, "/assets/app-9f8e7d6c.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, `import("/assets/x.js")`, w.Body.String())
	assert.Equal(t, "22", w.Header().Get("Content-Length"))

	w = gxGet(r, "/assets/missing.js")
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.NotContains(t, w.Body.String(), "<html")
}

func gxContextEngine(t *testing.T, consoleEnabled bool) (*gin.Engine, *bool) {
	t.Helper()
	s, err := newGateXFrontendServer(gxConsoleFS(), gxApp(), &mockSettingsProvider{}, t.TempDir(), consoleEnabled, "/gatex")
	require.NoError(t, err)
	reached := false
	r := gin.New()
	r.Use(s.Middleware())
	r.NoRoute(func(c *gin.Context) { reached = true; c.String(http.StatusTeapot, "next") })
	return r, &reached
}

func TestGateXFrontend_ContextPath(t *testing.T) {
	r, reached := gxContextEngine(t, false)

	for _, p := range []string{"/gatex/", "/gatex/login", "/gatex/platform/users?page=2", "/gatex/v1/models", "/gatex/api/v1/x"} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "gatex-app", p)
	}

	w := gxGet(r, "/gatex?x=1")
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/gatex/?x=1", w.Header().Get("Location"))

	w = gxGet(r, "/gatex/assets/app-9f8e7d6c.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, `import("/gatex/assets/x.js")`, w.Body.String())
	assert.Contains(t, w.Header().Get("Cache-Control"), "immutable")
	assert.Equal(t, http.StatusNotFound, gxGet(r, "/gatex/assets/missing.js").Code)
	assert.Equal(t, "guard()", gxGet(r, "/gatex/console-guard.js").Body.String())
	assert.Equal(t, "<svg app/>", gxGet(r, "/gatex/logo.svg").Body.String())

	// Pages bookmarked before the context path move under it.
	for p, want := range map[string]string{
		"/":                 "/gatex/",
		"/login?redirect=x": "/gatex/login?redirect=x",
		"/platform/users":   "/gatex/platform/users",
		"/console-guard.js": "/gatex/console-guard.js",
		"//evil.com/x":      "/gatex/evil.com/x",
	} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusFound, w.Code, p)
		assert.Equal(t, want, w.Header().Get("Location"), p)
	}
	assert.Equal(t, http.StatusFound, gxDo(r, http.MethodHead, "/login").Code)

	// The API, the LLM API and other methods are left to the routes; the console stays closed.
	for _, p := range []string{"/api/v1/x", "/v1/messages", "/v1beta/models", "/health"} {
		*reached = false
		assert.Equal(t, http.StatusTeapot, gxGet(r, p).Code, p)
		assert.True(t, *reached, p)
	}
	*reached = false
	assert.Equal(t, http.StatusTeapot, gxDo(r, http.MethodPost, "/login").Code)
	assert.True(t, *reached)
	assert.Equal(t, http.StatusNotFound, gxGet(r, "/console/").Code)
}

func TestGateXFrontend_ContextPathConsole(t *testing.T) {
	r, _ := gxContextEngine(t, true)
	w := gxGet(r, "/console/admin")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `<script src="/gatex/console-guard.js"></script>`)

	w = gxGet(r, "/payment/result?x=1")
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/console/payment/result?x=1", w.Header().Get("Location"))
}

func TestNormalizeContextPath(t *testing.T) {
	for in, want := range map[string]string{
		"": "/gatex", "  ": "/gatex", "/": "/", "gatex": "/gatex", "/gatex/": "/gatex", "/ai/gatex": "/ai/gatex", "/Gate_X-1.0": "/Gate_X-1.0",
	} {
		got, ok := NormalizeContextPath(in)
		assert.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"/api", "/v1", "/V1", "/console", "/assets", "/health", "/a/../b", "/a b", "/a?x", "/a%2f", "/.well-known"} {
		_, ok := NormalizeContextPath(in)
		assert.False(t, ok, in)
	}
}

func TestWithContextPathAPI(t *testing.T) {
	var got string
	record := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Path + " " + r.RequestURI
	})
	h := withContextPathAPI("/gatex", record)
	for in, want := range map[string]string{
		"/gatex/api/v1/gatex/auth/me?x=1": "/api/v1/gatex/auth/me /api/v1/gatex/auth/me?x=1",
		"/api/v1/x":                       "/api/v1/x /api/v1/x",
		"/gatex/login":                    "/gatex/login /gatex/login",
		"/gatex/apix":                     "/gatex/apix /gatex/apix",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, in, nil))
		assert.Equal(t, want, got, in)
	}
	withContextPathAPI("/", record).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/gatex/api/v1/x", nil))
	assert.Equal(t, "/gatex/api/v1/x /gatex/api/v1/x", got)
}

func TestGateXFrontend_Degraded(t *testing.T) {
	r, _ := gxEngine(t, fstest.MapFS{".keep": {}}, t.TempDir(), nil)

	for _, p := range []string{"/", "/keys"} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusFound, w.Code, p)
		assert.Equal(t, "/console/", w.Header().Get("Location"))
	}
	assert.Equal(t, http.StatusOK, gxGet(r, "/console/admin").Code)
	assert.Equal(t, http.StatusTeapot, gxGet(r, "/api/v1/x").Code)

	w := gxGet(r, "/logo.svg")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "<svg/>", w.Body.String())
}

func TestGateXFrontend_InvalidateCache(t *testing.T) {
	s, err := newGateXFrontendServer(gxConsoleFS(), gxApp(), &mockSettingsProvider{}, t.TempDir(), true, "/")
	require.NoError(t, err)
	r := gin.New()
	r.Use(s.Middleware())
	gxGet(r, "/console/")
	gxGet(r, "/")
	require.NotNil(t, s.console.cache.Get())
	require.NotNil(t, s.app.cache.Get())
	s.InvalidateCache()
	assert.Nil(t, s.console.cache.Get())
	assert.Nil(t, s.app.cache.Get())
}

func TestInjectConsoleGuard(t *testing.T) {
	assert.Equal(t, "<head>"+gxGuard+"</head>", string(injectConsoleGuard([]byte("<head></head>"), gxGuard)))
	assert.Equal(t, "<HEAD>x"+gxGuard+"</HEAD></head>", string(injectConsoleGuard([]byte("<HEAD>x</HEAD></head>"), gxGuard)))
	assert.Equal(t, "<p>x</p>", string(injectConsoleGuard([]byte("<p>x</p>"), gxGuard)))
	assert.Equal(t, gxGuard, consoleGuardTag("/"))
	assert.Equal(t, `<script src="/gatex/console-guard.js"></script>`, consoleGuardTag("/gatex"))
}

func gxSetupEngine(fsys fs.FS) (*gin.Engine, *bool) {
	reached := false
	r := gin.New()
	r.Use(newGateXSetupHandler(fsys))
	r.NoRoute(func(c *gin.Context) { reached = true; c.String(http.StatusTeapot, "next") })
	return r, &reached
}

func TestGateXSetup_Routing(t *testing.T) {
	r, reached := gxSetupEngine(gxConsoleFS())

	for _, p := range []string{"/", "/login", "/dashboard", "/keys?x=1"} {
		w := gxGet(r, p)
		assert.Equal(t, http.StatusFound, w.Code, p)
		assert.Equal(t, "/console/setup", w.Header().Get("Location"), p)
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"), p)
	}
	assert.Equal(t, http.StatusFound, gxDo(r, http.MethodHead, "/login").Code)

	w := gxGet(r, "/console")
	assert.Equal(t, http.StatusMovedPermanently, w.Code)
	assert.Equal(t, "/console/", w.Header().Get("Location"))

	for _, p := range []string{"/console/setup", "/console/", "/console/setup/status", "/console/v1/models", "/console/images/x.png", "/console/assets"} {
		*reached = false
		w = gxGet(r, p)
		assert.Equal(t, http.StatusOK, w.Code, p)
		assert.Contains(t, w.Body.String(), "console</body>", p)
		assert.NotContains(t, w.Body.String(), "console-guard.js", p)
		assertNoStoreHTMLHeaders(t, w.Header())
		assert.False(t, *reached, p)
	}

	w = gxGet(r, "/console/assets/app-1a2b3c4d.js")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "console-js", w.Body.String())
	assert.Contains(t, w.Header().Get("Content-Type"), "javascript")
	assert.Contains(t, w.Header().Get("Cache-Control"), "immutable")

	w = gxGet(r, "/console/logo.svg")
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "image/svg+xml")
	assert.Empty(t, w.Header().Get("Cache-Control"))
}

func TestGateXSetup_BypassAndMethods(t *testing.T) {
	r, reached := gxSetupEngine(gxConsoleFS())
	for _, p := range []string{"/setup/status", "/api/v1/x", "/health"} {
		*reached = false
		assert.Equal(t, http.StatusTeapot, gxGet(r, p).Code, p)
		assert.True(t, *reached, p)
	}
	for _, p := range []string{"/anything", "/console/setup"} {
		*reached = false
		w := gxDo(r, http.MethodPost, p)
		assert.Equal(t, http.StatusTeapot, w.Code, p)
		assert.True(t, *reached, p)
		assert.Empty(t, w.Header().Get("Location"))
	}
}

func TestGateXSetup_DotSegmentsCannotEscape(t *testing.T) {
	r, reached := gxSetupEngine(gxConsoleFS())
	for _, p := range []string{"/console/..%2f..%2fsetup/install", "/console/%2e%2e/setup/install", "/console/../setup/install"} {
		*reached = false
		w := gxGet(r, p)
		assert.False(t, *reached, p)
		assert.NotEqual(t, "/setup/install", w.Header().Get("Location"), p)
		if w.Code == http.StatusFound || w.Code == http.StatusMovedPermanently {
			assert.Regexp(t, `^/console/`, w.Header().Get("Location"), p)
		}
	}
}

func TestGateXSetup_PathRestored(t *testing.T) {
	var after string
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Next(); after = c.Request.URL.Path })
	r.Use(newGateXSetupHandler(gxConsoleFS()))
	gxGet(r, "/console/assets/app-1a2b3c4d.js")
	assert.Equal(t, "/console/assets/app-1a2b3c4d.js", after)

	after = ""
	pr := gin.New()
	pr.Use(func(c *gin.Context) {
		defer func() { _ = recover(); after = c.Request.URL.Path }()
		c.Next()
	})
	pr.Use(func(c *gin.Context) {
		// panic from inside the delegated file server path: wrap the handler's writer
		c.Writer = gxPanicWriter{c.Writer}
		c.Next()
	})
	pr.Use(newGateXSetupHandler(gxConsoleFS()))
	gxGet(pr, "/console/assets/app-1a2b3c4d.js")
	assert.Equal(t, "/console/assets/app-1a2b3c4d.js", after)
}

type gxPanicWriter struct{ gin.ResponseWriter }

func (gxPanicWriter) Write([]byte) (int, error) { panic("boom") }

func TestGateXSetup_MissingIndex(t *testing.T) {
	r, _ := gxSetupEngine(fstest.MapFS{})
	assert.Equal(t, http.StatusNotFound, gxGet(r, "/console/setup").Code)
}

func TestGateXFrontend_NormalModeStillInjectsGuard(t *testing.T) {
	r, _ := gxEngine(t, gxApp(), t.TempDir(), nil)
	assert.Contains(t, gxGet(r, "/console/setup").Body.String(), gxGuard)
}
