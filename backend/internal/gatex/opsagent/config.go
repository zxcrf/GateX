// Package opsagent embeds an isolated AgentKit platform-operations assistant
// inside GateX, strictly restricted to authenticated platform administrators.
package opsagent

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/spf13/viper"
)

const keyPrefix = "gatex.ops_agent."

// Configuration keys under config.yaml `gatex.ops_agent.*` and environment `GATEX_OPS_AGENT_*`.
const (
	KeyEnabled                   = keyPrefix + "enabled"
	KeyLLMBaseURL                = keyPrefix + "llm.base_url"
	KeyLLMAPIKey                 = keyPrefix + "llm.api_key"
	KeyLLMModel                  = keyPrefix + "llm.model"
	KeyLLMSupportsReasoning      = keyPrefix + "llm.supports_reasoning"
	KeyLLMReasoningEffort        = keyPrefix + "llm.reasoning_effort"
	KeyLLMSupportsVision         = keyPrefix + "llm.supports_vision"
	KeyLLMSupportsAudio          = keyPrefix + "llm.supports_audio"
	KeyLLMMaxContextImages       = keyPrefix + "llm.max_context_images"
	KeyLLMMaxInlineImageBytes    = keyPrefix + "llm.max_inline_image_bytes"
	KeyLLMMaxContextAudio        = keyPrefix + "llm.max_context_audio"
	KeyLLMMaxInlineAudioBytes    = keyPrefix + "llm.max_inline_audio_bytes"
	KeyLLMContextWindow          = keyPrefix + "llm.context_window"
	KeyLLMHTTPTimeout            = keyPrefix + "llm.http_timeout"
	KeyLLMSummaryModel           = keyPrefix + "llm.summary_model"
	KeyLLMSummaryReasoningEffort = keyPrefix + "llm.summary_reasoning_effort"
	KeyLLMJudgeModel             = keyPrefix + "llm.judge_model"
	KeyLLMJudgeReasoningEffort   = keyPrefix + "llm.judge_reasoning_effort"
	KeyWorkspaceDir              = keyPrefix + "workspace_dir"
	KeyUploadsEnabled            = keyPrefix + "uploads.enabled"
	KeyUploadsDir                = keyPrefix + "uploads.dir"
	KeyUploadsMaxFileBytes       = keyPrefix + "uploads.max_file_bytes"
	KeyUploadsMaxFilesPerRequest = keyPrefix + "uploads.max_files_per_request"
	KeyUploadsAllowedExtensions  = keyPrefix + "uploads.allowed_extensions"
	KeyTablePrefix               = keyPrefix + "table_prefix"
	KeyApprovalMode              = keyPrefix + "approval_mode"
	KeyAllowApprovalModeOverride = keyPrefix + "allow_approval_mode_override"
	KeyMaxSteps                  = keyPrefix + "max_steps"
	KeyToolTimeout               = keyPrefix + "tool_timeout"
	KeyRateLimitPerMinute        = keyPrefix + "rate_limit_per_minute"
	KeyMaxConcurrentRunsPerActor = keyPrefix + "max_concurrent_runs_per_actor"
)

// LLMConfig configures the OpenAI-compatible chat model used by the platform ops agent.
type LLMConfig struct {
	BaseURL                string
	APIKey                 string
	Model                  string
	SupportsReasoning      bool
	ReasoningEffort        string
	SupportsVision         bool
	SupportsAudio          bool
	MaxContextImages       int
	MaxInlineImageBytes    int64
	MaxContextAudio        int
	MaxInlineAudioBytes    int64
	ContextWindow          int
	HTTPTimeout            time.Duration
	SummaryModel           string
	SummaryReasoningEffort string
	JudgeModel             string
	JudgeReasoningEffort   string
}

// UploadsConfig configures sandboxed attachment uploads inside the ops agent workspace.
type UploadsConfig struct {
	Enabled            bool
	Dir                string
	MaxFileBytes       int64
	MaxFilesPerRequest int
	AllowedExtensions  []string
}

// Config configures the GateX platform operations agent.
type Config struct {
	Enabled                   bool
	LLM                       LLMConfig
	WorkspaceDir              string
	Uploads                   UploadsConfig
	TablePrefix               string
	ApprovalMode              string
	AllowApprovalModeOverride bool
	MaxSteps                  int
	ToolTimeout               time.Duration
	RateLimitPerMinute        int
	MaxConcurrentRunsPerActor int
}

// DefaultConfig returns the safe default configuration (disabled until explicitly configured).
func DefaultConfig() Config {
	return Config{
		Enabled: false,
		LLM: LLMConfig{
			ContextWindow: 128000,
			HTTPTimeout:   120 * time.Second,
		},
		TablePrefix:               "gatex_ops_agent_",
		ApprovalMode:              string(agentkit.ApprovalModeAuto),
		AllowApprovalModeOverride: true,
		MaxSteps:                  16,
		ToolTimeout:               30 * time.Second,
		RateLimitPerMinute:        30,
		MaxConcurrentRunsPerActor: 4,
	}
}

func (c *Config) applyDefaults() {
	def := DefaultConfig()
	if strings.TrimSpace(c.TablePrefix) == "" {
		c.TablePrefix = def.TablePrefix
	}
	if strings.TrimSpace(c.ApprovalMode) == "" {
		c.ApprovalMode = def.ApprovalMode
	}
	if c.MaxSteps <= 0 {
		c.MaxSteps = def.MaxSteps
	}
	if c.ToolTimeout <= 0 {
		c.ToolTimeout = def.ToolTimeout
	}
	if c.RateLimitPerMinute == 0 {
		c.RateLimitPerMinute = def.RateLimitPerMinute
	}
	if c.MaxConcurrentRunsPerActor == 0 {
		c.MaxConcurrentRunsPerActor = def.MaxConcurrentRunsPerActor
	}
	if c.LLM.ContextWindow <= 0 {
		c.LLM.ContextWindow = def.LLM.ContextWindow
	}
	if c.LLM.HTTPTimeout <= 0 {
		c.LLM.HTTPTimeout = def.LLM.HTTPTimeout
	}
	if c.LLM.SupportsReasoning {
		if strings.TrimSpace(c.LLM.ReasoningEffort) == "" {
			c.LLM.ReasoningEffort = "low"
		}
		if strings.TrimSpace(c.LLM.SummaryReasoningEffort) == "" {
			c.LLM.SummaryReasoningEffort = "low"
		}
		if strings.TrimSpace(c.LLM.JudgeReasoningEffort) == "" {
			c.LLM.JudgeReasoningEffort = "low"
		}
	}
	c.Uploads.Dir = strings.TrimSpace(c.Uploads.Dir)
	c.Uploads.AllowedExtensions = normalizeExtensions(c.Uploads.AllowedExtensions)
}

// LoadConfig reads `gatex.ops_agent.*` from Viper and applies `GATEX_OPS_AGENT_*` environment overrides.
func LoadConfig(v *viper.Viper) Config {
	cfg := DefaultConfig()

	if v != nil {
		registerDefaults(v, cfg)
		cfg.Enabled = v.GetBool(KeyEnabled)
		cfg.LLM.BaseURL = strings.TrimSpace(v.GetString(KeyLLMBaseURL))
		cfg.LLM.APIKey = strings.TrimSpace(v.GetString(KeyLLMAPIKey))
		cfg.LLM.Model = strings.TrimSpace(v.GetString(KeyLLMModel))
		cfg.LLM.SupportsReasoning = v.GetBool(KeyLLMSupportsReasoning)
		cfg.LLM.ReasoningEffort = strings.TrimSpace(v.GetString(KeyLLMReasoningEffort))
		cfg.LLM.SupportsVision = v.GetBool(KeyLLMSupportsVision)
		cfg.LLM.SupportsAudio = v.GetBool(KeyLLMSupportsAudio)
		cfg.LLM.MaxContextImages = v.GetInt(KeyLLMMaxContextImages)
		cfg.LLM.MaxInlineImageBytes = v.GetInt64(KeyLLMMaxInlineImageBytes)
		cfg.LLM.MaxContextAudio = v.GetInt(KeyLLMMaxContextAudio)
		cfg.LLM.MaxInlineAudioBytes = v.GetInt64(KeyLLMMaxInlineAudioBytes)
		cfg.LLM.ContextWindow = v.GetInt(KeyLLMContextWindow)
		cfg.LLM.HTTPTimeout = readDuration(v, KeyLLMHTTPTimeout, cfg.LLM.HTTPTimeout)
		cfg.LLM.SummaryModel = strings.TrimSpace(v.GetString(KeyLLMSummaryModel))
		cfg.LLM.SummaryReasoningEffort = strings.TrimSpace(v.GetString(KeyLLMSummaryReasoningEffort))
		cfg.LLM.JudgeModel = strings.TrimSpace(v.GetString(KeyLLMJudgeModel))
		cfg.LLM.JudgeReasoningEffort = strings.TrimSpace(v.GetString(KeyLLMJudgeReasoningEffort))
		cfg.WorkspaceDir = strings.TrimSpace(v.GetString(KeyWorkspaceDir))
		cfg.Uploads.Enabled = v.GetBool(KeyUploadsEnabled)
		cfg.Uploads.Dir = strings.TrimSpace(v.GetString(KeyUploadsDir))
		cfg.Uploads.MaxFileBytes = v.GetInt64(KeyUploadsMaxFileBytes)
		cfg.Uploads.MaxFilesPerRequest = v.GetInt(KeyUploadsMaxFilesPerRequest)
		cfg.Uploads.AllowedExtensions = normalizeExtensions(v.GetStringSlice(KeyUploadsAllowedExtensions))
		cfg.TablePrefix = strings.TrimSpace(v.GetString(KeyTablePrefix))
		cfg.ApprovalMode = strings.TrimSpace(v.GetString(KeyApprovalMode))
		cfg.AllowApprovalModeOverride = v.GetBool(KeyAllowApprovalModeOverride)
		cfg.MaxSteps = v.GetInt(KeyMaxSteps)
		cfg.ToolTimeout = readDuration(v, KeyToolTimeout, cfg.ToolTimeout)
		cfg.RateLimitPerMinute = v.GetInt(KeyRateLimitPerMinute)
		cfg.MaxConcurrentRunsPerActor = v.GetInt(KeyMaxConcurrentRunsPerActor)
	}

	applyEnvOverrides(&cfg)
	cfg.applyDefaults()
	return cfg
}

func registerDefaults(v *viper.Viper, def Config) {
	v.SetDefault(KeyEnabled, def.Enabled)
	v.SetDefault(KeyLLMSupportsAudio, def.LLM.SupportsAudio)
	v.SetDefault(KeyLLMContextWindow, def.LLM.ContextWindow)
	v.SetDefault(KeyLLMHTTPTimeout, def.LLM.HTTPTimeout)
	v.SetDefault(KeyUploadsEnabled, def.Uploads.Enabled)
	v.SetDefault(KeyTablePrefix, def.TablePrefix)
	v.SetDefault(KeyApprovalMode, def.ApprovalMode)
	v.SetDefault(KeyAllowApprovalModeOverride, def.AllowApprovalModeOverride)
	v.SetDefault(KeyMaxSteps, def.MaxSteps)
	v.SetDefault(KeyToolTimeout, def.ToolTimeout)
	v.SetDefault(KeyRateLimitPerMinute, def.RateLimitPerMinute)
	v.SetDefault(KeyMaxConcurrentRunsPerActor, def.MaxConcurrentRunsPerActor)
}

func readDuration(v *viper.Viper, key string, fallback time.Duration) time.Duration {
	if raw := strings.TrimSpace(v.GetString(key)); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			return d
		}
		if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}
	if d := v.GetDuration(key); d > 0 {
		return d
	}
	return fallback
}

func applyEnvOverrides(cfg *Config) {
	envBool("GATEX_OPS_AGENT_ENABLED", &cfg.Enabled)
	envString("GATEX_OPS_AGENT_LLM_BASE_URL", &cfg.LLM.BaseURL)
	envString("GATEX_OPS_AGENT_LLM_API_KEY", &cfg.LLM.APIKey)
	envString("GATEX_OPS_AGENT_LLM_MODEL", &cfg.LLM.Model)
	envBool("GATEX_OPS_AGENT_LLM_SUPPORTS_REASONING", &cfg.LLM.SupportsReasoning)
	envString("GATEX_OPS_AGENT_LLM_REASONING_EFFORT", &cfg.LLM.ReasoningEffort)
	envBool("GATEX_OPS_AGENT_LLM_SUPPORTS_VISION", &cfg.LLM.SupportsVision)
	envBool("GATEX_OPS_AGENT_LLM_SUPPORTS_AUDIO", &cfg.LLM.SupportsAudio)
	envInt("GATEX_OPS_AGENT_LLM_MAX_CONTEXT_IMAGES", &cfg.LLM.MaxContextImages)
	envInt64("GATEX_OPS_AGENT_LLM_MAX_INLINE_IMAGE_BYTES", &cfg.LLM.MaxInlineImageBytes)
	envInt("GATEX_OPS_AGENT_LLM_MAX_CONTEXT_AUDIO", &cfg.LLM.MaxContextAudio)
	envInt64("GATEX_OPS_AGENT_LLM_MAX_INLINE_AUDIO_BYTES", &cfg.LLM.MaxInlineAudioBytes)
	envInt("GATEX_OPS_AGENT_LLM_CONTEXT_WINDOW", &cfg.LLM.ContextWindow)
	envDuration("GATEX_OPS_AGENT_LLM_HTTP_TIMEOUT", &cfg.LLM.HTTPTimeout)
	envString("GATEX_OPS_AGENT_LLM_SUMMARY_MODEL", &cfg.LLM.SummaryModel)
	envString("GATEX_OPS_AGENT_LLM_SUMMARY_REASONING_EFFORT", &cfg.LLM.SummaryReasoningEffort)
	envString("GATEX_OPS_AGENT_LLM_JUDGE_MODEL", &cfg.LLM.JudgeModel)
	envString("GATEX_OPS_AGENT_LLM_JUDGE_REASONING_EFFORT", &cfg.LLM.JudgeReasoningEffort)
	envString("GATEX_OPS_AGENT_WORKSPACE_DIR", &cfg.WorkspaceDir)
	envBool("GATEX_OPS_AGENT_UPLOADS_ENABLED", &cfg.Uploads.Enabled)
	envString("GATEX_OPS_AGENT_UPLOADS_DIR", &cfg.Uploads.Dir)
	envInt64("GATEX_OPS_AGENT_UPLOADS_MAX_FILE_BYTES", &cfg.Uploads.MaxFileBytes)
	envInt("GATEX_OPS_AGENT_UPLOADS_MAX_FILES_PER_REQUEST", &cfg.Uploads.MaxFilesPerRequest)
	envStringSlice("GATEX_OPS_AGENT_UPLOADS_ALLOWED_EXTENSIONS", &cfg.Uploads.AllowedExtensions)
	envString("GATEX_OPS_AGENT_TABLE_PREFIX", &cfg.TablePrefix)
	envString("GATEX_OPS_AGENT_APPROVAL_MODE", &cfg.ApprovalMode)
	envBool("GATEX_OPS_AGENT_ALLOW_APPROVAL_MODE_OVERRIDE", &cfg.AllowApprovalModeOverride)
	envInt("GATEX_OPS_AGENT_MAX_STEPS", &cfg.MaxSteps)
	envDuration("GATEX_OPS_AGENT_TOOL_TIMEOUT", &cfg.ToolTimeout)
	envInt("GATEX_OPS_AGENT_RATE_LIMIT_PER_MINUTE", &cfg.RateLimitPerMinute)
	envInt("GATEX_OPS_AGENT_MAX_CONCURRENT_RUNS_PER_ACTOR", &cfg.MaxConcurrentRunsPerActor)
}

func envString(name string, dst *string) {
	if raw, ok := os.LookupEnv(name); ok {
		*dst = strings.TrimSpace(raw)
	}
}

func envBool(name string, dst *bool) {
	if raw, ok := os.LookupEnv(name); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(raw)); err == nil {
			*dst = b
		}
	}
}

func envInt(name string, dst *int) {
	if raw, ok := os.LookupEnv(name); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			*dst = n
		}
	}
}

func envInt64(name string, dst *int64) {
	if raw, ok := os.LookupEnv(name); ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			*dst = n
		}
	}
}

func envStringSlice(name string, dst *[]string) {
	if raw, ok := os.LookupEnv(name); ok {
		*dst = normalizeExtensions([]string{raw})
	}
}

func normalizeExtensions(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, item := range items {
		for _, part := range strings.Split(item, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func envDuration(name string, dst *time.Duration) {
	raw, ok := os.LookupEnv(name)
	if !ok {
		return
	}
	trimmed := strings.TrimSpace(raw)
	if d, err := time.ParseDuration(trimmed); err == nil && d > 0 {
		*dst = d
		return
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs > 0 {
		*dst = time.Duration(secs) * time.Second
	}
}

// Validate checks configuration correctness when Enabled is true. Errors never expose credentials.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if strings.TrimSpace(c.LLM.BaseURL) == "" {
		return errors.New("opsagent: llm.base_url is required when enabled")
	}
	parsed, err := url.Parse(strings.TrimSpace(c.LLM.BaseURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return errors.New("opsagent: llm.base_url must be a valid http or https URL")
	}
	if strings.TrimSpace(c.LLM.APIKey) == "" {
		return errors.New("opsagent: llm.api_key is required when enabled")
	}
	if strings.TrimSpace(c.LLM.Model) == "" {
		return errors.New("opsagent: llm.model is required when enabled")
	}
	if c.LLM.MaxContextImages < 0 {
		return errors.New("opsagent: llm.max_context_images must not be negative")
	}
	if c.LLM.MaxInlineImageBytes < 0 {
		return errors.New("opsagent: llm.max_inline_image_bytes must not be negative")
	}
	if c.LLM.MaxContextAudio < 0 {
		return errors.New("opsagent: llm.max_context_audio must not be negative")
	}
	if c.LLM.MaxInlineAudioBytes < 0 {
		return errors.New("opsagent: llm.max_inline_audio_bytes must not be negative")
	}
	if c.Uploads.MaxFileBytes < 0 {
		return errors.New("opsagent: uploads.max_file_bytes must not be negative")
	}
	if c.Uploads.MaxFilesPerRequest < 0 {
		return errors.New("opsagent: uploads.max_files_per_request must not be negative")
	}
	if _, ok := agentkit.NormalizeApprovalMode(c.ApprovalMode); !ok {
		return fmt.Errorf("opsagent: invalid approval_mode %q (expected auto, yolo, or strict)", c.ApprovalMode)
	}
	if !isSafeSQLPrefix(c.TablePrefix) {
		return errors.New("opsagent: table_prefix must use only ASCII letters, digits, and underscores")
	}
	return nil
}

func isSafeSQLPrefix(prefix string) bool {
	if prefix == "" {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		ch := prefix[i]
		isAlpha := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z')
		isDigit := ch >= '0' && ch <= '9'
		if !isAlpha && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}
