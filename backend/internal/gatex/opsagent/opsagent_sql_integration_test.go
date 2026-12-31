//go:build integration

package opsagent

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/internal/testharness"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(testharness.Run(m))
}

/* ---------------- minimal in-package fixtures ---------------- */

type itTokens struct{ claims map[string]*service.JWTClaims }

func (f *itTokens) ValidateToken(tok string) (*service.JWTClaims, error) {
	c, ok := f.claims[tok]
	if !ok {
		return nil, errors.New("invalid jwt")
	}
	return c, nil
}

type itUsers struct{ users map[int64]*service.User }

func (f *itUsers) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := f.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	return u, nil
}

type itPlatform struct{}

func (itPlatform) IsPlatformAdminRow(_ context.Context, u *service.User) (bool, error) {
	return u != nil && u.ID == 1, nil
}

type itScope struct{}

func (itScope) GetActiveScopeByNativeUserID(_ context.Context, id int64) (*domain.MemberDetail, error) {
	if id != 1 {
		return nil, domain.ErrNotFound
	}
	return &domain.MemberDetail{
		Member: domain.Member{ID: 10, GatexUserID: 100, NativeUserID: 1, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
		Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
		User:   domain.User{ID: 100, Email: "it@gatex.local", DisplayName: "IT Admin", Status: domain.StatusActive},
	}, nil
}

type itCatalog struct{}

func (itCatalog) ListCallable(_ context.Context, _, _ int64) ([]catalog.CallableModel, float64, error) {
	return []catalog.CallableModel{{Code: "m1", DisplayName: "Model One", Platform: "openai", ContextWindow: 100000, Available: true}}, 1, nil
}

type itGrants struct{}

func (itGrants) PublicGroup() (int64, string, bool)  { return 10, "gatex-public", true }
func (itGrants) SubscriptionGroups() ([]int64, bool) { return nil, false }

type itKeys struct{}

func (itKeys) ListByUserID(_ context.Context, userID int64, _ pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	gid := int64(10)
	return []service.APIKey{{
		ID:      11,
		UserID:  userID,
		Key:     "sk-it-test-aaaaaaaaaaaaaaaa",
		Name:    "it-key",
		GroupID: &gid,
		Group:   &service.Group{ID: gid, Name: "gatex-public", Status: service.StatusActive},
		Status:  service.StatusActive,
	}}, nil, nil
}

type itCall struct {
	Body   string
	Stream bool
}

type itGateway struct {
	mu      sync.Mutex
	calls   []itCall
	handler func(c *gin.Context, body string)
}

func (g *itGateway) record(call itCall) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, call)
}

func (g *itGateway) Calls() []itCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]itCall, len(g.calls))
	copy(out, g.calls)
	return out
}

func (g *itGateway) last() itCall {
	calls := g.Calls()
	if len(calls) == 0 {
		return itCall{}
	}
	return calls[len(calls)-1]
}

type itToolCall struct {
	id   string
	name string
	args string
}

func itToolMsgs(body string) []struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
} {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal([]byte(body), &req) != nil {
		return nil
	}
	return req.Messages
}

func itToolContents(body string) []string {
	var out []string
	for _, m := range itToolMsgs(body) {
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

func itWriteTurn(w http.ResponseWriter, calls []itToolCall, content, finish string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	var chunk map[string]any
	if len(calls) > 0 {
		tcs := make([]map[string]any, 0, len(calls))
		for i, tc := range calls {
			tcs = append(tcs, map[string]any{
				"index": i, "id": tc.id, "type": "function",
				"function": map[string]any{"name": tc.name, "arguments": tc.args},
			})
		}
		chunk = map[string]any{
			"id": "turn", "object": "chat.completion.chunk", "created": 1733600000, "model": "m",
			"choices": []map[string]any{{"index": 0, "finish_reason": finish, "delta": map[string]any{"role": "assistant", "tool_calls": tcs}}},
		}
	} else {
		chunk = map[string]any{
			"id": "turn", "object": "chat.completion.chunk", "created": 1733600000, "model": "m",
			"choices": []map[string]any{{"index": 0, "finish_reason": finish, "delta": map[string]any{"role": "assistant", "content": content}}},
		}
	}
	raw, _ := json.Marshal(chunk)
	_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func itScripted(calls []itToolCall, final string) func(*gin.Context, string) {
	return func(c *gin.Context, body string) {
		if len(itToolContents(body)) < len(calls) {
			itWriteTurn(c.Writer, []itToolCall{calls[len(itToolContents(body))]}, "", "tool_calls")
			return
		}
		itWriteTurn(c.Writer, nil, final, "stop")
	}
}

func newITService(t *testing.T, db *sql.DB, gw *itGateway, tweak func(*Config)) (*Service, *gin.Engine) {
	t.Helper()
	wsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("hello it world\n"), 0o600))

	cfg := DefaultConfig()
	cfg.WorkspaceDir = wsDir
	if tweak != nil {
		tweak(&cfg)
	}
	require.NoError(t, cfg.Validate())

	deps := Deps{
		AppConfig: &config.Config{RunMode: "standard", Timezone: "Asia/Shanghai"},
		DB:        db,
		Auth: AuthDeps{
			Tokens:   &itTokens{claims: map[string]*service.JWTClaims{"jwt-it-platform": {UserID: 1, Role: service.RoleAdmin, TokenVersion: 1}}},
			Users:    &itUsers{users: map[int64]*service.User{1: {ID: 1, Email: "it@gatex.local", Username: "ITAdmin", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1}}},
			Platform: itPlatform{},
			Scope:    itScope{},
		},
		Catalog: itCatalog{},
		Grants:  itGrants{},
		APIKeys: itKeys{},
		Now:     func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}
	svc, err := New(cfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })

	engine := gin.New()
	engine.GET("/v1/models", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"object": "list", "data": []map[string]any{{"id": "m1", "object": "model"}}})
	})
	engine.POST("/v1/chat/completions", func(c *gin.Context) {
		raw, _ := io.ReadAll(c.Request.Body)
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.Unmarshal(raw, &req)
		gw.record(itCall{Body: string(raw), Stream: req.Stream})
		if gw.handler != nil {
			gw.handler(c, string(raw))
			return
		}
		itWriteTurn(c.Writer, nil, "OK", "stop")
	})
	svc.RegisterRoutes(engine)
	return svc, engine
}

func itChatPayload(sessionID, text string) map[string]any {
	return map[string]any{
		"id":           sessionID,
		"approvalMode": "strict",
		"pageContext":  map[string]any{"model": "m1", "api_key_id": 11},
		"messages": []map[string]any{{
			"id": "m-" + sessionID, "role": "user",
			"parts": []map[string]any{{"type": "text", "text": text}},
		}},
	}
}

func itDoJSON(t *testing.T, h http.Handler, method, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-it-platform")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func itSQLCall(id, query string) itToolCall {
	raw, _ := json.Marshal(map[string]string{"query": query})
	return itToolCall{id: id, name: "gatex_sql_query", args: string(raw)}
}

/* ---------------- integration tests ---------------- */

func TestSQLQueryIntegrationEngineReadOnlyAndTimeout(t *testing.T) {
	db := testharness.New(t)

	// Bypass the lexical guard to prove the PostgreSQL engine itself rejects
	// writes inside the READ ONLY transaction, leaving no row behind.
	_, _, _, err := queryReadOnlySQL(context.Background(), db.DB,
		"INSERT INTO settings (key, value, updated_at) VALUES ('ro_probe', 'x', now())")
	require.Error(t, err)
	require.Contains(t, strings.ToLower(err.Error()), "read-only")
	var count int
	require.NoError(t, db.DB.QueryRow(`SELECT count(*) FROM settings WHERE key = 'ro_probe'`).Scan(&count))
	require.Zero(t, count)

	// Heavy read-only query through the HTTP chat seam must be cut off by the 5s timeout.
	gw := &itGateway{}
	_, engine := newITService(t, db.DB, gw, func(c *Config) {
		c.MaxSteps = 8
		c.ToolTimeout = 15 * time.Second
	})
	const heavy = "SELECT count(*) FROM generate_series(1, 1000000000) AS g(i)"
	sqlTool, err := json.Marshal(map[string]string{"query": heavy})
	require.NoError(t, err)
	gw.handler = itScripted([]itToolCall{{id: "slow", name: "gatex_sql_query", args: string(sqlTool)}}, "SLOW_DONE")

	start := time.Now()
	w := itDoJSON(t, engine, http.MethodPost, MountPrefix+"/api/chat", itChatPayload("sess-it-timeout", "run a slow read query"))
	elapsed := time.Since(start)
	require.Equal(t, http.StatusOK, w.Code)
	results := itToolContents(gw.last().Body)
	require.Len(t, results, 1)
	require.Contains(t, results[0], `"ok":false`)
	lower := strings.ToLower(results[0])
	require.True(t, strings.Contains(lower, "timeout") || strings.Contains(lower, "cancel") || strings.Contains(lower, "取消") || strings.Contains(lower, "deadline"), results[0])
	require.GreaterOrEqual(t, elapsed, 4*time.Second, "query must run until the 5s statement timeout")
	require.Less(t, elapsed, 15*time.Second, "query must not hang past the tool timeout")
}

func TestSQLQueryIntegrationRedactionRowLimitAndTemplates(t *testing.T) {
	db := testharness.New(t)
	_, err := db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES
		('jwt_secret', 'it-super-secret-value-xyz', now()),
		('site_name', 'IT_SITE_NAME', now())
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO settings (key, value, updated_at)
		SELECT 'it_probe_' || lpad(g::text, 3, '0'), 'value-' || g, now()
		FROM generate_series(1, 250) AS g`)
	require.NoError(t, err)

	doc, err := fs.ReadFile(embeddedWorkspace, "workspace/skills/gatex-ops/references/sql-playbook.md")
	require.NoError(t, err)
	manual := string(doc)
	templates := extractSQLTemplates(t, manual)
	require.GreaterOrEqual(t, len(templates), 12, "playbook must ship enough SQL templates")
	for _, bad := range []string{"backend/internal", "internal/gatex", "migrations/", ".agents/skills", "read_file", "list_dir"} {
		require.NotContains(t, manual, bad)
	}
	require.Contains(t, manual, "load_skill")
	for i, tpl := range templates {
		require.Contains(t, strings.ToLower(tpl), "limit", "template %d must carry LIMIT", i)
		if !strings.Contains(tpl, "information_schema.columns") {
			require.Contains(t, strings.ToLower(tpl), "interval", "template %d must carry a time window", i)
		}
	}

	gw := &itGateway{}
	_, engine := newITService(t, db.DB, gw, func(c *Config) {
		c.MaxSteps = len(templates) + 12
		c.RateLimitPerMinute = 1000
		c.ToolTimeout = 15 * time.Second
	})

	probeCalls := []itToolCall{
		itSQLCall("secret", `SELECT key, value FROM settings WHERE key IN ('jwt_secret', 'site_name') ORDER BY key LIMIT 10`),
		itSQLCall("rows", `SELECT key FROM settings WHERE key LIKE 'it_probe_%' ORDER BY key LIMIT 500`),
	}
	gw.handler = itScripted(probeCalls, "PROBES_DONE")
	w := itDoJSON(t, engine, http.MethodPost, MountPrefix+"/api/chat", itChatPayload("sess-it-probes", "probe settings redaction and row cap"))
	require.Equal(t, http.StatusOK, w.Code)
	probeResults := itToolContents(gw.last().Body)
	require.Len(t, probeResults, 2)
	require.Contains(t, probeResults[0], `"ok":true`)
	require.Contains(t, probeResults[0], "[REDACTED]")
	require.NotContains(t, probeResults[0], "it-super-secret-value-xyz")
	require.Contains(t, probeResults[0], "IT_SITE_NAME")
	require.Contains(t, probeResults[1], `"ok":true`)
	require.Contains(t, probeResults[1], `"truncated":true`)
	var rowsPayload struct {
		RowCount  int     `json:"row_count"`
		Truncated bool    `json:"truncated"`
		Rows      [][]any `json:"rows"`
	}
	require.NoError(t, json.Unmarshal([]byte(probeResults[1]), &rowsPayload))
	require.Equal(t, 200, rowsPayload.RowCount)
	require.Len(t, rowsPayload.Rows, 200)
	require.True(t, rowsPayload.Truncated)

	// Every documented SQL template must pass the guard and run on the migrated schema.
	allCalls := make([]itToolCall, 0, len(templates))
	for i, tpl := range templates {
		allCalls = append(allCalls, itSQLCall(fmt.Sprintf("tpl_%d", i), tpl))
	}
	gw.handler = itScripted(allCalls, "TEMPLATES_DONE")
	w = itDoJSON(t, engine, http.MethodPost, MountPrefix+"/api/chat", itChatPayload("sess-it-templates", "run all playbook templates"))
	require.Equal(t, http.StatusOK, w.Code)
	tplResults := itToolContents(gw.last().Body)
	require.Len(t, tplResults, len(templates))
	for i, res := range tplResults {
		require.NotContains(t, res, "拒绝", "template %d must pass the guard: %s", i, templates[i])
		require.NotContains(t, res, "执行失败", "template %d must execute on the migrated schema: %s (%s)", i, templates[i], res)
		require.Contains(t, res, `"ok":true`, "template %d must succeed: %s", i, templates[i])
	}
}

var sqlTemplateBlockRe = regexp.MustCompile("(?s)```sql\\s*\\n(.*?)```")

func extractSQLTemplates(t *testing.T, doc string) []string {
	t.Helper()
	matches := sqlTemplateBlockRe.FindAllStringSubmatch(doc, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		tpl := strings.TrimSpace(m[1])
		if tpl != "" {
			out = append(out, tpl)
		}
	}
	return out
}
