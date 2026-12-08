//go:build integration

package gatex_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// mirrorES is a fake customer Elasticsearch: GET / answers a version, _bulk
// collects the documents.
type mirrorES struct {
	srv  *httptest.Server
	mu   sync.Mutex
	docs []map[string]any
	auth []string
}

func newMirrorES(t *testing.T) *mirrorES {
	es := &mirrorES{}
	es.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		es.mu.Lock()
		es.auth = append(es.auth, r.Header.Get("Authorization"))
		es.mu.Unlock()
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			_, _ = io.WriteString(w, `{"version":{"number":"7.10.2"}}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			if !sc.Scan() {
				break
			}
			var doc map[string]any
			if json.Unmarshal(sc.Bytes(), &doc) == nil {
				es.mu.Lock()
				es.docs = append(es.docs, doc)
				es.mu.Unlock()
			}
		}
		_, _ = io.WriteString(w, `{"errors":false,"items":[]}`)
	}))
	t.Cleanup(es.srv.Close)
	return es
}

func (es *mirrorES) count() int {
	es.mu.Lock()
	defer es.mu.Unlock()
	return len(es.docs)
}

// TestLogMirrorEndpoints: the 现场日志镜像 settings of the admin console. They
// are kept in the settings table, applied at once on the answering instance and
// within the poll period on the others; only the platform admin may use them.
func TestLogMirrorEndpoints(t *testing.T) {
	es := newMirrorES(t)
	var opt gatex.Options
	opt.LogMirror = logmirror.DefaultConfig()
	opt.LogMirror.FlushInterval = 20 * time.Millisecond
	opt.LogMirror.BatchSize = 1
	opt.LogMirrorPoll = 50 * time.Millisecond
	e := newEnv(t, envOpts{opt: opt})
	adm := e.admin()
	alpha := e.createTeam(adm, adm.teamID, "alpha")
	ta := e.firstLogin(e.createMember(adm, alpha, "ta@example.com", "team_admin"))
	tm := e.firstLogin(e.createMember(adm, alpha, "tm@example.com", "team_member"))
	path := base + "/admin/log-mirror"

	// The tap is installed while the mirror is off: the console can switch it on.
	require.True(t, servermiddleware.GatexGatewayTapInstalled())

	r := e.do("GET", path, adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var view map[string]any
	r.into(t, &view)
	require.Equal(t, "deployment_config", view["source"])
	require.Equal(t, false, view["enabled"])
	require.Equal(t, []any{}, view["urls"])
	require.Equal(t, "ai_model_log_", view["index_prefix"])
	require.Equal(t, "Asia/Shanghai", view["timezone"])
	require.Equal(t, "{group}", view["route_name_template"])
	require.Equal(t, map[string]any{"raw_credentials": false, "auth_mode": "none", "insecure_skip_verify": false, "urls_locked": false}, view["deployment"])
	require.Equal(t, false, view["status"].(map[string]any)["active"])

	// Another instance of the same deployment.
	other := logmirror.New(opt.LogMirror, logmirror.NewSQLStore(e.svcDB), nil)
	other.SetPollInterval(50 * time.Millisecond)
	other.Start(context.Background())
	t.Cleanup(func() { other.Stop(context.Background()) })
	require.False(t, other.Active())

	in := map[string]any{"enabled": true, "urls": []string{es.srv.URL + "/"}, "index_prefix": "ai_model_log_", "timezone": "Asia/Shanghai",
		"route_name_template": "ai-route-{group}.internal"}
	r = e.do("PUT", path, adm.jwt, in)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &view)
	require.Equal(t, "runtime_setting", view["source"])
	require.Equal(t, []any{es.srv.URL}, view["urls"])
	require.Equal(t, map[string]any{"active": true, "urls": []any{es.srv.URL}, "dropped": float64(0), "failures": float64(0)}, view["status"])
	stored, ok := e.settingValue(logmirror.SettingKey)
	require.True(t, ok)
	require.JSONEq(t, `{"enabled":true,"urls":["`+es.srv.URL+`"],"index_prefix":"ai_model_log_","timezone":"Asia/Shanghai","route_name_template":"ai-route-{group}.internal"}`, stored)
	require.Eventually(t, other.Active, 3*time.Second, 20*time.Millisecond, "the other instance follows within the poll period")

	// A gateway request through the installed tap lands in the customer index.
	gw := gin.New()
	gw.Use(servermiddleware.GatexGatewayTap(servermiddleware.ClientRequestID()))
	gw.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 1, UserID: 1, Key: "sk-mirror-e2e-0000", Name: "e2e", Group: &service.Group{Name: "pub"}})
		c.Next()
	})
	gw.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Data(200, "application/json", []byte(`{"id":"chatcmpl-M","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`))
	})
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m","messages":[]}`))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Eventually(t, func() bool { return es.count() == 1 }, 5*time.Second, 20*time.Millisecond)
	es.mu.Lock()
	doc := es.docs[0]
	es.mu.Unlock()
	require.Equal(t, "ai-route-pub.internal", doc["routeName"])
	require.Equal(t, "6", doc["totalTokens"])
	require.Equal(t, "chatcmpl-M", doc["modelMessageId"])
	require.NotContains(t, doc["apiKey"], "sk-mirror-e2e-0000")

	// Refused settings change nothing.
	for _, bad := range []map[string]any{
		{"enabled": true, "urls": []string{}, "index_prefix": "ai_model_log_"},
		{"enabled": true, "urls": []string{"ftp://es"}, "index_prefix": "ai_model_log_"},
		{"enabled": true, "urls": []string{"http://u:p@es"}, "index_prefix": "ai_model_log_"},
		{"enabled": false, "index_prefix": "UPPER"},
		{"enabled": false, "index_prefix": "x", "timezone": "Mars/Base"},
		{"enabled": false, "index_prefix": "x"}, // timezone is required
		{"enabled": false},
		{"index_prefix": "x"},
	} {
		r := e.do("PUT", path, adm.jwt, bad)
		require.Equal(t, 400, r.Status, "%v: %s", bad, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason, "%v", bad)
	}
	stored2, _ := e.settingValue(logmirror.SettingKey)
	require.Equal(t, stored, stored2)

	// Connectivity check.
	r = e.do("POST", path+"/test", adm.jwt, map[string]any{"urls": []string{es.srv.URL, "http://127.0.0.1:1"}})
	require.Equal(t, 200, r.Status, r.raw)
	var tested struct {
		Results []logmirror.TestResult `json:"results"`
	}
	r.into(t, &tested)
	require.Equal(t, []logmirror.TestResult{{URL: es.srv.URL, OK: true, Version: "7.10.2"}, {URL: "http://127.0.0.1:1", Error: "unreachable"}}, tested.Results)
	// No urls: the deployment ones, and this deployment has none.
	r = e.do("POST", path+"/test", adm.jwt, map[string]any{"urls": []string{}})
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason)
	require.Equal(t, 400, e.do("POST", path+"/test", adm.jwt, map[string]any{"urls": []string{"file:///etc/passwd"}}).Status)

	// Platform admin only.
	for _, s := range []*session{ta, tm} {
		require.Equal(t, 403, e.do("GET", path, s.jwt, nil).Status)
		require.Equal(t, 403, e.do("PUT", path, s.jwt, in).Status)
		require.Equal(t, 403, e.do("DELETE", path, s.jwt, nil).Status)
		require.Equal(t, 403, e.do("POST", path+"/test", s.jwt, nil).Status)
	}
	require.Equal(t, 401, e.do("GET", path, "", nil).Status)

	// Reset: the deployment configuration (off) again, everywhere.
	r = e.do("DELETE", path, adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &view)
	require.Equal(t, "deployment_config", view["source"])
	require.Equal(t, false, view["enabled"])
	_, ok = e.settingValue(logmirror.SettingKey)
	require.False(t, ok)
	require.Eventually(t, func() bool { return !other.Active() }, 3*time.Second, 20*time.Millisecond)
}

// With credentials in the deployment configuration the console cannot point
// the output at another host, and the credentials never reach one.
func TestLogMirrorLockedURLs(t *testing.T) {
	es := newMirrorES(t)
	evil := newMirrorES(t)
	var opt gatex.Options
	opt.LogMirror = logmirror.DefaultConfig()
	opt.LogMirror.URLs = []string{es.srv.URL}
	opt.LogMirror.Username, opt.LogMirror.Password = "elastic", "CANARY-PW"
	e := newEnv(t, envOpts{opt: opt})
	adm := e.admin()
	path := base + "/admin/log-mirror"

	r := e.do("GET", path, adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, "CANARY")
	require.NotContains(t, r.raw, "elastic")
	dep := r.field(t, "deployment").(map[string]any)
	require.Equal(t, true, dep["urls_locked"])
	require.Equal(t, "basic", dep["auth_mode"])

	r = e.do("PUT", path, adm.jwt, map[string]any{"enabled": true, "urls": []string{evil.srv.URL}, "index_prefix": "ai_model_log_"})
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason)
	r = e.do("PUT", path, adm.jwt, map[string]any{"enabled": true, "urls": []string{es.srv.URL}, "index_prefix": "ai_model_log_", "timezone": "Asia/Shanghai"})
	require.Equal(t, 200, r.Status, r.raw)

	r = e.do("POST", path+"/test", adm.jwt, map[string]any{"urls": []string{es.srv.URL, evil.srv.URL}})
	require.Equal(t, 200, r.Status, r.raw)
	// Locked: the console sends an empty list, which tests the deployment URLs.
	r = e.do("POST", path+"/test", adm.jwt, map[string]any{"urls": []string{}})
	require.Equal(t, 200, r.Status, r.raw)
	var tested struct {
		Results []logmirror.TestResult `json:"results"`
	}
	r.into(t, &tested)
	require.Equal(t, []logmirror.TestResult{{URL: es.srv.URL, OK: true, Version: "7.10.2"}}, tested.Results)
	es.mu.Lock()
	require.Contains(t, es.auth, "Basic ZWxhc3RpYzpDQU5BUlktUFc=")
	es.mu.Unlock()
	evil.mu.Lock()
	defer evil.mu.Unlock()
	require.Equal(t, []string{""}, evil.auth, "deployment credentials only go to deployment urls")
}
