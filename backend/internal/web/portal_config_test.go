package web

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const samplePortalConfig = `{
  "portal": { "title": "集成门户", "favicon": "/logo-aistack.png", "contextPath": "/app" },
  "apps": {
    "gatex": {
      "label": "GateX",
      "devEntry": "/",
      "prodEntry": "/gatex/",
      "routePrefix": "/app/gatex",
      "apiPrefix": "/api",
      "contextPath": "/gatex"
    },
    "aistack": {
      "label": "AIStack",
      "devEntry": "http://localhost:3002/app/aistack/micro.html",
      "prodEntry": "/remotes/aistack/micro.html",
      "routePrefix": "/app/aistack",
      "apiPrefix": "/token/api",
      "basePath": "/token",
      "remotePath": "/remotes/aistack",
      "contextPath": "/aistack"
    }
  }
}`

func TestDerivePortalConfig_ComposesPrefixes(t *testing.T) {
	out, err := derivePortalConfig([]byte(samplePortalConfig), "/gatex", "/portal", "/aistack")
	require.NoError(t, err)

	var cfg portalConfigJSON
	require.NoError(t, json.Unmarshal(out, &cfg))

	assert.Equal(t, "/portal", cfg.Portal.ContextPath)

	assert.Equal(t, "/gatex", cfg.Apps.Gatex.ContextPath)
	assert.Equal(t, "/portal/gatex", cfg.Apps.Gatex.RoutePrefix)
	assert.Equal(t, "/portal/gatex/api", cfg.Apps.Gatex.APIPrefix)
	assert.Equal(t, "/gatex/", cfg.Apps.Gatex.ProdEntry)

	assert.Equal(t, "/aistack", cfg.Apps.Aistack.ContextPath)
	assert.Equal(t, "/portal/aistack", cfg.Apps.Aistack.RoutePrefix)
	// 用户拍板：浏览器可见 AIStack API 前缀不带 /token。
	assert.Equal(t, "/portal/aistack/api", cfg.Apps.Aistack.APIPrefix)
	// basePath 仍保留 /token，供网关回写。
	assert.Equal(t, "/token", cfg.Apps.Aistack.BasePath)
	assert.Equal(t, "/remotes/aistack/micro.html", cfg.Apps.Aistack.ProdEntry)
	assert.Equal(t, "/remotes/aistack", cfg.Apps.Aistack.RemotePath)

	// 非派生字段保留。
	assert.Equal(t, "集成门户", cfg.Portal.Title)
	assert.Equal(t, "GateX", cfg.Apps.Gatex.Label)
	assert.Equal(t, "/", cfg.Apps.Gatex.DevEntry)
}

func TestDerivePortalConfig_RootPortalKeepsSegments(t *testing.T) {
	out, err := derivePortalConfig([]byte(samplePortalConfig), "/gatex", "/", "/aistack")
	require.NoError(t, err)

	var cfg portalConfigJSON
	require.NoError(t, json.Unmarshal(out, &cfg))

	assert.Equal(t, "/gatex", cfg.Apps.Gatex.RoutePrefix)
	assert.Equal(t, "/gatex/api", cfg.Apps.Gatex.APIPrefix)
	assert.Equal(t, "/aistack", cfg.Apps.Aistack.RoutePrefix)
	assert.Equal(t, "/aistack/api", cfg.Apps.Aistack.APIPrefix)
}

func TestDerivePortalConfig_PreservesDevelopmentSection(t *testing.T) {
	base := `{"portal":{"contextPath":"/app"},"apps":{"gatex":{"routePrefix":"/app/gatex"},"aistack":{"routePrefix":"/app/aistack"}},"development":{"apps":{"gatex":{"entry":"/dev/micro.html"}}}}`
	out, err := derivePortalConfig([]byte(base), "/gatex", "/portal", "/aistack")
	require.NoError(t, err)

	assert.Contains(t, string(out), `"development":{"apps":{"gatex":{"entry":"/dev/micro.html"}}}`)
}

func TestPortalPathOverrides_DefaultsWhenUnset(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "")
	t.Setenv("AISTACK_CONTEXT_PATH", "")
	t.Setenv("GATEX_CONTEXT_PATH", "")
	portal, aistack, enabled := portalPathOverrides()
	assert.True(t, enabled)
	assert.Equal(t, "/portal", portal)
	assert.Equal(t, "/aistack", aistack)
}

func TestPortalPathOverrides_EnabledAndNormalized(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "/aistack")
	portal, aistack, enabled := portalPathOverrides()
	assert.True(t, enabled)
	assert.Equal(t, "/portal", portal)
	assert.Equal(t, "/aistack", aistack)
}

func TestPortalPathOverrides_OnlyPortalSetFillsDefaults(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "")
	portal, aistack, enabled := portalPathOverrides()
	assert.True(t, enabled)
	assert.Equal(t, "/portal", portal)
	assert.Equal(t, "/aistack", aistack)
}

func TestMenuRoutePrefixes_DefaultsWhenUnset(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "")
	t.Setenv("AISTACK_CONTEXT_PATH", "")
	gatex, aistack := MenuRoutePrefixes()
	assert.Equal(t, "/portal/gatex", gatex)
	assert.Equal(t, "/portal/aistack", aistack)
}

func TestMenuRoutePrefixes_ComposedWithGateXContextPath(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "/aistack")
	gatex, aistack := MenuRoutePrefixes()
	// gatex.context_path defaults to /gatex, the same ContextPath() the GateX app is served under.
	assert.Equal(t, "/portal/gatex", gatex)
	assert.Equal(t, "/portal/aistack", aistack)
}
