//go:build unit

package opsagent_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
)

type esHit struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   string
}

type fakeES struct {
	mu      sync.Mutex
	hits    []esHit
	handler func(w http.ResponseWriter, r *http.Request, body string)
}

func newFakeES(t *testing.T) (*fakeES, *httptest.Server) {
	t.Helper()
	f := &fakeES{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		f.mu.Lock()
		f.hits = append(f.hits, esHit{
			Method: r.Method,
			Path:   r.URL.Path,
			Query:  r.URL.RawQuery,
			Auth:   r.Header.Get("Authorization"),
			Body:   body,
		})
		h := f.handler
		f.mu.Unlock()
		if h != nil {
			h(w, r, body)
			return
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/_count"):
			_, _ = w.Write([]byte(`{"count":7}`))
		case strings.HasSuffix(r.URL.Path, "/_search"):
			_, _ = w.Write([]byte(`{"hits":{"total":{"value":1},"hits":[{"_index":"gatex-body-log-2026.01","_id":"safe-1","_source":{"request_id":"req-safe-1","status_code":200,"request_body":"BODY_SECRET_MARKER","response_body":"RESP_BODY_SECRET_MARKER","request_header":{"authorization":"Bearer HEADER_SECRET_MARKER"},"response_header":{"x-secret":"RESP_HEADER_SECRET_MARKER"},"password":"PASSWORD_SECRET_MARKER","api_key":"API_KEY_SECRET_MARKER","apiKey":"CAMEL_API_KEY_SECRET","requestBody":"CAMEL_BODY_SECRET","responseHeader":{"a":"b"},"safe":"SAFE_VALUE"}}]}}`))
		case strings.Contains(r.URL.Path, "_cat/indices"):
			_, _ = w.Write([]byte(`[{"health":"yellow","status":"open","index":"gatex-body-log-2026.01","docs.count":"42","store.size":"1mb"}]`))
		case strings.HasSuffix(r.URL.Path, "_cluster/health"):
			_, _ = w.Write([]byte(`{"cluster_name":"gatex","status":"yellow","number_of_nodes":1,"active_primary_shards":3}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeES) all() []esHit {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]esHit, len(f.hits))
	copy(out, f.hits)
	return out
}

func esChannelCall(id string, args map[string]any) fakeToolCall {
	raw, _ := json.Marshal(args)
	return toolCall(id, "gatex_es_inspect", string(raw))
}

func TestESTopologyPromptShowsChannelsWithoutCredentials(t *testing.T) {
	const (
		urlSecret    = "url-basic-secret"
		apiKeySecret = "es-api-key-secret-12345"
		passSecret   = "es-password-secret-67890"
		mirrorSecret = "mirror-password-secret-abcde"
	)
	channels := []opsagent.ESChannel{
		{
			Name:          opsagent.ESChannelRequestLog,
			Enabled:       true,
			URLs:          []string{"https://" + urlSecret + "@es-req.internal:9200"},
			Username:      "es-req-user",
			Password:      passSecret,
			APIKey:        apiKeySecret,
			IndexPatterns: []string{"gatex-body-log-*", "sub2api-gateway-body-log-*"},
			TimeField:     "@timestamp",
		},
		{
			Name:          opsagent.ESChannelLogMirror,
			Enabled:       false,
			URLs:          []string{"https://es-mirror.internal:9200"},
			Username:      "mirror-user",
			Password:      mirrorSecret,
			IndexPatterns: []string{"ai_model_log_*"},
			TimeField:     "sTime",
		},
	}

	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, nil, func(d *opsagent.Deps) {
		d.ESChannels = func() []opsagent.ESChannel { return channels }
	})
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-es-topo", "m1", 11, "show topology"))
	require.Equal(t, http.StatusOK, w.Code)

	firstBody := gw.Calls()[0].Body
	systemPrompt := ""
	for _, m := range gatewayMessages(firstBody) {
		if m.Role == "system" {
			require.NoError(t, json.Unmarshal(m.Content, &systemPrompt))
			break
		}
	}
	require.Contains(t, systemPrompt, "request_log")
	require.Contains(t, systemPrompt, "gatex-body-log-*")
	require.Contains(t, systemPrompt, "sub2api-gateway-body-log-*")
	require.Contains(t, systemPrompt, "enabled=`true`")
	require.Contains(t, systemPrompt, "log_mirror")
	require.Contains(t, systemPrompt, "ai_model_log_*")
	require.Contains(t, systemPrompt, "enabled=`false`")
	require.Contains(t, systemPrompt, "es-req.internal:9200")
	for _, secret := range []string{urlSecret, apiKeySecret, passSecret, mirrorSecret, "es-req-user", "mirror-user"} {
		require.NotContains(t, systemPrompt, secret, "topology prompt must never leak %q", secret)
	}
}

func TestESInspectActionsChannelsAndGuards(t *testing.T) {
	esReq, reqSrv := newFakeES(t)
	esMirror, mirrorSrv := newFakeES(t)

	channels := []opsagent.ESChannel{
		{
			Name:          opsagent.ESChannelRequestLog,
			Enabled:       true,
			URLs:          []string{reqSrv.URL},
			APIKey:        "req-api-key-xyz",
			IndexPatterns: []string{"gatex-body-log-*", "sub2api-gateway-body-log-*"},
			TimeField:     "@timestamp",
		},
		{
			Name:          opsagent.ESChannelLogMirror,
			Enabled:       true,
			URLs:          []string{mirrorSrv.URL},
			Username:      "elastic",
			Password:      "mirror-pass-xyz",
			IndexPatterns: []string{"ai_model_log_*"},
			TimeField:     "sTime",
		},
	}

	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 64
		c.RateLimitPerMinute = 1000
	}, func(d *opsagent.Deps) {
		d.ESChannels = func() []opsagent.ESChannel { return channels }
	})

	calls := []fakeToolCall{
		esChannelCall("es1", map[string]any{"channel": "request_log", "action": "cluster_health"}),
		esChannelCall("es2", map[string]any{"channel": "request_log", "action": "indices", "index": "gatex-body-log-2026.01"}),
		esChannelCall("es3", map[string]any{"channel": "log_mirror", "action": "count", "from": "2026-01-01T00:00:00Z", "to": "2026-01-02T00:00:00Z"}),
		esChannelCall("es4", map[string]any{"channel": "request_log", "action": "search", "size": 999, "query": map[string]any{"term": map[string]any{"status_code": 500}}, "aggs": map[string]any{"by_model": map[string]any{"terms": map[string]any{"field": "model"}}}}),
		// Blocked calls: unregistered channel, cross-channel index, scripts, unknown action.
		esChannelCall("b1", map[string]any{"channel": "evil", "action": "cluster_health"}),
		esChannelCall("b2", map[string]any{"channel": "request_log", "action": "indices", "index": "ai_model_log_202601"}),
		esChannelCall("b3", map[string]any{"channel": "log_mirror", "action": "count", "index": "gatex-body-log-2026.01"}),
		esChannelCall("b4", map[string]any{"channel": "request_log", "action": "search", "query": map[string]any{"script": map[string]any{"script": "1"}}}),
		esChannelCall("b5", map[string]any{"channel": "request_log", "action": "delete"}),
		esChannelCall("b6", map[string]any{"channel": "request_log", "action": "indices", "index": "evil-index"}),
	}
	gw.handler = scriptedGateway(calls, "ES_DONE")

	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-es-inspect", "m1", 11, "inspect es"))
	require.Equal(t, http.StatusOK, w.Code)
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, len(calls))

	// cluster_health
	require.Contains(t, results[0], `"status":200`)
	require.Contains(t, results[0], `"yellow"`)
	// indices
	require.Contains(t, results[1], `"gatex-body-log-2026.01"`)
	require.Contains(t, results[1], `"docs.count":"42"`)
	// count
	require.Contains(t, results[2], `"count":7`)
	// search: hits kept, sensitive fields stripped, size clamped.
	require.Contains(t, results[3], "SAFE_VALUE")
	require.Contains(t, results[3], "req-safe-1")
	for _, leaked := range []string{
		"BODY_SECRET_MARKER", "RESP_BODY_SECRET_MARKER", "HEADER_SECRET_MARKER",
		"RESP_HEADER_SECRET_MARKER", "PASSWORD_SECRET_MARKER", "API_KEY_SECRET_MARKER",
		"CAMEL_API_KEY_SECRET", "CAMEL_BODY_SECRET",
	} {
		require.NotContains(t, results[3], leaked)
	}

	// Blocked calls fail closed.
	for i := 4; i < len(calls); i++ {
		require.Contains(t, results[i], "拒绝", "blocked call %d must be rejected", i)
	}
	require.Contains(t, results[4], "未登记")
	require.Contains(t, results[5], "跨通道")
	require.Contains(t, results[6], "跨通道")
	require.Contains(t, results[7], "script")
	require.Contains(t, results[8], "不支持的动作")
	require.Contains(t, results[9], "跨通道")

	// Only the four allowed actions reached the fake ES servers.
	reqHits := esReq.all()
	require.Len(t, reqHits, 3)
	require.Equal(t, "/_cluster/health", reqHits[0].Path)
	require.Equal(t, "ApiKey req-api-key-xyz", reqHits[0].Auth)
	require.Equal(t, "/_cat/indices/gatex-body-log-2026.01", reqHits[1].Path)
	require.Equal(t, "format=json&s=index", reqHits[1].Query)
	require.Equal(t, "/gatex-body-log-*,sub2api-gateway-body-log-*/_search", reqHits[2].Path)
	require.Equal(t, "ApiKey req-api-key-xyz", reqHits[2].Auth)

	var searchBody struct {
		Size    int    `json:"size"`
		Timeout string `json:"timeout"`
		Source  struct {
			Excludes []string `json:"excludes"`
		} `json:"_source"`
	}
	require.NoError(t, json.Unmarshal([]byte(reqHits[2].Body), &searchBody))
	require.Equal(t, 20, searchBody.Size, "search size must be clamped to 20")
	require.Equal(t, "5s", searchBody.Timeout)
	joined := strings.Join(searchBody.Source.Excludes, ",")
	for _, field := range []string{
		"request_body", "response_body", "request_header", "response_header",
		"requestBody", "responseBody", "requestHeader", "responseHeader",
		"password", "api_key", "apiKey", "authorization", "token", "cookie",
	} {
		require.Contains(t, joined, field)
	}

	mirrorHits := esMirror.all()
	require.Len(t, mirrorHits, 1)
	require.Equal(t, http.MethodPost, mirrorHits[0].Method)
	require.Equal(t, "/ai_model_log_*/_count", mirrorHits[0].Path)
	wantBasic := "Basic " + base64.StdEncoding.EncodeToString([]byte("elastic:mirror-pass-xyz"))
	require.Equal(t, wantBasic, mirrorHits[0].Auth)
	require.Contains(t, mirrorHits[0].Body, `"sTime"`)
	require.Contains(t, mirrorHits[0].Body, "2026-01-01T00:00:00Z")
	require.Contains(t, mirrorHits[0].Body, "2026-01-02T00:00:00Z")
}

func TestESInspectDisabledChannelAndOutputTruncation(t *testing.T) {
	es, srv := newFakeES(t)
	es.handler = func(w http.ResponseWriter, r *http.Request, _ string) {
		// Deliberately leak fields the tool must scrub even if ES ignores
		// _source excludes, plus a large result to force truncation.
		pad := strings.Repeat("x", 120*1024)
		_, _ = w.Write([]byte(`{"hits":{"hits":[{"_id":"big","_source":{"safe":"` + pad + `","request_body":"BIG_BODY_SECRET","password":"BIG_PASS_SECRET","api_key":"BIG_API_KEY_SECRET"}}]}}`))
	}

	channels := []opsagent.ESChannel{
		{
			Name:          opsagent.ESChannelRequestLog,
			Enabled:       false,
			URLs:          []string{srv.URL},
			APIKey:        "disabled-api-key",
			IndexPatterns: []string{"gatex-body-log-*"},
		},
		{
			Name:          opsagent.ESChannelLogMirror,
			Enabled:       true,
			URLs:          []string{srv.URL},
			IndexPatterns: []string{"ai_model_log_*"},
			TimeField:     "sTime",
		},
	}

	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 16
		c.RateLimitPerMinute = 1000
	}, func(d *opsagent.Deps) {
		d.ESChannels = func() []opsagent.ESChannel { return channels }
	})

	calls := []fakeToolCall{
		esChannelCall("d1", map[string]any{"channel": "request_log", "action": "cluster_health"}),
		esChannelCall("d2", map[string]any{"channel": "log_mirror", "action": "search", "size": 1}),
	}
	gw.handler = scriptedGateway(calls, "ES_TRUNC_DONE")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-es-disabled", "m1", 11, "disabled and big"))
	require.Equal(t, http.StatusOK, w.Code)
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, 2)

	require.Contains(t, results[0], `"enabled":false`)
	require.Contains(t, results[0], "disabled")
	require.NotContains(t, results[0], "BIG_BODY_SECRET")

	require.Contains(t, results[1], `"truncated":true`)
	require.LessOrEqual(t, len(results[1]), 64*1024)
	for _, leaked := range []string{"BIG_BODY_SECRET", "BIG_PASS_SECRET", "BIG_API_KEY_SECRET"} {
		require.NotContains(t, results[1], leaked)
	}
	// The disabled channel returned before any ES request.
	hits := es.all()
	require.Len(t, hits, 1)
	require.Equal(t, "/ai_model_log_*/_search", hits[0].Path)
}

func TestESInspectToolIsRegisteredReadOnlyWithoutConfirm(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, nil, func(d *opsagent.Deps) {
		d.ESChannels = func() []opsagent.ESChannel { return nil }
	})
	cfg := apiConfigPayload(t, engine, "jwt-platform", "")
	found := false
	for _, tl := range cfg.Tools {
		if tl.Name == "gatex_es_inspect" {
			found = true
			require.True(t, tl.ReadOnly)
			require.False(t, tl.RequireConfirm)
			require.Contains(t, tl.Description, "request_log")
			require.Contains(t, tl.Description, "log_mirror")
		}
	}
	require.True(t, found, "gatex_es_inspect must be exposed")
}
