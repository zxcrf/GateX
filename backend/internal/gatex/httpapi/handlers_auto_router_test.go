//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
)

type fakeAutoRouter struct {
	view         autorouter.View
	updateResult autorouter.UpdateResult
	updateErr    error
	gotDB        autorouter.DBConfig
	gotVersion   int
	updateCalls  int
}

func (f *fakeAutoRouter) View(context.Context) autorouter.View { return f.view }

func (f *fakeAutoRouter) Update(_ context.Context, db autorouter.DBConfig, expectedVersion int) (autorouter.UpdateResult, error) {
	f.updateCalls++
	f.gotDB = db
	f.gotVersion = expectedVersion
	if f.updateErr != nil {
		return autorouter.UpdateResult{}, f.updateErr
	}
	return f.updateResult, nil
}

func autoRouterTestAPI(f *fakeAutoRouter) (*API, *gin.Engine) {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{AutoRouter: f}}
	r := gin.New()
	r.GET("/config", a.getAutoRouterConfig)
	r.PUT("/config", a.putAutoRouterConfig)
	r.POST("/test-classifier", a.testAutoRouterClassifier)
	return a, r
}

func TestAutoRouterGetConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok","backend":"onnxruntime","model":"m"}`))
	}))
	defer srv.Close()

	url := srv.URL
	f := &fakeAutoRouter{view: autorouter.View{
		Config:       autorouter.DBConfig{Mode: autorouter.ModeActive, DecisionServiceURL: &url},
		Source:       autorouter.SourceDB,
		Version:      3,
		Warnings:     []string{"pool_empty:eco"},
		SandboxAgent: autorouter.SandboxAgentStatus{Enabled: false, Reason: "disabled"},
	}}
	a, r := autoRouterTestAPI(f)
	a.autoRouterHealth.ttl = 50 * time.Millisecond
	a.autoRouterHealth.timeout = time.Second

	code, env := serveJSON(t, r, "GET", "/config", "")
	require.Equal(t, 200, code)
	var got struct {
		Config           autorouter.DBConfig           `json:"config"`
		Source           string                        `json:"source"`
		Version          int                           `json:"version"`
		Warnings         []string                      `json:"warnings"`
		ClassifierHealth classifierHealthDTO           `json:"classifier_health"`
		SandboxAgent     autorouter.SandboxAgentStatus `json:"sandbox_agent"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, autorouter.SourceDB, got.Source)
	require.Equal(t, 3, got.Version)
	require.Equal(t, autorouter.ModeActive, got.Config.Mode)
	require.Equal(t, []string{"pool_empty:eco"}, got.Warnings)
	require.Equal(t, "unknown", got.ClassifierHealth.Status, "a cold cache answers unknown without blocking")
	require.False(t, got.SandboxAgent.Enabled)
	require.Equal(t, "disabled", got.SandboxAgent.Reason)

	require.Eventually(t, func() bool {
		_, env := serveJSON(t, r, "GET", "/config", "")
		var g struct {
			ClassifierHealth classifierHealthDTO `json:"classifier_health"`
		}
		_ = json.Unmarshal(env.Data, &g)
		return g.ClassifierHealth.Status == "healthy"
	}, time.Second, 10*time.Millisecond)
}

func TestAutoRouterGetConfigUnconfigured(t *testing.T) {
	f := &fakeAutoRouter{view: autorouter.View{Source: autorouter.SourceYAML}}
	_, r := autoRouterTestAPI(f)
	code, env := serveJSON(t, r, "GET", "/config", "")
	require.Equal(t, 200, code)
	var got struct {
		ClassifierHealth classifierHealthDTO `json:"classifier_health"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "unconfigured", got.ClassifierHealth.Status)
}

func TestAutoRouterPutConfig(t *testing.T) {
	f := &fakeAutoRouter{updateResult: autorouter.UpdateResult{
		Config:   autorouter.DBConfig{Mode: autorouter.ModeActive},
		Version:  3,
		Applied:  true,
		Warnings: []string{"pool_empty:eco"},
	}}
	_, r := autoRouterTestAPI(f)
	code, env := serveJSON(t, r, "PUT", "/config", `{"config":{"mode":"active"},"expected_version":2}`)
	require.Equal(t, 200, code)
	require.Equal(t, 1, f.updateCalls)
	require.Equal(t, 2, f.gotVersion)
	require.Equal(t, autorouter.ModeActive, f.gotDB.Mode)
	var got autorouter.UpdateResult
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, 3, got.Version)
	require.True(t, got.Applied)
}

func TestAutoRouterPutConfigErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
	}{
		{"conflict", autorouter.ErrVersionConflict, http.StatusConflict},
		{"invalid", &autorouter.InvalidError{Field: "config", Message: "bad"}, http.StatusBadRequest},
		{"no store", autorouter.ErrNoStore, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAutoRouter{updateErr: tc.err}
			_, r := autoRouterTestAPI(f)
			code, _ := serveJSON(t, r, "PUT", "/config", `{"config":{},"expected_version":0}`)
			require.Equal(t, tc.code, code)
		})
	}
}

func TestAutoRouterPutConfigUnknownField(t *testing.T) {
	f := &fakeAutoRouter{}
	_, r := autoRouterTestAPI(f)
	code, _ := serveJSON(t, r, "PUT", "/config", `{"config":{"bogus":1},"expected_version":0}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Zero(t, f.updateCalls)
}

func TestAutoRouterTestClassifierLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/healthz", r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"ok","backend":"onnxruntime","model":"m"}`))
	}))
	defer srv.Close()
	f := &fakeAutoRouter{}
	_, r := autoRouterTestAPI(f)
	code, env := serveJSON(t, r, "POST", "/test-classifier", `{"url":"`+srv.URL+`","timeout_ms":500}`)
	require.Equal(t, 200, code)
	var got autoRouterTestClassifierDTO
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.True(t, got.OK)
	require.Equal(t, "ok", got.Status)
	require.Equal(t, "onnxruntime", got.Backend)
}

func TestAutoRouterTestClassifierInvalidInput(t *testing.T) {
	f := &fakeAutoRouter{}
	_, r := autoRouterTestAPI(f)
	for _, body := range []string{
		`{"url":"file:///etc/passwd","timeout_ms":500}`,
		`{"url":"ftp://example.com","timeout_ms":500}`,
		`{"url":"","timeout_ms":500}`,
		`{"url":"http://example.com","timeout_ms":10}`,
		`{"url":"http://example.com","timeout_ms":0}`,
		`{"url":"http://example.com","timeout_ms":3000}`,
	} {
		code, _ := serveJSON(t, r, "POST", "/test-classifier", body)
		require.Equal(t, http.StatusBadRequest, code, body)
	}
}

func TestAutoRouterTestClassifierMetadataBlocked(t *testing.T) {
	f := &fakeAutoRouter{}
	_, r := autoRouterTestAPI(f)
	code, env := serveJSON(t, r, "POST", "/test-classifier", `{"url":"http://169.254.169.254","timeout_ms":200}`)
	require.Equal(t, 200, code)
	var got autoRouterTestClassifierDTO
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.False(t, got.OK)
	require.Contains(t, got.Error, "not allowed")
}

func TestAutoRouterTestClassifierRedirectBlocked(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/healthz", http.StatusFound)
	}))
	defer srv.Close()
	f := &fakeAutoRouter{}
	_, r := autoRouterTestAPI(f)
	code, env := serveJSON(t, r, "POST", "/test-classifier", `{"url":"`+srv.URL+`","timeout_ms":500}`)
	require.Equal(t, 200, code)
	var got autoRouterTestClassifierDTO
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.False(t, got.OK)
	require.Contains(t, got.Error, "302")
}

func TestAutoRouterHealthCacheTTL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	c := &classifierHealthCache{ttl: 50 * time.Millisecond, timeout: time.Second}
	require.Equal(t, "unknown", c.get(srv.URL).Status)
	require.Eventually(t, func() bool { return c.get(srv.URL).Status == "healthy" }, time.Second, 10*time.Millisecond)
	// After the TTL the entry is cold again and answers unknown while refreshing.
	time.Sleep(80 * time.Millisecond)
	require.Equal(t, "unknown", c.get(srv.URL).Status)
	require.Eventually(t, func() bool { return c.get(srv.URL).Status == "healthy" }, time.Second, 10*time.Millisecond)
}
