package opsagent

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/logredact"
)

// MountPrefix is the dedicated HTTP base path under which the GateX ops agent serves
// its UI, embed widget, and authenticated JSON/SSE APIs. It sits outside httpapi's
// 64 KiB BodyLimit group.
const MountPrefix = "/api/v1/gatex/ops-agent"

// ReasonDisabled identifies the disabled service state reported on /api/health.
const ReasonDisabled = "GATEX_OPS_AGENT_DISABLED"

//go:embed workspace
var embeddedWorkspace embed.FS

// Deps supplies the runtime GateX services and dependencies required by the ops agent.
type Deps struct {
	AppConfig         *config.Config
	DB                *sql.DB
	Auth              AuthDeps
	RequestLogEnabled func() bool
	Now               func() time.Time
	Logger            *slog.Logger
}

// Service owns the embedded AgentKit instance (or disabled stub) mounted into GateX.
type Service struct {
	enabled         bool
	disabledReason  string
	disabledMessage string
	agent           *agentkit.Agent
	handler         http.Handler
}

// New constructs the platform ops agent Service. When cfg.Enabled is false, a safe
// disabled stub is returned (answering 503 on MountPrefix) with nil error.
func New(cfg Config, deps Deps) (*Service, error) {
	cfg.applyDefaults()
	if !cfg.Enabled {
		return NewDisabled(ReasonDisabled,
			"运维智能体尚未启用；请在配置中开启 gatex.ops_agent.enabled=true（或设置环境变量 GATEX_OPS_AGENT_ENABLED=true）并配置可用的 LLM 通道。"), nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	workspaceFS, err := fs.Sub(embeddedWorkspace, "workspace")
	if err != nil {
		return nil, fmt.Errorf("opsagent: embedded workspace: %w", err)
	}

	approvalMode, _ := agentkit.NormalizeApprovalMode(cfg.ApprovalMode)
	llmCfg := buildAgentLLMConfig(cfg.LLM)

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

	var dbCfg agentkit.DatabaseConfig
	if deps.DB != nil {
		dbCfg = agentkit.DatabaseConfig{
			DB:          deps.DB,
			Dialect:     agentkit.DialectPostgres,
			TablePrefix: cfg.TablePrefix,
		}
	}

	agentCfg := agentkit.Config{
		Name:        "gatex-ops-agent",
		Description: "GateX 平台管理员专属运维智能体",
		LLM:         llmCfg,
		UI:          buildUIConfig(),
		Database:    dbCfg,
		Builtins:    builtins,
		Workspace: agentkit.WorkspaceConfig{
			FS:              workspaceFS,
			Dir:             cfg.WorkspaceDir,
			AutoReload:      cfg.WorkspaceDir != "",
			SkillPromptMode: "auto",
			Uploads: agentkit.WorkspaceUploadConfig{
				Enabled:            agentkit.Bool(cfg.Uploads.Enabled),
				Dir:                cfg.Uploads.Dir,
				MaxFileBytes:       cfg.Uploads.MaxFileBytes,
				MaxFilesPerRequest: cfg.Uploads.MaxFilesPerRequest,
				AllowedExtensions:  cfg.Uploads.AllowedExtensions,
			},
		},
		PromptExtenders:            []agentkit.PromptProvider{topologyPromptProvider(cfg, deps, workDir)},
		Now:                        deps.Now,
		ActorResolver:              NewActorResolver(deps.Auth),
		RequireAuthForConfig:       true,
		ToolFilter:                 requirePlatformAdminTool,
		ApprovalModeOverridePolicy: allowPlatformAdminOverride(cfg.AllowApprovalModeOverride),
		Redactor:                   agentkit.DefaultRedactor(),
		MaxSteps:                   cfg.MaxSteps,
		ToolTimeout:                cfg.ToolTimeout,
		MaxConcurrentRunsPerActor:  cfg.MaxConcurrentRunsPerActor,
		RateLimitPerMinute:         cfg.RateLimitPerMinute,
		ApprovalMode:               approvalMode,
		AllowApprovalModeOverride:  cfg.AllowApprovalModeOverride,
		FrameAncestors:             "'self'",
		Logger:                     deps.Logger,
	}

	ag, err := agentkit.New(agentCfg)
	if err != nil {
		return nil, fmt.Errorf("opsagent: initialize agentkit: %s", logredact.RedactText(err.Error()))
	}

	return &Service{
		enabled: true,
		agent:   ag,
		handler: ag.HandlerAt(MountPrefix),
	}, nil
}

// NewDisabled creates a disabled Service stub that consistently answers 503 under MountPrefix.
func NewDisabled(reason, message string) *Service {
	if strings.TrimSpace(reason) == "" {
		reason = ReasonDisabled
	}
	if strings.TrimSpace(message) == "" {
		message = "运维智能体尚未启用"
	}
	return &Service{
		enabled:         false,
		disabledReason:  reason,
		disabledMessage: message,
	}
}

// Enabled reports whether the ops agent is active.
func (s *Service) Enabled() bool {
	return s != nil && s.enabled
}

// RegisterRoutes mounts the ops agent directly onto r (bypassing httpapi 64 KiB body caps).
func (s *Service) RegisterRoutes(r gin.IRouter) {
	if s == nil || r == nil {
		return
	}
	if s.enabled && s.handler != nil {
		wrap := gin.WrapH(s.handler)
		r.Any(MountPrefix, wrap)
		r.Any(MountPrefix+"/*filepath", wrap)
		return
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

// Close releases AgentKit background workers and store resources.
func (s *Service) Close() error {
	if s == nil || s.agent == nil {
		return nil
	}
	return s.agent.Close()
}

func requirePlatformAdminTool(_ context.Context, actor agentkit.Actor, _ agentkit.Tool) bool {
	return actorHasRole(actor, RolePlatformAdmin)
}

func allowPlatformAdminOverride(allowed bool) func(context.Context, agentkit.Actor) bool {
	return func(_ context.Context, actor agentkit.Actor) bool {
		return allowed && actorHasRole(actor, RolePlatformAdmin)
	}
}

func buildAgentLLMConfig(in LLMConfig) agentkit.LLMConfig {
	out := agentkit.LLMConfig{
		BaseURL:             in.BaseURL,
		APIKey:              in.APIKey,
		Model:               in.Model,
		HTTPTimeout:         in.HTTPTimeout,
		ContextWindow:       in.ContextWindow,
		SupportsVision:      in.SupportsVision,
		SupportsAudio:       in.SupportsAudio,
		MaxContextImages:    in.MaxContextImages,
		MaxInlineImageBytes: in.MaxInlineImageBytes,
		MaxContextAudio:     in.MaxContextAudio,
		MaxInlineAudioBytes: in.MaxInlineAudioBytes,
		SupportsReasoning:   in.SupportsReasoning,
		ReasoningEffort:     in.ReasoningEffort,
	}
	if in.SummaryModel != "" || in.SummaryReasoningEffort != "" {
		summaryModel := in.SummaryModel
		if summaryModel == "" {
			summaryModel = in.Model
		}
		out.SummaryModel = &agentkit.LLMConfig{
			BaseURL:           in.BaseURL,
			APIKey:            in.APIKey,
			Model:             summaryModel,
			HTTPTimeout:       in.HTTPTimeout,
			SupportsReasoning: in.SupportsReasoning,
			ReasoningEffort:   in.SummaryReasoningEffort,
		}
	}
	if in.JudgeModel != "" || in.JudgeReasoningEffort != "" {
		judgeModel := in.JudgeModel
		if judgeModel == "" {
			judgeModel = in.Model
		}
		out.JudgeModel = &agentkit.LLMConfig{
			BaseURL:           in.BaseURL,
			APIKey:            in.APIKey,
			Model:             judgeModel,
			HTTPTimeout:       in.HTTPTimeout,
			SupportsReasoning: in.SupportsReasoning,
			ReasoningEffort:   in.JudgeReasoningEffort,
		}
	}
	return out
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
		fmt.Fprintf(&b, "- Working Directory (FS/Exec): `%s`\n", workDir)
		if cfg.WorkspaceDir != "" {
			fmt.Fprintf(&b, "- External Ops Workspace Dir: `%s`\n", cfg.WorkspaceDir)
		} else {
			_, _ = b.WriteString("- External Ops Workspace Dir: not configured (using embedded AGENTS.md)\n")
		}
		fmt.Fprintf(&b, "- Approval Mode: `%s` | Audit Table Prefix: `%s`\n", cfg.ApprovalMode, cfg.TablePrefix)
		fmt.Fprintf(&b, "- Uploads Enabled: `%v` | Vision: `%v` | Audio: `%v`\n", cfg.Uploads.Enabled, cfg.LLM.SupportsVision, cfg.LLM.SupportsAudio)
		return b.String(), nil
	})
}
