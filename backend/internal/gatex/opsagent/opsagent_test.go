//go:build unit

package opsagent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func init() {
	gin.SetMode(gin.TestMode)
}

/* ---------------- fakes & mocks ---------------- */

type fakeTokenValidator struct {
	claims map[string]*service.JWTClaims
	err    error
}

func (f *fakeTokenValidator) ValidateToken(tok string) (*service.JWTClaims, error) {
	if f.err != nil {
		return nil, f.err
	}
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

type fakePlatformChecker struct {
	genuine map[int64]bool
}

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
		Tokens: &fakeTokenValidator{
			claims: map[string]*service.JWTClaims{
				"jwt-platform": {UserID: 1, Role: service.RoleAdmin, TokenVersion: 10},
				"jwt-stale":    {UserID: 1, Role: service.RoleAdmin, TokenVersion: 9},
				"jwt-inactive": {UserID: 2, Role: service.RoleAdmin, TokenVersion: 1},
				"jwt-unmapped": {UserID: 3, Role: service.RoleAdmin, TokenVersion: 1},
				"jwt-member":   {UserID: 4, Role: service.RoleUser, TokenVersion: 1},
				"jwt-noscope":  {UserID: 5, Role: service.RoleAdmin, TokenVersion: 1},
			},
		},
		Users: &fakeUsers{
			users: map[int64]*service.User{
				1: {ID: 1, Email: "ops@gatex.local", Username: "OpsRoot", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 10},
				2: {ID: 2, Email: "disabled@gatex.local", Role: service.RoleAdmin, Status: service.StatusDisabled, TokenVersion: 1},
				3: {ID: 3, Email: "promoted@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
				4: {ID: 4, Email: "member@gatex.local", Role: service.RoleUser, Status: service.StatusActive, TokenVersion: 1},
				5: {ID: 5, Email: "noscope@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
			},
		},
		Platform: &fakePlatformChecker{
			genuine: map[int64]bool{1: true, 2: true, 5: true},
		},
		Scope: &fakeScopeLookup{
			scopes: map[int64]*domain.MemberDetail{
				1: {
					Member: domain.Member{ID: 10, GatexUserID: 100, NativeUserID: 1, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
					Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
					User:   domain.User{ID: 100, Email: "ops@gatex.local", DisplayName: "Platform Ops", Status: domain.StatusActive},
				},
			},
		},
	}
}

func newTestDeps(t *testing.T, auth opsagent.AuthDeps) opsagent.Deps {
	t.Helper()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	return opsagent.Deps{
		AppConfig: &config.Config{
			RunMode:  "standard",
			Timezone: "Asia/Shanghai",
			Server:   config.ServerConfig{Mode: "debug"},
			Database: config.DatabaseConfig{Host: "127.0.0.1", Port: 5432, DBName: "gatex_dev", SSLMode: "disable"},
			Redis:    config.RedisConfig{Host: "127.0.0.1", Port: 6379, DB: 3},
			Ops:      config.OpsConfig{Enabled: true},
		},
		Auth:              auth,
		Now:               func() time.Time { return now },
		RequestLogEnabled: func() bool { return false },
	}
}

type fakeToolCallSpec struct {
	id   string
	name string
	args string
}

func newFakeBuiltinsLLMServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)

		var lastUser string
		hasToolMsg := false
		allText := string(body)
		for _, m := range req.Messages {
			if m.Role == "tool" {
				hasToolMsg = true
			}
			if m.Role == "user" {
				if s, ok := m.Content.(string); ok {
					lastUser = s
				}
			}
		}

		if strings.Contains(lastUser, "write note.txt") {
			if !hasToolMsg {
				writeFakeToolCallsTurn(w, req.Stream, "write_turn", []fakeToolCallSpec{{
					id:   "call_write_1",
					name: "write_file",
					args: `{"path":"note.txt","content":"written after approval\n"}`,
				}}, "")
				return
			}
			writeFakeToolCallsTurn(w, req.Stream, "write_done", nil, "Write completed cleanly.")
			return
		}

		if strings.Contains(lastUser, "read hello.txt") {
			if !hasToolMsg {
				writeFakeToolCallsTurn(w, req.Stream, "read_turn", []fakeToolCallSpec{{
					id:   "call_read_1",
					name: "read_file",
					args: `{"path":"hello.txt"}`,
				}}, "")
				return
			}
			if !strings.Contains(allText, "hello ops world") {
				t.Errorf("expected hello.txt content in tool result sent to LLM, got: %s", allText)
			}
			writeFakeToolCallsTurn(w, req.Stream, "read_done", nil, "Read completed cleanly.")
			return
		}

		writeFakeToolCallsTurn(w, req.Stream, "fallback_turn", nil, "OK")
	}))
}

func writeFakeToolCallsTurn(w http.ResponseWriter, stream bool, id string, calls []fakeToolCallSpec, content string) {
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		msg := map[string]any{"role": "assistant", "content": content}
		finish := "stop"
		if len(calls) > 0 {
			finish = "tool_calls"
			tcs := make([]map[string]any, 0, len(calls))
			for _, tc := range calls {
				tcs = append(tcs, map[string]any{
					"id":   tc.id,
					"type": "function",
					"function": map[string]any{
						"name":      tc.name,
						"arguments": tc.args,
					},
				})
			}
			msg = map[string]any{"role": "assistant", "tool_calls": tcs}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "object": "chat.completion", "created": 1733600000, "model": "mock-model",
			"choices": []map[string]any{{"index": 0, "finish_reason": finish, "message": msg}},
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	var chunk map[string]any
	if len(calls) > 0 {
		tcs := make([]map[string]any, 0, len(calls))
		for i, tc := range calls {
			tcs = append(tcs, map[string]any{
				"index": i,
				"id":    tc.id,
				"type":  "function",
				"function": map[string]any{
					"name":      tc.name,
					"arguments": tc.args,
				},
			})
		}
		chunk = map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": 1733600000, "model": "mock-model",
			"choices": []map[string]any{{
				"index": 0, "finish_reason": "tool_calls",
				"delta": map[string]any{"role": "assistant", "tool_calls": tcs},
			}},
		}
	} else {
		chunk = map[string]any{
			"id": id, "object": "chat.completion.chunk", "created": 1733600000, "model": "mock-model",
			"choices": []map[string]any{{
				"index": 0, "finish_reason": "stop",
				"delta": map[string]any{"role": "assistant", "content": content},
			}},
		}
	}
	raw, _ := json.Marshal(chunk)
	_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	_, _ = w.Write([]byte("data: [DONE]\n\n"))
}

/* ---------------- tests ---------------- */

func TestLoadConfigEnvOverridesAndValidation(t *testing.T) {
	v := viper.New()
	v.Set(opsagent.KeyEnabled, true)
	v.Set(opsagent.KeyLLMBaseURL, "https://yaml.example/v1")
	v.Set(opsagent.KeyLLMAPIKey, "sk-yaml-secret-999")
	v.Set(opsagent.KeyLLMModel, "yaml-model")
	v.Set(opsagent.KeyTablePrefix, "custom_prefix_")

	t.Setenv("GATEX_OPS_AGENT_LLM_MODEL", "deepseek-v4.1-flash-1017")
	t.Setenv("GATEX_OPS_AGENT_LLM_SUPPORTS_REASONING", "true")
	t.Setenv("GATEX_OPS_AGENT_WORKSPACE_DIR", "/tmp/ops-ws")

	cfg := opsagent.LoadConfig(v)
	require.True(t, cfg.Enabled)
	require.Equal(t, "https://yaml.example/v1", cfg.LLM.BaseURL)
	require.Equal(t, "sk-yaml-secret-999", cfg.LLM.APIKey)
	require.Equal(t, "deepseek-v4.1-flash-1017", cfg.LLM.Model)
	require.True(t, cfg.LLM.SupportsReasoning)
	require.Equal(t, "low", cfg.LLM.ReasoningEffort)
	require.Equal(t, "low", cfg.LLM.SummaryReasoningEffort)
	require.Equal(t, "low", cfg.LLM.JudgeReasoningEffort)
	require.Equal(t, "/tmp/ops-ws", cfg.WorkspaceDir)
	require.Equal(t, "custom_prefix_", cfg.TablePrefix)
	require.NoError(t, cfg.Validate())

	bad := cfg
	bad.LLM.BaseURL = "ftp://invalid"
	err := bad.Validate()
	require.Error(t, err)
	require.NotContains(t, err.Error(), cfg.LLM.APIKey)

	badPrefix := cfg
	badPrefix.TablePrefix = "bad-prefix;"
	require.Error(t, badPrefix.Validate())

	badMode := cfg
	badMode.ApprovalMode = "unknown"
	require.Error(t, badMode.Validate())
}

func TestActorResolverAndHTTPAuthorization(t *testing.T) {
	llm := newFakeBuiltinsLLMServer(t)
	defer llm.Close()

	deps := newTestDeps(t, newAuthFixture())
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = true
	cfg.LLM.BaseURL = llm.URL + "/v1"
	cfg.LLM.APIKey = "sk-top-secret-key-xyz"
	cfg.LLM.Model = "mock-model"

	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	defer func() { _ = svc.Close() }()

	router := gin.New()
	svc.RegisterRoutes(router)

	doReq := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// Health & embedded assets
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, opsagent.MountPrefix+"/api/health", "").Code)
	wRedir := doReq(http.MethodGet, opsagent.MountPrefix, "")
	require.Contains(t, []int{http.StatusMovedPermanently, http.StatusFound}, wRedir.Code)
	require.Equal(t, opsagent.MountPrefix+"/", wRedir.Header().Get("Location"))

	wUI := doReq(http.MethodGet, opsagent.MountPrefix+"/", "")
	require.Equal(t, http.StatusOK, wUI.Code)
	require.Equal(t, "SAMEORIGIN", wUI.Header().Get("X-Frame-Options"))
	require.Contains(t, wUI.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'")
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, opsagent.MountPrefix+"/embed.js", "").Code)

	// 401 checks (missing, gxs_ token, unknown JWT, stale token version, disabled user)
	for _, tok := range []string{"", "gxs_session_token", "invalid", "jwt-stale", "jwt-inactive"} {
		require.Equal(t, http.StatusUnauthorized, doReq(http.MethodGet, opsagent.MountPrefix+"/api/config", tok).Code, "token=%q", tok)
		require.Equal(t, http.StatusUnauthorized, doReq(http.MethodGet, opsagent.MountPrefix+"/api/sessions", tok).Code, "token=%q", tok)
	}

	// 403 checks (regular user, unmapped admin, admin without active root scope)
	for _, tok := range []string{"jwt-member", "jwt-unmapped", "jwt-noscope"} {
		require.Equal(t, http.StatusForbidden, doReq(http.MethodGet, opsagent.MountPrefix+"/api/config", tok).Code, "token=%q", tok)
		require.Equal(t, http.StatusForbidden, doReq(http.MethodGet, opsagent.MountPrefix+"/api/sessions", tok).Code, "token=%q", tok)
	}

	// 200 verified platform admin -> standard 14 tools, 0 skills, 8 AgentKit built-in commands
	wCfg := doReq(http.MethodGet, opsagent.MountPrefix+"/api/config", "jwt-platform")
	require.Equal(t, http.StatusOK, wCfg.Code)
	body := wCfg.Body.String()
	require.NotContains(t, body, cfg.LLM.APIKey)

	var parsed struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Skills []struct {
			Name string `json:"name"`
		} `json:"skills"`
		Commands []struct {
			Name string `json:"name"`
		} `json:"commands"`
	}
	require.NoError(t, json.Unmarshal(wCfg.Body.Bytes(), &parsed))

	toolNames := make([]string, 0, len(parsed.Tools))
	for _, item := range parsed.Tools {
		toolNames = append(toolNames, item.Name)
		require.False(t, strings.HasPrefix(item.Name, "gatex_"), "unexpected custom tool %s", item.Name)
		require.NotEqual(t, "load_skill", item.Name)
	}
	require.ElementsMatch(t, []string{
		"read_file",
		"list_dir",
		"find_files",
		"grep_search",
		"stat_file",
		"tail_file",
		"read_image",
		"write_file",
		"edit_file",
		"move_file",
		"delete_file",
		"run_cmd",
		"run_shell",
		"ask_user",
	}, toolNames)

	require.Empty(t, parsed.Skills)

	cmdNames := make([]string, 0, len(parsed.Commands))
	for _, item := range parsed.Commands {
		cmdNames = append(cmdNames, item.Name)
	}
	require.ElementsMatch(t, []string{
		"help",
		"status",
		"new",
		"compact",
		"tools",
		"skills",
		"logs",
		"export",
	}, cmdNames)
}

func TestBuiltinsFSAndHITLResume(t *testing.T) {
	llm := newFakeBuiltinsLLMServer(t)
	defer llm.Close()

	wsDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "hello.txt"), []byte("hello ops world\n"), 0o600))

	deps := newTestDeps(t, newAuthFixture())
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = true
	cfg.WorkspaceDir = wsDir
	cfg.LLM.BaseURL = llm.URL + "/v1"
	cfg.LLM.APIKey = "sk-test-key"
	cfg.LLM.Model = "mock-model"
	cfg.ApprovalMode = string(agentkit.ApprovalModeStrict)

	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	defer func() { _ = svc.Close() }()

	router := gin.New()
	svc.RegisterRoutes(router)

	doJSON := func(method, path, token string, payload any) *httptest.ResponseRecorder {
		var bodyReader io.Reader
		if payload != nil {
			raw, _ := json.Marshal(payload)
			bodyReader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, bodyReader)
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	// Verify AgentKit built-in commands work and removed GateX custom commands are absent.
	require.Equal(t, http.StatusOK, doJSON(http.MethodPost, opsagent.MountPrefix+"/api/commands/help", "jwt-platform", map[string]any{}).Code)
	require.Equal(t, http.StatusOK, doJSON(http.MethodPost, opsagent.MountPrefix+"/api/commands/status", "jwt-platform", map[string]any{}).Code)
	require.Equal(t, http.StatusNotFound, doJSON(http.MethodPost, opsagent.MountPrefix+"/api/commands/ops-health", "jwt-platform", map[string]any{}).Code)

	// Read-only FS tool read_file executes directly without HITL pause.
	wRead := doJSON(http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":           "sess-read-1",
		"approvalMode": "strict",
		"messages": []map[string]any{{
			"id": "m-read", "role": "user",
			"parts": []map[string]any{{"type": "text", "text": "read hello.txt"}},
		}},
	})
	require.Equal(t, http.StatusOK, wRead.Code)
	require.Contains(t, wRead.Body.String(), "Read completed cleanly.")

	// Mutating FS tool write_file interrupts under strict approval mode before writing to disk.
	notePath := filepath.Join(wsDir, "note.txt")
	wWrite := doJSON(http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":           "sess-write-hitl-1",
		"approvalMode": "strict",
		"messages": []map[string]any{{
			"id": "m-write", "role": "user",
			"parts": []map[string]any{{"type": "text", "text": "write note.txt"}},
		}},
	})
	require.Equal(t, http.StatusOK, wWrite.Code)
	_, statErr := os.Stat(notePath)
	require.True(t, os.IsNotExist(statErr), "write_file must wait for HITL confirmation in strict mode")

	wSess := doJSON(http.MethodGet, opsagent.MountPrefix+"/api/sessions/sess-write-hitl-1", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, wSess.Code)
	var sessPayload struct {
		PendingInterrupt *struct {
			CheckpointID string `json:"checkpointId"`
			Requests     []struct {
				InterruptID string `json:"interruptId"`
				ToolName    string `json:"toolName"`
			} `json:"requests"`
		} `json:"pendingInterrupt"`
	}
	require.NoError(t, json.Unmarshal(wSess.Body.Bytes(), &sessPayload))
	require.NotNil(t, sessPayload.PendingInterrupt)
	require.NotEmpty(t, sessPayload.PendingInterrupt.CheckpointID)
	require.Len(t, sessPayload.PendingInterrupt.Requests, 1)
	require.Equal(t, "write_file", sessPayload.PendingInterrupt.Requests[0].ToolName)

	wResume := doJSON(http.MethodPost, opsagent.MountPrefix+"/api/chat/resume", "jwt-platform", map[string]any{
		"sessionId":    "sess-write-hitl-1",
		"checkpointId": sessPayload.PendingInterrupt.CheckpointID,
		"decisions": map[string]any{
			sessPayload.PendingInterrupt.Requests[0].InterruptID: map[string]any{
				"approved": true,
				"comment":  "approved by test admin",
			},
		},
	})
	require.Equal(t, http.StatusOK, wResume.Code)
	require.Contains(t, wResume.Body.String(), "Write completed cleanly.")

	written, err := os.ReadFile(notePath)
	require.NoError(t, err)
	require.Equal(t, "written after approval\n", string(written))
}

func TestDisabledServiceAnswers503(t *testing.T) {
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = false

	svc, err := opsagent.New(cfg, opsagent.Deps{})
	require.NoError(t, err)
	require.False(t, svc.Enabled())
	defer func() { _ = svc.Close() }()

	router := gin.New()
	svc.RegisterRoutes(router)

	for _, p := range []string{opsagent.MountPrefix, opsagent.MountPrefix + "/", opsagent.MountPrefix + "/api/health", opsagent.MountPrefix + "/api/config"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p, nil))
		require.Equal(t, http.StatusServiceUnavailable, w.Code, "path=%s", p)
		require.Contains(t, w.Body.String(), opsagent.ReasonDisabled)
	}
}

type stubTokenVersionUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *stubTokenVersionUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	clone := *u
	return &clone, nil
}

func (r *stubTokenVersionUserRepo) GetUserAvatar(context.Context, int64) (*service.UserAvatar, error) {
	return nil, nil
}

func TestActorResolverWithRealJWTAndUserServiceNormalization(t *testing.T) {
	repo := &stubTokenVersionUserRepo{
		users: map[int64]*service.User{
			1: {
				ID:           1,
				Email:        "ops@gatex.local",
				Username:     "OpsRoot",
				PasswordHash: "$2a$10$initialpasswordhashvalue000000000000000000000000",
				Role:         service.RoleAdmin,
				Status:       service.StatusActive,
				TokenVersion: 0,
			},
			2: {
				ID:           2,
				Email:        "member@gatex.local",
				PasswordHash: "$2a$10$memberpasswordhashvalue000000000000000000000000",
				Role:         service.RoleUser,
				Status:       service.StatusActive,
				TokenVersion: 0,
			},
		},
	}
	authSvc := service.NewAuthService(nil, repo, nil, nil, &config.Config{
		JWT: config.JWTConfig{
			Secret:                   "test-secret-key-at-least-32-bytes-long",
			AccessTokenExpireMinutes: 15,
		},
	}, nil, nil, nil, nil, nil, nil, nil, nil)
	userSvc := service.NewUserService(repo, nil, nil, nil)

	resolver := opsagent.NewActorResolver(opsagent.AuthDeps{
		Tokens:   authSvc,
		Users:    userSvc,
		Platform: &fakePlatformChecker{genuine: map[int64]bool{1: true}},
		Scope: &fakeScopeLookup{scopes: map[int64]*domain.MemberDetail{
			1: {
				Member: domain.Member{ID: 10, GatexUserID: 100, NativeUserID: 1, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
				Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
				User:   domain.User{ID: 100, Email: "ops@gatex.local", DisplayName: "Platform Ops", Status: domain.StatusActive},
			},
		}},
	})

	adminJWT, err := authSvc.GenerateToken(context.Background(), repo.users[1])
	require.NoError(t, err)
	memberJWT, err := authSvc.GenerateToken(context.Background(), repo.users[2])
	require.NoError(t, err)

	reqAdmin := httptest.NewRequest(http.MethodGet, "/", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+adminJWT)
	actor, err := resolver(context.Background(), reqAdmin)
	require.NoError(t, err)
	require.Equal(t, "gatex:user:1", actor.ID)

	// Regular user passes TokenVersion check and gets ErrForbidden (403), NOT 401!
	reqMember := httptest.NewRequest(http.MethodGet, "/", nil)
	reqMember.Header.Set("Authorization", "Bearer "+memberJWT)
	_, err = resolver(context.Background(), reqMember)
	require.ErrorIs(t, err, agentkit.ErrForbidden)

	// Password change invalidates existing JWT via fingerprint mismatch -> 401
	repo.users[1].PasswordHash = "$2a$10$rotatedpasswordhashvalue000000000000000000000000"
	_, err = resolver(context.Background(), reqAdmin)
	require.ErrorIs(t, err, agentkit.ErrUnauthenticated)
}
