package sandbox

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// MountPrefix is the dedicated HTTP base path of the embedded sandbox agent. It
// sits outside httpapi's 64 KiB BodyLimit group; the sandbox caps request
// bodies itself (MaxBodyBytes).
const MountPrefix = "/api/v1/gatex/auto-router/sandbox-agent"

// Deps are the collaborators of the sandbox service.
type Deps struct {
	// Runner answers the dry-run tools; nil disables them.
	Runner DryRunner
	// Inspector answers inspect_group_grants; nil disables that tool.
	Inspector GroupInspector
	// Auth is the fail-closed platform-administrator resolver.
	Auth AuthDeps
	// Now optionally overrides the clock (tests).
	Now func() time.Time
	// Logger receives the SDK diagnostics.
	Logger *slog.Logger
}

// Service owns the embedded AgentKit instance, or the disabled stub.
type Service struct {
	enabled  bool
	reason   string
	message  string
	agent    *agentkit.Agent
	handler  http.Handler
	maxBytes int64
}

// Status is what the console reports as sandbox_agent.
type Status struct {
	Enabled bool   `json:"enabled"`
	Reason  string `json:"reason"`
}

// New builds the sandbox agent. A disabled or incomplete configuration returns
// a stub (never an error) so the console keeps working and the endpoint answers
// 503 with the reason.
func New(cfg Config, deps Deps) (*Service, error) {
	cfg.applyDefaults()
	if !cfg.Enabled {
		return NewDisabled(ReasonDisabled, "智能路由沙箱未启用；请设置 gatex.auto_router.sandbox_agent.enabled=true 并配置 LLM 通道。"), nil
	}
	if !cfg.Configured() {
		return NewDisabled(ReasonNoLLM, "智能路由沙箱已启用但缺少 llm.base_url 或 llm.model；请补全 gatex.auto_router.sandbox_agent.llm.*。"), nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	// One in-memory store for sessions, checkpoints and audit events: accepted
	// single-replica, survives no restart.
	store := agentkit.NewMemoryStore()
	agentCfg := agentkit.Config{
		Name:        "gatex-auto-router-sandbox",
		Description: "GateX 智能路由只读调优助手",
		LLM: agentkit.LLMConfig{
			BaseURL:           cfg.LLM.BaseURL,
			APIKey:            cfg.LLM.APIKey,
			Model:             cfg.LLM.Model,
			ContextWindow:     cfg.LLM.ContextWindow,
			HTTPTimeout:       cfg.LLM.HTTPTimeout,
			SupportsReasoning: cfg.LLM.SupportsReason,
			ReasoningEffort:   cfg.LLM.ReasoningEffort,
		},
		UI:                         agentkit.UIConfig{Title: "智能路由调优助手"},
		PromptProvider:             promptProvider(),
		Now:                        deps.Now,
		ActorResolver:              NewActorResolver(deps.Auth),
		RequireAuthForConfig:       true,
		ToolFilter:                 requireReadOnlyTool,
		ApprovalModeOverridePolicy: allowPlatformAdminOverride(),
		ReadOnlyMode:               true,
		SessionStore:               store,
		CheckpointStore:            store,
		AuditStore:                 store,
		MaxSteps:                   cfg.MaxSteps,
		ToolTimeout:                cfg.ToolTimeout,
		RateLimitPerMinute:         cfg.RateLimitPerMinute,
		MaxConcurrentRunsPerActor:  1,
		Logger:                     deps.Logger,
	}
	ag, err := agentkit.New(agentCfg)
	if err != nil {
		return nil, fmt.Errorf("sandbox: initialize agentkit: %s", logredact.RedactText(err.Error()))
	}
	ag.RegisterTools(tools(deps.Runner, deps.Inspector)...)
	// Builtins and Workspace stay zero: no filesystem, no shell, no runtime
	// tools, no uploads, no AGENTS.md/skills.
	return &Service{
		enabled:  true,
		reason:   ReasonReady,
		agent:    ag,
		handler:  ag.HandlerAt(MountPrefix),
		maxBytes: cfg.MaxBodyBytes,
	}, nil
}

// NewDisabled builds the stub answering 503 under MountPrefix.
func NewDisabled(reason, message string) *Service {
	if strings.TrimSpace(reason) == "" {
		reason = ReasonDisabled
	}
	if strings.TrimSpace(message) == "" {
		message = "智能路由沙箱未启用"
	}
	return &Service{reason: reason, message: message, maxBytes: DefaultMaxBodyBytes}
}

// Status reports whether the agent runs and why not.
func (s *Service) Status() Status {
	if s == nil {
		return Status{Enabled: false, Reason: ReasonDisabled}
	}
	if s.enabled {
		return Status{Enabled: true, Reason: ReasonReady}
	}
	reason := s.reason
	if reason == "" {
		reason = ReasonDisabled
	}
	return Status{Enabled: false, Reason: reason}
}

// Enabled reports whether the agent runs.
func (s *Service) Enabled() bool { return s != nil && s.enabled }

// RegisterRoutes mounts the sandbox under MountPrefix on r, outside httpapi's
// body limit. Every request body is capped at MaxBodyBytes (413 when exceeded).
func (s *Service) RegisterRoutes(r gin.IRouter) {
	if s == nil || r == nil {
		return
	}
	if !s.enabled {
		r.Any(MountPrefix, s.disabledHandler())
		r.Any(MountPrefix+"/*filepath", s.disabledHandler())
		return
	}
	cap := bodyCapMiddleware(s.maxBytes)
	mount := func(c *gin.Context) {
		cap(c)
		if c.IsAborted() {
			return
		}
		s.handler.ServeHTTP(c.Writer, c.Request)
	}
	r.Any(MountPrefix, mount)
	r.Any(MountPrefix+"/*filepath", mount)
}

func (s *Service) disabledHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"status":  "disabled",
			"enabled": false,
			"reason":  s.reason,
			"message": s.message,
		})
	}
}

// Close releases AgentKit background workers and stores.
func (s *Service) Close() error {
	if s == nil || s.agent == nil {
		return nil
	}
	return s.agent.Close()
}

// bodyCapMiddleware refuses a body above maxBytes with 413 before the agent
// reads it. A declared length is checked up front; an unknown (chunked) length
// is buffered up to maxBytes+1 so it is refused with 413 too, then the
// buffered body is handed to the agent.
func bodyCapMiddleware(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil {
			return
		}
		if c.Request.ContentLength > maxBytes {
			tooLarge(c, maxBytes)
			return
		}
		if c.Request.Body != nil {
			buf, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBytes+1))
			if err != nil {
				c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
					"status": "body_read_error",
					"error":  "could not read request body",
				})
				return
			}
			if int64(len(buf)) > maxBytes {
				tooLarge(c, maxBytes)
				return
			}
			c.Request.Body = io.NopCloser(bytes.NewReader(buf))
			c.Request.ContentLength = int64(len(buf))
		}
		c.Next()
	}
}

func tooLarge(c *gin.Context, maxBytes int64) {
	c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{
		"status":         "body_too_large",
		"error":          "request body too large",
		"max_body_bytes": maxBytes,
	})
}
