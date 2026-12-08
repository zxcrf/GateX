//go:build unit

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
)

type fakeLogMirror struct {
	view      logmirror.View
	updated   *logmirror.Runtime
	resets    int
	tested    []string
	testCalls int
	err       error
}

func (f *fakeLogMirror) View(context.Context) (logmirror.View, error) { return f.view, f.err }

func (f *fakeLogMirror) Update(_ context.Context, rt logmirror.Runtime) (logmirror.View, error) {
	if f.err != nil {
		return logmirror.View{}, f.err
	}
	f.updated = &rt
	v := f.view
	v.Source, v.Runtime = logmirror.SourceRuntime, rt
	return v, nil
}

func (f *fakeLogMirror) Reset(context.Context) (logmirror.View, error) {
	f.resets++
	return f.view, f.err
}

func (f *fakeLogMirror) Test(_ context.Context, urls []string) ([]logmirror.TestResult, error) {
	f.testCalls++
	f.tested = urls
	if f.err != nil {
		return nil, f.err
	}
	return []logmirror.TestResult{{URL: "http://es:9200", OK: true, Version: "8.15.3"}}, nil
}

func logMirrorRouter(f *fakeLogMirror) (*gin.Engine, *string) {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{LogMirror: f}}
	r := gin.New()
	var action string
	r.Use(func(c *gin.Context) {
		c.Next()
		if v, ok := c.Get("audit_action"); ok {
			action, _ = v.(string)
		}
	})
	r.GET("/log-mirror", a.getLogMirror)
	r.PUT("/log-mirror", a.putLogMirror)
	r.DELETE("/log-mirror", a.deleteLogMirror)
	r.POST("/log-mirror/test", a.testLogMirror)
	return r, &action
}

type envelope struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Reason  string          `json:"reason"`
	Data    json.RawMessage `json:"data"`
}

func serveJSON(t *testing.T, r *gin.Engine, method, path, body string) (int, envelope) {
	t.Helper()
	var rd *bytes.Reader
	if body != "" {
		rd = bytes.NewReader([]byte(body))
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var env envelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
	return w.Code, env
}

func TestLogMirrorGetView(t *testing.T) {
	f := &fakeLogMirror{view: logmirror.View{
		Source:     logmirror.SourceDeployment,
		Runtime:    logmirror.Runtime{URLs: []string{}, IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai", RouteNameTemplate: "{group}"},
		Deployment: logmirror.DeploymentInfo{AuthMode: "none"},
		Status:     logmirror.Status{URLs: []string{}},
	}}
	r, _ := logMirrorRouter(f)
	code, env := serveJSON(t, r, "GET", "/log-mirror", "")
	require.Equal(t, 200, code)
	require.Zero(t, env.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, map[string]any{
		"source": "deployment_config", "enabled": false, "urls": []any{}, "index_prefix": "ai_model_log_",
		"timezone": "Asia/Shanghai", "route_name_template": "{group}",
		"deployment": map[string]any{"raw_credentials": false, "auth_mode": "none", "insecure_skip_verify": false, "urls_locked": false},
		"status":     map[string]any{"active": false, "urls": []any{}, "dropped": float64(0), "failures": float64(0)},
	}, got)
}

func TestLogMirrorPut(t *testing.T) {
	f := &fakeLogMirror{}
	r, action := logMirrorRouter(f)
	code, env := serveJSON(t, r, "PUT", "/log-mirror", `{"enabled":true,"urls":["http://es:9200"],"index_prefix":"ai_model_log_","timezone":"Asia/Shanghai","route_name_template":"ai-route-{group}.internal"}`)
	require.Equal(t, 200, code, string(env.Data))
	require.Equal(t, &logmirror.Runtime{Enabled: true, URLs: []string{"http://es:9200"}, IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai",
		RouteNameTemplate: "ai-route-{group}.internal"}, f.updated)
	require.Equal(t, AuditActionLogMirrorUpdate, *action)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "runtime_setting", got["source"])

	for _, bad := range []string{
		`{"urls":[],"index_prefix":"x"}`,        // enabled missing
		`{"enabled":true,"urls":["http://es"]}`, // index_prefix missing
		`{"enabled":"yes","index_prefix":"x"}`,  // wrong type
		`{"enabled":true,"urls":"http://es","index_prefix":"x"}`,
		`not json`,
	} {
		f.updated = nil
		code, env := serveJSON(t, r, "PUT", "/log-mirror", bad)
		require.Equal(t, 400, code, bad)
		require.Equal(t, ReasonInvalidRequest, env.Reason, bad)
		require.Nil(t, f.updated, bad)
	}

	// A refused setting: 400 with the service's message.
	f.err = &logmirror.InvalidError{Code: "URLS_LOCKED", Message: "urls are locked because credentials are configured in the deployment configuration"}
	code, env = serveJSON(t, r, "PUT", "/log-mirror", `{"enabled":true,"urls":["http://evil:9200"],"index_prefix":"x"}`)
	require.Equal(t, 400, code)
	require.Equal(t, ReasonInvalidRequest, env.Reason)
	require.Contains(t, env.Message, "locked")

	f.err = logmirror.ErrStoreUnavailable
	code, env = serveJSON(t, r, "PUT", "/log-mirror", `{"enabled":false,"index_prefix":"x"}`)
	require.Equal(t, 503, code)
	require.Equal(t, ReasonUnavailable, env.Reason)

	// A database failure is a 500 that says nothing of its cause.
	f.err = errors.New("pq: connection refused to 10.0.0.1 password=SECRET")
	code, env = serveJSON(t, r, "PUT", "/log-mirror", `{"enabled":false,"index_prefix":"x"}`)
	require.Equal(t, 500, code)
	require.NotContains(t, env.Message, "SECRET")
}

func TestLogMirrorDelete(t *testing.T) {
	f := &fakeLogMirror{view: logmirror.View{Source: logmirror.SourceDeployment}}
	r, action := logMirrorRouter(f)
	code, env := serveJSON(t, r, "DELETE", "/log-mirror", "")
	require.Equal(t, 200, code)
	require.Equal(t, 1, f.resets)
	require.Equal(t, AuditActionLogMirrorReset, *action)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "deployment_config", got["source"])
}

func TestLogMirrorTest(t *testing.T) {
	f := &fakeLogMirror{}
	r, action := logMirrorRouter(f)
	code, env := serveJSON(t, r, "POST", "/log-mirror/test", `{"urls":["http://es:9200"]}`)
	require.Equal(t, 200, code)
	require.Equal(t, []string{"http://es:9200"}, f.tested)
	require.Equal(t, AuditActionLogMirrorTest, *action)
	var got map[string]any
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, map[string]any{"results": []any{map[string]any{"url": "http://es:9200", "ok": true, "version": "8.15.3", "error": ""}}}, got)

	// No body: the current URLs.
	code, _ = serveJSON(t, r, "POST", "/log-mirror/test", "")
	require.Equal(t, 200, code)
	require.Nil(t, f.tested)

	f.err = &logmirror.InvalidError{Code: "URL_INVALID", Message: "each url must be http(s)://host[:port] without credentials, query or fragment"}
	code, env = serveJSON(t, r, "POST", "/log-mirror/test", `{"urls":["file:///etc/passwd"]}`)
	require.Equal(t, 400, code)
	require.Equal(t, ReasonInvalidRequest, env.Reason)
	require.Equal(t, 3, f.testCalls)
	code, _ = serveJSON(t, r, "POST", "/log-mirror/test", `{"urls":"x"}`)
	require.Equal(t, 400, code)
	require.Equal(t, 3, f.testCalls)
}

// {urls: []} (sent while the URLs are locked) tests the deployment URLs, with
// the deployment credentials, even while the console runs other URLs; a URL
// that is not a deployment URL never gets the credentials.
func TestLogMirrorTestEmptyURLsUsesDeployment(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{} // host -> Authorization
	esHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.Host] = r.Header.Get("Authorization")
		mu.Unlock()
		_, _ = io.WriteString(w, `{"version":{"number":"8.15.3"}}`)
	})
	dep := httptest.NewServer(esHandler)
	defer dep.Close()
	other := httptest.NewServer(esHandler)
	defer other.Close()

	cfg := logmirror.DefaultConfig()
	cfg.URLs, cfg.APIKey = []string{dep.URL}, "DEPLOY-KEY"
	m := logmirror.New(cfg, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m.Start(context.Background())
	defer m.Stop(context.Background())
	a := &API{d: Deps{LogMirror: m}}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/log-mirror/test", a.testLogMirror)

	for _, body := range []string{`{"urls":[]}`, ""} {
		code, env := serveJSON(t, r, "POST", "/log-mirror/test", body)
		require.Equal(t, 200, code, body)
		var got struct {
			Results []logmirror.TestResult `json:"results"`
		}
		require.NoError(t, json.Unmarshal(env.Data, &got))
		require.Equal(t, []logmirror.TestResult{{URL: dep.URL, OK: true, Version: "8.15.3"}}, got.Results, body)
	}
	code, _ := serveJSON(t, r, "POST", "/log-mirror/test", `{"urls":["`+other.URL+`"]}`)
	require.Equal(t, 200, code)

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, "ApiKey DEPLOY-KEY", seen[strings.TrimPrefix(dep.URL, "http://")])
	require.Equal(t, "", seen[strings.TrimPrefix(other.URL, "http://")], "credentials only go to deployment urls")

	// Nothing given and nothing deployed: 400.
	empty := logmirror.New(logmirror.DefaultConfig(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.d.LogMirror = empty
	code, env := serveJSON(t, r, "POST", "/log-mirror/test", `{"urls":[]}`)
	require.Equal(t, 400, code)
	require.Equal(t, ReasonInvalidRequest, env.Reason)
}
