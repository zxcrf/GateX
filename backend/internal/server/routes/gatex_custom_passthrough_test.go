package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func setFixedPassthroughConfig(t *testing.T, enabled bool, routes []map[string]any) {
	t.Helper()
	viper.Set(gatexFixedPassthroughKey+".enabled", enabled)
	viper.Set(gatexFixedPassthroughKey+".routes", routes)
	t.Cleanup(func() {
		viper.Set(gatexFixedPassthroughKey+".enabled", false)
		viper.Set(gatexFixedPassthroughKey+".routes", nil)
		middleware.SetGatexFixedPassthroughPaths(nil)
	})
}

func TestGatexFixedPassthroughConfigValidation(t *testing.T) {
	load := func(routes []map[string]any) error {
		v := viper.New()
		v.Set(gatexFixedPassthroughKey+".enabled", true)
		v.Set(gatexFixedPassthroughKey+".routes", routes)
		_, err := loadGatexFixedPassthroughConfig(v)
		return err
	}
	require.NoError(t, load([]map[string]any{{"path": "/gc_tele/asr", "model": "Whisper-ASR"}, {"path": "/v1/asr", "model": "funasr-audio"}}))
	for _, bad := range [][]map[string]any{
		{{"path": "gc_tele/asr", "model": "m"}},
		{{"path": "/x/:model", "model": "m"}},
		{{"path": "/a/*rest", "model": "m"}},
		{{"path": "/a/../b", "model": "m"}},
		{{"path": "/a?b=1", "model": "m"}},
		{{"path": "/a", "model": ""}},
		{{"path": "/a", "model": "m"}, {"path": "/a", "model": "n"}},
	} {
		require.Error(t, load(bad), "%v", bad)
	}

	v := viper.New()
	v.Set(gatexFixedPassthroughKey+".enabled", true)
	v.Set(gatexFixedPassthroughKey+".routes", []map[string]any{{"path": " /gc_tele/asr ", "model": " Whisper-ASR "}})
	cfg, err := loadGatexFixedPassthroughConfig(v)
	require.NoError(t, err)
	require.Equal(t, []gatexFixedPassthroughRoute{{Path: "/gc_tele/asr", Model: "whisper-asr"}}, cfg.Routes, "a routes list replaces the built-in one")
}

// Without a routes list the built-in 17 paths are used, switched off unless
// the switch says otherwise (the configuration file or the environment).
func TestGatexFixedPassthroughDefaults(t *testing.T) {
	cfg, err := loadGatexFixedPassthroughConfig(viper.New())
	require.NoError(t, err)
	require.False(t, cfg.Enabled, "off by default")
	require.Len(t, cfg.Routes, 17)
	require.Contains(t, cfg.Routes, gatexFixedPassthroughRoute{Path: "/gc_tele/asr", Model: "whisper-asr"})

	v := viper.New()
	v.SetConfigFile("../../../../deploy/config.example.yaml")
	require.NoError(t, v.ReadInConfig())
	cfg, err = loadGatexFixedPassthroughConfig(v)
	require.NoError(t, err)
	require.False(t, cfg.Enabled, "the example ships switched off")
	require.Equal(t, gatexFixedPassthroughDefaultRoutes, cfg.Routes, "the example lists no routes of its own")

	t.Setenv("GATEX_FIXED_PASSTHROUGH_ENABLED", "true")
	v = viper.New()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	cfg, err = loadGatexFixedPassthroughConfig(v)
	require.NoError(t, err)
	require.True(t, cfg.Enabled, "the environment switches it on")
	require.Len(t, cfg.Routes, 17)
}

// The configured paths are served as they are: the model comes from the
// configuration (the group allowlist, and with it the member grants, applies to
// it), any method is accepted, and a private body is never refused for its
// content. Off, the paths are not served at all.
func TestGatexFixedPassthroughRoutes(t *testing.T) {
	setFixedPassthroughConfig(t, true, []map[string]any{
		{"path": "/gc_tele/asr", "model": "whisper-asr"},
		{"path": "/qwen3/v1/embeddings", "model": "qwen3-embedding-0.6b"},
		{"path": "/v1/asr", "model": "funasr-audio"},
	})
	router := newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformOpenAI, true, "whisper-asr", "qwen3-embedding-0.6b"))
	send := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	require.True(t, middleware.IsGatexFixedPassthroughPath("/gc_tele/asr"))
	blocked := send(http.MethodPost, "/v1/asr", `{"audio_url":"http://h/a.wav"}`)
	require.Equal(t, http.StatusNotFound, blocked.Code, blocked.Body.String())
	require.Contains(t, blocked.Body.String(), "funasr-audio", "the configured model is what the allowlist checks")

	// Allowed: the request reaches the handler (whose test instance has no
	// dependencies and answers 5xx).
	for _, tc := range []struct{ method, path, body string }{
		{http.MethodPost, "/gc_tele/asr", `{"voiceBase64":"AAAA"}`},
		{http.MethodPost, "/gc_tele/asr?trace=1", `{"model":"a","model":"b"}`},
		{http.MethodPut, "/qwen3/v1/embeddings", `raw bytes`},
	} {
		w := send(tc.method, tc.path, tc.body)
		require.GreaterOrEqual(t, w.Code, http.StatusInternalServerError, "%s %s should reach the handler: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "more than once", "%s %s", tc.method, tc.path)
	}
	require.Equal(t, http.StatusNotFound, send(http.MethodPost, "/gc_tele/asr/extra", `{}`).Code, "only the configured paths")
}

// The built-in 17 paths (the customer's small models) register next to every
// gateway route without a collision.
func TestGatexFixedPassthroughDefaultsRegister(t *testing.T) {
	routes := make([]map[string]any, 0, len(gatexFixedPassthroughDefaultRoutes))
	for _, r := range gatexFixedPassthroughDefaultRoutes {
		routes = append(routes, map[string]any{"path": r.Path, "model": r.Model})
	}
	setFixedPassthroughConfig(t, true, routes)
	newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformOpenAI, false))
	for _, r := range gatexFixedPassthroughDefaultRoutes {
		require.True(t, middleware.IsGatexFixedPassthroughPath(r.Path), r.Path)
	}
}

func TestGatexFixedPassthroughRoutesOff(t *testing.T) {
	setFixedPassthroughConfig(t, false, []map[string]any{{"path": "/gc_tele/asr", "model": "whisper-asr"}})
	router := newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformOpenAI, false))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/gc_tele/asr", strings.NewReader(`{}`)))
	require.Equal(t, http.StatusNotFound, w.Code)
	require.False(t, middleware.IsGatexFixedPassthroughPath("/gc_tele/asr"))
}

func TestGatexFixedPassthroughRoutesConflictStopsStart(t *testing.T) {
	setFixedPassthroughConfig(t, true, []map[string]any{{"path": "/v1/chat/completions", "model": "m"}})
	defer func() {
		rec := recover()
		require.NotNil(t, rec, "a path taken by a gateway route must stop the start")
		msg, ok := rec.(string)
		require.True(t, ok, "the start stops with a message: %v", rec)
		require.Contains(t, msg, `"/v1/chat/completions" cannot be registered`)
	}()
	newGatewayRoutesTestRouterWithGroup(allowlistGroup(service.PlatformOpenAI, false))
}
