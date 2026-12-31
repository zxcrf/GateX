//go:build unit

package opsagent_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func init() {
	gin.SetMode(gin.TestMode)
}

/* ---------------- fakes ---------------- */

type fakeTokenValidator struct {
	claims map[string]*service.JWTClaims
}

func (f *fakeTokenValidator) ValidateToken(tok string) (*service.JWTClaims, error) {
	c, ok := f.claims[tok]
	if !ok {
		return nil, errors.New("invalid jwt")
	}
	return c, nil
}

type fakeUsers struct {
	users map[int64]*service.User
}

func (f *fakeUsers) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := f.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	return u, nil
}

type fakePlatformChecker struct{ genuine map[int64]bool }

func (f *fakePlatformChecker) IsPlatformAdminRow(_ context.Context, native *service.User) (bool, error) {
	if native == nil {
		return false, nil
	}
	return f.genuine[native.ID], nil
}

type fakeScopeLookup struct {
	scopes map[int64]*domain.MemberDetail
}

func (f *fakeScopeLookup) GetActiveScopeByNativeUserID(_ context.Context, nativeUserID int64) (*domain.MemberDetail, error) {
	d, ok := f.scopes[nativeUserID]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return d, nil
}

func newAuthFixture() opsagent.AuthDeps {
	return opsagent.AuthDeps{
		Tokens: &fakeTokenValidator{claims: map[string]*service.JWTClaims{
			"jwt-platform": {UserID: 1, Role: service.RoleAdmin, TokenVersion: 10},
			"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIiwidG9rZW5fdmVyc2lvbiI6MTB9.c2lnbmF0dXJlLXRlc3QtYWRtaW4": {UserID: 1, Role: service.RoleAdmin, TokenVersion: 10},
			"jwt-platform-2": {UserID: 6, Role: service.RoleAdmin, TokenVersion: 1},
			"jwt-stale":      {UserID: 1, Role: service.RoleAdmin, TokenVersion: 9},
			"jwt-inactive":   {UserID: 2, Role: service.RoleAdmin, TokenVersion: 1},
			"jwt-unmapped":   {UserID: 3, Role: service.RoleAdmin, TokenVersion: 1},
			"jwt-member":     {UserID: 4, Role: service.RoleUser, TokenVersion: 1},
			"jwt-noscope":    {UserID: 5, Role: service.RoleAdmin, TokenVersion: 1},
		}},
		Users: &fakeUsers{users: map[int64]*service.User{
			1: {ID: 1, Email: "ops@gatex.local", Username: "OpsRoot", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 10},
			2: {ID: 2, Email: "disabled@gatex.local", Role: service.RoleAdmin, Status: service.StatusDisabled, TokenVersion: 1},
			3: {ID: 3, Email: "promoted@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
			4: {ID: 4, Email: "member@gatex.local", Role: service.RoleUser, Status: service.StatusActive, TokenVersion: 1},
			5: {ID: 5, Email: "noscope@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
			6: {ID: 6, Email: "ops2@gatex.local", Username: "OpsSecond", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
		}},
		Platform: &fakePlatformChecker{genuine: map[int64]bool{1: true, 2: true, 5: true, 6: true}},
		Scope: &fakeScopeLookup{scopes: map[int64]*domain.MemberDetail{
			1: {
				Member: domain.Member{ID: 10, GatexUserID: 100, NativeUserID: 1, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
				Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
				User:   domain.User{ID: 100, Email: "ops@gatex.local", DisplayName: "Platform Ops", Status: domain.StatusActive},
			},
			6: {
				Member: domain.Member{ID: 16, GatexUserID: 106, NativeUserID: 6, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
				Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
				User:   domain.User{ID: 106, Email: "ops2@gatex.local", DisplayName: "Platform Ops 2", Status: domain.StatusActive},
			},
		}},
	}
}

type fakeCatalog struct {
	models  []catalog.CallableModel
	members map[int64]int64 // native user -> member
}

func (f *fakeCatalog) ListCallable(_ context.Context, memberID, nativeUserID int64) ([]catalog.CallableModel, float64, error) {
	if f.members != nil && f.members[nativeUserID] != memberID {
		return []catalog.CallableModel{}, 1, nil
	}
	return f.models, 1, nil
}

type fakeGrants struct {
	public  int64
	subs    []int64
	hasPub  bool
	hasSubs bool
}

func (f *fakeGrants) PublicGroup() (int64, string, bool) {
	if !f.hasPub {
		return 0, "", false
	}
	return f.public, "gatex-public", true
}

func (f *fakeGrants) SubscriptionGroups() ([]int64, bool) {
	if !f.hasSubs {
		return nil, false
	}
	return f.subs, true
}

type fakeKeyStore struct {
	mu   sync.Mutex
	keys map[int64][]service.APIKey
}

func (f *fakeKeyStore) ListByUserID(_ context.Context, userID int64, _ pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]service.APIKey, 0, len(f.keys[userID]))
	for _, k := range f.keys[userID] {
		if filters.Status != "" && k.Status != filters.Status {
			continue
		}
		out = append(out, k)
	}
	return out, nil, nil
}

/* ---------------- test gateway ---------------- */

type gatewayCall struct {
	Model  string
	Auth   string
	Body   string
	Path   string
	Method string
}

type fakeGateway struct {
	mu            sync.Mutex
	calls         []gatewayCall
	handler       func(c *gin.Context, call gatewayCall)
	models        []string
	modelsHandler func(c *gin.Context)
}

func (g *fakeGateway) record(call gatewayCall) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, call)
}

func (g *fakeGateway) Calls() []gatewayCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]gatewayCall, len(g.calls))
	copy(out, g.calls)
	return out
}

func (g *fakeGateway) Last() gatewayCall {
	calls := g.Calls()
	if len(calls) == 0 {
		return gatewayCall{}
	}
	return calls[len(calls)-1]
}

func newTestEngine(gw *fakeGateway) *gin.Engine {
	e := gin.New()
	e.GET("/v1/models", func(c *gin.Context) {
		call := gatewayCall{Auth: c.GetHeader("Authorization"), Path: "/v1/models", Method: http.MethodGet}
		gw.record(call)
		if gw.modelsHandler != nil {
			gw.modelsHandler(c)
			return
		}
		data := make([]map[string]any, 0, len(gw.models))
		for _, id := range gw.models {
			data = append(data, map[string]any{"id": id, "object": "model"})
		}
		c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
	})
	e.POST("/v1/chat/completions", func(c *gin.Context) {
		raw, _ := io.ReadAll(c.Request.Body)
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.Unmarshal(raw, &req)
		call := gatewayCall{Model: jsonStringField(raw, "model"), Auth: c.GetHeader("Authorization"), Body: string(raw), Path: "/v1/chat/completions", Method: http.MethodPost}
		gw.record(call)
		if gw.handler != nil {
			gw.handler(c, call)
			return
		}
		writeDefaultTurn(c.Writer, string(raw))
	})
	return e
}

func jsonStringField(raw []byte, key string) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

type fakeToolCall struct {
	id   string
	name string
	args string
}

// writeDefaultTurn answers as an OpenAI-compatible SSE turn: tool calls for the
// two scripted prompts, plain text otherwise.
func writeDefaultTurn(w http.ResponseWriter, body string) {
	hasTool := strings.Contains(body, `"role":"tool"`)
	content := "OK"
	finish := "stop"
	var calls []fakeToolCall
	switch {
	case strings.Contains(body, "write note.txt"):
		if !hasTool {
			content, finish = "", "tool_calls"
			calls = []fakeToolCall{{id: "call_write_1", name: "write_file", args: `{"path":"note.txt","content":"written after approval\n"}`}}
		} else {
			content = "Write completed cleanly."
		}
	case strings.Contains(body, "read hello.txt"):
		if !hasTool {
			content, finish = "", "tool_calls"
			calls = []fakeToolCall{{id: "call_read_1", name: "read_file", args: `{"path":"hello.txt"}`}}
		} else {
			content = "Read completed cleanly."
		}
	}
	writeSSETurn(w, calls, content, finish)
}

func writeSSETurn(w http.ResponseWriter, calls []fakeToolCall, content, finish string) {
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

func chatModels() []catalog.CallableModel {
	return []catalog.CallableModel{
		{Code: "m1", DisplayName: "Model One", Vendor: "V1", Platform: "openai", ModelType: "chat", ContextWindow: 100000, Available: true},
		{Code: "m2", DisplayName: "Model Two", Vendor: "V2", Platform: "openai", ModelType: "chat", ContextWindow: 200000, Available: true},
	}
}

func newTestService(t *testing.T, gw *fakeGateway, models []catalog.CallableModel, keys map[int64][]service.APIKey, tweak func(*opsagent.Config)) (*opsagent.Service, *gin.Engine, string) {
	t.Helper()
	return newTestServiceWithDeps(t, gw, models, keys, tweak, nil)
}

func newTestServiceWithDeps(t *testing.T, gw *fakeGateway, models []catalog.CallableModel, keys map[int64][]service.APIKey, tweak func(*opsagent.Config), depsTweak func(*opsagent.Deps)) (*opsagent.Service, *gin.Engine, string) {
	t.Helper()
	wsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("hello ops world\n"), 0o600))

	if models == nil {
		models = chatModels()
	}
	if keys == nil {
		keys = map[int64][]service.APIKey{
			1: {testKey(11, 1, "sk-user1-public-aaaaaaaaaaaaaaaa", 10, "gatex-public")},
			6: {testKey(61, 6, "sk-user6-public-bbbbbbbbbbbbbbbb", 10, "gatex-public")},
		}
	}
	cfg := opsagent.DefaultConfig()
	cfg.WorkspaceDir = wsDir
	if tweak != nil {
		tweak(&cfg)
	}
	require.NoError(t, cfg.Validate())

	deps := opsagent.Deps{
		AppConfig: &config.Config{RunMode: "standard", Timezone: "Asia/Shanghai"},
		Auth:      newAuthFixture(),
		Catalog:   &fakeCatalog{models: models, members: map[int64]int64{1: 10, 6: 16}},
		Grants:    &fakeGrants{public: 10, hasPub: true, subs: []int64{11}, hasSubs: true},
		APIKeys:   &fakeKeyStore{keys: keys},
		Now:       func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}
	if depsTweak != nil {
		depsTweak(&deps)
	}
	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })

	engine := newTestEngine(gw)
	svc.RegisterRoutes(engine)
	return svc, engine, wsDir
}

func testKey(id, userID int64, plaintext string, groupID int64, groupName string) service.APIKey {
	gid := groupID
	return service.APIKey{
		ID:        id,
		UserID:    userID,
		Key:       plaintext,
		Name:      fmt.Sprintf("key-%d", id),
		GroupID:   &gid,
		Group:     &service.Group{ID: gid, Name: groupName, Status: service.StatusActive},
		Status:    service.StatusActive,
		ExpiresAt: timePtr(time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)),
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func doJSON(t *testing.T, h http.Handler, method, path, token string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		body = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func chatPayload(sessionID, model string, keyID int64, text string) map[string]any {
	pc := map[string]any{}
	if model != "" {
		pc["model"] = model
	}
	if keyID > 0 {
		pc["api_key_id"] = keyID
	}
	return map[string]any{
		"id":           sessionID,
		"approvalMode": "strict",
		"pageContext":  pc,
		"messages": []map[string]any{{
			"id": "m-" + sessionID, "role": "user",
			"parts": []map[string]any{{"type": "text", "text": text}},
		}},
	}
}

/* ---------------- tests ---------------- */

func TestDefaultConfigAndNoStaticLLM(t *testing.T) {
	cfg := opsagent.DefaultConfig()
	require.True(t, cfg.Enabled)
	require.Equal(t, "gatex_ops_agent_", cfg.TablePrefix)
	require.Equal(t, "auto", cfg.ApprovalMode)
	require.True(t, cfg.AllowApprovalModeOverride)
	require.Equal(t, 16, cfg.MaxSteps)
	require.Equal(t, 30*time.Second, cfg.ToolTimeout)
	require.Equal(t, 120*time.Second, cfg.HTTPTimeout)
	require.Equal(t, 30, cfg.RateLimitPerMinute)
	require.Equal(t, 4, cfg.MaxConcurrentRunsPerActor)

	v := viper.New()
	cfg = opsagent.LoadConfig(v)
	require.True(t, cfg.Enabled)
	require.Equal(t, 120*time.Second, cfg.HTTPTimeout)
	require.Contains(t, opsagent.KeyHTTPTimeout, "http_timeout")
	require.NoError(t, cfg.Validate())

	t.Setenv("GATEX_OPS_AGENT_ENABLED", "false")
	cfg = opsagent.LoadConfig(v)
	require.False(t, cfg.Enabled)
	require.NoError(t, cfg.Validate())
}

func TestActorResolverFailClosed(t *testing.T) {
	resolver := opsagent.NewActorResolver(newAuthFixture())
	call := func(header string) (agentkit.Actor, error) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		return resolver(context.Background(), req)
	}

	for name, header := range map[string]string{
		"no header":   "",
		"no bearer":   "jwt-platform",
		"gxs token":   "Bearer gxs_session_token",
		"unknown jwt": "Bearer nope",
		"stale jwt":   "Bearer jwt-stale",
		"inactive":    "Bearer jwt-inactive",
	} {
		_, err := call(header)
		require.ErrorIs(t, err, agentkit.ErrUnauthenticated, name)
	}
	for name, header := range map[string]string{
		"not admin":        "Bearer jwt-member",
		"not platform row": "Bearer jwt-unmapped",
		"no gatex scope":   "Bearer jwt-noscope",
	} {
		_, err := call(header)
		require.ErrorIs(t, err, agentkit.ErrForbidden, name)
	}

	actor, err := call("Bearer jwt-platform")
	require.NoError(t, err)
	require.Equal(t, "gatex:user:1", actor.ID)
	require.Contains(t, actor.Roles, opsagent.RolePlatformAdmin)
	require.Equal(t, "10", actor.Meta["member_id"])
	require.Equal(t, "1", actor.Meta["native_user_id"])
	require.Equal(t, "100", actor.Meta["gatex_user_id"])
}

func TestOptionsEndpointFiltersAndMasks(t *testing.T) {
	gw := &fakeGateway{}
	models := []catalog.CallableModel{
		{Code: "m1", DisplayName: "Model One", Vendor: "V1", Platform: "openai", ModelType: "chat", ContextWindow: 100000, Available: true, Description: "one"},
		{Code: "m2", DisplayName: "Model Two", Vendor: "V2", Platform: "openai", ModelType: "chat", ContextWindow: 200000, Available: false, Description: "two"},
		{Code: "m4", DisplayName: "Model Four", Vendor: "V4", Platform: "openai", ModelType: "", ContextWindow: 8000, Available: true, Description: "four"},
		{Code: "embed", DisplayName: "Embed", Vendor: "V", Platform: "openai", ModelType: "embedding", ContextWindow: 8000, Available: true},
	}
	expired := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	plain := "sk-user1-public-aaaaaaaaaaaaaaaa"
	other := "sk-user1-othergroup-cccccccccccccccc"
	disabled := "sk-user1-disabled-dddddddddddddddd"
	keys := map[int64][]service.APIKey{1: {
		testKey(11, 1, plain, 10, "gatex-public"),
		func() service.APIKey {
			k := testKey(12, 1, "sk-user1-expired-eeeeeeeeeeeeeeee", 10, "gatex-public")
			k.ExpiresAt = &expired
			return k
		}(),
		testKey(13, 1, other, 99, "some-other-group"),
		func() service.APIKey {
			k := testKey(14, 1, disabled, 10, "gatex-public")
			k.Status = service.StatusDisabled
			return k
		}(),
		testKey(15, 1, "sk-user1-subgroup-ffffffffffffffff", 11, "gatex-public-sub"),
	}}

	_, engine, _ := newTestService(t, gw, models, keys, nil)

	// Fail-closed at the HTTP boundary too.
	require.Equal(t, http.StatusUnauthorized, doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "", nil).Code)
	require.Equal(t, http.StatusForbidden, doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "jwt-member", nil).Code)

	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	var resp opsagent.OptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.True(t, resp.Enabled)
	require.Len(t, resp.Models, 3, "only chat models (empty model_type included) are listed")
	for _, m := range resp.Models {
		require.NotEqual(t, "embed", m.Code)
	}
	require.Equal(t, "m1", resp.DefaultModel)

	require.Len(t, resp.Keys, 3, "all active keys in active groups are offered, public/subscription first")
	require.Equal(t, int64(11), resp.Keys[0].ID)
	require.Equal(t, "gatex-public", resp.Keys[0].GroupName)
	require.Equal(t, int64(15), resp.Keys[1].ID)
	require.Equal(t, int64(13), resp.Keys[2].ID, "non-public active group sorts after public/subscription")
	require.NotNil(t, resp.DefaultKeyID)
	require.Equal(t, int64(11), *resp.DefaultKeyID)
	require.NotNil(t, resp.SelectedKeyID)
	require.Equal(t, int64(11), *resp.SelectedKeyID)

	body := w.Body.String()
	require.NotContains(t, body, plain)
	require.NotContains(t, body, other)
	require.NotContains(t, body, disabled)
	require.NotContains(t, body, "sk-user1-subgroup")
	require.Contains(t, resp.Keys[0].MaskedKey, "****")
}

func TestOptionsKeyFilteringAndOrdering(t *testing.T) {
	gw := &fakeGateway{}
	fallbackID := int64(10)
	otherGroup := int64(99)
	keys := map[int64][]service.APIKey{1: {
		// Non-public group listed first upstream must sort after public/subscription.
		testKey(13, 1, "sk-exclusive-cccccccccccccccccccc", 99, "exclusive-group"),
		testKey(11, 1, "sk-public-aaaaaaaaaaaaaaaaaaaaaaaa", 10, "gatex-public"),
		testKey(15, 1, "sk-sub-fffffffffffffffffffffffffff", 11, "gatex-public-sub"),
		func() service.APIKey {
			k := testKey(16, 1, "sk-inactive-group-1111111111111111", 98, "inactive-group")
			k.Group.Status = service.StatusDisabled
			return k
		}(),
		func() service.APIKey {
			k := testKey(17, 1, "sk-claude-only-2222222222222222222", 97, "claude-only")
			k.Group.ClaudeCodeOnly = true
			return k
		}(),
		func() service.APIKey {
			k := testKey(18, 1, "sk-claude-fallback-333333333333333", 96, "claude-fallback")
			k.Group.ClaudeCodeOnly = true
			k.Group.FallbackGroupID = &fallbackID
			return k
		}(),
		func() service.APIKey {
			k := testKey(19, 1, "sk-ip-4444444444444444444444444444", 10, "gatex-public")
			k.IPWhitelist = []string{"10.0.0.0/8"}
			return k
		}(),
	}}
	keys[1][0].Group.Platform = service.PlatformAnthropic
	_ = otherGroup

	_, engine, _ := newTestService(t, gw, nil, keys, nil)
	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp opsagent.OptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Keys, 4)
	require.Equal(t, []int64{11, 15, 13, 18}, []int64{resp.Keys[0].ID, resp.Keys[1].ID, resp.Keys[2].ID, resp.Keys[3].ID})
	require.NotNil(t, resp.SelectedKeyID)
	require.Equal(t, int64(11), *resp.SelectedKeyID)
}

func TestOptionsAPIKeyIDValidationAndGatewayCascade(t *testing.T) {
	gw := &fakeGateway{models: []string{
		"m1",
		"gpt-image-1",
		"text-embedding-3-large",
		"exclusive-new",
		"claude-sonnet-video",
	}}
	models := []catalog.CallableModel{
		{Code: "m1", DisplayName: "Model One", Vendor: "V1", Platform: "openai", ModelType: "chat", ContextWindow: 100000, Available: true, Description: "one"},
		{Code: "m2", DisplayName: "Model Two", Vendor: "V2", Platform: "openai", ModelType: "chat", ContextWindow: 200000, Available: true, Description: "two"},
		{Code: "embed", DisplayName: "Embed", Vendor: "V", Platform: "openai", ModelType: "embedding", ContextWindow: 8000, Available: true},
	}
	exclusive := testKey(13, 1, "sk-exclusive-cccccccccccccccccccc", 99, "exclusive-group")
	exclusive.Group.Platform = service.PlatformAnthropic
	keys := map[int64][]service.APIKey{
		1: {
			testKey(11, 1, "sk-public-aaaaaaaaaaaaaaaaaaaaaaaa", 10, "gatex-public"),
			exclusive,
		},
		6: {testKey(61, 6, "sk-user6-666666666666666666666666", 10, "gatex-public")},
	}

	_, engine, _ := newTestService(t, gw, models, keys, nil)
	base := opsagent.MountPrefix + "/api/options"

	for _, bad := range []string{"abc", "0", "-3", ""} {
		w := doJSON(t, engine, http.MethodGet, base+"?api_key_id="+bad, "jwt-platform", nil)
		require.Equal(t, http.StatusBadRequest, w.Code, "api_key_id=%q", bad)
	}
	for _, forbidden := range []string{"999", "61"} {
		w := doJSON(t, engine, http.MethodGet, base+"?api_key_id="+forbidden, "jwt-platform", nil)
		require.Equal(t, http.StatusForbidden, w.Code, "api_key_id=%s", forbidden)
	}

	w := doJSON(t, engine, http.MethodGet, base+"?api_key_id=13", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp opsagent.OptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.SelectedKeyID)
	require.Equal(t, int64(13), *resp.SelectedKeyID)
	require.NotNil(t, resp.DefaultKeyID)
	require.Equal(t, int64(11), *resp.DefaultKeyID)
	require.Len(t, resp.Models, 2, "image/embedding/video models are dropped")
	require.Equal(t, "m1", resp.Models[0].Code)
	require.Equal(t, "Model One", resp.Models[0].DisplayName)
	require.Equal(t, "V1", resp.Models[0].Vendor)
	require.Equal(t, 100000, resp.Models[0].ContextWindow)
	require.Equal(t, "one", resp.Models[0].Description)
	require.True(t, resp.Models[0].Available)
	require.Equal(t, "exclusive-new", resp.Models[1].Code)
	require.Equal(t, "exclusive-new", resp.Models[1].DisplayName)
	require.Equal(t, service.PlatformAnthropic, resp.Models[1].Platform)
	require.Equal(t, 128000, resp.Models[1].ContextWindow)
	require.True(t, resp.Models[1].Available)
	require.Equal(t, "m1", resp.DefaultModel)

	calls := gw.Calls()
	require.Len(t, calls, 1)
	require.Equal(t, "/v1/models", calls[0].Path)
	require.Equal(t, http.MethodGet, calls[0].Method)
	require.Equal(t, "Bearer sk-exclusive-cccccccccccccccccccc", calls[0].Auth)

	// Key-first: m2 is callable through the public catalog but not by key 13.
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-cross-key", "m2", 13, "cross key"))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "不属于所选 API 密钥")
	for _, call := range gw.Calls() {
		require.NotEqual(t, "/v1/chat/completions", call.Path, "cross-key model must never reach the gateway")
	}

	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-exclusive", "exclusive-new", 13, "hello exclusive"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "OK")
	var chatCall *gatewayCall
	for _, call := range gw.Calls() {
		if call.Path == "/v1/chat/completions" {
			c := call
			chatCall = &c
		}
	}
	require.NotNil(t, chatCall)
	require.Equal(t, "exclusive-new", chatCall.Model)
	require.Equal(t, "Bearer sk-exclusive-cccccccccccccccccccc", chatCall.Auth)

	// GET /api/config routes by (api_key_id, model), falling back to base when
	// the model is not callable by that key.
	configFor := func(context string) (string, int) {
		t.Helper()
		w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/config?context="+urlQueryEscape(context), "jwt-platform", nil)
		require.Equal(t, http.StatusOK, w.Code)
		var payload struct {
			Model            string `json:"model"`
			MaxContextTokens int    `json:"maxContextTokens"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
		return payload.Model, payload.MaxContextTokens
	}
	modelName, window := configFor(`{"model":"exclusive-new","api_key_id":13}`)
	require.Equal(t, "exclusive-new", modelName)
	require.Equal(t, 128000, window)
	modelName, _ = configFor(`{"model":"m2","api_key_id":13}`)
	require.Empty(t, modelName)
	modelName, window = configFor(`{"model":"m1","api_key_id":11}`)
	require.Equal(t, "m1", modelName)
	require.Equal(t, 100000, window)
}

func TestOptionsNoUsableKeysReturnsEmptySelection(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{1: {}}
	_, engine, _ := newTestService(t, gw, nil, keys, nil)
	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp opsagent.OptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Empty(t, resp.Keys)
	require.Empty(t, resp.Models)
	require.Nil(t, resp.DefaultKeyID)
	require.Nil(t, resp.SelectedKeyID)
	require.Empty(t, resp.DefaultModel)
}

func TestConfigReflectsSelectedModel(t *testing.T) {
	gw := &fakeGateway{}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)

	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+`/api/config?context=%7B%22model%22%3A%22m1%22%7D`, "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var payload struct {
		Model            string `json:"model"`
		MaxContextTokens int    `json:"maxContextTokens"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	require.Equal(t, "m1", payload.Model)
	require.Equal(t, 100000, payload.MaxContextTokens)

	// An unselected or unavailable model falls back to the base agent.
	w = doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+`/api/config?context=%7B%22model%22%3A%22nope%22%7D`, "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var fallback struct {
		Model string `json:"model"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fallback))
	require.Empty(t, fallback.Model)
}

func TestChatModelSwitchSharesStoreAndKey(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{1: {
		testKey(11, 1, "sk-key-one-11111111111111111111", 10, "gatex-public"),
		testKey(12, 1, "sk-key-two-22222222222222222222", 11, "gatex-public-sub"),
	}}
	_, engine, _ := newTestService(t, gw, nil, keys, nil)

	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-1", "m1", 11, "hello ops first"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "OK")
	first := gw.Last()
	require.Equal(t, "m1", first.Model)
	require.Equal(t, "Bearer sk-key-one-11111111111111111111", first.Auth)

	// Same session, another model and key: the transcript must carry over from the
	// shared store, and the gateway call must use the new model and key.
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-1", "m2", 12, "hello ops second"))
	require.Equal(t, http.StatusOK, w.Code)
	second := gw.Last()
	require.Equal(t, "m2", second.Model)
	require.Equal(t, "Bearer sk-key-two-22222222222222222222", second.Auth)
	require.Contains(t, second.Body, "hello ops first", "shared store keeps the earlier turn")
	require.Contains(t, second.Body, "hello ops second")

	// Header override wins over pageContext.
	payload := chatPayload("sess-2", "m1", 11, "header override")
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", payload)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "m1", gw.Last().Model)

	// The base agent still lists sessions for the actor.
	w = doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/sessions", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "sess-1")
}

func TestCrossUserKeyAndUnusableModelRejected(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{
		1: {testKey(11, 1, "sk-user1-1111111111111111111111", 10, "gatex-public")},
		6: {testKey(61, 6, "sk-user6-6666666666666666666666", 10, "gatex-public")},
	}
	_, engine, _ := newTestService(t, gw, nil, keys, nil)

	// User 6 asks for user 1's key id: IDOR must fail closed and never reach the gateway.
	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2",
		chatPayload("sess-idor", "m1", 11, "steal"))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Empty(t, gw.Calls())

	// Unknown or unauthorized model.
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-badmodel", "does-not-exist", 0, "hi"))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Empty(t, gw.Calls())

	// Model unavailable in the catalog.
	models := chatModels()
	models[0].Available = false
	gw2 := &fakeGateway{}
	_, engine2, _ := newTestService(t, gw2, models, keys, nil)
	w = doJSON(t, engine2, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-unavailable", "m1", 0, "hi"))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Empty(t, gw2.Calls())
}

func pendingInterruptOf(t *testing.T, engine *gin.Engine, sessionID string) (checkpointID string, interruptID string) {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/sessions/"+sessionID, "jwt-platform", nil)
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
	require.Equal(t, "write_file", payload.PendingInterrupt.Requests[0].ToolName)
	return payload.PendingInterrupt.CheckpointID, payload.PendingInterrupt.Requests[0].InterruptID
}

func resumePayload(sessionID, checkpointID, interruptID string) map[string]any {
	return map[string]any{
		"sessionId":    sessionID,
		"checkpointId": checkpointID,
		"decisions": map[string]any{
			interruptID: map[string]any{"approved": true, "comment": "approved by test admin"},
		},
	}
}

func TestHITLResumeRestoresModelFromCheckpointMeta(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{1: {
		testKey(11, 1, "sk-key-one-11111111111111111111", 10, "gatex-public"),
		testKey(12, 1, "sk-key-two-22222222222222222222", 11, "gatex-public-sub"),
	}}
	_, engine, wsDir := newTestService(t, gw, nil, keys, func(c *opsagent.Config) {
		c.ApprovalMode = string(agentkit.ApprovalModeStrict)
	})

	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-hitl-meta", "m1", 11, "write note.txt"))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "data-interrupt")
	notePath := filepath.Join(wsDir, "note.txt")
	_, statErr := os.Stat(notePath)
	require.True(t, os.IsNotExist(statErr), "write_file must wait for HITL confirmation")

	checkpointID, interruptID := pendingInterruptOf(t, engine, "sess-hitl-meta")

	// No model header and a fresh service memory would have no model; the resume
	// must recover m1 from the shared checkpoint meta pageContext.
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat/resume", "jwt-platform",
		resumePayload("sess-hitl-meta", checkpointID, interruptID))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Write completed cleanly.")
	require.Equal(t, "m1", gw.Last().Model)
	require.Equal(t, "Bearer sk-key-one-11111111111111111111", gw.Last().Auth)
	written, err := os.ReadFile(notePath)
	require.NoError(t, err)
	require.Equal(t, "written after approval\n", string(written))
}

func TestHITLResumeAcrossModels(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{1: {
		testKey(11, 1, "sk-key-one-11111111111111111111", 10, "gatex-public"),
		testKey(12, 1, "sk-key-two-22222222222222222222", 11, "gatex-public-sub"),
	}}
	_, engine, _ := newTestService(t, gw, nil, keys, func(c *opsagent.Config) {
		c.ApprovalMode = string(agentkit.ApprovalModeStrict)
	})

	w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-hitl-cross", "m1", 11, "write note.txt"))
	require.Equal(t, http.StatusOK, w.Code)
	checkpointID, interruptID := pendingInterruptOf(t, engine, "sess-hitl-cross")

	req := httptest.NewRequest(http.MethodPost, opsagent.MountPrefix+"/api/chat/resume",
		bytes.NewReader(mustJSON(t, resumePayload("sess-hitl-cross", checkpointID, interruptID))))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-platform")
	req.Header.Set(opsagent.HeaderModel, "m2")
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Write completed cleanly.")
	require.Equal(t, "m2", gw.Last().Model, "resume runs on the explicitly selected model")
}

// Resume selection priority: header > pageContext > checkpoint meta > session memory.
func TestHITLResumeSelectionPriority(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{1: {
		testKey(11, 1, "sk-key-one-11111111111111111111", 10, "gatex-public"),
		testKey(12, 1, "sk-key-two-22222222222222222222", 11, "gatex-public-sub"),
	}}
	_, engine, _ := newTestService(t, gw, nil, keys, func(c *opsagent.Config) {
		c.ApprovalMode = string(agentkit.ApprovalModeStrict)
	})

	resumeWith := func(sessionID, checkpointID, interruptID string, pageContext map[string]any, headerModel string) *httptest.ResponseRecorder {
		t.Helper()
		payload := resumePayload(sessionID, checkpointID, interruptID)
		if pageContext != nil {
			payload["pageContext"] = pageContext
		}
		req := httptest.NewRequest(http.MethodPost, opsagent.MountPrefix+"/api/chat/resume", bytes.NewReader(mustJSON(t, payload)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer jwt-platform")
		if headerModel != "" {
			req.Header.Set(opsagent.HeaderModel, headerModel)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	// The checkpoint was written by m1 with key 11; pageContext names m2 with key 12,
	// which must win over both the checkpoint meta and the session memory.
	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-priority-a", "m1", 11, "write note.txt")).Code)
	checkpointID, interruptID := pendingInterruptOf(t, engine, "sess-priority-a")
	w := resumeWith("sess-priority-a", checkpointID, interruptID, map[string]any{"model": "m2", "api_key_id": 12}, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "Write completed cleanly.")
	require.Equal(t, "m2", gw.Last().Model)
	require.Equal(t, "Bearer sk-key-two-22222222222222222222", gw.Last().Auth)

	// An explicit header still wins over pageContext.
	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-priority-b", "m1", 11, "write note.txt")).Code)
	checkpointID, interruptID = pendingInterruptOf(t, engine, "sess-priority-b")
	w = resumeWith("sess-priority-b", checkpointID, interruptID, map[string]any{"model": "m2", "api_key_id": 12}, "m1")
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "m1", gw.Last().Model)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

func TestInProcessStreamingPassesThroughAndCancelStops(t *testing.T) {
	released := make(chan struct{})
	gatewayDone := make(chan error, 1)
	gw := &fakeGateway{handler: func(c *gin.Context, _ gatewayCall) {
		w := c.Writer
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunk, _ := json.Marshal(map[string]any{
			"id": "turn", "object": "chat.completion.chunk", "created": 1, "model": "m",
			"choices": []map[string]any{{"index": 0, "finish_reason": "", "delta": map[string]any{"role": "assistant", "content": "hello-chunk"}}},
		})
		_, _ = w.Write([]byte("data: " + string(chunk) + "\n\n"))
		w.Flush()
		select {
		case <-released:
			gatewayDone <- nil
		case <-c.Request.Context().Done():
			gatewayDone <- c.Request.Context().Err()
		}
	}}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)

	srv := httptest.NewServer(engine)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+opsagent.MountPrefix+"/api/chat",
		bytes.NewReader(mustJSON(t, chatPayload("sess-stream", "m1", 0, "stream please"))))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-platform")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The first streamed content must arrive while the gateway is still blocked,
	// proving the SSE bytes are passed through instead of buffered.
	reader := bufio.NewReader(resp.Body)
	gotFirst := make(chan bool, 1)
	go func() {
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				gotFirst <- false
				return
			}
			if strings.Contains(line, "hello-chunk") {
				gotFirst <- true
				return
			}
		}
	}()
	select {
	case ok := <-gotFirst:
		require.True(t, ok, "expected the first streamed chunk before the gateway finished")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the first streamed chunk")
	}

	// Cancelling the client must unwind the in-process gateway goroutine.
	cancel()
	select {
	case err := <-gatewayDone:
		require.Error(t, err, "gateway handler must observe the client cancellation")
	case <-time.After(5 * time.Second):
		t.Fatal("gateway goroutine leaked after client cancel")
	}
}

func TestConcurrentAdminsNoCrossTalk(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{
		1: {testKey(11, 1, "sk-user1-1111111111111111111111", 10, "gatex-public")},
		6: {testKey(61, 6, "sk-user6-6666666666666666666666", 10, "gatex-public")},
	}
	_, engine, _ := newTestService(t, gw, nil, keys, func(c *opsagent.Config) {
		c.RateLimitPerMinute = 10000
		c.MaxConcurrentRunsPerActor = 128
	})

	const perAdmin = 8
	var wg sync.WaitGroup
	errs := make(chan error, perAdmin*2)
	run := func(token, sessionPrefix, model string, keyID int64, key string) {
		defer wg.Done()
		w := doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", token,
			chatPayload(sessionPrefix, model, keyID, "hi "+sessionPrefix))
		if w.Code != http.StatusOK {
			errs <- fmt.Errorf("%s model %s: status %d body %s", sessionPrefix, model, w.Code, w.Body.String())
			return
		}
	}
	for i := 0; i < perAdmin; i++ {
		wg.Add(2)
		go run("jwt-platform", fmt.Sprintf("sess-a-%d", i), "m1", 11, "sk-user1-1111111111111111111111")
		go run("jwt-platform-2", fmt.Sprintf("sess-b-%d", i), "m2", 61, "sk-user6-6666666666666666666666")
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	calls := gw.Calls()
	require.Len(t, calls, perAdmin*2)
	for _, call := range calls {
		switch call.Model {
		case "m1":
			require.Equal(t, "Bearer sk-user1-1111111111111111111111", call.Auth, "m1 must only use admin 1's key")
		case "m2":
			require.Equal(t, "Bearer sk-user6-6666666666666666666666", call.Auth, "m2 must only use admin 2's key")
		default:
			t.Fatalf("unexpected model routed: %q", call.Model)
		}
	}
}

// A gateway that keeps writing must still unblock when the client disappears:
// the transport closes both pipe ends on cancellation.
func TestCancelUnblocksBlockedGatewayWriter(t *testing.T) {
	handlerDone := make(chan struct{})
	gw := &fakeGateway{handler: func(c *gin.Context, _ gatewayCall) {
		defer close(handlerDone)
		w := c.Writer
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		payload := []byte("data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m\",\"choices\":[{\"index\":0,\"finish_reason\":\"\",\"delta\":{\"role\":\"assistant\",\"content\":\"chunk\"}}]}\n\n")
		for {
			if _, err := w.Write(payload); err != nil {
				return
			}
			w.Flush()
		}
	}}
	_, engine, _ := newTestService(t, gw, nil, nil, nil)

	srv := httptest.NewServer(engine)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+opsagent.MountPrefix+"/api/chat",
		bytes.NewReader(mustJSON(t, chatPayload("sess-writer", "m1", 0, "stream"))))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-platform")

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	for i := 0; i < 3; i++ {
		_, err := reader.ReadString('\n')
		require.NoError(t, err)
	}

	cancel()
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway writer leaked after client cancel: pipe not closed")
	}
}

// The remembered (model, key) choice is per actor: a client-supplied session id
// must not let one administrator overwrite another's memory.
func TestSessionChoiceMemoryIsActorScoped(t *testing.T) {
	gw := &fakeGateway{}
	keys := map[int64][]service.APIKey{
		1: {testKey(11, 1, "sk-user1-1111111111111111111111", 10, "gatex-public")},
		6: {testKey(61, 6, "sk-user6-6666666666666666666666", 10, "gatex-public")},
	}
	_, engine, _ := newTestService(t, gw, nil, keys, nil)

	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-shared", "m1", 11, "first")).Code)
	// Another administrator naming that session id must not overwrite it (AgentKit
	// refuses the foreign session afterwards, but the memory write happens first).
	require.Equal(t, http.StatusForbidden, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2",
		chatPayload("sess-shared", "m2", 61, "second")).Code)

	// The owner still gets their own model and key.
	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-shared", "", 0, "third")).Code)
	require.Equal(t, "m1", gw.Last().Model)
	require.Equal(t, "Bearer sk-user1-1111111111111111111111", gw.Last().Auth)

	// And the second administrator keeps theirs on their own session.
	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2",
		chatPayload("sess-own", "m2", 61, "fourth")).Code)
	require.Equal(t, http.StatusOK, doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2",
		chatPayload("sess-own", "", 0, "fifth")).Code)
	require.Equal(t, "m2", gw.Last().Model)
	require.Equal(t, "Bearer sk-user6-6666666666666666666666", gw.Last().Auth)
}

// A key with an IP whitelist cannot pass the gateway from inside the process, so
// it must never be offered or accepted.
func TestIPRestrictedKeyIsNotUsable(t *testing.T) {
	gw := &fakeGateway{}
	restricted := testKey(12, 1, "sk-user1-ipwhitelisted-1111111111", 10, "gatex-public")
	restricted.IPWhitelist = []string{"10.0.0.0/8"}
	blacklisted := testKey(13, 1, "sk-user1-ipblacklisted-1111111111", 10, "gatex-public")
	blacklisted.IPBlacklist = []string{"10.0.0.1/32"}
	keys := map[int64][]service.APIKey{1: {restricted, blacklisted}}
	_, engine, _ := newTestService(t, gw, nil, keys, nil)

	w := doJSON(t, engine, http.MethodGet, opsagent.MountPrefix+"/api/options", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, w.Code)
	var resp opsagent.OptionsResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Empty(t, resp.Keys)
	require.Nil(t, resp.DefaultKeyID)

	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-ip", "m1", 12, "hi"))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Empty(t, gw.Calls())

	// A blacklist-only key is denied just the same: the in-process request has no IP.
	w = doJSON(t, engine, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform",
		chatPayload("sess-ip2", "m1", 13, "hi"))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Empty(t, gw.Calls())
}

func urlQueryEscape(v string) string { return url.QueryEscape(v) }
