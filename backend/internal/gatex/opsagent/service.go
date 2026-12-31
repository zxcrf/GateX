package opsagent

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// MountPrefix is the dedicated HTTP base path under which the GateX ops agent serves
// its UI, embed widget, and authenticated JSON/SSE APIs. It sits outside httpapi's
// 64 KiB BodyLimit group.
const MountPrefix = "/api/v1/gatex/ops-agent"

// ReasonDisabled identifies the disabled service state reported on /api/health.
const ReasonDisabled = "GATEX_OPS_AGENT_DISABLED"

const (
	// defaultContextWindow is used when the catalog reports no context window.
	defaultContextWindow = 128000
	// The global LLM channel is always the local gateway; these are placeholders.
	gatewayPlaceholderBaseURL = "http://gatex-inproc/v1"
	gatewayPlaceholderAPIKey  = "gatex-inproc"
	checkpointMetaPrefix      = "ak:cpmeta:"
	maxChatBodyBytes          = 12 << 20
	maxResumeBodyBytes        = 2 << 20
	// maxSessionChoices bounds the per-session (model, key) memory.
	maxSessionChoices = 2048
)

// runCmdAllowlist is the production-safe Alpine BusyBox read-only command set:
// no source tree, git, go, curl, dig or redis-cli exists in the single binary image.
var runCmdAllowlist = []string{"ls", "cat", "head", "tail", "wc", "pwd", "uname", "date", "df", "ps"}

//go:embed workspace
var embeddedWorkspace embed.FS

var (
	errDependencyMissing = errors.New("opsagent: required dependency missing")
	errNoMember          = errors.New("opsagent: actor has no active member scope")
)

// Deps supplies the runtime GateX services and dependencies required by the ops agent.
type Deps struct {
	AppConfig         *config.Config
	DB                *sql.DB
	Auth              AuthDeps
	Catalog           Catalog
	Grants            GroupScopes
	APIKeys           APIKeys
	RequestLogEnabled func() bool
	// ESChannels returns the effective ES log channels (request body log and
	// site log mirror), including runtime switches, target overrides and
	// credentials, at call time. The result stays in process memory.
	ESChannels func() []ESChannel
	// UpstreamAccount resolves one registered upstream account's non-secret
	// service address by id (credentials never leave the resolver).
	UpstreamAccount func(ctx context.Context, id int64) (UpstreamAccountTarget, error)
	Now             func() time.Time
	Logger          *slog.Logger
}

// Service owns the shared AgentKit store, the model-less base agent (UI, sessions,
// uploads, audit) and the lazily built per-model agent pool.
type Service struct {
	enabled         bool
	disabledReason  string
	disabledMessage string

	cfg      Config
	deps     Deps
	now      func() time.Time
	workDir  string
	wsFS     fs.FS
	builtins agentkit.BuiltinToolsConfig

	resolver agentkit.ActorResolver
	store    *noCloseStore

	base   *poolEntry
	pool   *agentPool
	sess   *sessionMemory
	router http.Handler

	handler http.Handler
	closeMu sync.Mutex
	closed  bool
}

// New constructs the platform ops agent Service. When cfg.Enabled is false, a safe
// disabled stub is returned (answering 503 on MountPrefix) with nil error.
func New(cfg Config, deps Deps) (*Service, error) {
	cfg.applyDefaults()
	if !cfg.Enabled {
		return NewDisabled(ReasonDisabled,
			"运维智能体已关闭；如需重新开启请设置 gatex.ops_agent.enabled=true 或 GATEX_OPS_AGENT_ENABLED=true。"), nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	workspaceFS, err := fs.Sub(embeddedWorkspace, "workspace")
	if err != nil {
		return nil, fmt.Errorf("opsagent: embedded workspace: %w", err)
	}

	workDir := strings.TrimSpace(cfg.WorkspaceDir)
	if workDir == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil && strings.TrimSpace(wd) != "" {
			workDir = wd
		} else {
			workDir = "."
		}
	}
	builtins := agentkit.BuiltinsStandard(workDir)
	builtins.Runtime = false
	if builtins.Exec != nil {
		builtins.Exec.AllowedCommands = append([]string(nil), runCmdAllowlist...)
	}

	store, err := openStore(cfg, deps.DB)
	if err != nil {
		return nil, err
	}

	now := deps.Now
	if now == nil {
		now = time.Now
	}

	s := &Service{
		enabled:  true,
		cfg:      cfg,
		deps:     deps,
		now:      now,
		workDir:  workDir,
		wsFS:     workspaceFS,
		builtins: builtins,
		resolver: NewActorResolver(deps.Auth),
		store:    store,
		sess:     newSessionMemory(maxSessionChoices),
	}
	s.pool = newAgentPool(maxPooledModels, now, func(model string, contextWindow int) (*agentkit.Agent, error) {
		return s.buildAgent(model, contextWindow)
	})

	baseAgent, err := s.buildAgent("", 0)
	if err != nil {
		_ = store.closeUnderlying()
		return nil, err
	}
	s.base = &poolEntry{agent: baseAgent, handler: baseAgent.Handler(), lastUsed: now()}
	s.handler = s.newHandler()
	return s, nil
}

// NewDisabled creates a disabled Service stub that consistently answers 503 under MountPrefix.
func NewDisabled(reason, message string) *Service {
	if strings.TrimSpace(reason) == "" {
		reason = ReasonDisabled
	}
	if strings.TrimSpace(message) == "" {
		message = "运维智能体已关闭"
	}
	return &Service{enabled: false, disabledReason: reason, disabledMessage: message}
}

// Enabled reports whether the ops agent is active.
func (s *Service) Enabled() bool {
	return s != nil && s.enabled
}

// SetGatewayRouter binds the in-process gateway target (`*gin.Engine`):
// model agents call its `POST /v1/chat/completions` through the streaming
// RoundTripper instead of looping back over TCP.
func (s *Service) SetGatewayRouter(h http.Handler) {
	if s == nil || !s.enabled || h == nil {
		return
	}
	s.closeMu.Lock()
	s.router = h
	s.closeMu.Unlock()
}

// gatewayHandler returns the bound in-process gateway router, or nil before
// RegisterRoutes binds it.
func (s *Service) gatewayHandler() http.Handler {
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	return s.router
}

// RegisterRoutes mounts the ops agent directly onto r (bypassing httpapi's 64 KiB
// body cap) and binds r as the in-process gateway router when it is an http.Handler.
func (s *Service) RegisterRoutes(r gin.IRouter) {
	if s == nil || r == nil {
		return
	}
	if s.enabled {
		if h, ok := r.(http.Handler); ok {
			s.SetGatewayRouter(h)
		}
		if s.handler != nil {
			wrap := gin.WrapH(s.handler)
			r.Any(MountPrefix, wrap)
			r.Any(MountPrefix+"/*filepath", wrap)
			return
		}
	}
	disabledHandler := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"status":  "disabled",
			"enabled": false,
			"reason":  s.disabledReason,
			"message": s.disabledMessage,
		})
	}
	r.Any(MountPrefix, disabledHandler)
	r.Any(MountPrefix+"/*filepath", disabledHandler)
}

// Close releases the agent pool, the base agent and the underlying store.
func (s *Service) Close() error {
	if s == nil || !s.enabled {
		return nil
	}
	s.closeMu.Lock()
	if s.closed {
		s.closeMu.Unlock()
		return nil
	}
	s.closed = true
	s.closeMu.Unlock()

	if s.pool != nil {
		s.pool.closeAll()
	}
	if s.base != nil && s.base.agent != nil {
		_ = s.base.agent.Close()
	}
	if s.store != nil {
		return s.store.closeUnderlying()
	}
	return nil
}

func (s *Service) newHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/options", s.handleOptions)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/chat", s.handleChat)
	mux.HandleFunc("/api/chat/resume", s.handleChatResume)
	mux.HandleFunc("/api/sessions", s.forwardToBase)
	mux.HandleFunc("/api/sessions/", s.handleSessionRoute)
	mux.Handle("/", s.base.handler)
	return http.StripPrefix(MountPrefix, mux)
}

func (s *Service) buildAgent(model string, contextWindow int) (*agentkit.Agent, error) {
	approvalMode, _ := agentkit.NormalizeApprovalMode(s.cfg.ApprovalMode)
	agentCfg := agentkit.Config{
		Name:                       "gatex-ops-agent",
		Description:                "GateX 平台管理员专属运维智能体",
		UI:                         buildUIConfig(),
		SessionStore:               s.store,
		CheckpointStore:            s.store,
		AuditStore:                 s.store,
		Builtins:                   s.builtins,
		Workspace:                  s.workspaceConfig(),
		PromptExtenders:            []agentkit.PromptProvider{topologyPromptProvider(s.cfg, s.deps, s.workDir)},
		Now:                        s.now,
		ActorResolver:              s.resolver,
		RequireAuthForConfig:       true,
		ToolFilter:                 requirePlatformAdminTool,
		ApprovalModeOverridePolicy: allowPlatformAdminOverride(s.cfg.AllowApprovalModeOverride),
		Redactor:                   agentkit.DefaultRedactor(),
		MaxSteps:                   s.cfg.MaxSteps,
		ToolTimeout:                s.cfg.ToolTimeout,
		MaxConcurrentRunsPerActor:  s.cfg.MaxConcurrentRunsPerActor,
		RateLimitPerMinute:         s.cfg.RateLimitPerMinute,
		ApprovalMode:               approvalMode,
		AllowApprovalModeOverride:  s.cfg.AllowApprovalModeOverride,
		FrameAncestors:             "'self'",
		Logger:                     s.deps.Logger,
	}
	if model != "" {
		if contextWindow <= 0 {
			contextWindow = defaultContextWindow
		}
		agentCfg.LLM = agentkit.LLMConfig{
			BaseURL:       gatewayPlaceholderBaseURL,
			APIKey:        gatewayPlaceholderAPIKey,
			Model:         model,
			ContextWindow: contextWindow,
			HTTPTimeout:   s.cfg.HTTPTimeout,
			HTTPClient:    &http.Client{Transport: &inProcessTransport{engine: s.gatewayHandler}},
		}
		// Model agents are only reached through the dispatcher, never directly.
		agentCfg.UI.DisableUI = true
	}
	ag, err := agentkit.New(agentCfg)
	if err != nil {
		return nil, fmt.Errorf("opsagent: initialize agentkit: %s", logredact.RedactText(err.Error()))
	}
	// Same read-only admin API, controlled action, PG, ES and network diagnostic tools on the base and every model agent.
	ag.RegisterTools(s.newAPIReadTool(), s.newAPIActionTool(), s.newSQLQueryTool(), s.newESInspectTool(), s.newNetProbeTool())
	return ag, nil
}

func (s *Service) workspaceConfig() agentkit.WorkspaceConfig {
	return agentkit.WorkspaceConfig{
		FS:              s.wsFS,
		Dir:             s.cfg.WorkspaceDir,
		AutoReload:      s.cfg.WorkspaceDir != "",
		SkillPromptMode: "auto",
		Uploads: agentkit.WorkspaceUploadConfig{
			Enabled:            agentkit.Bool(s.cfg.Uploads.Enabled),
			Dir:                s.cfg.Uploads.Dir,
			MaxFileBytes:       s.cfg.Uploads.MaxFileBytes,
			MaxFilesPerRequest: s.cfg.Uploads.MaxFilesPerRequest,
			AllowedExtensions:  s.cfg.Uploads.AllowedExtensions,
		},
	}
}

/* ---------------- HTTP dispatch ---------------- */

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// authenticate applies the same fail-closed platform-admin rule as AgentKit.
func (s *Service) authenticate(r *http.Request) (agentkit.Actor, int, error) {
	actor, err := s.resolver(r.Context(), r)
	if err != nil {
		if errors.Is(err, agentkit.ErrForbidden) {
			return agentkit.Actor{}, http.StatusForbidden, err
		}
		return agentkit.Actor{}, http.StatusUnauthorized, err
	}
	return actor, 0, nil
}

func (s *Service) handleOptions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "仅支持 GET")
		return
	}
	actor, status, err := s.authenticate(r)
	if err != nil {
		writeError(w, status, "仅平台管理员可访问")
		return
	}
	nativeUserID, _ := actorMetaInt64(actor, "native_user_id")
	keys, err := s.usableKeys(r.Context(), nativeUserID, s.now())
	if err != nil {
		s.writeResolveError(w, err)
		return
	}

	resp := OptionsResponse{
		Enabled: s.cfg.Enabled,
		Models:  []ModelOption{},
		Keys:    make([]KeyOption, 0, len(keys)),
	}
	for _, key := range keys {
		resp.Keys = append(resp.Keys, toKeyOption(key))
	}
	if len(keys) > 0 {
		id := keys[0].ID
		resp.DefaultKeyID = &id
	}

	var selected *service.APIKey
	if r.URL.Query().Has("api_key_id") {
		raw := strings.TrimSpace(r.URL.Query().Get("api_key_id"))
		id, parseErr := strconv.ParseInt(raw, 10, 64)
		if parseErr != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "api_key_id 参数必须为正整数")
			return
		}
		for i := range keys {
			if keys[i].ID == id {
				selected = &keys[i]
				break
			}
		}
		if selected == nil {
			writeError(w, http.StatusForbidden, "所选 API Key 不可用：不属于当前管理员或不可用")
			return
		}
	} else if len(keys) > 0 {
		selected = &keys[0]
	}

	if selected != nil {
		id := selected.ID
		resp.SelectedKeyID = &id
		models, err := s.modelsForKey(r.Context(), actor, *selected)
		if err != nil {
			s.writeResolveError(w, err)
			return
		}
		resp.Models = models
		if first, ok := firstAvailableOption(models); ok {
			resp.DefaultModel = first.Code
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Service) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.base.handler.ServeHTTP(w, r)
		return
	}
	actor, status, err := s.authenticate(r)
	if err != nil {
		writeError(w, status, "仅平台管理员可访问")
		return
	}
	modelCode, keyID := selectionFromConfigContext(r.URL.Query().Get("context"))
	if modelCode != "" {
		m, _, _, resolveErr := s.resolveModelAndKey(r.Context(), actor, modelCode, keyID)
		if resolveErr == nil {
			entry, err := s.pool.get(m.Code, m.ContextWindow)
			if err != nil {
				s.writeResolveError(w, err)
				return
			}
			entry.handler.ServeHTTP(w, r)
			return
		}
	}
	s.base.handler.ServeHTTP(w, r)
}

// selectionFromConfigContext reads pageContext.model and pageContext.api_key_id
// from GET /api/config?context=...
func selectionFromConfigContext(raw string) (string, int64) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0
	}
	var payload struct {
		Model    string `json:"model"`
		APIKeyID any    `json:"api_key_id"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", 0
	}
	return strings.TrimSpace(payload.Model), coerceID(payload.APIKeyID)
}

type chatPeek struct {
	ID          string         `json:"id"`
	SessionID   string         `json:"sessionId"`
	Checkpoint  string         `json:"checkpointId"`
	PageContext map[string]any `json:"pageContext"`
}

func (c chatPeek) pageModel() string {
	if v, ok := c.PageContext["model"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func (c chatPeek) pageKeyID() int64 {
	return coerceID(c.PageContext["api_key_id"])
}

func coerceID(v any) int64 {
	switch n := v.(type) {
	case float64:
		if n > 0 && n == math.Trunc(n) && n <= math.MaxInt64 {
			return int64(n)
		}
	case string:
		if id, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil && id > 0 {
			return id
		}
	case json.Number:
		if id, err := n.Int64(); err == nil && id > 0 {
			return id
		}
	}
	return 0
}

func readBody(r *http.Request, limit int64) ([]byte, bool, error) {
	if r.Body == nil {
		return nil, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(body)) > limit {
		return nil, true, nil
	}
	return body, false, nil
}

func (s *Service) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.base.handler.ServeHTTP(w, r)
		return
	}
	actor, status, err := s.authenticate(r)
	if err != nil {
		writeError(w, status, "仅平台管理员可访问")
		return
	}
	body, tooLarge, err := readBody(r, maxChatBodyBytes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if tooLarge {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}
	var peek chatPeek
	if len(body) > 0 {
		_ = json.Unmarshal(body, &peek)
	}
	sessionID := strings.TrimSpace(peek.ID)
	modelCode := firstNonEmpty(r.Header.Get(HeaderModel), peek.pageModel())
	keyID := firstID(headerID(r, HeaderKeyID), peek.pageKeyID())
	if modelCode == "" || keyID == 0 {
		if choice, ok := s.sess.get(sessionChoiceKey(actor, sessionID)); ok {
			if modelCode == "" {
				modelCode = choice.model
			}
			if keyID == 0 {
				keyID = choice.keyID
			}
		}
	}

	model, key, status, err := s.resolveModelAndKey(r.Context(), actor, modelCode, keyID)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if memKey := sessionChoiceKey(actor, sessionID); memKey != "" {
		s.sess.set(memKey, sessionChoice{model: model.Code, keyID: key.ID})
	}

	entry, err := s.pool.get(model.Code, model.ContextWindow)
	if err != nil {
		s.writeResolveError(w, err)
		return
	}
	ctxOut := withGatewayAPIKey(r.Context(), key.Key)
	if token, ok := bearerToken(r.Header.Get("Authorization")); ok {
		ctxOut = withAdminJWT(ctxOut, token)
	}
	out := r.WithContext(ctxOut)
	out.Body = io.NopCloser(bytes.NewReader(body))
	entry.handler.ServeHTTP(w, out)
}

func (s *Service) handleChatResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.base.handler.ServeHTTP(w, r)
		return
	}
	actor, status, err := s.authenticate(r)
	if err != nil {
		writeError(w, status, "仅平台管理员可访问")
		return
	}
	body, tooLarge, err := readBody(r, maxResumeBodyBytes)
	if err != nil {
		writeError(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if tooLarge {
		writeError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}
	var peek chatPeek
	if len(body) > 0 {
		_ = json.Unmarshal(body, &peek)
	}
	sessionID := strings.TrimSpace(peek.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(peek.ID)
	}
	modelCode := firstNonEmpty(r.Header.Get(HeaderModel), peek.pageModel())
	if modelCode == "" {
		modelCode = s.checkpointModel(r.Context(), peek.Checkpoint)
	}
	keyID := firstID(headerID(r, HeaderKeyID), peek.pageKeyID())
	if choice, ok := s.sess.get(sessionChoiceKey(actor, sessionID)); ok {
		if modelCode == "" {
			modelCode = choice.model
		}
		if keyID == 0 {
			keyID = choice.keyID
		}
	}

	model, key, status, err := s.resolveModelAndKey(r.Context(), actor, modelCode, keyID)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if memKey := sessionChoiceKey(actor, sessionID); memKey != "" {
		s.sess.set(memKey, sessionChoice{model: model.Code, keyID: key.ID})
	}

	entry, err := s.pool.get(model.Code, model.ContextWindow)
	if err != nil {
		s.writeResolveError(w, err)
		return
	}
	outCtx := withGatewayAPIKey(r.Context(), key.Key)
	if token, ok := bearerToken(r.Header.Get("Authorization")); ok {
		outCtx = withAdminJWT(outCtx, token)
	}
	out := r.WithContext(outCtx)
	out.Body = io.NopCloser(bytes.NewReader(body))
	entry.handler.ServeHTTP(w, out)
}

// checkpointModel reads the pageContext.model recorded in the shared checkpoint
// meta (`ak:cpmeta:<id>`), so a resume can pick the model the run was using.
func (s *Service) checkpointModel(ctx context.Context, checkpointID string) string {
	checkpointID = strings.TrimSpace(checkpointID)
	if checkpointID == "" || s.store == nil {
		return ""
	}
	raw, ok, err := s.store.Get(ctx, checkpointMetaPrefix+checkpointID)
	if err != nil || !ok || len(raw) == 0 {
		return ""
	}
	var meta struct {
		PageContext map[string]any `json:"pageContext"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return ""
	}
	if v, ok := meta.PageContext["model"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func (s *Service) forwardToBase(w http.ResponseWriter, r *http.Request) {
	s.base.handler.ServeHTTP(w, r)
}

func (s *Service) handleSessionRoute(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/compact") {
		s.base.handler.ServeHTTP(w, r)
		return
	}
	actor, status, err := s.authenticate(r)
	if err != nil {
		writeError(w, status, "仅平台管理员可访问")
		return
	}
	sessionID := sessionIDFromCompactPath(r.URL.Path)
	modelCode := firstNonEmpty(r.Header.Get(HeaderModel), r.URL.Query().Get("model"))
	keyID := headerID(r, HeaderKeyID)
	if choice, ok := s.sess.get(sessionChoiceKey(actor, sessionID)); ok {
		if modelCode == "" {
			modelCode = choice.model
		}
		if keyID == 0 {
			keyID = choice.keyID
		}
	}

	model, key, status, err := s.resolveModelAndKey(r.Context(), actor, modelCode, keyID)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	entry, err := s.pool.get(model.Code, model.ContextWindow)
	if err != nil {
		s.writeResolveError(w, err)
		return
	}
	entry.handler.ServeHTTP(w, r.WithContext(withGatewayAPIKey(r.Context(), key.Key)))
}

func sessionIDFromCompactPath(path string) string {
	rest := strings.TrimPrefix(path, "/api/sessions/")
	rest = strings.TrimSuffix(rest, "/compact")
	rest = strings.Trim(rest, "/")
	return rest
}

// resolveKey verifies that the requested key (or the first usable one when
// keyID is 0) belongs to this administrator and is usable.
func (s *Service) resolveKey(ctx context.Context, actor agentkit.Actor, keyID int64) (service.APIKey, int, error) {
	nativeUserID, _ := actorMetaInt64(actor, "native_user_id")
	keys, err := s.usableKeys(ctx, nativeUserID, s.now())
	if err != nil {
		return service.APIKey{}, s.statusForError(err), err
	}
	if keyID > 0 {
		for _, key := range keys {
			if key.ID == keyID {
				return key, 0, nil
			}
		}
		return service.APIKey{}, http.StatusForbidden, errors.New("所选 API Key 不可用：不属于当前管理员或未绑定有效分组")
	}
	if len(keys) == 0 {
		return service.APIKey{}, http.StatusBadRequest, errors.New("当前账号没有可用的 API Key：需为启用、未过期、已绑定有效分组且未设置 IP 白/黑名单的密钥，可到 /keys 创建或调整")
	}
	return keys[0], 0, nil
}

// resolveModelAndKey is key-first: the key decides which models are callable,
// and a model outside that key's list is rejected.
func (s *Service) resolveModelAndKey(ctx context.Context, actor agentkit.Actor, modelCode string, keyID int64) (catalog.CallableModel, service.APIKey, int, error) {
	key, status, err := s.resolveKey(ctx, actor, keyID)
	if err != nil {
		return catalog.CallableModel{}, service.APIKey{}, status, err
	}
	models, err := s.modelsForKey(ctx, actor, key)
	if err != nil {
		return catalog.CallableModel{}, service.APIKey{}, s.statusForError(err), err
	}
	model, ok := findModelOption(models, modelCode)
	if !ok && strings.TrimSpace(modelCode) == "" {
		if first, has := firstAvailableOption(models); has {
			model, ok = first, true
		}
	}
	if !ok || !model.Available {
		return catalog.CallableModel{}, service.APIKey{}, http.StatusBadRequest, errors.New("所选模型不可用，或不属于所选 API 密钥的可用模型范围")
	}
	return catalog.CallableModel{
		Code:          model.Code,
		DisplayName:   model.DisplayName,
		Platform:      model.Platform,
		ContextWindow: model.ContextWindow,
		Available:     true,
	}, key, 0, nil
}

func (s *Service) statusForError(err error) int {
	switch {
	case errors.Is(err, errNoMember):
		return http.StatusForbidden
	case errors.Is(err, errDependencyMissing):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func (s *Service) writeResolveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoMember):
		writeError(w, http.StatusForbidden, "当前账号没有有效的 GateX 成员身份")
	case errors.Is(err, errDependencyMissing):
		writeError(w, http.StatusServiceUnavailable, "运维智能体服务未正确装配")
	default:
		writeError(w, http.StatusInternalServerError, "服务暂时不可用，请稍后重试")
	}
}

/* ---------------- request helpers ---------------- */

const (
	// HeaderModel / HeaderKeyID let the console pin the model and key per request.
	HeaderModel = "X-Ops-Agent-Model"
	HeaderKeyID = "X-Ops-Agent-Key-Id"
)

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstID(values ...int64) int64 {
	for _, v := range values {
		if v > 0 {
			return v
		}
	}
	return 0
}

func headerID(r *http.Request, name string) int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get(name)), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

/* ---------------- per-session choice memory ---------------- */

// sessionChoiceKey scopes the remembered choice to its actor: a session id is
// client-supplied, so one administrator must never overwrite another's memory.
func sessionChoiceKey(actor agentkit.Actor, sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	return actor.ID + "|" + sessionID
}

type sessionChoice struct {
	model string
	keyID int64
}

type sessionMemory struct {
	mu    sync.Mutex
	max   int
	order []string
	items map[string]sessionChoice
}

func newSessionMemory(max int) *sessionMemory {
	if max <= 0 {
		max = maxSessionChoices
	}
	return &sessionMemory{max: max, items: make(map[string]sessionChoice)}
}

func (m *sessionMemory) set(sessionID string, choice sessionChoice) {
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.items[sessionID]; exists {
		delete(m.items, sessionID)
		for i, id := range m.order {
			if id == sessionID {
				m.order = append(m.order[:i], m.order[i+1:]...)
				break
			}
		}
	}
	for len(m.items) >= m.max && len(m.order) > 0 {
		oldest := m.order[0]
		m.order = m.order[1:]
		delete(m.items, oldest)
	}
	m.items[sessionID] = choice
	m.order = append(m.order, sessionID)
}

func (m *sessionMemory) get(sessionID string) (sessionChoice, bool) {
	if sessionID == "" {
		return sessionChoice{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	choice, ok := m.items[sessionID]
	return choice, ok
}

/* ---------------- shared store wrapper ---------------- */

type sharedStore interface {
	agentkit.SessionStore
	agentkit.CheckpointStore
	agentkit.AuditStore
	UpdateSessionMeta(ctx context.Context, sessionID, actorID, model string, totalTokens int) error
	Delete(ctx context.Context, checkpointID string) error
	PruneCheckpoints(ctx context.Context, olderThan time.Time) (int64, error)
}

// noCloseStore shares one AgentKit store between the base agent and every model
// agent: each Agent.Close() closes its SessionStore, which must not tear down the
// shared store. Only Service.Close closes the underlying store.
type noCloseStore struct {
	inner sharedStore
}

func openStore(cfg Config, db *sql.DB) (*noCloseStore, error) {
	var inner sharedStore
	if db != nil {
		sqlStore, err := agentkit.NewSQLStore(db, agentkit.DialectPostgres, cfg.TablePrefix)
		if err != nil {
			return nil, fmt.Errorf("opsagent: open store: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := sqlStore.InitSchema(ctx); err != nil {
			return nil, fmt.Errorf("opsagent: init schema: %w", err)
		}
		inner = sqlStore
	} else {
		inner = agentkit.NewMemoryStore()
	}
	return &noCloseStore{inner: inner}, nil
}

func (n *noCloseStore) closeUnderlying() error {
	if n == nil || n.inner == nil {
		return nil
	}
	return n.inner.Close()
}

func (n *noCloseStore) GetSession(ctx context.Context, sessionID string) (*agentkit.Session, bool, error) {
	return n.inner.GetSession(ctx, sessionID)
}
func (n *noCloseStore) AppendMessages(ctx context.Context, sessionID, actorID string, msgs ...agentkit.StoredMessage) error {
	return n.inner.AppendMessages(ctx, sessionID, actorID, msgs...)
}
func (n *noCloseStore) ReplaceMessages(ctx context.Context, sessionID, actorID string, msgs ...agentkit.StoredMessage) error {
	return n.inner.ReplaceMessages(ctx, sessionID, actorID, msgs...)
}
func (n *noCloseStore) ListSessions(ctx context.Context, actorID string) ([]*agentkit.Session, error) {
	return n.inner.ListSessions(ctx, actorID)
}
func (n *noCloseStore) DeleteSession(ctx context.Context, sessionID, actorID string) error {
	return n.inner.DeleteSession(ctx, sessionID, actorID)
}
func (n *noCloseStore) Close() error { return nil }

func (n *noCloseStore) Get(ctx context.Context, checkpointID string) ([]byte, bool, error) {
	return n.inner.Get(ctx, checkpointID)
}
func (n *noCloseStore) Set(ctx context.Context, checkpointID string, data []byte) error {
	return n.inner.Set(ctx, checkpointID, data)
}
func (n *noCloseStore) Delete(ctx context.Context, checkpointID string) error {
	return n.inner.Delete(ctx, checkpointID)
}
func (n *noCloseStore) PruneCheckpoints(ctx context.Context, olderThan time.Time) (int64, error) {
	return n.inner.PruneCheckpoints(ctx, olderThan)
}

func (n *noCloseStore) AppendAudit(ctx context.Context, event agentkit.AuditEvent) error {
	return n.inner.AppendAudit(ctx, event)
}
func (n *noCloseStore) ListAudits(ctx context.Context, query agentkit.AuditQuery) ([]agentkit.AuditEvent, error) {
	return n.inner.ListAudits(ctx, query)
}
func (n *noCloseStore) UpdateSessionMeta(ctx context.Context, sessionID, actorID, model string, totalTokens int) error {
	return n.inner.UpdateSessionMeta(ctx, sessionID, actorID, model, totalTokens)
}

/* ---------------- agent kit policy & UI ---------------- */

func requirePlatformAdminTool(_ context.Context, actor agentkit.Actor, _ agentkit.Tool) bool {
	return actorHasRole(actor, RolePlatformAdmin)
}

func allowPlatformAdminOverride(allowed bool) func(context.Context, agentkit.Actor) bool {
	return func(_ context.Context, actor agentkit.Actor) bool {
		return allowed && actorHasRole(actor, RolePlatformAdmin)
	}
}

func buildUIConfig() agentkit.UIConfig {
	const intro = "仅面向平台管理员开放，提供文件读写检索、命令与 Shell 执行及交互确认等通用运维基础能力，所有写入与 Shell 操作均受审批策略保护。"
	return agentkit.UIConfig{
		Title:   "GateX 平台运维智能体",
		Welcome: intro,
		Theme: agentkit.ThemeConfig{
			DefaultMode: "light",
			AccentColor: "#2563eb",
		},
		WelcomePage: agentkit.WelcomeConfig{
			Layout:     "console",
			Badge:      "PLATFORM OPS",
			Title:      "GateX 平台运维智能体",
			Subtitle:   intro,
			FooterNote: "仅平台管理员 (platform_admin) 可用 · 会话与工具调用均已持久化审计",
		},
	}
}

func topologyPromptProvider(cfg Config, deps Deps, workDir string) agentkit.PromptProvider {
	return agentkit.PromptFunc(func(_ context.Context, actor agentkit.Actor, _ agentkit.PageContext) (string, error) {
		var b strings.Builder
		_, _ = b.WriteString("## Current GateX Runtime Topology (Non-Secret)\n")
		fmt.Fprintf(&b, "- Authenticated Operator: `%s` (`%s`, roles=`%s`)\n",
			actor.ID, actor.Name, strings.Join(actor.Roles, ","))

		if app := deps.AppConfig; app != nil {
			runMode := strings.TrimSpace(app.RunMode)
			if runMode == "" {
				runMode = "standard"
			}
			fmt.Fprintf(&b, "- Server Mode: `%s` | Run Mode: `%s` | Timezone: `%s`\n",
				app.Server.Mode, runMode, app.Timezone)
			if app.Database.Host != "" || app.Database.DBName != "" {
				fmt.Fprintf(&b, "- PostgreSQL Target: `%s:%d/%s` (sslmode=`%s`, credentials omitted)\n",
					app.Database.Host, app.Database.Port, app.Database.DBName, app.Database.SSLMode)
			}
			if app.Redis.Host != "" {
				fmt.Fprintf(&b, "- Redis Target: `%s:%d` db=`%d` (tls=`%v`, credentials omitted)\n",
					app.Redis.Host, app.Redis.Port, app.Redis.DB, app.Redis.EnableTLS)
			}
			fmt.Fprintf(&b, "- Ops Hard Switch (`ops.enabled`): `%v`\n", app.Ops.Enabled)
		}
		if deps.RequestLogEnabled != nil {
			fmt.Fprintf(&b, "- Gateway ES Request Body Log Active: `%v`\n", deps.RequestLogEnabled())
		}
		if deps.ESChannels != nil {
			_, _ = b.WriteString("- ES Log Channels (credentials omitted):\n")
			for _, ch := range deps.ESChannels() {
				endpoints := make([]string, 0, len(ch.URLs))
				for _, raw := range ch.URLs {
					endpoints = append(endpoints, sanitizeESEndpoint(raw))
				}
				fmt.Fprintf(&b, "  - `%s`: enabled=`%v` | index_patterns=`%s` | endpoints=`%s`\n",
					ch.Name, ch.Enabled, strings.Join(ch.IndexPatterns, ","), strings.Join(endpoints, ","))
			}
		}
		fmt.Fprintf(&b, "- Working Directory (FS/Exec): `%s`\n", workDir)
		if cfg.WorkspaceDir != "" {
			fmt.Fprintf(&b, "- External Ops Workspace Dir: `%s`\n", cfg.WorkspaceDir)
		} else {
			_, _ = b.WriteString("- External Ops Workspace Dir: not configured (using embedded AGENTS.md)\n")
		}
		fmt.Fprintf(&b, "- Approval Mode: `%s` | Audit Table Prefix: `%s`\n", cfg.ApprovalMode, cfg.TablePrefix)
		fmt.Fprintf(&b, "- Uploads Enabled: `%v`\n", cfg.Uploads.Enabled)
		return b.String(), nil
	})
}
