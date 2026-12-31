//go:build unit

package opsagent_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
)

// TestESInspectAgainstRealElasticsearch is an opt-in check against a real
// Elasticsearch (for example 8.11): it skips unless GATEX_TEST_ES_URL is set.
// It only creates uniquely prefixed indices and deletes those exact names.
func TestESInspectAgainstRealElasticsearch(t *testing.T) {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("GATEX_TEST_ES_URL")), "/")
	if base == "" {
		t.Skip("GATEX_TEST_ES_URL not set; skipping real Elasticsearch check")
	}

	client := &http.Client{
		Timeout: 20 * time.Second,
		// Never use HTTP(S)_PROXY from the environment.
		Transport: &http.Transport{Proxy: nil},
	}
	do := func(t *testing.T, method, path, body string) (int, []byte) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(context.Background(), method, base+path, reader)
		require.NoError(t, err)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		require.NoError(t, err, "real ES request %s %s", method, path)
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	var seed [4]byte
	_, err := rand.Read(seed[:])
	require.NoError(t, err)
	suffix := hex.EncodeToString(seed[:])

	reqIndex := fmt.Sprintf("gatex-test-reqlog-%s-2027.01", suffix)
	mirrorIndex := fmt.Sprintf("gatex-test-ai_model_log_%s_202701", suffix)
	reqPattern := fmt.Sprintf("gatex-test-reqlog-%s-*", suffix)
	mirrorPattern := fmt.Sprintf("gatex-test-ai_model_log_%s_*", suffix)

	createIndex := func(index string) {
		status, raw := do(t, http.MethodPut, "/"+index,
			`{"settings":{"number_of_shards":1,"number_of_replicas":0}}`)
		require.True(t, status == http.StatusOK || status == http.StatusCreated,
			"create %s: status=%d body=%s", index, status, string(raw))
		t.Cleanup(func() {
			status, raw := do(t, http.MethodDelete, "/"+index, "")
			if status != http.StatusOK && status != http.StatusNotFound {
				t.Errorf("cleanup delete %s: status=%d body=%s", index, status, string(raw))
			}
		})
	}
	createIndex(reqIndex)
	createIndex(mirrorIndex)

	seedDoc := func(index, doc string) {
		status, raw := do(t, http.MethodPost, "/"+index+"/_doc?refresh=true", doc)
		require.True(t, status == http.StatusCreated || status == http.StatusOK,
			"seed %s: status=%d body=%s", index, status, string(raw))
	}
	seedDoc(reqIndex, `{"@timestamp":"2027-01-15T10:00:00Z","request_id":"req-real-safe-1","status_code":200,"model":"real-test-model","request_body":"REAL_BODY_SECRET_1","response_body":"REAL_RESP_BODY_SECRET_1","request_header":{"authorization":"Bearer REAL_HEADER_SECRET_1"},"response_header":{"set-cookie":"REAL_COOKIE_SECRET_1"},"password":"REAL_PASSWORD_SECRET_1","api_key":"REAL_API_KEY_SECRET_1"}`)
	seedDoc(reqIndex, `{"@timestamp":"2027-01-15T11:00:00Z","request_id":"req-real-safe-2","status_code":500,"model":"real-test-model","request_body":"REAL_BODY_SECRET_2","response_body":"REAL_RESP_BODY_SECRET_2"}`)
	seedDoc(reqIndex, `{"@timestamp":"2027-01-16T10:00:00Z","request_id":"req-real-safe-3","status_code":200,"model":"real-test-model","request_body":"REAL_BODY_SECRET_3","response_body":"REAL_RESP_BODY_SECRET_3"}`)
	seedDoc(mirrorIndex, `{"sTime":"2027-01-15T10:00:00Z","routeName":"real-route","method":"POST","requestBody":"REAL_MIRROR_BODY_SECRET","responseBody":["REAL_MIRROR_RESP_SECRET"],"requestHeader":{"authorization":"Bearer REAL_MIRROR_HEADER_SECRET"},"responseHeader":{"set-cookie":"REAL_MIRROR_COOKIE_SECRET"},"apiKey":"sk-real-mirror-api-key","apiKeySearch":"sk-real","safe":"REAL_MIRROR_SAFE_VALUE"}`)

	channels := []opsagent.ESChannel{
		{
			Name:          opsagent.ESChannelRequestLog,
			Enabled:       true,
			URLs:          []string{base},
			IndexPatterns: []string{reqPattern},
			TimeField:     "@timestamp",
		},
		{
			Name:          opsagent.ESChannelLogMirror,
			Enabled:       true,
			URLs:          []string{base},
			IndexPatterns: []string{mirrorPattern},
			TimeField:     "sTime",
		},
	}

	gw := &fakeGateway{}
	_, engine, _ := newTestServiceWithDeps(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 32
		c.RateLimitPerMinute = 1000
	}, func(d *opsagent.Deps) {
		d.ESChannels = func() []opsagent.ESChannel { return channels }
	})

	calls := []fakeToolCall{
		esChannelCall("r1", map[string]any{"channel": "request_log", "action": "cluster_health"}),
		esChannelCall("r2", map[string]any{"channel": "request_log", "action": "indices", "index": reqIndex}),
		esChannelCall("r3", map[string]any{"channel": "request_log", "action": "count", "index": reqIndex, "from": "2027-01-15T00:00:00Z", "to": "2027-01-15T23:59:59Z"}),
		esChannelCall("r4", map[string]any{"channel": "request_log", "action": "search", "index": reqIndex, "size": 999, "query": map[string]any{"term": map[string]any{"status_code": 200}}}),
		esChannelCall("r5", map[string]any{"channel": "log_mirror", "action": "count", "index": mirrorIndex, "from": "2027-01-15T00:00:00Z", "to": "2027-01-16T00:00:00Z"}),
		esChannelCall("r6", map[string]any{"channel": "log_mirror", "action": "search", "index": mirrorIndex, "size": 5}),
		esChannelCall("r7", map[string]any{"channel": "log_mirror", "action": "indices", "index": reqIndex}),
	}
	gw.handler = scriptedGateway(calls, "REAL_ES_DONE")

	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-real-es", "m1", 11, "inspect real es"))
	require.Equal(t, http.StatusOK, w.Code)
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, len(calls))

	// cluster_health
	require.Contains(t, results[0], `"status":200`)
	require.Contains(t, results[0], "active_primary_shards")
	require.Contains(t, results[0], `"status":"`)
	// indices: the real _cat/indices answer for the exact index.
	require.Contains(t, results[1], `"status":200`)
	require.Contains(t, results[1], reqIndex)
	require.Contains(t, results[1], "docs.count")
	require.Contains(t, results[1], "3")
	// count with @timestamp range.
	require.Contains(t, results[2], `"status":200`)
	require.Contains(t, results[2], `"count":2`)
	// search keeps safe metadata, filters on status_code, strips secret fields on real ES.
	require.Contains(t, results[3], `"status":200`)
	require.Contains(t, results[3], "req-real-safe-1")
	require.Contains(t, results[3], "req-real-safe-3")
	require.NotContains(t, results[3], "req-real-safe-2")
	// log mirror count/search on sTime with forced exclusion of camelCase fields.
	require.Contains(t, results[4], `"status":200`)
	require.Contains(t, results[4], `"count":1`)
	require.Contains(t, results[5], `"status":200`)
	require.Contains(t, results[5], "REAL_MIRROR_SAFE_VALUE")
	require.Contains(t, results[5], "real-route")
	require.Contains(t, results[6], "拒绝")

	for _, leaked := range []string{
		"REAL_BODY_SECRET", "REAL_RESP_BODY_SECRET", "REAL_HEADER_SECRET",
		"REAL_COOKIE_SECRET", "REAL_PASSWORD_SECRET", "REAL_API_KEY_SECRET",
		"REAL_MIRROR_BODY_SECRET", "REAL_MIRROR_RESP_SECRET",
		"REAL_MIRROR_HEADER_SECRET", "REAL_MIRROR_COOKIE_SECRET",
		"sk-real-mirror-api-key",
	} {
		for i, result := range results[:6] {
			require.NotContains(t, result, leaked, "result %d must not leak %s", i, leaked)
		}
	}
}
