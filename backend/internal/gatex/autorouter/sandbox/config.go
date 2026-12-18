// Package sandbox embeds an isolated AgentKit tuning assistant inside GateX,
// mounted under /api/v1/gatex/auto-router/sandbox-agent. It is strictly
// restricted to authenticated platform administrators and exposes exactly the
// three read-only auto-router tools; it never writes configuration.
package sandbox

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// keyPrefix is the config.yaml / environment prefix (GATEX_AUTO_ROUTER_SANDBOX_AGENT_*).
const keyPrefix = "gatex.auto_router.sandbox_agent."

// Configuration keys.
const (
	KeyEnabled            = keyPrefix + "enabled"
	KeyLLMBaseURL         = keyPrefix + "llm.base_url"
	KeyLLMAPIKey          = keyPrefix + "llm.api_key"
	KeyLLMModel           = keyPrefix + "llm.model"
	KeyLLMContextWindow   = keyPrefix + "llm.context_window"
	KeyLLMHTTPTimeout     = keyPrefix + "llm.http_timeout"
	KeyLLMReasoning       = keyPrefix + "llm.supports_reasoning"
	KeyLLMReasoningEffort = keyPrefix + "llm.reasoning_effort"
	KeyMaxSteps           = keyPrefix + "max_steps"
	KeyToolTimeout        = keyPrefix + "tool_timeout"
	KeyRateLimitPerMinute = keyPrefix + "rate_limit_per_minute"
	KeyMaxBodyBytes       = keyPrefix + "max_body_bytes"
)

// Defaults (the v1.2 contract).
const (
	DefaultMaxSteps           = 8
	DefaultToolTimeout        = 5 * time.Second
	DefaultRateLimitPerMinute = 20
	DefaultMaxBodyBytes       = 262144 // 256 KiB
	DefaultLLMHTTPTimeout     = 60 * time.Second
	DefaultLLMContextWindow   = 128000
)

// Reasons reported to the console (GET /admin/auto-router/config sandbox_agent.reason).
const (
	ReasonReady      = "ready"
	ReasonDisabled   = "disabled"
	ReasonNoLLM      = "no_llm"
	ReasonInitFailed = "init_failed"
)

// LLMConfig mirrors the fields of agentkit.LLMConfig the sandbox may set. The
// credential is injected from YAML/env only and is never returned by the API.
// There is deliberately no provider field: the channel is OpenAI-compatible.
type LLMConfig struct {
	BaseURL         string
	APIKey          string
	Model           string
	ContextWindow   int
	HTTPTimeout     time.Duration
	SupportsReason  bool
	ReasoningEffort string
}

// Config configures the auto-router sandbox agent.
type Config struct {
	Enabled            bool
	LLM                LLMConfig
	MaxSteps           int
	ToolTimeout        time.Duration
	RateLimitPerMinute int
	MaxBodyBytes       int64
}

// DefaultConfig is the safe default: off until explicitly configured.
func DefaultConfig() Config {
	return Config{
		MaxSteps:           DefaultMaxSteps,
		ToolTimeout:        DefaultToolTimeout,
		RateLimitPerMinute: DefaultRateLimitPerMinute,
		MaxBodyBytes:       DefaultMaxBodyBytes,
		LLM: LLMConfig{
			ContextWindow: DefaultLLMContextWindow,
			HTTPTimeout:   DefaultLLMHTTPTimeout,
		},
	}
}

func (c *Config) applyDefaults() {
	d := DefaultConfig()
	if c.MaxSteps <= 0 {
		c.MaxSteps = d.MaxSteps
	}
	if c.ToolTimeout <= 0 {
		c.ToolTimeout = d.ToolTimeout
	}
	if c.RateLimitPerMinute <= 0 {
		c.RateLimitPerMinute = d.RateLimitPerMinute
	}
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = d.MaxBodyBytes
	}
	if c.LLM.ContextWindow <= 0 {
		c.LLM.ContextWindow = d.LLM.ContextWindow
	}
	if c.LLM.HTTPTimeout <= 0 {
		c.LLM.HTTPTimeout = d.LLM.HTTPTimeout
	}
	c.LLM.BaseURL = strings.TrimSpace(c.LLM.BaseURL)
	c.LLM.APIKey = strings.TrimSpace(c.LLM.APIKey)
	c.LLM.Model = strings.TrimSpace(c.LLM.Model)
	c.LLM.ReasoningEffort = strings.TrimSpace(c.LLM.ReasoningEffort)
	if c.LLM.SupportsReason && c.LLM.ReasoningEffort == "" {
		c.LLM.ReasoningEffort = "low"
	}
}

// LoadConfig reads gatex.auto_router.sandbox_agent.* from v; a nil viper
// returns the defaults (off).
func LoadConfig(v *viper.Viper) Config {
	cfg := DefaultConfig()
	if v != nil {
		cfg.Enabled = v.GetBool(KeyEnabled)
		cfg.LLM.BaseURL = v.GetString(KeyLLMBaseURL)
		cfg.LLM.APIKey = v.GetString(KeyLLMAPIKey)
		cfg.LLM.Model = v.GetString(KeyLLMModel)
		cfg.LLM.ContextWindow = v.GetInt(KeyLLMContextWindow)
		cfg.LLM.SupportsReason = v.GetBool(KeyLLMReasoning)
		cfg.LLM.ReasoningEffort = v.GetString(KeyLLMReasoningEffort)
		if raw := strings.TrimSpace(v.GetString(KeyLLMHTTPTimeout)); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				cfg.LLM.HTTPTimeout = d
			}
		}
		cfg.MaxSteps = v.GetInt(KeyMaxSteps)
		if raw := strings.TrimSpace(v.GetString(KeyToolTimeout)); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				cfg.ToolTimeout = d
			}
		}
		cfg.RateLimitPerMinute = v.GetInt(KeyRateLimitPerMinute)
		cfg.MaxBodyBytes = v.GetInt64(KeyMaxBodyBytes)
	}
	cfg.applyDefaults()
	return cfg
}

// ErrNoLLM: the sandbox is enabled but its model channel is not configured.
var ErrNoLLM = errors.New("sandbox: gatex.auto_router.sandbox_agent.llm.base_url and llm.model are required")

// Validate checks what makes the sandbox usable: a complete model channel and
// positive bounds. A disabled configuration always validates.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if c.LLM.BaseURL == "" || c.LLM.Model == "" {
		return ErrNoLLM
	}
	if c.MaxSteps < 1 {
		return fmt.Errorf("sandbox: max_steps %d must be >= 1", c.MaxSteps)
	}
	if c.ToolTimeout <= 0 {
		return fmt.Errorf("sandbox: tool_timeout must be > 0")
	}
	if c.RateLimitPerMinute < 1 {
		return fmt.Errorf("sandbox: rate_limit_per_minute %d must be >= 1", c.RateLimitPerMinute)
	}
	if c.MaxBodyBytes < 1 {
		return fmt.Errorf("sandbox: max_body_bytes %d must be >= 1", c.MaxBodyBytes)
	}
	return nil
}

// Configured reports whether the model channel is complete.
func (c Config) Configured() bool {
	return c.LLM.BaseURL != "" && c.LLM.Model != ""
}
