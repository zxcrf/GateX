//go:build embed

package web

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gxPortalConfigEngine(middleware gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.Use(middleware)
	r.NoRoute(func(c *gin.Context) { c.Status(404) })
	return r
}

func gxAppWithPortalConfig() fstest.MapFS {
	fsys := gxAppWithPortal()
	fsys["portal.config.json"] = &fstest.MapFile{Data: []byte(samplePortalConfig)}
	return fsys
}

func TestGateXFrontend_PortalConfigDerivedAndOverrideWins(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "/aistack")

	overrideRoot := t.TempDir()
	s, err := newGateXFrontendServer(gxConsoleFS(), gxAppWithPortalConfig(), &mockSettingsProvider{}, overrideRoot, false, "/gatex")
	require.NoError(t, err)
	r := gxPortalConfigEngine(s.Middleware())

	w := gxGet(r, "/gatex/portal.config.json")
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"routePrefix":"/portal/gatex"`)
	assert.Contains(t, w.Body.String(), `"apiPrefix":"/portal/aistack/api"`)
	assert.Contains(t, w.Body.String(), `"basePath":"/token"`)

	// 本地覆盖 data/public/portal.config.json 仍最高优先。
	override := `{"portal":{"contextPath":"/custom"},"apps":{}}`
	require.NoError(t, os.MkdirAll(filepath.Join(overrideRoot), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(overrideRoot, "portal.config.json"), []byte(override), 0o644))

	w = gxGet(r, "/gatex/portal.config.json")
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"contextPath":"/custom"`)
	assert.NotContains(t, w.Body.String(), "/portal/gatex")
}

// Without the env the derived scheme still applies, with the default three values (/portal, /gatex, /aistack):
// portal.config.json carries no path fields of its own any more (portalPathOverrides).
func TestGateXFrontend_PortalConfigDefaultsWithoutOverrides(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "")
	t.Setenv("AISTACK_CONTEXT_PATH", "")

	overrideRoot := t.TempDir()
	s, err := newGateXFrontendServer(gxConsoleFS(), gxAppWithPortalConfig(), &mockSettingsProvider{}, overrideRoot, false, "/gatex")
	require.NoError(t, err)
	r := gxPortalConfigEngine(s.Middleware())

	w := gxGet(r, "/gatex/portal.config.json")
	assert.Equal(t, 200, w.Code)
	assert.Contains(t, w.Body.String(), `"routePrefix":"/portal/gatex"`)
	assert.Contains(t, w.Body.String(), `"routePrefix":"/portal/aistack"`)
	assert.NotContains(t, w.Body.String(), "/app/gatex")
}

func TestGateXFrontend_DerivedPortalDeepLinkServed(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "/aistack")

	s, err := newGateXFrontendServer(gxConsoleFS(), gxAppWithPortalConfig(), &mockSettingsProvider{}, t.TempDir(), false, "/gatex")
	require.NoError(t, err)
	r := gxPortalConfigEngine(s.Middleware())

	for _, p := range []string{"/portal", "/portal/gatex/dashboard", "/portal/aistack/admin/gpu-instances"} {
		w := gxGet(r, p)
		assert.Equal(t, 200, w.Code, p)
		assert.Contains(t, w.Body.String(), "portal", p)
	}
}
