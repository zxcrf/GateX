//go:build unit

package gatex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/logmirror"
	"github.com/Wei-Shaw/sub2api/internal/gatex/opsagent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type opsESMemStore struct {
	mu    sync.Mutex
	value string
	ok    bool
}

func (s *opsESMemStore) Get(context.Context) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value, s.ok, nil
}

func (s *opsESMemStore) Set(_ context.Context, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value, s.ok = value, true
	return nil
}

func (s *opsESMemStore) Delete(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value, s.ok = "", false
	return nil
}

type opsESFakeTokens struct{}

func (opsESFakeTokens) ValidateToken(tok string) (*service.JWTClaims, error) {
	if tok != "jwt-module-es" {
		return nil, errors.New("invalid jwt")
	}
	return &service.JWTClaims{UserID: 1, Role: service.RoleAdmin, TokenVersion: 1}, nil
}

type opsESFakeUsers struct{}

func (opsESFakeUsers) GetByID(context.Context, int64) (*service.User, error) {
	return &service.User{ID: 1, Email: "ops@gatex.local", Username: "Ops", Role: service.RoleAdmin, Status: service.StatusActive, TokenVersion: 1}, nil
}

type opsESFakePlatform struct{}

func (opsESFakePlatform) IsPlatformAdminRow(context.Context, *service.User) (bool, error) {
	return true, nil
}

type opsESFakeScopes struct{}

func (opsESFakeScopes) GetActiveScopeByNativeUserID(context.Context, int64) (*domain.MemberDetail, error) {
	return &domain.MemberDetail{
		Member: domain.Member{ID: 10, GatexUserID: 100, NativeUserID: 1, Role: domain.RoleTeamAdmin, Status: domain.StatusActive},
		Team:   domain.Team{ID: 1, Code: domain.RootCode, Kind: domain.KindRoot, Status: domain.StatusActive, Path: "/1/"},
		User:   domain.User{ID: 100, Email: "ops@gatex.local", DisplayName: "Platform Ops", Status: domain.StatusActive},
	}, nil
}

type opsESFakeCatalog struct{}

func (opsESFakeCatalog) ListCallable(context.Context, int64, int64) ([]catalog.CallableModel, float64, error) {
	return []catalog.CallableModel{
		{Code: "m1", DisplayName: "Model One", Vendor: "V1", Platform: "openai", ModelType: "chat", ContextWindow: 100000, Available: true},
	}, 1, nil
}

type opsESFakeGrants struct{}

func (opsESFakeGrants) PublicGroup() (int64, string, bool)  { return 10, "gatex-public", true }
func (opsESFakeGrants) SubscriptionGroups() ([]int64, bool) { return nil, false }

type opsESFakeKeys struct{}

func (opsESFakeKeys) ListByUserID(_ context.Context, _ int64, _ pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	gid := int64(10)
	return []service.APIKey{{
		ID: 11, UserID: 1, Key: "sk-module-es-111111111111111111", Name: "key-11",
		GroupID: &gid, Group: &service.Group{ID: gid, Name: "gatex-public", Status: service.StatusActive},
		Status: service.StatusActive,
	}}, nil, nil
}

type opsESGateway struct {
	mu       sync.Mutex
	nextArgs map[string]any
	prompts  []string
	results  []string
}

func (g *opsESGateway) recordPrompt(prompt string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.prompts = append(g.prompts, prompt)
}

func (g *opsESGateway) lastPrompt() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.prompts) == 0 {
		return ""
	}
	return g.prompts[len(g.prompts)-1]
}

func (g *opsESGateway) lastResult() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.results) == 0 {
		return ""
	}
	return g.results[len(g.results)-1]
}

func (g *opsESGateway) setNext(args map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextArgs = args
}

func (g *opsESGateway) handle(c *gin.Context) {
	raw, _ := io.ReadAll(c.Request.Body)
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &req)
	var toolResults []string
	systemPrompt := ""
	for _, m := range req.Messages {
		var text string
		_ = json.Unmarshal(m.Content, &text)
		switch m.Role {
		case "system":
			systemPrompt = text
		case "tool":
			toolResults = append(toolResults, text)
		}
	}
	if len(toolResults) == 0 {
		g.recordPrompt(systemPrompt)
	}
	c.Header("Content-Type", "text/event-stream")
	c.Writer.WriteHeader(http.StatusOK)
	if len(toolResults) == 0 {
		g.mu.Lock()
		args := g.nextArgs
		g.mu.Unlock()
		argsJSON, _ := json.Marshal(args)
		chunk, _ := json.Marshal(map[string]any{
			"id": "turn", "object": "chat.completion.chunk", "created": 1, "model": "m1",
			"choices": []map[string]any{{"index": 0, "finish_reason": "tool_calls", "delta": map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{{
					"index": 0, "id": "call_es", "type": "function",
					"function": map[string]any{"name": "gatex_es_inspect", "arguments": string(argsJSON)},
				}},
			}}},
		})
		_, _ = c.Writer.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
	} else {
		g.mu.Lock()
		g.results = append(g.results, toolResults[len(toolResults)-1])
		g.mu.Unlock()
		chunk, _ := json.Marshal(map[string]any{
			"id": "turn", "object": "chat.completion.chunk", "created": 1, "model": "m1",
			"choices": []map[string]any{{"index": 0, "finish_reason": "stop", "delta": map[string]any{"role": "assistant", "content": "DONE"}}},
		})
		_, _ = c.Writer.Write([]byte("data: " + string(chunk) + "\n\ndata: [DONE]\n\n"))
	}
	c.Writer.Flush()
}

func postOpsESChat(t *testing.T, engine http.Handler, sessionID string) {
	t.Helper()
	payload := map[string]any{
		"id":           sessionID,
		"approvalMode": "strict",
		"pageContext":  map[string]any{"model": "m1", "api_key_id": 11},
		"messages": []map[string]any{{
			"id": "m-" + sessionID, "role": "user",
			"parts": []map[string]any{{"type": "text", "text": "诊断 ES 通道"}},
		}},
	}
	raw, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, opsagent.MountPrefix+"/api/chat", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer jwt-module-es")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// Runtime URL overrides are reflected by the channel callback when the
// deployment carries no credentials (the mirror only locks URLs then).
func TestModuleESChannelsReflectRuntimeURLOverride(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })

	cfg := logmirror.DefaultConfig()
	cfg.URLs = []string{"http://deploy-es.internal:9200"}
	done := make(chan struct{})
	close(done)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Module{opt: Options{LogMirror: cfg}, log: log, done: done}
	m.logMirror = logmirror.New(cfg, &opsESMemStore{}, log)
	m.logMirror.SetPollInterval(time.Hour)
	m.startLogMirror(context.Background())
	t.Cleanup(func() { m.Stop(context.Background()) })

	findMirror := func() opsagent.ESChannel {
		for _, ch := range m.esChannels() {
			if ch.Name == opsagent.ESChannelLogMirror {
				return ch
			}
		}
		t.Fatal("missing log_mirror channel")
		return opsagent.ESChannel{}
	}
	ch := findMirror()
	require.False(t, ch.Enabled)
	require.Equal(t, []string{"http://deploy-es.internal:9200"}, ch.URLs)
	require.Equal(t, []string{"ai_model_log_*"}, ch.IndexPatterns)

	_, err := m.logMirror.Update(context.Background(), logmirror.Runtime{
		Enabled:           true,
		URLs:              []string{"http://runtime-es.internal:9200"},
		IndexPrefix:       "runtime_log_",
		Timezone:          logmirror.DefaultTimezone,
		RouteNameTemplate: "{group}",
	})
	require.NoError(t, err)
	ch = findMirror()
	require.True(t, ch.Enabled)
	require.Equal(t, []string{"http://runtime-es.internal:9200"}, ch.URLs)
	require.Equal(t, []string{"runtime_log_*"}, ch.IndexPatterns)
}

// The module's ES channel callback must carry both channels' effective targets,
// runtime switches and credentials into the ops agent's topology prompt and tool.
func TestModuleESChannelsFlowIntoOpsAgent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	servermiddleware.SetGatexGatewayTap(nil)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })

	const (
		reqAPIKey     = "module-req-api-key-secret"
		mirrorPass    = "module-mirror-pass-secret"
		requestESBody = `{"cluster_name":"gatex","status":"green","number_of_nodes":1}`
	)
	var (
		reqMu, mirrorMu sync.Mutex
		reqHits         []string
		mirrorHits      []string
		mirrorAuth      string
	)
	reqES := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqMu.Lock()
		reqHits = append(reqHits, r.URL.Path+"|"+r.Header.Get("Authorization"))
		reqMu.Unlock()
		_, _ = w.Write([]byte(requestESBody))
	}))
	defer reqES.Close()
	mirrorES := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorMu.Lock()
		mirrorHits = append(mirrorHits, r.URL.Path)
		mirrorAuth = r.Header.Get("Authorization")
		mirrorMu.Unlock()
		_, _ = w.Write([]byte(`{"cluster_name":"mirror","status":"yellow","number_of_nodes":1}`))
	}))
	defer mirrorES.Close()

	// Build the module with the request log running and the log mirror off.
	reqCfg := reqlog.DefaultConfig()
	reqCfg.Enabled = true
	reqCfg.ES.URL = reqES.URL
	reqCfg.ES.APIKey = reqAPIKey
	reqCfg.ES.Password = "unused-request-password"
	reqCfg.ES.ManageTemplate = false

	mirrorCfg := logmirror.DefaultConfig()
	mirrorCfg.URLs = []string{mirrorES.URL}
	mirrorCfg.Username = "mirror-user"
	mirrorCfg.Password = mirrorPass

	done := make(chan struct{})
	close(done)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Module{opt: Options{RequestLog: reqCfg, LogMirror: mirrorCfg}, log: log, done: done}
	m.startRequestLog()
	require.NotNil(t, m.reqlog)

	mirrorStore := &opsESMemStore{}
	m.logMirror = logmirror.New(mirrorCfg, mirrorStore, log)
	m.logMirror.SetPollInterval(time.Hour)
	m.startLogMirror(context.Background())
	t.Cleanup(func() { m.Stop(context.Background()) })

	opsCfg := opsagent.DefaultConfig()
	opsCfg.RateLimitPerMinute = 1000
	opsCfg.MaxSteps = 16
	deps := m.opsAgentDeps(Options{OpsAgent: opsCfg}, ModuleDeps{})
	deps.Auth = opsagent.AuthDeps{
		Tokens:   opsESFakeTokens{},
		Users:    opsESFakeUsers{},
		Platform: opsESFakePlatform{},
		Scope:    opsESFakeScopes{},
	}
	deps.Catalog = opsESFakeCatalog{}
	deps.Grants = opsESFakeGrants{}
	deps.APIKeys = opsESFakeKeys{}
	svc, err := opsagent.New(opsCfg, deps)
	require.NoError(t, err)
	t.Cleanup(func() { _ = svc.Close() })

	gw := &opsESGateway{}
	engine := gin.New()
	engine.POST("/v1/chat/completions", gw.handle)
	svc.RegisterRoutes(engine)

	// Run 1: request log enabled and reachable with its API key; mirror off.
	gw.setNext(map[string]any{"channel": "request_log", "action": "cluster_health"})
	postOpsESChat(t, engine, "sess-mod-es-1")
	prompt := gw.lastPrompt()
	require.Contains(t, prompt, "request_log")
	require.Contains(t, prompt, "gatex-body-log-*")
	require.Contains(t, prompt, "enabled=`true`")
	require.Contains(t, prompt, "log_mirror")
	require.Contains(t, prompt, "ai_model_log_*")
	require.Contains(t, prompt, "enabled=`false`")
	for _, secret := range []string{reqAPIKey, mirrorPass, "unused-request-password"} {
		require.NotContains(t, prompt, secret)
	}
	require.Contains(t, gw.lastResult(), `"status":"green"`)

	reqMu.Lock()
	require.Len(t, reqHits, 1)
	require.Equal(t, "/_cluster/health|ApiKey "+reqAPIKey, reqHits[0])
	reqMu.Unlock()

	// Switch the log mirror on at runtime with a new target URL and index prefix.
	_, err = m.logMirror.Update(context.Background(), logmirror.Runtime{
		Enabled:           true,
		URLs:              []string{mirrorES.URL},
		IndexPrefix:       "site_log_",
		Timezone:          logmirror.DefaultTimezone,
		RouteNameTemplate: "{group}",
	})
	require.NoError(t, err)

	// Run 2: the runtime switch must reach both the prompt and the tool.
	gw.setNext(map[string]any{"channel": "log_mirror", "action": "cluster_health"})
	postOpsESChat(t, engine, "sess-mod-es-2")
	prompt = gw.lastPrompt()
	require.Contains(t, prompt, "site_log_*")
	require.Contains(t, prompt, "enabled=`true`")
	require.NotContains(t, prompt, mirrorPass)
	require.Contains(t, gw.lastResult(), `"status":"yellow"`)

	mirrorMu.Lock()
	require.Len(t, mirrorHits, 1)
	require.Equal(t, "/_cluster/health", mirrorHits[0])
	require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("mirror-user:"+mirrorPass)), mirrorAuth)
	mirrorMu.Unlock()

	// Switching it back off is reflected again.
	_, err = m.logMirror.Update(context.Background(), logmirror.Runtime{
		Enabled:           false,
		URLs:              []string{mirrorES.URL},
		IndexPrefix:       "site_log_",
		Timezone:          logmirror.DefaultTimezone,
		RouteNameTemplate: "{group}",
	})
	require.NoError(t, err)
	gw.setNext(map[string]any{"channel": "log_mirror", "action": "cluster_health"})
	postOpsESChat(t, engine, "sess-mod-es-3")
	require.Contains(t, gw.lastPrompt(), "enabled=`false`")
	require.Contains(t, gw.lastResult(), `"enabled":false`)
}
