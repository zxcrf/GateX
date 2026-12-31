//go:build unit

package opsagent_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
)

type apiHit struct {
	Method string
	Path   string
	Query  string
	Auth   string
}

type apiHits struct {
	mu   sync.Mutex
	hits []apiHit
}

func (h *apiHits) add(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.hits = append(h.hits, apiHit{
		Method: c.Request.Method,
		Path:   c.Request.URL.Path,
		Query:  c.Request.URL.RawQuery,
		Auth:   c.GetHeader("Authorization"),
	})
}

func (h *apiHits) all() []apiHit {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]apiHit, len(h.hits))
	copy(out, h.hits)
	return out
}

type gatewayBodyMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func gatewayMessages(body string) []gatewayBodyMessage {
	var req struct {
		Messages []gatewayBodyMessage `json:"messages"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return nil
	}
	return req.Messages
}

func gatewayToolContents(body string) []string {
	var out []string
	for _, m := range gatewayMessages(body) {
		if m.Role != "tool" {
			continue
		}
		var s string
		if json.Unmarshal(m.Content, &s) == nil {
			out = append(out, s)
			continue
		}
		out = append(out, string(m.Content))
	}
	return out
}

func lastChatCall(t *testing.T, gw *fakeGateway) gatewayCall {
	t.Helper()
	calls := gw.Calls()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Path == "/v1/chat/completions" {
			return calls[i]
		}
	}
	t.Fatal("no /v1/chat/completions call recorded")
	return gatewayCall{}
}

func scriptedGateway(calls []fakeToolCall, final string) func(*gin.Context, gatewayCall) {
	return func(c *gin.Context, call gatewayCall) {
		done := len(gatewayToolContents(call.Body))
		if done < len(calls) {
			writeSSETurn(c.Writer, []fakeToolCall{calls[done]}, "", "tool_calls")
			return
		}
		writeSSETurn(c.Writer, nil, final, "stop")
	}
}

func httptestJSONRequest(t *testing.T, method, path, token string, payload any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func toolCall(id, name, args string) fakeToolCall {
	return fakeToolCall{id: id, name: name, args: args}
}

func pathCall(id, path string) fakeToolCall {
	raw, _ := json.Marshal(map[string]string{"path": path})
	return toolCall(id, "gatex_api_read", string(raw))
}

func apiConfigPayload(t *testing.T, engine *gin.Engine, token, context string) struct {
	SkillPromptMode string `json:"skillPromptMode"`
	Tools           []struct {
		Name           string `json:"name"`
		Description    string `json:"description"`
		ReadOnly       bool   `json:"readOnly"`
		RequireConfirm bool   `json:"requireConfirm"`
	} `json:"tools"`
	Skills []struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Path        string   `json:"path"`
		References  []string `json:"references"`
	} `json:"skills"`
} {
	t.Helper()
	path := opsagent.MountPrefix + "/api/config"
	if context != "" {
		path += "?context=" + urlQueryEscape(context)
	}
	w := doJSON(t, engine, http.MethodGet, path, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var payload struct {
		SkillPromptMode string `json:"skillPromptMode"`
		Tools           []struct {
			Name           string `json:"name"`
			Description    string `json:"description"`
			ReadOnly       bool   `json:"readOnly"`
			RequireConfirm bool   `json:"requireConfirm"`
		} `json:"tools"`
		Skills []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Path        string   `json:"path"`
			References  []string `json:"references"`
		} `json:"skills"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	return payload
}

func TestConfigExposesAPIReadSkillAndConvergedRunCmd(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)

	// Fail closed for unauthenticated and non-platform callers.
	require.Equal(t, http.StatusUnauthorized, doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/config", "", nil).Code)
	require.Equal(t, http.StatusForbidden, doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/config", "jwt-member", nil).Code)

	for name, context := range map[string]string{
		"base":        "",
		"model agent": `{"model":"m1","api_key_id":11}`,
	} {
		cfg := apiConfigPayload(t, engine, "jwt-platform", context)
		require.Equal(t, "auto", cfg.SkillPromptMode, name)

		tools := map[string]struct {
			desc     string
			readOnly bool
			confirm  bool
		}{}
		for _, tl := range cfg.Tools {
			tools[tl.Name] = struct {
				desc     string
				readOnly bool
				confirm  bool
			}{tl.Description, tl.ReadOnly, tl.RequireConfirm}
		}
		apiRead, ok := tools["gatex_api_read"]
		require.True(t, ok, "%s must expose gatex_api_read", name)
		require.True(t, apiRead.readOnly, "%s gatex_api_read must be read-only", name)
		require.False(t, apiRead.confirm, "%s gatex_api_read must not require confirmation", name)
		apiAction, ok := tools["gatex_api_action"]
		require.True(t, ok, "%s must expose gatex_api_action", name)
		require.False(t, apiAction.readOnly, "%s gatex_api_action must not be read-only", name)
		require.True(t, apiAction.confirm, "%s gatex_api_action must require confirmation", name)
		require.Contains(t, apiAction.desc, "/api/v1/gatex/admin/pending/drain", name)
		require.Contains(t, apiAction.desc, "/api/v1/admin/ops/upstream-errors/{id}/resolve", name)
		// The remaining three in-process diagnostic tools must also be exposed as read-only without confirmation.
		for _, toolName := range []string{"gatex_sql_query", "gatex_es_inspect", "gatex_net_probe"} {
			tool, ok := tools[toolName]
			require.True(t, ok, "%s must expose %s", name, toolName)
			require.True(t, tool.readOnly, "%s %s must be read-only", name, toolName)
			require.False(t, tool.confirm, "%s %s must not require confirmation", name, toolName)
		}
		_, hasLoadSkill := tools["load_skill"]
		require.True(t, hasLoadSkill, "%s must expose load_skill", name)

		runCmd, ok := tools["run_cmd"]
		require.True(t, ok, "%s must expose run_cmd", name)
		require.Contains(t, runCmd.desc, "Allowed executables: ls, cat, head, tail, wc, pwd, uname, date, df, ps.", name)
		require.NotContains(t, runCmd.desc, "git", name)
		require.NotContains(t, runCmd.desc, ", go", name)

		foundSkill := false
		for _, sk := range cfg.Skills {
			if sk.Name == "gatex-ops" {
				foundSkill = true
				require.Contains(t, sk.Path, "skills/gatex-ops/SKILL.md")
				require.Equal(t, []string{"api-surface.md", "sql-playbook.md", "triage-auth-jobs.md", "triage-es.md", "triage-gateway-5xx.md", "triage-live-stuck.md", "triage-team-projection.md"}, sk.References)
			}
		}
		require.True(t, foundSkill, "%s must expose gatex-ops skill", name)
	}
}

func loadSkillContent(t *testing.T, toolResult string) string {
	t.Helper()
	var payload struct {
		Content string `json:"content"`
	}
	require.NoError(t, json.Unmarshal([]byte(toolResult), &payload), "load_skill result must be JSON")
	require.NotEmpty(t, payload.Content)
	return payload.Content
}

func extractBacktickPaths(doc string) []string {
	re := regexp.MustCompile("`(/[^`\\s]+)`")
	placeholder := regexp.MustCompile(`\{[^}]+\}`)
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(doc, -1) {
		p := placeholder.ReplaceAllString(m[1], "1")
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// Loads the embedded skill and every reference through load_skill over the chat
// seam, checks the drift guards on the actual loaded content, then feeds every
// documented read path straight into gatex_api_read and asserts it passes.
func TestSkillDocsDriftGuardsAndEveryDocumentedPathReadable(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)
	cfg := apiConfigPayload(t, engine, "jwt-platform", "")
	require.NotEmpty(t, cfg.Skills)
	require.Equal(t, []string{"api-surface.md", "sql-playbook.md", "triage-auth-jobs.md", "triage-es.md", "triage-gateway-5xx.md", "triage-live-stuck.md", "triage-team-projection.md"}, cfg.Skills[0].References)

	refs := append([]string{"SKILL.md"}, cfg.Skills[0].References...)
	loadCalls := make([]fakeToolCall, 0, len(refs))
	for i, ref := range refs {
		if ref == "SKILL.md" {
			loadCalls = append(loadCalls, toolCall(fmt.Sprintf("call_load_%d", i), "load_skill", `{"name":"gatex-ops"}`))
			continue
		}
		raw, _ := json.Marshal(map[string]string{"name": "gatex-ops", "reference": ref})
		loadCalls = append(loadCalls, toolCall(fmt.Sprintf("call_load_%d", i), "load_skill", string(raw)))
	}

	gw.handler = scriptedGateway(loadCalls, "SKILLS_LOADED")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-skill-load", "m1", 11, "load gatex-ops and references"))
	require.Equal(t, http.StatusOK, w.Code)

	finalBody := lastChatCall(t, gw).Body
	results := gatewayToolContents(finalBody)
	require.Len(t, results, len(refs))
	docs := map[string]string{}
	for i, ref := range refs {
		content := loadSkillContent(t, results[i])
		docs[ref] = content
		require.NotContains(t, content, "backend/internal", ref)
		require.NotContains(t, content, "internal/gatex", ref)
		require.NotContains(t, content, "migrations/", ref)
		require.NotContains(t, content, ".agents/skills", ref)
		require.NotContains(t, content, "read_file", ref)
		require.NotContains(t, content, "list_dir", ref)
		require.Contains(t, content, "load_skill", ref)
	}
	require.LessOrEqual(t, len(docs["SKILL.md"]), 5*1024, "SKILL.md body must stay <= 5 KiB")
	require.LessOrEqual(t, len(docs["SKILL.md"]), 16*1024, "inline skill budget is 16 KiB")

	// References are not inlined into the system prompt; SKILL.md is.
	firstBody := gw.Calls()[0].Body
	systemPrompt := ""
	for _, m := range gatewayMessages(firstBody) {
		if m.Role == "system" {
			require.NoError(t, json.Unmarshal(m.Content, &systemPrompt))
			break
		}
	}
	require.Contains(t, systemPrompt, "gatex-ops")
	require.Contains(t, systemPrompt, "[Workspace Skills (Preloaded)]", "gatex-ops must be preloaded inline within the 16 KiB budget")
	require.NotContains(t, systemPrompt, "[Additional Agent Skills (load on demand)]", "inline skill budget must not overflow")
	require.NotContains(t, systemPrompt, strings.SplitN(docs["api-surface.md"], "\n", 2)[0])

	// Source-path drift guard also covers the embedded system guide loaded in
	// the system prompt.
	for _, forbidden := range []string{"backend/internal", "internal/gatex", "migrations/", ".agents/skills", "read_file", "list_dir"} {
		require.NotContains(t, systemPrompt, forbidden)
	}

	paths := extractBacktickPaths(docs["api-surface.md"])
	require.GreaterOrEqual(t, len(paths), 30, "api-surface.md should document the real read surface")

	// Fresh service so hit accounting is scoped to the path sweep.
	gwPaths := &fakeGateway{}
	_, enginePaths, _ := newTestService(t, gwPaths, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = len(paths) + 10
		c.RateLimitPerMinute = 1000
	})
	hits := &apiHits{}
	okHandler := func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"ok": true, "marker": "API_READ_OK", "path": c.Request.URL.Path})
	}
	enginePaths.NoRoute(okHandler)

	pathCalls := make([]fakeToolCall, 0, len(paths))
	for i, p := range paths {
		pathCalls = append(pathCalls, pathCall(fmt.Sprintf("call_path_%d", i), p))
	}
	gwPaths.handler = scriptedGateway(pathCalls, "PATHS_DONE")
	w = doJSON(t, enginePaths, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-api-surface", "m1", 11, "verify every documented read path"))
	require.Equal(t, http.StatusOK, w.Code)

	finalPathBody := lastChatCall(t, gwPaths).Body
	require.NotContains(t, finalPathBody, "拒绝调用", "every documented path must pass the fail-closed whitelist")
	require.Contains(t, finalPathBody, "API_READ_OK")
	gotPaths := map[string]bool{}
	for _, h := range hits.all() {
		require.Equal(t, http.MethodGet, h.Method)
		require.Equal(t, "Bearer jwt-platform", h.Auth)
		gotPaths[h.Path] = true
	}
	for _, p := range paths {
		require.True(t, gotPaths[p], "documented path %s must be reachable via gatex_api_read", p)
	}
}

func TestAPIReadRejectsUnsafeRequestsAndNeverLeaksJWT(t *testing.T) {
	const adminJWT = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIiwidG9rZW5fdmVyc2lvbiI6MTB9.c2lnbmF0dXJlLXRlc3QtYWRtaW4"
	const upstreamKey = "sk-super-secret-upstream-key-1234567890"
	const dbPassword = "hunter2-db-password"

	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 32
		c.RateLimitPerMinute = 1000
	})
	hits := &apiHits{}
	engine.GET("/api/v1/gatex/admin/pending", func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{
			"ok":       true,
			"marker":   "PENDING_OK",
			"echoAuth": c.GetHeader("Authorization"),
			"leak":     map[string]string{"password": dbPassword, "api_key": upstreamKey},
		})
	})
	engine.NoRoute(func(c *gin.Context) {
		hits.add(c)
		c.JSON(http.StatusOK, gin.H{"unexpected": true})
	})

	blocked := []fakeToolCall{
		pathCall("b1", "/api/v1/gatex/admin/../secret"),
		pathCall("b2", "/api/v1/gatex/admin/%2e%2e/users"),
		pathCall("b3", "/api/v1/gatex/admin/%2fadmin/users"),
		pathCall("b4", "/api/v1/gatex/admin/business/pivot/export"),
		pathCall("b5", "/api/v1/admin/ops/credentials"),
		pathCall("b6", "/api/v1/admin/ops/password"),
		pathCall("b7", "/api/v1/gatex/team/teams"),
		pathCall("b8", "/etc/passwd"),
		pathCall("b9", "http://127.0.0.1/api/v1/gatex/admin/pending"),
		toolCall("b10", "gatex_api_read", `{"path":"/api/v1/gatex/admin/pending","method":"POST"}`),
	}
	calls := append(append([]fakeToolCall{}, blocked...), pathCall("ok1", "/api/v1/gatex/admin/pending?limit=1"))
	gw.handler = scriptedGateway(calls, "REJECTIONS_DONE")

	req := httptestJSONRequest(t, http.MethodPost, opsagent.MountPrefix+"/api/chat", adminJWT,
		chatPayload("sess-api-read-sec", "m1", 11, "probe unsafe api reads"))
	rec := serve(engine, req)
	require.Equal(t, http.StatusOK, rec.Code)

	finalCall := lastChatCall(t, gw)
	results := gatewayToolContents(finalCall.Body)
	require.Len(t, results, len(calls))
	for i := 0; i < len(blocked); i++ {
		require.Contains(t, results[i], `"ok":false`, "blocked call %d must fail closed", i)
		require.Contains(t, results[i], "拒绝", "blocked call %d must explain rejection", i)
	}
	require.Contains(t, results[len(blocked)], "PENDING_OK")

	got := hits.all()
	require.Len(t, got, 1, "only the whitelisted GET path may reach the router")
	require.Equal(t, "/api/v1/gatex/admin/pending", got[0].Path)
	require.Equal(t, "limit=1", got[0].Query)
	require.Equal(t, "Bearer "+adminJWT, got[0].Auth, "validated admin JWT is forwarded in-process")

	// Raw JWT and secrets must never appear in the model-visible tool output or
	// the client-facing stream.
	require.NotContains(t, finalCall.Body, adminJWT)
	require.NotContains(t, finalCall.Body, dbPassword)
	require.NotContains(t, finalCall.Body, upstreamKey)
	require.Contains(t, finalCall.Body, "[REDACTED]")
	require.NotContains(t, rec.Body.String(), adminJWT)
	for _, call := range gw.Calls() {
		require.NotContains(t, call.Body, adminJWT)
	}
}

func TestAPIReadTruncatesLargeBodyAndHonoursTimeout(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, func(c *opsagent.Config) {
		c.MaxSteps = 8
	})
	var mu sync.Mutex
	var deadlineLeft time.Duration
	var hasDeadline bool
	hits := &apiHits{}
	engine.GET("/api/v1/admin/ops/system-logs", func(c *gin.Context) {
		if deadline, ok := c.Request.Context().Deadline(); ok {
			mu.Lock()
			hasDeadline = true
			deadlineLeft = time.Until(deadline)
			mu.Unlock()
		}
		hits.add(c)
		c.Data(http.StatusOK, "application/json", []byte(`{"prefix":"`+strings.Repeat("x", 100*1024)+`","tail":"TAIL_SHOULD_NOT_APPEAR"}`))
	})
	engine.NoRoute(func(c *gin.Context) { hits.add(c) })

	calls := []fakeToolCall{pathCall("t1", "/api/v1/admin/ops/system-logs")}
	gw.handler = scriptedGateway(calls, "LARGE_DONE")
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-api-read-large", "m1", 11, "read large logs"))
	require.Equal(t, http.StatusOK, w.Code)

	results := gatewayToolContents(lastChatCall(t, gw).Body)
	require.Len(t, results, 1)
	require.Contains(t, results[0], `"truncated":true`)
	require.LessOrEqual(t, len(results[0]), 64*1024, "tool result must remain within agentkit output cap")
	require.NotContains(t, results[0], "TAIL_SHOULD_NOT_APPEAR")

	mu.Lock()
	defer mu.Unlock()
	require.True(t, hasDeadline, "in-process request must carry a deadline")
	require.Greater(t, deadlineLeft, 9*time.Second)
	require.LessOrEqual(t, deadlineLeft, 10*time.Second)
}
