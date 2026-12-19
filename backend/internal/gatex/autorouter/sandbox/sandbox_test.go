//go:build unit

package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestLoadConfigDefaults(t *testing.T) {
	cfg := LoadConfig(nil)
	require.False(t, cfg.Enabled, "the sandbox is off by default")
	require.Equal(t, DefaultMaxSteps, cfg.MaxSteps)
	require.Equal(t, DefaultToolTimeout, cfg.ToolTimeout)
	require.Equal(t, DefaultRateLimitPerMinute, cfg.RateLimitPerMinute)
	require.EqualValues(t, DefaultMaxBodyBytes, cfg.MaxBodyBytes)
	require.NoError(t, cfg.Validate(), "a disabled configuration always validates")
}

func TestLoadConfig(t *testing.T) {
	v := viper.New()
	v.Set(KeyEnabled, true)
	v.Set(KeyLLMBaseURL, "https://llm.example.com/v1")
	v.Set(KeyLLMAPIKey, "sk-secret")
	v.Set(KeyLLMModel, "gpt-4o-mini")
	v.Set(KeyMaxSteps, 6)
	v.Set(KeyToolTimeout, "3s")
	v.Set(KeyRateLimitPerMinute, 9)
	v.Set(KeyMaxBodyBytes, 1024)
	cfg := LoadConfig(v)
	require.True(t, cfg.Enabled)
	require.Equal(t, "https://llm.example.com/v1", cfg.LLM.BaseURL)
	require.Equal(t, "sk-secret", cfg.LLM.APIKey)
	require.Equal(t, "gpt-4o-mini", cfg.LLM.Model)
	require.Equal(t, 6, cfg.MaxSteps)
	require.Equal(t, 3*time.Second, cfg.ToolTimeout)
	require.Equal(t, 9, cfg.RateLimitPerMinute)
	require.EqualValues(t, 1024, cfg.MaxBodyBytes)
	require.NoError(t, cfg.Validate())
}

func TestConfigValidate(t *testing.T) {
	on := DefaultConfig()
	on.Enabled = true
	require.ErrorIs(t, on.Validate(), ErrNoLLM, "enabled without a model channel is not usable")

	on.LLM.BaseURL = "https://llm.example.com/v1"
	on.LLM.Model = "m"
	require.NoError(t, on.Validate())

	bad := on
	bad.MaxSteps = 0
	require.ErrorContains(t, bad.Validate(), "max_steps")
}

func TestNewDisabledStates(t *testing.T) {
	svc, err := New(DefaultConfig(), Deps{})
	require.NoError(t, err)
	require.NotNil(t, svc)
	require.False(t, svc.Enabled())
	require.Equal(t, Status{Enabled: false, Reason: ReasonDisabled}, svc.Status())

	on := DefaultConfig()
	on.Enabled = true
	svc, err = New(on, Deps{})
	require.NoError(t, err)
	require.False(t, svc.Enabled())
	require.Equal(t, ReasonNoLLM, svc.Status().Reason)

	var nilSvc *Service
	require.Equal(t, Status{Enabled: false, Reason: ReasonDisabled}, nilSvc.Status())
	require.False(t, nilSvc.Enabled())
	require.NoError(t, nilSvc.Close())
}

func TestDisabledRouteAnswers503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, err := New(DefaultConfig(), Deps{})
	require.NoError(t, err)
	r := gin.New()
	svc.RegisterRoutes(r)
	for _, path := range []string{MountPrefix, MountPrefix + "/api/health", MountPrefix + "/embed.js"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusServiceUnavailable, w.Code, path)
		require.Contains(t, w.Body.String(), "disabled")
		require.Contains(t, w.Body.String(), ReasonDisabled)
	}
}

func enabledConfig() Config {
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.LLM.BaseURL = "https://llm.example.com/v1"
	cfg.LLM.Model = "gpt-4o-mini"
	return cfg
}

func TestEnabledServiceConfigExposesOnlyThreeReadOnlyTools(t *testing.T) {
	gin.SetMode(gin.TestMode)
	user, detail := activeAdmin()
	auth := AuthDeps{
		Tokens:   fakeTokens{claims: &service.JWTClaims{UserID: 5, TokenVersion: 2}},
		Users:    fakeUsers{user: user},
		Platform: fakePlatform{ok: true},
		Scope:    fakeScope{detail: detail},
	}
	svc, err := New(enabledConfig(), Deps{Auth: auth, Runner: &fakeRunner{}, Inspector: fakeInspector{}})
	require.NoError(t, err)
	require.True(t, svc.Enabled())
	defer func() { _ = svc.Close() }()
	r := gin.New()
	svc.RegisterRoutes(r)

	// Unauthenticated config is refused (RequireAuthForConfig).
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, MountPrefix+"/api/config", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)

	// Authenticated: exactly the three read-only tools, no workspace/uploads/skills.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, MountPrefix+"/api/config", nil)
	req.Header.Set("Authorization", "Bearer good-token")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var cfg struct {
		Tools []struct {
			Name     string `json:"name"`
			ReadOnly bool   `json:"readOnly"`
		} `json:"tools"`
		WorkspaceRoot string `json:"workspaceRoot"`
		Skills        []any  `json:"skills"`
		Uploads       struct {
			Enabled bool `json:"enabled"`
		} `json:"uploads"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cfg))
	require.Len(t, cfg.Tools, 3)
	names := make([]string, 0, 3)
	for _, tool := range cfg.Tools {
		names = append(names, tool.Name)
		require.True(t, tool.ReadOnly, tool.Name)
	}
	require.ElementsMatch(t, ToolNames, names)
	require.Empty(t, cfg.WorkspaceRoot)
	require.Empty(t, cfg.Skills)
	require.False(t, cfg.Uploads.Enabled)

	// Health is public and answers ok.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, MountPrefix+"/api/health", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "ok")
}

func TestBodyCap(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, err := New(enabledConfig(), Deps{})
	require.NoError(t, err)
	require.True(t, svc.Enabled())
	defer func() { _ = svc.Close() }()
	svc.maxBytes = 16
	r := gin.New()
	svc.RegisterRoutes(r)

	// Above the cap: 413 before the agent runs.
	big := strings.NewReader(strings.Repeat("x", 64))
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, MountPrefix+"/api/chat", big)
	req.ContentLength = 64
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.Contains(t, w.Body.String(), "body_too_large")
}

func TestBodyCapMiddlewareUnknownLength(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newRouter := func(limit int64, got *string) *gin.Engine {
		r := gin.New()
		r.Use(bodyCapMiddleware(limit))
		r.POST("/x", func(c *gin.Context) {
			buf, _ := io.ReadAll(c.Request.Body)
			*got = string(buf)
			c.Status(http.StatusOK)
		})
		return r
	}

	// An unknown-length body above the cap is refused with 413 (not a silent
	// truncation), and the agent never sees it.
	var got string
	r := newRouter(8, &got)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("y", 32)))
	req.ContentLength = -1
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	require.Empty(t, got)

	// An unknown-length body within the cap reaches the agent intact, with a
	// ContentLength the agent can rely on.
	got = ""
	r = newRouter(64, &got)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader("hello"))
	req.ContentLength = -1
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "hello", got)
}

// --- tools ---

type fakeRunner struct {
	calls  int
	inputs []autorouter.DryRunInput
	err    error
	delay  time.Duration
	result autorouter.DryRunResult
}

func (f *fakeRunner) DryRun(ctx context.Context, in autorouter.DryRunInput) (autorouter.DryRunResult, error) {
	f.calls++
	f.inputs = append(f.inputs, in)
	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return autorouter.DryRunResult{}, ctx.Err()
		case <-time.After(f.delay):
		}
	}
	if f.err != nil {
		return autorouter.DryRunResult{}, f.err
	}
	res := f.result
	if res.Steps.Step3.SelectedModel == "" {
		res.Steps.Step3.SelectedModel = "balanced-1"
	}
	if res.Steps.Step3.Tier == "" {
		res.Steps.Step3.Tier = autorouter.TierBalanced
	}
	if res.Steps.Step1.Path == "" {
		res.Steps.Step1.Path = "heuristic"
	}
	return res, nil
}

type fakeInspector struct {
	grants GroupGrants
	err    error
}

func (f fakeInspector) InspectGroup(context.Context, int64) (GroupGrants, error) {
	return f.grants, f.err
}

func toolByName(t *testing.T, ts []agentkit.Tool, name string) agentkit.Tool {
	t.Helper()
	for _, tool := range ts {
		if tool.Name() == name {
			return tool
		}
	}
	t.Fatalf("tool %q not registered", name)
	return nil
}

func TestToolsAreReadOnlyAndWhitelisted(t *testing.T) {
	ts := tools(&fakeRunner{}, fakeInspector{})
	require.Len(t, ts, 3)
	names := make([]string, 0, 3)
	for _, tool := range ts {
		names = append(names, tool.Name())
		require.True(t, tool.ReadOnly(), tool.Name())
		require.NotNil(t, tool.ParametersSchema(), tool.Name())
	}
	require.ElementsMatch(t, ToolNames, names)

	actor := agentkit.Actor{ID: "gatex:user:1", Roles: []string{RolePlatformAdmin}}
	for _, tool := range ts {
		require.True(t, requireReadOnlyTool(context.Background(), actor, tool), tool.Name())
	}
	// A non-platform-admin sees nothing.
	other := agentkit.Actor{ID: "gatex:user:2", Roles: []string{RoleAdmin}}
	require.False(t, requireReadOnlyTool(context.Background(), other, ts[0]))
	require.False(t, requireReadOnlyTool(context.Background(), actor, nil))
	// An unlisted tool is filtered even if it were registered.
	extra := agentkit.NewFuncTool("load_skill", "x", nil, nil)
	require.False(t, requireReadOnlyTool(context.Background(), actor, extra))
}

func TestDryRunRouteTool(t *testing.T) {
	runner := &fakeRunner{}
	tool := dryRunRouteTool(runner)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"model":"auto","group_id":7,"endpoint":"chat","prompt":"hi","user_id":42,"has_tools":true}`))
	require.NoError(t, err)
	require.NotEmpty(t, out)
	require.Equal(t, 1, runner.calls)
	require.Equal(t, "auto", runner.inputs[0].Model)
	require.Equal(t, int64(7), runner.inputs[0].GroupID)
	require.Equal(t, int64(42), runner.inputs[0].UserID)
	require.True(t, runner.inputs[0].HasTools)
	require.Equal(t, "hi", runner.inputs[0].Prompt)

	// No runner: a plain error, never a panic.
	_, err = dryRunRouteTool(nil).Execute(context.Background(), json.RawMessage(`{}`))
	require.Error(t, err)
}

func TestBatchDryRunTool(t *testing.T) {
	runner := &fakeRunner{result: autorouter.DryRunResult{Steps: autorouter.DryRunSteps{
		Step2: []autorouter.DryRunCandidate{{Code: "eco-1", Allowed: false, Reason: autorouter.ReasonNotInAllowlist}},
	}}}
	tool := batchDryRunTool(runner)
	body, err := json.Marshal(batchDryRunArgs{Items: []batchDryRunItem{
		{Model: "auto", GroupID: 7, Endpoint: "chat", Prompt: "a"},
		{Model: "auto:eco", GroupID: 7, Endpoint: "messages", Prompt: "b"},
	}})
	require.NoError(t, err)
	out, err := tool.Execute(context.Background(), body)
	require.NoError(t, err)
	require.Equal(t, 2, runner.calls)
	var res batchDryRunResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	require.Equal(t, 2, res.Total)
	require.Equal(t, 2, res.Completed)
	require.Equal(t, 2, res.Tiers["balanced"])
	require.Len(t, res.Results, 2)
	require.Equal(t, []string{"eco-1:not_in_allowlist"}, res.Results[0].Rejected)
}

func TestBatchDryRunLimits(t *testing.T) {
	runner := &fakeRunner{}
	tool := batchDryRunTool(runner)

	_, err := tool.Execute(context.Background(), json.RawMessage(`{"items":[]}`))
	require.ErrorContains(t, err, "must not be empty")

	many := make([]batchDryRunItem, BatchMaxItems+1)
	for i := range many {
		many[i] = batchDryRunItem{Model: "auto", GroupID: 7, Endpoint: "chat"}
	}
	body, err := json.Marshal(batchDryRunArgs{Items: many})
	require.NoError(t, err)
	_, err = tool.Execute(context.Background(), body)
	require.ErrorContains(t, err, "must not exceed")

	big := []batchDryRunItem{{Model: "auto", GroupID: 7, Endpoint: "chat", Prompt: strings.Repeat("p", BatchMaxPromptBytes+1)}}
	body, err = json.Marshal(batchDryRunArgs{Items: big})
	require.NoError(t, err)
	_, err = tool.Execute(context.Background(), body)
	require.ErrorContains(t, err, "total prompt")
	require.Zero(t, runner.calls, "limits are checked before any simulation")
}

func TestBatchPerItemTimeout(t *testing.T) {
	runner := &fakeRunner{delay: 2 * time.Second}
	res, err := runBatch(context.Background(), runner, []batchDryRunItem{{Model: "auto", GroupID: 7, Endpoint: "chat"}})
	require.NoError(t, err)
	require.Equal(t, 1, res.Errors)
	require.True(t, res.Results[0].TimedOut)
	require.Zero(t, res.Completed)
}

func TestBatchOverallTimeout(t *testing.T) {
	runner := &fakeRunner{delay: 400 * time.Millisecond}
	items := make([]batchDryRunItem, 20)
	for i := range items {
		items[i] = batchDryRunItem{Model: "auto", GroupID: 7, Endpoint: "chat"}
	}
	start := time.Now()
	res, err := runBatch(context.Background(), runner, items)
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Less(t, elapsed, BatchOverallTimeout+2*time.Second, "the batch is bounded")
	require.Equal(t, 20, res.Total)
	require.Greater(t, res.Errors, 0, "the cases past the deadline are reported as timed out")
}

func TestBatchOutputTruncation(t *testing.T) {
	runner := &fakeRunner{result: autorouter.DryRunResult{Steps: autorouter.DryRunSteps{
		Step2: []autorouter.DryRunCandidate{
			{Code: strings.Repeat("m", 500), Allowed: false, Reason: autorouter.ReasonNotInAllowlist},
			{Code: strings.Repeat("n", 500), Allowed: false, Reason: autorouter.ReasonEndpointIncompatible},
		},
	}}}
	items := make([]batchDryRunItem, BatchMaxItems)
	for i := range items {
		items[i] = batchDryRunItem{Model: "auto", GroupID: 7, Endpoint: "chat", Prompt: strings.Repeat("p", 200)}
	}
	res, err := runBatch(context.Background(), runner, items)
	require.NoError(t, err)
	raw, err := json.Marshal(res)
	require.NoError(t, err)
	require.LessOrEqual(t, len(raw), BatchMaxOutputBytes, "the encoded answer stays within the cap")
	require.True(t, res.Truncated)
}

func TestInspectGroupGrantsTool(t *testing.T) {
	insp := fakeInspector{grants: GroupGrants{GroupID: 7, Name: "g", Platform: "openai", PublicGroup: true,
		AllowMessagesDispatch: true, AllowlistEnabled: true, AllowlistCount: 2, Allowlist: []string{"a", "b"}}}
	tool := inspectGroupGrantsTool(insp)
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"group_id":7}`))
	require.NoError(t, err)
	var got GroupGrants
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.True(t, got.PublicGroup)
	require.True(t, got.AllowMessagesDispatch)
	require.Equal(t, []string{"a", "b"}, got.Allowlist)
	require.False(t, got.Truncated)

	_, err = tool.Execute(context.Background(), json.RawMessage(`{"group_id":0}`))
	require.ErrorContains(t, err, "group_id")

	_, err = inspectGroupGrantsTool(nil).Execute(context.Background(), json.RawMessage(`{"group_id":1}`))
	require.Error(t, err)

	errInsp := inspectGroupGrantsTool(fakeInspector{err: errors.New("boom")})
	_, err = errInsp.Execute(context.Background(), json.RawMessage(`{"group_id":1}`))
	require.ErrorContains(t, err, "boom")
}

func TestInspectGroupGrantsTruncatesAllowlist(t *testing.T) {
	long := make([]string, inspectGroupListOutput+5)
	for i := range long {
		long[i] = "code"
	}
	tool := inspectGroupGrantsTool(fakeInspector{grants: GroupGrants{GroupID: 1, Allowlist: long}})
	out, err := tool.Execute(context.Background(), json.RawMessage(`{"group_id":1}`))
	require.NoError(t, err)
	var got GroupGrants
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	require.Len(t, got.Allowlist, inspectGroupListOutput)
	require.True(t, got.Truncated)
}

// --- prompt ---

func TestPromptProviderIsCompact(t *testing.T) {
	provider := promptProvider()
	big := strings.Repeat("z", 40000)
	prompt, err := provider.SystemPrompt(context.Background(), agentkit.Actor{ID: "gatex:user:1", Name: "Admin"},
		agentkit.PageContext{"draft_config": big, "page": "auto-router", "count": float64(3)})
	require.NoError(t, err)
	require.Contains(t, prompt, "dry_run_route")
	require.Contains(t, prompt, "batch_dry_run")
	require.Contains(t, prompt, "inspect_group_grants")
	require.Contains(t, prompt, "只能引用只读工具实际返回的入口名与模型名")
	require.Contains(t, prompt, "严禁编造配置中不存在的入口")
	require.Contains(t, prompt, "Admin")
	require.NotContains(t, prompt, big, "the raw draft never reaches the prompt")
	require.NotContains(t, prompt, big[:201], "the draft is clipped to a short summary")
	require.Less(t, len(prompt), 4<<10)
}

func TestPageContextSummary(t *testing.T) {
	require.Empty(t, pageContextSummary(nil))
	require.Empty(t, pageContextSummary(agentkit.PageContext{}))

	s := pageContextSummary(agentkit.PageContext{"k": "v", "n": float64(2)})
	require.Contains(t, s, `"k":"v"`)
	require.Contains(t, s, `"n":2`)

	// A long string is clipped.
	s = pageContextSummary(agentkit.PageContext{"s": strings.Repeat("a", 500)})
	require.Less(t, len(s), 400)

	// A structured value is reduced to its size.
	s = pageContextSummary(agentkit.PageContext{"draft": map[string]any{"a": 1}})
	require.Contains(t, s, "items")
	require.NotContains(t, s, `"a"`)
}

// --- auth ---

type fakeTokens struct {
	claims *service.JWTClaims
	err    error
}

func (f fakeTokens) ValidateToken(string) (*service.JWTClaims, error) { return f.claims, f.err }

type fakeUsers struct {
	user *service.User
	err  error
}

func (f fakeUsers) GetByID(context.Context, int64) (*service.User, error) { return f.user, f.err }

type fakePlatform struct {
	ok  bool
	err error
}

func (f fakePlatform) IsPlatformAdminRow(context.Context, *service.User) (bool, error) {
	return f.ok, f.err
}

type fakeScope struct {
	detail *domain.MemberDetail
	err    error
}

func (f fakeScope) GetActiveScopeByNativeUserID(context.Context, int64) (*domain.MemberDetail, error) {
	return f.detail, f.err
}

func activeAdmin() (*service.User, *domain.MemberDetail) {
	user := &service.User{ID: 5, Email: "admin@example.com", Username: "admin", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 2}
	detail := &domain.MemberDetail{Status: domain.StatusActive}
	detail.User.Status = domain.StatusActive
	detail.User.DisplayName = "Admin"
	detail.GatexUserID = 11
	return user, detail
}

func TestActorResolverFailClosed(t *testing.T) {
	user, detail := activeAdmin()
	good := AuthDeps{
		Tokens:   fakeTokens{claims: &service.JWTClaims{UserID: 5, TokenVersion: 2}},
		Users:    fakeUsers{user: user},
		Platform: fakePlatform{ok: true},
		Scope:    fakeScope{detail: detail},
	}
	req := func(auth string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		return r
	}

	actor, err := NewActorResolver(good)(context.Background(), req("Bearer good-token"))
	require.NoError(t, err)
	require.Equal(t, "gatex:user:5", actor.ID)
	require.Contains(t, actor.Roles, RolePlatformAdmin)
	require.Equal(t, "Admin", actor.Name)

	cases := []struct {
		name string
		deps AuthDeps
		req  *http.Request
	}{
		{"no request", good, nil},
		{"missing deps", AuthDeps{}, req("Bearer t")},
		{"no header", good, req("")},
		{"wrong scheme", good, req("Basic x")},
		{"gatex session token", good, req("Bearer " + "gxs_abc")},
		{"invalid token", AuthDeps{Tokens: fakeTokens{err: errors.New("bad")}, Users: good.Users, Platform: good.Platform, Scope: good.Scope}, req("Bearer t")},
		{"user not found", AuthDeps{Tokens: good.Tokens, Users: fakeUsers{err: service.ErrUserNotFound}, Platform: good.Platform, Scope: good.Scope}, req("Bearer t")},
		{"token version mismatch", AuthDeps{Tokens: fakeTokens{claims: &service.JWTClaims{UserID: 5, TokenVersion: 1}}, Users: good.Users, Platform: good.Platform, Scope: good.Scope}, req("Bearer t")},
		{"inactive user", AuthDeps{Tokens: good.Tokens, Users: fakeUsers{user: &service.User{ID: 5, Role: service.RoleAdmin, Status: service.StatusDisabled}}, Platform: good.Platform, Scope: good.Scope}, req("Bearer t")},
		{"not admin role", AuthDeps{Tokens: good.Tokens, Users: fakeUsers{user: &service.User{ID: 5, Role: "user", Status: service.StatusActive, TokenVersion: 2}}, Platform: good.Platform, Scope: good.Scope}, req("Bearer t")},
		{"not platform admin", AuthDeps{Tokens: good.Tokens, Users: good.Users, Platform: fakePlatform{ok: false}, Scope: good.Scope}, req("Bearer t")},
		{"no active scope", AuthDeps{Tokens: good.Tokens, Users: good.Users, Platform: good.Platform, Scope: fakeScope{err: domain.ErrNotFound}}, req("Bearer t")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewActorResolver(tc.deps)(context.Background(), tc.req)
			require.Error(t, err)
			require.True(t, errors.Is(err, agentkit.ErrUnauthenticated) || errors.Is(err, agentkit.ErrForbidden), "got %v", err)
		})
	}
}

func TestActorResolverForbiddenVsUnauthenticated(t *testing.T) {
	user, detail := activeAdmin()
	notAdmin := AuthDeps{
		Tokens:   fakeTokens{claims: &service.JWTClaims{UserID: 5, TokenVersion: 2}},
		Users:    fakeUsers{user: &service.User{ID: 5, Role: "user", Status: service.StatusActive, TokenVersion: 2}},
		Platform: fakePlatform{ok: true},
		Scope:    fakeScope{detail: detail},
	}
	_, err := NewActorResolver(notAdmin)(context.Background(), bearerReq("t"))
	require.ErrorIs(t, err, agentkit.ErrForbidden)

	noScope := AuthDeps{
		Tokens:   fakeTokens{claims: &service.JWTClaims{UserID: 5, TokenVersion: 2}},
		Users:    fakeUsers{user: user},
		Platform: fakePlatform{ok: true},
		Scope:    fakeScope{err: domain.ErrNotFound},
	}
	_, err = NewActorResolver(noScope)(context.Background(), bearerReq("t"))
	require.ErrorIs(t, err, agentkit.ErrForbidden)
}

func bearerReq(token string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}
