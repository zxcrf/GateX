//go:build unit

package opsagent_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
)

const actionAdminJWT = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIiwidG9rZW5fdmVyc2lvbiI6MTB9.c2lnbmF0dXJlLXRlc3QtYWRtaW4"

type actionHit struct {
	Method string
	Path   string
	Auth   string
	Body   string
}

type actionHits struct {
	mu   sync.Mutex
	hits []actionHit
}

func (h *actionHits) add(c *gin.Context) {
	raw, _ := c.GetRawData()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits = append(h.hits, actionHit{
		Method: c.Request.Method,
		Path:   c.Request.URL.Path,
		Auth:   c.GetHeader("Authorization"),
		Body:   string(raw),
	})
}

func (h *actionHits) all() []actionHit {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]actionHit, len(h.hits))
	copy(out, h.hits)
	return out
}

func actionCall(id, method, path string, body any) fakeToolCall {
	args := map[string]any{"method": method, "path": path}
	if body != nil {
		args["body"] = body
	}
	raw, _ := json.Marshal(args)
	return toolCall(id, "gatex_api_action", string(raw))
}

func actionChatPayload(sessionID, model string, keyID int64, approvalMode, text string) map[string]any {
	payload := chatPayload(sessionID, model, keyID, text)
	if approvalMode != "" {
		payload["approvalMode"] = approvalMode
	}
	return payload
}

func pendingActionInterrupt(t *testing.T, engine *gin.Engine, token, sessionID string) (checkpointID, interruptID string) {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/sessions/"+sessionID, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var payload struct {
		PendingInterrupt *struct {
			CheckpointID string `json:"checkpointId"`
			Requests     []struct {
				InterruptID string `json:"interruptId"`
				ToolName    string `json:"toolName"`
			} `json:"requests"`
		} `json:"pendingInterrupt"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.NotNil(t, payload.PendingInterrupt, "expected a pending HITL interrupt")
	require.NotEmpty(t, payload.PendingInterrupt.CheckpointID)
	require.Len(t, payload.PendingInterrupt.Requests, 1)
	require.Equal(t, "gatex_api_action", payload.PendingInterrupt.Requests[0].ToolName)
	return payload.PendingInterrupt.CheckpointID, payload.PendingInterrupt.Requests[0].InterruptID
}

func TestAPIActionStrictHITLExecutesSixWhitelistedActionsAndRedactsJWT(t *testing.T) {
	const upstreamKey = "sk-super-secret-upstream-key-1234567890"
	const dbPassword = "hunter2-db-password"

	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 32
		c.RateLimitPerMinute = 1000
	})
	hits := &actionHits{}
	okHandler := func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{
			"ok":       true,
			"marker":   "ACTION_OK_" + c.Request.Method + "_" + c.Request.URL.Path,
			"echoAuth": c.GetHeader("Authorization"),
			"leak":     map[string]string{"password": dbPassword, "api_key": upstreamKey},
		})
	}
	engine.POST("/api/v1/gatex/admin/pending/drain", okHandler)
	engine.POST("/api/v1/gatex/admin/reconcile", okHandler)
	engine.POST("/api/v1/gatex/admin/log-mirror/test", okHandler)
	engine.PUT("/api/v1/admin/ops/alert-events/:id/status", okHandler)
	engine.PUT("/api/v1/admin/ops/request-errors/:id/resolve", okHandler)
	engine.PUT("/api/v1/admin/ops/upstream-errors/:id/resolve", okHandler)
	engine.NoRoute(func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"unexpected": true})
	})

	type wantAction struct {
		method string
		path   string
		body   map[string]any
	}
	wants := []wantAction{
		{http.MethodPost, "/api/v1/gatex/admin/pending/drain", map[string]any{"limit": 100}},
		{http.MethodPost, "/api/v1/gatex/admin/reconcile", map[string]any{"scope_path": "/1/", "contain_tampered": false}},
		{http.MethodPost, "/api/v1/gatex/admin/log-mirror/test", map[string]any{"urls": []string{}}},
		{http.MethodPut, "/api/v1/admin/ops/alert-events/101/status", map[string]any{"status": "manual_resolved"}},
		{http.MethodPut, "/api/v1/admin/ops/request-errors/202/resolve", map[string]any{"resolved": true}},
		{http.MethodPut, "/api/v1/admin/ops/upstream-errors/303/resolve", map[string]any{"resolved": true}},
	}
	calls := make([]fakeToolCall, 0, len(wants))
	for i, w := range wants {
		calls = append(calls, actionCall(fmt.Sprintf("action_%d", i), w.method, w.path, w.body))
	}
	gw.handler = scriptedGateway(calls, "ACTIONS_DONE")

	const sessionID = "sess-api-action-strict"
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", actionAdminJWT,
		chatPayload(sessionID, "m1", 11, "run controlled actions"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "data-interrupt")
	require.Empty(t, hits.all(), "no action may run before human approval")

	for i := range wants {
		checkpointID, interruptID := pendingActionInterrupt(t, engine, actionAdminJWT, sessionID)
		resumed := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat/resume", actionAdminJWT,
			resumePayload(sessionID, checkpointID, interruptID))
		require.Equal(t, http.StatusOK, resumed.Code)
		require.NotContains(t, resumed.Body.String(), actionAdminJWT)
		if i == len(wants)-1 {
			require.Contains(t, resumed.Body.String(), "ACTIONS_DONE")
		}
	}

	got := hits.all()
	require.Len(t, got, len(wants))
	for i, w := range wants {
		require.Equal(t, w.method, got[i].Method)
		require.Equal(t, w.path, got[i].Path)
		require.Equal(t, "Bearer "+actionAdminJWT, got[i].Auth, "validated admin JWT is forwarded in-process")
		var gotBody, wantBody map[string]any
		require.NoError(t, json.Unmarshal([]byte(got[i].Body), &gotBody), "recorded body for %s", w.path)
		wantRaw, err := json.Marshal(w.body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(wantRaw, &wantBody))
		require.Equal(t, wantBody, gotBody)
	}

	finalCall := lastChatCall(t, gw)
	results := gatewayToolContents(finalCall.Body)
	require.Len(t, results, len(wants))
	for i, w := range wants {
		require.Contains(t, results[i], "ACTION_OK_"+w.method+"_"+w.path)
		require.Contains(t, results[i], `"status":200`)
	}
	require.Contains(t, finalCall.Body, "[REDACTED]")
	require.NotContains(t, finalCall.Body, actionAdminJWT)
	require.NotContains(t, finalCall.Body, dbPassword)
	require.NotContains(t, finalCall.Body, upstreamKey)
	for _, call := range gw.Calls() {
		require.NotContains(t, call.Body, actionAdminJWT)
	}
}

func TestAPIActionAutoModeStillRequiresHumanApproval(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)
	hits := &actionHits{}
	engine.POST("/api/v1/gatex/admin/pending/drain", func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	gw.handler = scriptedGateway([]fakeToolCall{
		actionCall("auto_1", http.MethodPost, "/api/v1/gatex/admin/pending/drain", map[string]any{"limit": 1}),
	}, "AUTO_DONE")

	const sessionID = "sess-api-action-auto"
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", actionAdminJWT,
		actionChatPayload(sessionID, "m1", 11, "auto", "drain pending"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "data-interrupt")
	require.Empty(t, hits.all(), "auto mode must still interrupt: no exemption from the risk judge")
	_, _ = pendingActionInterrupt(t, engine, actionAdminJWT, sessionID)
}

func TestAPIActionRejectsNonWhitelistedWritesInvalidIDsAndBadBodies(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 64
		c.RateLimitPerMinute = 1000
	})
	hits := &actionHits{}
	engine.POST("/api/v1/gatex/admin/pending/drain", func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"unexpected": true})
	})
	engine.NoRoute(func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"unexpected": true})
	})

	bigBody := strings.Repeat("x", 70*1024)
	specs := []string{
		`{"method":"GET","path":"/api/v1/gatex/admin/pending/drain"}`,
		`{"method":"DELETE","path":"/api/v1/admin/ops/alert-events/1/status"}`,
		`{"method":"PATCH","path":"/api/v1/gatex/admin/reconcile"}`,
		`{"method":"post","path":"/api/v1/gatex/admin/pending/drain"}`,
		`{"method":"","path":"/api/v1/gatex/admin/pending/drain"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/users"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/pending/drain/extra"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/pending/drain?limit=1"}`,
		`{"method":"PUT","path":"/api/v1/gatex/admin/log-mirror"}`,
		`{"method":"POST","path":"/api/v1/admin/ops/alert-rules"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/%70ending/drain"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/pending/../pending/drain"}`,
		`{"method":"POST","path":"http://127.0.0.1/api/v1/gatex/admin/pending/drain"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/alert-events/0/status"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/alert-events/-1/status"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/alert-events/abc/status"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/request-errors/0/resolve"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/upstream-errors/1.5/resolve"}`,
		`{"method":"PUT","path":"/api/v1/admin/ops/upstream-errors/9999999999999999999999/resolve"}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/pending/drain","body":[]}`,
		`{"method":"POST","path":"/api/v1/gatex/admin/pending/drain","body":"nope"}`,
		fmt.Sprintf(`{"method":"POST","path":"/api/v1/gatex/admin/pending/drain","body":{"pad":%q}}`, bigBody),
	}
	calls := make([]fakeToolCall, 0, len(specs))
	for i, raw := range specs {
		calls = append(calls, toolCall(fmt.Sprintf("blocked_%d", i), "gatex_api_action", raw))
	}
	gw.handler = scriptedGateway(calls, "BLOCKED_DONE")

	const sessionID = "sess-api-action-blocked"
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", actionAdminJWT,
		actionChatPayload(sessionID, "m1", 11, "yolo", "probe blocked actions"))
	require.Equal(t, http.StatusOK, w.Code)

	finalCall := lastChatCall(t, gw)
	results := gatewayToolContents(finalCall.Body)
	require.Len(t, results, len(calls))
	for i := range specs {
		require.Contains(t, results[i], `"ok":false`, "blocked call %d must fail closed", i)
		require.Contains(t, results[i], "拒绝", "blocked call %d must explain rejection", i)
	}
	require.Empty(t, hits.all(), "no rejected request may reach the router")
	require.NotContains(t, finalCall.Body, actionAdminJWT)
	require.NotContains(t, w.Body.String(), actionAdminJWT)
}

var actionDocPairRe = regexp.MustCompile("`(POST|PUT) (/[^`\\s]+)`")

func extractActionDocPairs(doc string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range actionDocPairRe.FindAllStringSubmatch(doc, -1) {
		pair := m[1] + " " + m[2]
		if !seen[pair] {
			seen[pair] = true
			out = append(out, pair)
		}
	}
	sort.Strings(out)
	return out
}

var actionIDRe = regexp.MustCompile(`/(alert-events|request-errors|upstream-errors)/[0-9]+/`)

func normalizeActionPair(pair string) string {
	return actionIDRe.ReplaceAllString(pair, `/$1/{id}/`)
}

// The action examples and templates in the embedded manuals must match the six
// whitelisted actions, and every documented example must pass the real tool.
func TestAPIActionManualExamplesAndTemplatesPassToolBlackbox(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)
	loadCalls := []fakeToolCall{
		toolCall("load_api_surface", "load_skill", `{"name":"gatex-ops","reference":"api-surface.md"}`),
		toolCall("load_triage_team", "load_skill", `{"name":"gatex-ops","reference":"triage-team-projection.md"}`),
	}
	gw.handler = scriptedGateway(loadCalls, "MANUALS_LOADED")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-api-action-docs", "m1", 11, "load manuals"))
	require.Equal(t, http.StatusOK, w.Code)
	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, 2)
	apiSurface := loadSkillContent(t, results[0])
	triageTeam := loadSkillContent(t, results[1])

	const norm = "先只读查证 → 列明目标与影响范围 → 人工审批执行 → 二次只读复核恢复"
	require.Contains(t, apiSurface, norm)
	require.Contains(t, triageTeam, norm)

	docPairs := extractActionDocPairs(apiSurface)
	require.Len(t, docPairs, 6, "api-surface.md must document exactly the six controlled actions")
	normalizedDocs := make([]string, 0, len(docPairs))
	for _, pair := range docPairs {
		normalizedDocs = append(normalizedDocs, normalizeActionPair(pair))
		parts := strings.SplitN(pair, " ", 2)
		require.NoError(t, opsagent.ValidateAPIAction(parts[0], parts[1]), pair)
	}
	sort.Strings(normalizedDocs)
	normalizedTriage := make([]string, 0, len(docPairs))
	for _, pair := range extractActionDocPairs(triageTeam) {
		normalizedTriage = append(normalizedTriage, normalizeActionPair(pair))
	}
	sort.Strings(normalizedTriage)
	require.Equal(t, normalizedDocs, normalizedTriage, "triage-team-projection.md must match api-surface.md actions")

	// Feed every documented example through the real gatex_api_action tool.
	docHits := &actionHits{}
	okHandler := func(c *gin.Context) {
		docHits.add(c)
		c.JSON(http.StatusOK, gin.H{"ok": true, "marker": "DOC_ACTION_OK"})
	}
	gw2 := &fakeGateway{}
	_, engine2, _ := newTestService(t, gw2, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 32
		c.RateLimitPerMinute = 1000
	})
	engine2.NoRoute(okHandler)

	toolCalls := make([]fakeToolCall, 0, len(docPairs))
	for i, pair := range docPairs {
		parts := strings.SplitN(pair, " ", 2)
		toolCalls = append(toolCalls, actionCall(fmt.Sprintf("doc_action_%d", i), parts[0], parts[1], map[string]any{}))
	}
	gw2.handler = scriptedGateway(toolCalls, "DOC_ACTIONS_DONE")
	w = doJSON(t, engine2, http.MethodPost, opsagent.MountPrefix+"/api/chat", actionAdminJWT,
		actionChatPayload("sess-api-action-doc-sweep", "m1", 11, "yolo", "run documented actions"))
	require.Equal(t, http.StatusOK, w.Code)

	finalCall := lastChatCall(t, gw2)
	require.NotContains(t, finalCall.Body, "拒绝调用", "every documented action example must pass the whitelist")
	require.Contains(t, finalCall.Body, "DOC_ACTION_OK")
	got := docHits.all()
	require.Len(t, got, len(docPairs))
	gotPairs := make([]string, 0, len(got))
	for _, h := range got {
		gotPairs = append(gotPairs, h.Method+" "+h.Path)
		require.Equal(t, "Bearer "+actionAdminJWT, h.Auth)
	}
	sort.Strings(gotPairs)
	require.Equal(t, docPairs, gotPairs)
}
