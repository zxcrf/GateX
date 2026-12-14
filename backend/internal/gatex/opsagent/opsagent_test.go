//go:build unit

package opsagent_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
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
				"jwt-platform":   {UserID: 1, Role: service.RoleAdmin, TokenVersion: 10},
				"jwt-stale":      {UserID: 1, Role: service.RoleAdmin, TokenVersion: 9},
				"jwt-inactive":   {UserID: 2, Role: service.RoleAdmin, TokenVersion: 1},
				"jwt-unmapped":   {UserID: 3, Role: service.RoleAdmin, TokenVersion: 1},
				"jwt-member":     {UserID: 4, Role: service.RoleUser, TokenVersion: 1},
				"jwt-noscope":    {UserID: 5, Role: service.RoleAdmin, TokenVersion: 1},
				"jwt-platform-2": {UserID: 6, Role: service.RoleAdmin, TokenVersion: 1},
			},
		},
		Users: &fakeUsers{
			users: map[int64]*service.User{
				1: {ID: 1, Email: "ops@gatex.local", Username: "OpsRoot", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 10},
				2: {ID: 2, Email: "disabled@gatex.local", Role: service.RoleAdmin, Status: service.StatusDisabled, TokenVersion: 1},
				3: {ID: 3, Email: "promoted@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
				4: {ID: 4, Email: "member@gatex.local", Role: service.RoleUser, Status: service.StatusActive, TokenVersion: 1},
				5: {ID: 5, Email: "noscope@gatex.local", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
				6: {ID: 6, Email: "ops2@gatex.local", Username: "OpsSecond", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1},
			},
		},
		Platform: &fakePlatformChecker{
			genuine: map[int64]bool{1: true, 2: true, 5: true, 6: true},
		},
		Scope: &fakeScopeLookup{
			scopes: map[int64]*domain.MemberDetail{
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
	v.Set(opsagent.KeyLLMSupportsAudio, false)
	v.Set(opsagent.KeyLLMMaxContextImages, 2)
	v.Set(opsagent.KeyUploadsEnabled, false)
	v.Set(opsagent.KeyUploadsDir, "yaml-uploads")
	v.Set(opsagent.KeyUploadsAllowedExtensions, []string{".txt"})
	v.Set(opsagent.KeyTablePrefix, "custom_prefix_")

	t.Setenv("GATEX_OPS_AGENT_LLM_MODEL", "deepseek-v4.1-flash-1017")
	t.Setenv("GATEX_OPS_AGENT_LLM_SUPPORTS_REASONING", "true")
	t.Setenv("GATEX_OPS_AGENT_LLM_SUPPORTS_AUDIO", "true")
	t.Setenv("GATEX_OPS_AGENT_LLM_MAX_CONTEXT_IMAGES", "5")
	t.Setenv("GATEX_OPS_AGENT_LLM_MAX_INLINE_IMAGE_BYTES", "2097152")
	t.Setenv("GATEX_OPS_AGENT_LLM_MAX_CONTEXT_AUDIO", "3")
	t.Setenv("GATEX_OPS_AGENT_LLM_MAX_INLINE_AUDIO_BYTES", "4194304")
	t.Setenv("GATEX_OPS_AGENT_WORKSPACE_DIR", "/tmp/ops-ws")
	t.Setenv("GATEX_OPS_AGENT_UPLOADS_ENABLED", "true")
	t.Setenv("GATEX_OPS_AGENT_UPLOADS_DIR", ".agentkit/custom-uploads")
	t.Setenv("GATEX_OPS_AGENT_UPLOADS_MAX_FILE_BYTES", "10485760")
	t.Setenv("GATEX_OPS_AGENT_UPLOADS_MAX_FILES_PER_REQUEST", "4")
	t.Setenv("GATEX_OPS_AGENT_UPLOADS_ALLOWED_EXTENSIONS", ".log, .png , .wav")

	cfg := opsagent.LoadConfig(v)
	require.True(t, cfg.Enabled)
	require.Equal(t, "https://yaml.example/v1", cfg.LLM.BaseURL)
	require.Equal(t, "sk-yaml-secret-999", cfg.LLM.APIKey)
	require.Equal(t, "deepseek-v4.1-flash-1017", cfg.LLM.Model)
	require.True(t, cfg.LLM.SupportsReasoning)
	require.True(t, cfg.LLM.SupportsAudio)
	require.Equal(t, 5, cfg.LLM.MaxContextImages)
	require.Equal(t, int64(2097152), cfg.LLM.MaxInlineImageBytes)
	require.Equal(t, 3, cfg.LLM.MaxContextAudio)
	require.Equal(t, int64(4194304), cfg.LLM.MaxInlineAudioBytes)
	require.Equal(t, "low", cfg.LLM.ReasoningEffort)
	require.Equal(t, "low", cfg.LLM.SummaryReasoningEffort)
	require.Equal(t, "low", cfg.LLM.JudgeReasoningEffort)
	require.Equal(t, "/tmp/ops-ws", cfg.WorkspaceDir)
	require.True(t, cfg.Uploads.Enabled)
	require.Equal(t, ".agentkit/custom-uploads", cfg.Uploads.Dir)
	require.Equal(t, int64(10485760), cfg.Uploads.MaxFileBytes)
	require.Equal(t, 4, cfg.Uploads.MaxFilesPerRequest)
	require.Equal(t, []string{".log", ".png", ".wav"}, cfg.Uploads.AllowedExtensions)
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

	for _, tc := range []struct {
		name   string
		mutate func(*opsagent.Config)
	}{
		{name: "MaxContextImages", mutate: func(c *opsagent.Config) { c.LLM.MaxContextImages = -1 }},
		{name: "MaxInlineImageBytes", mutate: func(c *opsagent.Config) { c.LLM.MaxInlineImageBytes = -1 }},
		{name: "MaxContextAudio", mutate: func(c *opsagent.Config) { c.LLM.MaxContextAudio = -1 }},
		{name: "MaxInlineAudioBytes", mutate: func(c *opsagent.Config) { c.LLM.MaxInlineAudioBytes = -1 }},
		{name: "UploadsMaxFileBytes", mutate: func(c *opsagent.Config) { c.Uploads.MaxFileBytes = -1 }},
		{name: "UploadsMaxFilesPerRequest", mutate: func(c *opsagent.Config) { c.Uploads.MaxFilesPerRequest = -1 }},
	} {
		invalid := cfg
		tc.mutate(&invalid)
		verr := invalid.Validate()
		require.Error(t, verr, tc.name)
		require.NotContains(t, verr.Error(), cfg.LLM.APIKey, tc.name)
	}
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
	router.Use(servermiddleware.SecurityHeaders(config.CSPConfig{Enabled: true, Policy: config.DefaultCSPPolicy}, nil))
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

	// Health & embedded assets (verifying AgentKit CSP overrides GateX baseline DENY/frame-ancestors)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, opsagent.MountPrefix+"/api/health", "").Code)
	wRedir := doReq(http.MethodGet, opsagent.MountPrefix, "")
	require.Contains(t, []int{http.StatusMovedPermanently, http.StatusFound}, wRedir.Code)
	require.Equal(t, opsagent.MountPrefix+"/", wRedir.Header().Get("Location"))

	wUI := doReq(http.MethodGet, opsagent.MountPrefix+"/", "")
	require.Equal(t, http.StatusOK, wUI.Code)
	require.Equal(t, "SAMEORIGIN", wUI.Header().Get("X-Frame-Options"))
	csp := wUI.Header().Get("Content-Security-Policy")
	require.Contains(t, csp, "frame-ancestors 'self'")
	require.Contains(t, csp, "img-src 'self' data: blob:")
	require.Contains(t, csp, "media-src 'self' blob:")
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

	// 200 verified platform admin -> standard 14 tools, 0 skills, 8 AgentKit built-in commands, uploads disabled by default
	wCfg := doReq(http.MethodGet, opsagent.MountPrefix+"/api/config", "jwt-platform")
	require.Equal(t, http.StatusOK, wCfg.Code)
	body := wCfg.Body.String()
	require.NotContains(t, body, cfg.LLM.APIKey)

	var parsed struct {
		SupportsAudio bool `json:"supportsAudio"`
		Uploads       struct {
			Enabled bool `json:"enabled"`
		} `json:"uploads"`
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
	require.False(t, parsed.Uploads.Enabled)
	require.False(t, parsed.SupportsAudio)
	require.Equal(t, http.StatusNotImplemented, doReq(http.MethodPost, opsagent.MountPrefix+"/api/uploads", "jwt-platform").Code)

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

	// Resume SSE stream must emit start.messageId; stale ID rejects with 409, and matching ID succeeds (200, re-triggering strict HITL).
	resumedMsgID := parseSSEStartMessageID(wResume.Body.String())
	require.NotEmpty(t, resumedMsgID, "expected start messageId in resume SSE: %s", wResume.Body.String())
	wStaleAfterResume := doJSON(http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":           "sess-write-hitl-1",
		"approvalMode": "strict",
		"trigger":      "regenerate-message",
		"messageId":    "msg-stale-after-resume",
	})
	require.Equal(t, http.StatusConflict, wStaleAfterResume.Code)
	wRegenAfterResume := doJSON(http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":           "sess-write-hitl-1",
		"approvalMode": "strict",
		"trigger":      "regenerate-message",
		"messageId":    resumedMsgID,
	})
	require.Equal(t, http.StatusOK, wRegenAfterResume.Code)
	require.Contains(t, wRegenAfterResume.Body.String(), "data-interrupt")
	require.Contains(t, wRegenAfterResume.Body.String(), `"write_file"`)
}

func parseSSEStartMessageID(sseBody string) string {
	for _, line := range strings.Split(sseBody, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Type      string `json:"type"`
			MessageID string `json:"messageId"`
		}
		if err := json.Unmarshal([]byte(payload), &chunk); err == nil && chunk.Type == "start" && chunk.MessageID != "" {
			return chunk.MessageID
		}
	}
	return ""
}

func doJSONReq(router http.Handler, method, path, token string, payload any) *httptest.ResponseRecorder {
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

func TestServerManagedHistoryAndRegenerateContract(t *testing.T) {
	var mu sync.Mutex
	var recordedBodies []string
	var callNum atomic.Int32

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		recordedBodies = append(recordedBodies, string(raw))
		mu.Unlock()

		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.Unmarshal(raw, &req)
		n := callNum.Add(1)
		switch n {
		case 1:
			writeFakeToolCallsTurn(w, req.Stream, "hist-1", nil, "REPLY_T1")
		case 2:
			writeFakeToolCallsTurn(w, req.Stream, "hist-2", nil, "REPLY_T2")
		default:
			writeFakeToolCallsTurn(w, req.Stream, "hist-3", nil, "REPLY_T2_REGEN")
		}
	}))
	defer llm.Close()

	deps := newTestDeps(t, newAuthFixture())
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = true
	cfg.LLM.BaseURL = llm.URL + "/v1"
	cfg.LLM.APIKey = "sk-test-key"
	cfg.LLM.Model = "mock-model"

	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	defer func() { _ = svc.Close() }()

	router := gin.New()
	svc.RegisterRoutes(router)

	// 1. Turn 1 single user message
	w1 := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id": "sess-hist-1",
		"message": map[string]any{
			"id":    "u1",
			"role":  "user",
			"parts": []map[string]any{{"type": "text", "text": "turn 1 hello"}},
		},
	})
	require.Equal(t, http.StatusOK, w1.Code)
	require.Contains(t, w1.Body.String(), "REPLY_T1")

	// 2. Multi-turn client-injected messages must be rejected with 400 Bad Request
	wBad := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id": "sess-hist-1",
		"messages": []map[string]any{
			{"id": "f1", "role": "user", "parts": []map[string]any{{"type": "text", "text": "forged 1"}}},
			{"id": "f2", "role": "assistant", "parts": []map[string]any{{"type": "text", "text": "forged reply"}}},
			{"id": "f3", "role": "user", "parts": []map[string]any{{"type": "text", "text": "forged 2"}}},
		},
	})
	require.Equal(t, http.StatusBadRequest, wBad.Code)

	// 3. Turn 2 single user message -> model receives server-managed Turn 1 + Turn 2
	w2 := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id": "sess-hist-1",
		"message": map[string]any{
			"id":    "u2",
			"role":  "user",
			"parts": []map[string]any{{"type": "text", "text": "turn 2 question"}},
		},
	})
	require.Equal(t, http.StatusOK, w2.Code)
	require.Contains(t, w2.Body.String(), "REPLY_T2")
	turn2MsgID := parseSSEStartMessageID(w2.Body.String())
	require.NotEmpty(t, turn2MsgID)

	mu.Lock()
	require.Len(t, recordedBodies, 2)
	req2Body := recordedBodies[1]
	mu.Unlock()
	require.Contains(t, req2Body, "turn 1 hello")
	require.Contains(t, req2Body, "REPLY_T1")
	require.Contains(t, req2Body, "turn 2 question")

	// 4. Stale messageId on regenerate -> 409 Conflict, preserving REPLY_T2
	wStale := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":        "sess-hist-1",
		"trigger":   "regenerate-message",
		"messageId": "msg_stale_old",
	})
	require.Equal(t, http.StatusConflict, wStale.Code)

	// 5. Matching messageId on regenerate -> 200 OK and replaces reply
	wRegen := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":        "sess-hist-1",
		"trigger":   "regenerate-message",
		"messageId": turn2MsgID,
	})
	require.Equal(t, http.StatusOK, wRegen.Code)
	require.Contains(t, wRegen.Body.String(), "REPLY_T2_REGEN")

	wSess := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/sessions/sess-hist-1", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, wSess.Code)
	require.Contains(t, wSess.Body.String(), "REPLY_T2_REGEN")
	require.NotContains(t, wSess.Body.String(), "\"REPLY_T2\"")
}

func extractOpenAIMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, item := range v {
			part, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if typ, _ := part["type"].(string); typ == "text" {
				if txt, _ := part["text"].(string); txt != "" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(txt)
				}
			}
		}
		return sb.String()
	default:
		return ""
	}
}

func TestUploadsMultimodalAndActorIsolation(t *testing.T) {
	var mu sync.Mutex
	var recordedBodies []string

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		mu.Lock()
		recordedBodies = append(recordedBodies, bodyStr)
		mu.Unlock()

		var req struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)

		var lastUser string
		var toolContent string
		for _, m := range req.Messages {
			if m.Role == "tool" {
				if s := extractOpenAIMessageText(m.Content); s != "" {
					toolContent = s
				}
			}
			if m.Role == "user" {
				if s := extractOpenAIMessageText(m.Content); s != "" {
					lastUser = s
				}
			}
		}

		if idx := strings.Index(lastUser, "READ_CROSS_ACTOR:"); idx >= 0 {
			rest := lastUser[idx+len("READ_CROSS_ACTOR:"):]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
				rest = rest[:nl]
			}
			targetPath := strings.TrimSpace(rest)
			if toolContent == "" {
				argBytes, _ := json.Marshal(map[string]string{"path": targetPath})
				writeFakeToolCallsTurn(w, req.Stream, "iso_call", []fakeToolCallSpec{{
					id:   "call_iso_1",
					name: "read_file",
					args: string(argBytes),
				}}, "")
				return
			}
			writeFakeToolCallsTurn(w, req.Stream, "iso_done", nil, "Blocked cross-actor read: "+toolContent)
			return
		}

		writeFakeToolCallsTurn(w, req.Stream, "mm_ok", nil, "Analyzed image and audio.")
	}))
	defer llm.Close()

	wsDir := t.TempDir()
	deps := newTestDeps(t, newAuthFixture())
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = true
	cfg.WorkspaceDir = wsDir
	cfg.Uploads.Enabled = true
	cfg.LLM.BaseURL = llm.URL + "/v1"
	cfg.LLM.APIKey = "sk-test-key"
	cfg.LLM.Model = "omni-mock"
	cfg.LLM.SupportsVision = true
	cfg.LLM.SupportsAudio = true

	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	defer func() { _ = svc.Close() }()

	router := gin.New()
	router.Use(servermiddleware.SecurityHeaders(config.CSPConfig{Enabled: true, Policy: config.DefaultCSPPolicy}, nil))
	svc.RegisterRoutes(router)

	// 1. /api/config reflects uploads + vision + audio
	wCfg := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/config", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, wCfg.Code)
	var cfgPayload struct {
		SupportsVision bool `json:"supportsVision"`
		SupportsAudio  bool `json:"supportsAudio"`
		Uploads        struct {
			Enabled bool `json:"enabled"`
		} `json:"uploads"`
	}
	require.NoError(t, json.Unmarshal(wCfg.Body.Bytes(), &cfgPayload))
	require.True(t, cfgPayload.Uploads.Enabled)
	require.True(t, cfgPayload.SupportsVision)
	require.True(t, cfgPayload.SupportsAudio)

	// 2. Upload PNG + WAV as Admin 1 via pure Bearer JWT
	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	require.NoError(t, err)
	wavBytes := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt "), make([]byte, 20)...)

	uploadOne := func(token, sessionID, name string, content []byte) map[string]any {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("sessionId", sessionID)
		fw, fErr := mw.CreateFormFile("files", name)
		require.NoError(t, fErr)
		_, _ = fw.Write(content)
		require.NoError(t, mw.Close())

		req := httptest.NewRequest(http.MethodPost, opsagent.MountPrefix+"/api/uploads", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Contains(t, []int{http.StatusOK, http.StatusCreated}, w.Code, "upload %s failed: %s", name, w.Body.String())

		var out struct {
			Attachments []map[string]any `json:"attachments"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Len(t, out.Attachments, 1)
		return out.Attachments[0]
	}

	pngAtt := uploadOne("jwt-platform", "sess-mm-1", "pixel.png", pngBytes)
	wavAtt := uploadOne("jwt-platform", "sess-mm-1", "clip.wav", wavBytes)
	pngPath, _ := pngAtt["path"].(string)
	wavPath, _ := wavAtt["path"].(string)
	require.NotEmpty(t, pngPath)
	require.NotEmpty(t, wavPath)

	// 3. Admin 1 GET /api/uploads/<path> succeeds with sandbox CSP + nosniff
	for _, rel := range []string{pngPath, wavPath} {
		req := httptest.NewRequest(http.MethodGet, opsagent.MountPrefix+"/api/uploads/"+rel, nil)
		req.Header.Set("Authorization", "Bearer jwt-platform")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		require.Equal(t, "sandbox", w.Header().Get("Content-Security-Policy"))
		require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	}

	// 4. Admin 2 GET and DELETE on Admin 1's uploads return 403 Forbidden
	for _, rel := range []string{pngPath, wavPath} {
		reqGet := httptest.NewRequest(http.MethodGet, opsagent.MountPrefix+"/api/uploads/"+rel, nil)
		reqGet.Header.Set("Authorization", "Bearer jwt-platform-2")
		wGet := httptest.NewRecorder()
		router.ServeHTTP(wGet, reqGet)
		require.Equal(t, http.StatusForbidden, wGet.Code)

		reqDel := httptest.NewRequest(http.MethodDelete, opsagent.MountPrefix+"/api/uploads/"+rel, nil)
		reqDel.Header.Set("Authorization", "Bearer jwt-platform-2")
		wDel := httptest.NewRecorder()
		router.ServeHTTP(wDel, reqDel)
		require.Equal(t, http.StatusForbidden, wDel.Code)
	}

	// 5. Admin 1 submits chat turn with PNG + WAV -> model receives image_url + input_audio; session persists attachments
	wChat := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
		"id":          "sess-mm-1",
		"attachments": []map[string]any{pngAtt, wavAtt},
		"message": map[string]any{
			"id":    "u-mm-1",
			"role":  "user",
			"parts": []map[string]any{{"type": "text", "text": "inspect pixel and audio"}},
		},
	})
	require.Equal(t, http.StatusOK, wChat.Code)
	require.Contains(t, wChat.Body.String(), "Analyzed image and audio.")

	mu.Lock()
	mmBody := recordedBodies[0]
	mu.Unlock()
	require.Contains(t, mmBody, `"type":"image_url"`)
	require.Contains(t, mmBody, `"type":"input_audio"`)

	wSess := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/sessions/sess-mm-1", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, wSess.Code)
	require.Contains(t, wSess.Body.String(), `"attachments":[`)
	require.Contains(t, wSess.Body.String(), "./api/uploads/")

	// 6. Admin 2 tries to read Admin 1's upload via Builtins.FS read_file -> UploadDir actor isolation blocks it
	secretNote := uploadOne("jwt-platform", "sess-mm-1", "secret.txt", []byte("ADMIN1_SECRET_PAYLOAD"))
	secretPath, _ := secretNote["path"].(string)
	require.NotEmpty(t, secretPath)

	wIso := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2", map[string]any{
		"id": "sess-iso-2",
		"message": map[string]any{
			"id":    "u-iso-2",
			"role":  "user",
			"parts": []map[string]any{{"type": "text", "text": "READ_CROSS_ACTOR:" + secretPath}},
		},
	})
	require.Equal(t, http.StatusOK, wIso.Code)
	isoSSE := wIso.Body.String()
	require.NotContains(t, isoSSE, "ADMIN1_SECRET_PAYLOAD")
	require.NotContains(t, isoSSE, "[生成因异常中断]")
	require.Contains(t, isoSSE, `"type":"tool-output-error"`)
	require.Contains(t, isoSSE, "belongs to another actor")

	wIsoLogs := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/logs?sessionId=sess-iso-2", "jwt-platform-2", nil)
	require.Equal(t, http.StatusOK, wIsoLogs.Code)
	require.Contains(t, wIsoLogs.Body.String(), `"toolName":"read_file"`)
	require.Contains(t, wIsoLogs.Body.String(), `"status":"error"`)
	require.Contains(t, wIsoLogs.Body.String(), "belongs to another actor")
	mu.Lock()
	for _, b := range recordedBodies {
		require.NotContains(t, b, "ADMIN1_SECRET_PAYLOAD")
	}
	mu.Unlock()
}

func TestInterruptedTurnPersistenceAndSessionSerialization(t *testing.T) {
	t.Run("client_cancel_persists_partial_and_audit", func(t *testing.T) {
		llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			chunk, _ := json.Marshal(map[string]any{
				"id": "c1", "object": "chat.completion.chunk", "created": 1733600000, "model": "mock-model",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": "partial progress..."},
				}},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			<-r.Context().Done()
		}))
		defer llm.Close()

		deps := newTestDeps(t, newAuthFixture())
		cfg := opsagent.DefaultConfig()
		cfg.Enabled = true
		cfg.LLM.BaseURL = llm.URL + "/v1"
		cfg.LLM.APIKey = "sk-test-key"
		cfg.LLM.Model = "mock-model"

		svc, err := opsagent.New(cfg, deps)
		require.NoError(t, err)
		defer func() { _ = svc.Close() }()

		router := gin.New()
		handlerDone := make(chan struct{})
		router.Use(func(c *gin.Context) {
			if c.Request.Method == http.MethodPost && strings.HasSuffix(c.Request.URL.Path, "/api/chat") {
				defer close(handlerDone)
			}
			c.Next()
		})
		svc.RegisterRoutes(router)

		srv := httptest.NewServer(router)
		defer srv.Close()

		reqCtx, cancel := context.WithCancel(context.Background())
		payload := `{"id":"sess-int-1","message":{"id":"u-int-1","role":"user","parts":[{"type":"text","text":"stream slow"}]}}`
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, srv.URL+opsagent.MountPrefix+"/api/chat", strings.NewReader(payload))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer jwt-platform")

		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)

		scanner := bufio.NewScanner(resp.Body)
		sawPartial := false
		for scanner.Scan() {
			if strings.Contains(scanner.Text(), "partial progress...") {
				sawPartial = true
				break
			}
		}
		require.True(t, sawPartial, "expected partial progress chunk before cancel")
		cancel()
		_ = resp.Body.Close()
		<-handlerDone

		wSess := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/sessions/sess-int-1", "jwt-platform", nil)
		require.Equal(t, http.StatusOK, wSess.Code)
		require.Contains(t, wSess.Body.String(), "partial progress...")
		require.Contains(t, wSess.Body.String(), "[已停止生成]")

		wLogs := doJSONReq(router, http.MethodGet, opsagent.MountPrefix+"/api/logs?sessionId=sess-int-1", "jwt-platform", nil)
		require.Equal(t, http.StatusOK, wLogs.Code)
		var logs []struct {
			Action string `json:"action"`
			Status string `json:"status"`
		}
		require.NoError(t, json.Unmarshal(wLogs.Body.Bytes(), &logs))
		var foundCanceled bool
		for _, entry := range logs {
			if entry.Action == "run.error" && entry.Status == "canceled" {
				foundCanceled = true
				break
			}
		}
		require.True(t, foundCanceled, "expected run.error with status=canceled in audit logs, got %+v", logs)
	})

	t.Run("concurrent_session_conflict_409", func(t *testing.T) {
		unblock := make(chan struct{})
		var unblockOnce sync.Once
		releaseUnblock := func() { unblockOnce.Do(func() { close(unblock) }) }
		defer releaseUnblock()

		llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			chunk, _ := json.Marshal(map[string]any{
				"id": "b1", "object": "chat.completion.chunk", "created": 1733600000, "model": "mock-model",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{"role": "assistant", "content": "slot busy"},
				}},
			})
			_, _ = w.Write([]byte("data: " + string(chunk) + "\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
			// Hold stream past defaultSessionWaitTimeout (2s) so non-canceling operations hit 409.
			select {
			case <-unblock:
			case <-r.Context().Done():
			case <-time.After(4 * time.Second):
			}
			doneChunk, _ := json.Marshal(map[string]any{
				"id": "b1", "object": "chat.completion.chunk", "created": 1733600000, "model": "mock-model",
				"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "delta": map[string]any{}}},
			})
			_, _ = w.Write([]byte("data: " + string(doneChunk) + "\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		}))
		defer llm.Close()

		deps := newTestDeps(t, newAuthFixture())
		cfg := opsagent.DefaultConfig()
		cfg.Enabled = true
		cfg.LLM.BaseURL = llm.URL + "/v1"
		cfg.LLM.APIKey = "sk-test-key"
		cfg.LLM.Model = "mock-model"

		svc, err := opsagent.New(cfg, deps)
		require.NoError(t, err)
		defer func() { _ = svc.Close() }()

		router := gin.New()
		svc.RegisterRoutes(router)

		srv := httptest.NewServer(router)
		defer srv.Close()

		turn1Done := make(chan error, 1)
		turn1Started := make(chan struct{})
		go func() {
			payload := `{"id":"sess-busy-1","message":{"id":"u-busy-1","role":"user","parts":[{"type":"text","text":"hold slot"}]}}`
			req, rErr := http.NewRequest(http.MethodPost, srv.URL+opsagent.MountPrefix+"/api/chat", strings.NewReader(payload))
			if rErr != nil {
				turn1Done <- rErr
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer jwt-platform")
			resp, dErr := srv.Client().Do(req)
			if dErr != nil {
				turn1Done <- dErr
				return
			}
			defer func() { _ = resp.Body.Close() }()
			scanner := bufio.NewScanner(resp.Body)
			for scanner.Scan() {
				if strings.Contains(scanner.Text(), "slot busy") {
					close(turn1Started)
					break
				}
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			turn1Done <- nil
		}()

		<-turn1Started

		// Cross-actor chat must return 403 without disturbing Admin 1.
		wOther := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform-2", map[string]any{
			"id":      "sess-busy-1",
			"message": map[string]any{"id": "u-other", "role": "user", "parts": []map[string]any{{"type": "text", "text": "hijack"}}},
		})
		require.Equal(t, http.StatusForbidden, wOther.Code)

		// Same-actor non-canceling operation (/compact, cancelExisting=false) while Turn 1 holds the slot returns 409 Conflict.
		wConflict := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/sessions/sess-busy-1/compact", "jwt-platform", nil)
		require.Equal(t, http.StatusConflict, wConflict.Code)
		releaseUnblock()
		require.NoError(t, <-turn1Done)
	})
}

func TestContextPathPrefixStripping(t *testing.T) {
	llm := newFakeBuiltinsLLMServer(t)
	defer llm.Close()

	deps := newTestDeps(t, newAuthFixture())
	cfg := opsagent.DefaultConfig()
	cfg.Enabled = true
	cfg.LLM.BaseURL = llm.URL + "/v1"
	cfg.LLM.APIKey = "sk-test-key"
	cfg.LLM.Model = "mock-model"

	svc, err := opsagent.New(cfg, deps)
	require.NoError(t, err)
	defer func() { _ = svc.Close() }()

	router := gin.New()
	router.Use(servermiddleware.SecurityHeaders(config.CSPConfig{Enabled: true, Policy: config.DefaultCSPPolicy}, nil))
	svc.RegisterRoutes(router)

	// Mirror web.withContextPathAPI("/gatex", router) without mutating global web.ContextPath() sync.Once.
	cpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const cp = "/gatex"
		if strings.HasPrefix(r.URL.Path, cp+"/api/") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = strings.TrimPrefix(r.URL.Path, cp)
			if r.URL.RawPath != "" {
				r2.URL.RawPath = strings.TrimPrefix(r.URL.RawPath, cp)
			}
			r2.RequestURI = r2.URL.RequestURI()
			router.ServeHTTP(w, r2)
			return
		}
		router.ServeHTTP(w, r)
	})

	wHealth := doJSONReq(cpHandler, http.MethodGet, "/gatex"+opsagent.MountPrefix+"/api/health", "", nil)
	require.Equal(t, http.StatusOK, wHealth.Code)

	wUI := doJSONReq(cpHandler, http.MethodGet, "/gatex"+opsagent.MountPrefix+"/", "", nil)
	require.Equal(t, http.StatusOK, wUI.Code)
	require.Equal(t, "SAMEORIGIN", wUI.Header().Get("X-Frame-Options"))
	require.Contains(t, wUI.Header().Get("Content-Security-Policy"), "media-src 'self' blob:")

	wUnauth := doJSONReq(cpHandler, http.MethodGet, "/gatex"+opsagent.MountPrefix+"/api/config", "", nil)
	require.Equal(t, http.StatusUnauthorized, wUnauth.Code)

	wCfg := doJSONReq(cpHandler, http.MethodGet, "/gatex"+opsagent.MountPrefix+"/api/config", "jwt-platform", nil)
	require.Equal(t, http.StatusOK, wCfg.Code)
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

func TestRecoverableToolErrorAndCompactionSummaryContract(t *testing.T) {
	t.Run("parallel_recoverable_and_unknown_tool", func(t *testing.T) {
		llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Stream   bool `json:"stream"`
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(raw, &req)

			lastUserIdx := -1
			var lastUser string
			for i, m := range req.Messages {
				if m.Role == "user" {
					lastUserIdx = i
					lastUser = extractOpenAIMessageText(m.Content)
				}
			}
			var toolMsgs []string
			for i := lastUserIdx + 1; i < len(req.Messages); i++ {
				if req.Messages[i].Role == "tool" {
					toolMsgs = append(toolMsgs, extractOpenAIMessageText(req.Messages[i].Content))
				}
			}

			switch {
			case strings.Contains(lastUser, "parallel list and missing"):
				if len(toolMsgs) == 0 {
					writeFakeToolCallsTurn(w, req.Stream, "par_calls", []fakeToolCallSpec{
						{id: "call_ls", name: "list_dir", args: `{"path":"."}`},
						{id: "call_miss", name: "read_file", args: `{"path":"does-not-exist.txt"}`},
					}, "")
					return
				}
				writeFakeToolCallsTurn(w, req.Stream, "par_done", nil, "Recovered parallel tool error: "+strings.Join(toolMsgs, " | "))

			case strings.Contains(lastUser, "call unknown tool"):
				if len(toolMsgs) == 0 {
					writeFakeToolCallsTurn(w, req.Stream, "unk_call", []fakeToolCallSpec{
						{id: "call_unk", name: "nonexistent_gatex_tool", args: `{"target":"cluster"}`},
					}, "")
					return
				}
				writeFakeToolCallsTurn(w, req.Stream, "unk_done", nil, "Recovered unknown tool: "+strings.Join(toolMsgs, " | "))

			default:
				writeFakeToolCallsTurn(w, req.Stream, "par_default", nil, "OK")
			}
		}))
		defer llm.Close()

		wsDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(wsDir, "healthy.txt"), []byte("healthy"), 0o600))

		deps := newTestDeps(t, newAuthFixture())
		cfg := opsagent.DefaultConfig()
		cfg.Enabled = true
		cfg.WorkspaceDir = wsDir
		cfg.LLM.BaseURL = llm.URL + "/v1"
		cfg.LLM.APIKey = "sk-test-key"
		cfg.LLM.Model = "mock-model"

		svc, err := opsagent.New(cfg, deps)
		require.NoError(t, err)
		defer func() { _ = svc.Close() }()

		router := gin.New()
		svc.RegisterRoutes(router)

		// 1. Parallel list_dir succeeds while read_file(missing) emits tool-output-error and feeds back to the model cleanly.
		wPar := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
			"id": "sess-par-v020",
			"message": map[string]any{
				"id":    "u-par-1",
				"role":  "user",
				"parts": []map[string]any{{"type": "text", "text": "parallel list and missing"}},
			},
		})
		require.Equal(t, http.StatusOK, wPar.Code)
		parSSE := wPar.Body.String()
		require.Contains(t, parSSE, `"type":"tool-output-available"`)
		require.Contains(t, parSSE, `"type":"tool-output-error"`)
		require.Contains(t, parSSE, "Recovered parallel tool error:")
		require.NotContains(t, parSSE, "[生成因异常中断]")

		// 2. Single user turn with multiple tool steps must not be split mid-turn by manual compaction.
		wCompactSingle := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/sessions/sess-par-v020/compact", "jwt-platform", nil)
		require.Equal(t, http.StatusOK, wCompactSingle.Code)
		require.Contains(t, wCompactSingle.Body.String(), `"compacted":false`)

		// 3. Unknown tool returns recoverable error rather than aborting the stream.
		wUnk := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
			"id": "sess-unk-v020",
			"message": map[string]any{
				"id":    "u-unk-1",
				"role":  "user",
				"parts": []map[string]any{{"type": "text", "text": "call unknown tool"}},
			},
		})
		require.Equal(t, http.StatusOK, wUnk.Code)
		unkSSE := wUnk.Body.String()
		require.Contains(t, unkSSE, `"type":"tool-output-error"`)
		require.Contains(t, unkSSE, "unknown tool")
		require.Contains(t, unkSSE, "Recovered unknown tool:")
		require.NotContains(t, unkSSE, "[生成因异常中断]")
	})

	t.Run("manual_and_auto_compaction_summary_fields", func(t *testing.T) {
		llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			var req struct {
				Stream   bool `json:"stream"`
				Messages []struct {
					Role    string `json:"role"`
					Content any    `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(raw, &req)

			var sysText, lastUser string
			for _, m := range req.Messages {
				if m.Role == "system" {
					sysText += extractOpenAIMessageText(m.Content) + "\n"
				} else if m.Role == "user" {
					lastUser = extractOpenAIMessageText(m.Content)
				}
			}

			if strings.Contains(sysText, "conversation compactor") {
				writeFakeToolCallsTurn(w, req.Stream, "cmp_sum", nil, "- 保留核心诊断摘要\n- 下一步检查连接池")
				return
			}
			if strings.Contains(lastUser, "pad verbose") {
				writeFakeToolCallsTurn(w, req.Stream, "cmp_pad", nil, strings.Repeat("网关错误详情与下游耗时指标记录 ", 25))
				return
			}
			writeFakeToolCallsTurn(w, req.Stream, "cmp_ok", nil, "已基于上下文继续排查。")
		}))
		defer llm.Close()

		deps := newTestDeps(t, newAuthFixture())
		cfg := opsagent.DefaultConfig()
		cfg.Enabled = true
		cfg.LLM.BaseURL = llm.URL + "/v1"
		cfg.LLM.APIKey = "sk-test-key"
		cfg.LLM.Model = "mock-model"
		cfg.LLM.ContextWindow = 220

		svc, err := opsagent.New(cfg, deps)
		require.NoError(t, err)
		defer func() { _ = svc.Close() }()

		router := gin.New()
		svc.RegisterRoutes(router)

		// 1. Two-turn session -> manual compaction returns summary and messageId, and immediate second compact is a no-op.
		for i, id := range []string{"u-m1", "u-m2"} {
			wTurn := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
				"id": "sess-compact-man",
				"message": map[string]any{
					"id":    id,
					"role":  "user",
					"parts": []map[string]any{{"type": "text", "text": "short question " + string(rune('1'+i))}},
				},
			})
			require.Equal(t, http.StatusOK, wTurn.Code)
		}

		wMan := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/sessions/sess-compact-man/compact", "jwt-platform", nil)
		require.Equal(t, http.StatusOK, wMan.Code)
		var manResp struct {
			Compacted    bool   `json:"compacted"`
			BeforeTokens int    `json:"beforeTokens"`
			AfterTokens  int    `json:"afterTokens"`
			Summary      string `json:"summary"`
			MessageID    string `json:"messageId"`
		}
		require.NoError(t, json.Unmarshal(wMan.Body.Bytes(), &manResp))
		require.True(t, manResp.Compacted)
		require.NotEmpty(t, manResp.Summary)
		require.True(t, strings.HasPrefix(manResp.MessageID, "compact-"), "messageId=%q", manResp.MessageID)

		wManAgain := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/sessions/sess-compact-man/compact", "jwt-platform", nil)
		require.Equal(t, http.StatusOK, wManAgain.Code)
		require.Contains(t, wManAgain.Body.String(), `"compacted":false`)

		// 2. Verbose multi-turn history triggers auto-compaction on turn 3 and streams summary + messageId in data-compacted.
		for i, id := range []string{"u-a1", "u-a2"} {
			wPad := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
				"id": "sess-compact-auto",
				"message": map[string]any{
					"id":    id,
					"role":  "user",
					"parts": []map[string]any{{"type": "text", "text": "pad verbose " + string(rune('1'+i))}},
				},
			})
			require.Equal(t, http.StatusOK, wPad.Code)
		}

		wAuto := doJSONReq(router, http.MethodPost, opsagent.MountPrefix+"/api/chat", "jwt-platform", map[string]any{
			"id": "sess-compact-auto",
			"message": map[string]any{
				"id":    "u-a3",
				"role":  "user",
				"parts": []map[string]any{{"type": "text", "text": "continue root cause analysis"}},
			},
		})
		require.Equal(t, http.StatusOK, wAuto.Code)
		autoSSE := wAuto.Body.String()
		require.Contains(t, autoSSE, `"type":"data-compacted"`)
		require.Contains(t, autoSSE, `"summary":`)
		require.Contains(t, autoSSE, `"messageId":"compact-`)
		require.Contains(t, autoSSE, "已基于上下文继续排查。")
	})
}
