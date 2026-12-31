// Package opsagent embeds an isolated AgentKit platform-operations assistant
// inside GateX, strictly restricted to authenticated platform administrators.
package opsagent

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/SummerTea/agentkit"
	"github.com/spf13/viper"
)

// Configuration keys under config.yaml `gatex.ops_agent.*` and environment `GATEX_OPS_AGENT_*`.
const (
	keyPrefix = "gatex.ops_agent."

	KeyEnabled                   = keyPrefix + "enabled"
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
	KeyHTTPTimeout               = keyPrefix + "http_timeout"
	KeyRateLimitPerMinute        = keyPrefix + "rate_limit_per_minute"
	KeyMaxConcurrentRunsPerActor = keyPrefix + "max_concurrent_runs_per_actor"
)

// UploadsConfig configures sandboxed attachment uploads inside the ops agent workspace.
type UploadsConfig struct {
	Enabled            bool
	Dir                string
	MaxFileBytes       int64
	MaxFilesPerRequest int
	AllowedExtensions  []string
}

// Config configures the GateX platform operations agent. It carries no model
// settings: the platform administrator picks a callable model (and API key) in
// the console, and every model runs on the same in-process gateway.
type Config struct {
	Enabled                   bool
	WorkspaceDir              string
	Uploads                   UploadsConfig
	TablePrefix               string
	ApprovalMode              string
	AllowApprovalModeOverride bool
	MaxSteps                  int
	ToolTimeout               time.Duration
	HTTPTimeout               time.Duration
	RateLimitPerMinute        int
	MaxConcurrentRunsPerActor int
}

// DefaultConfig returns the default configuration: enabled, with any emergency
// shutdown left to `gatex.ops_agent.enabled`/GATEX_OPS_AGENT_ENABLED.
func DefaultConfig() Config {
	return Config{
		Enabled:                   true,
		TablePrefix:               "gatex_ops_agent_",
		ApprovalMode:              string(agentkit.ApprovalModeAuto),
		AllowApprovalModeOverride: true,
		MaxSteps:                  16,
		ToolTimeout:               30 * time.Second,
		HTTPTimeout:               120 * time.Second,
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
	if c.HTTPTimeout <= 0 {
		c.HTTPTimeout = def.HTTPTimeout
	}
	if c.RateLimitPerMinute == 0 {
		c.RateLimitPerMinute = def.RateLimitPerMinute
	}
	if c.MaxConcurrentRunsPerActor == 0 {
		c.MaxConcurrentRunsPerActor = def.MaxConcurrentRunsPerActor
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
		cfg.HTTPTimeout = readDuration(v, KeyHTTPTimeout, cfg.HTTPTimeout)
		cfg.RateLimitPerMinute = v.GetInt(KeyRateLimitPerMinute)
		cfg.MaxConcurrentRunsPerActor = v.GetInt(KeyMaxConcurrentRunsPerActor)
	}

	applyEnvOverrides(&cfg)
	cfg.applyDefaults()
	return cfg
}

func registerDefaults(v *viper.Viper, def Config) {
	v.SetDefault(KeyEnabled, def.Enabled)
	v.SetDefault(KeyUploadsEnabled, def.Uploads.Enabled)
	v.SetDefault(KeyTablePrefix, def.TablePrefix)
	v.SetDefault(KeyApprovalMode, def.ApprovalMode)
	v.SetDefault(KeyAllowApprovalModeOverride, def.AllowApprovalModeOverride)
	v.SetDefault(KeyMaxSteps, def.MaxSteps)
	v.SetDefault(KeyToolTimeout, def.ToolTimeout)
	v.SetDefault(KeyHTTPTimeout, def.HTTPTimeout)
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
	envDuration("GATEX_OPS_AGENT_HTTP_TIMEOUT", &cfg.HTTPTimeout)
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

// Validate checks configuration correctness when Enabled is true.
func (c Config) Validate() error {
	if !c.Enabled {
		return nil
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
