// Package logmirror writes one extra document per gateway request to the
// customer's Elasticsearch, in the _source shape of their existing Higress/MSE
// AI gateway index (ai_model_log_YYYYMM). It is ported from AIStack's 现场日志镜像
// (sub2api gateway.body_log_mirror) and is independent of GateX's own request
// body log (package reqlog): either may run while the other is off.
//
// It is off by default. The platform administrator can switch it and change
// its URLs, index prefix, timezone and route name template at runtime (the
// settings table, key SettingKey); every instance picks a change up within
// PollInterval. Credentials, raw_credentials and TLS settings come only from
// the deployment configuration (gatex.log_mirror.*).
//
// Token counts are parsed from the answer the client was sent (usage.go). An
// answer without usage (a Gemini-backed chat stream without include_usage, a
// stream cut before its final usage event, a backend that reports none) is
// written "0" on a success, like the site's numeric strings; only an error
// without usage has empty token strings.
//
// Nothing in it may block or fail a gateway request: queue full, memory budget
// exhausted or Elasticsearch failing all end in counted drops and rate-limited
// warnings that never contain credentials or bodies.
package logmirror

import (
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config keys (config.yaml gatex.log_mirror.*, or env GATEX_LOG_MIRROR_*; the
// URL list is comma separated in the environment). Read once at startup.
const (
	keyPrefix = "gatex.log_mirror."

	KeyEnabled             = keyPrefix + "enabled"
	KeyURLs                = keyPrefix + "urls"
	KeyUsername            = keyPrefix + "username"
	KeyPassword            = keyPrefix + "password"
	KeyAPIKey              = keyPrefix + "api_key"
	KeyIndexPrefix         = keyPrefix + "index_prefix"
	KeyTimezone            = keyPrefix + "timezone"
	KeyRouteNameTemplate   = keyPrefix + "route_name_template"
	KeyRawCredentials      = keyPrefix + "raw_credentials"
	KeyInsecureSkipVerify  = keyPrefix + "insecure_skip_verify"
	KeyQueueSize           = keyPrefix + "queue_size"
	KeyBatchSize           = keyPrefix + "batch_size"
	KeyFlushInterval       = keyPrefix + "flush_interval"
	KeyTimeout             = keyPrefix + "timeout"
	KeyMaxRequestBytes     = keyPrefix + "max_request_bytes"
	KeyMaxResponseBytes    = keyPrefix + "max_response_bytes"
	KeyInflightBudgetBytes = keyPrefix + "inflight_budget_bytes"
)

// Defaults.
const (
	DefaultIndexPrefix       = "ai_model_log_"
	DefaultRouteNameTemplate = "{group}"
	// DefaultBodyCapBytes bounds each body of a document. Agent sessions send
	// request bodies of several hundred KB; 10 MB keeps them whole while a
	// document (both bodies base64 plus the request messages again) stays far
	// below Elasticsearch's 100 MB http.max_content_length.
	DefaultBodyCapBytes = 10 << 20
	// DefaultInflightBudgetBytes bounds the raw bodies of the requests being
	// captured and queued. At ~30 req/s with ~400 concurrent requests of a few
	// hundred KB each, ordinary traffic holds well under 100 MB.
	DefaultInflightBudgetBytes = 256 << 20
)

// Hard limits a misconfiguration cannot exceed.
const (
	maxBodyCapBytes  = 16 << 20
	maxQueueSize     = 1 << 16
	maxBatchSize     = 10000
	maxInflightBytes = 4 << 30
)

// Config is the deployment configuration. It holds credentials: never log it.
type Config struct {
	Enabled            bool
	URLs               []string
	Username           string
	Password           string
	APIKey             string
	IndexPrefix        string
	Timezone           string
	RouteNameTemplate  string
	RawCredentials     bool
	InsecureSkipVerify bool

	QueueSize           int
	BatchSize           int
	FlushInterval       time.Duration
	Timeout             time.Duration
	MaxRequestBytes     int
	MaxResponseBytes    int
	InflightBudgetBytes int64
}

// DefaultConfig is the configuration with nothing set: off.
func DefaultConfig() Config {
	return Config{
		URLs:                []string{},
		IndexPrefix:         DefaultIndexPrefix,
		Timezone:            DefaultTimezone,
		RouteNameTemplate:   DefaultRouteNameTemplate,
		QueueSize:           4096,
		BatchSize:           200,
		FlushInterval:       time.Second,
		Timeout:             10 * time.Second,
		MaxRequestBytes:     DefaultBodyCapBytes,
		MaxResponseBytes:    DefaultBodyCapBytes,
		InflightBudgetBytes: DefaultInflightBudgetBytes,
	}
}

// LoadConfig reads the configuration from v; unset keys keep their defaults.
func LoadConfig(v *viper.Viper) Config {
	c := DefaultConfig()
	if v == nil {
		return c
	}
	c.Enabled = v.GetBool(KeyEnabled)
	c.URLs = stringList(v.Get(KeyURLs))
	c.Username = strings.TrimSpace(v.GetString(KeyUsername))
	c.Password = v.GetString(KeyPassword)
	c.APIKey = strings.TrimSpace(v.GetString(KeyAPIKey))
	if v.IsSet(KeyIndexPrefix) {
		c.IndexPrefix = strings.TrimSpace(v.GetString(KeyIndexPrefix))
	}
	if v.IsSet(KeyTimezone) {
		c.Timezone = strings.TrimSpace(v.GetString(KeyTimezone))
	}
	if v.IsSet(KeyRouteNameTemplate) {
		c.RouteNameTemplate = strings.TrimSpace(v.GetString(KeyRouteNameTemplate))
	}
	c.RawCredentials = v.GetBool(KeyRawCredentials)
	c.InsecureSkipVerify = v.GetBool(KeyInsecureSkipVerify)
	if v.IsSet(KeyQueueSize) {
		c.QueueSize = v.GetInt(KeyQueueSize)
	}
	if v.IsSet(KeyBatchSize) {
		c.BatchSize = v.GetInt(KeyBatchSize)
	}
	if v.IsSet(KeyFlushInterval) {
		c.FlushInterval = v.GetDuration(KeyFlushInterval)
	}
	if v.IsSet(KeyTimeout) {
		c.Timeout = v.GetDuration(KeyTimeout)
	}
	if v.IsSet(KeyMaxRequestBytes) {
		c.MaxRequestBytes = v.GetInt(KeyMaxRequestBytes)
	}
	if v.IsSet(KeyMaxResponseBytes) {
		c.MaxResponseBytes = v.GetInt(KeyMaxResponseBytes)
	}
	if v.IsSet(KeyInflightBudgetBytes) {
		c.InflightBudgetBytes = v.GetInt64(KeyInflightBudgetBytes)
	}
	return c
}

// stringList reads a list from YAML (a sequence) or the environment (one
// comma-separated string).
func stringList(raw any) []string {
	var parts []string
	switch v := raw.(type) {
	case nil:
	case string:
		parts = strings.Split(v, ",")
	case []string:
		parts = v
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
	}
	return NormalizeURLs(parts)
}

// validate checks the deployment configuration and replaces out-of-range sizes
// by their defaults or bounds. Its errors never contain credentials or URLs.
// It also checks the runtime part when the mirror is enabled.
func (c *Config) validate() error {
	d := DefaultConfig()
	c.Username = strings.TrimSpace(c.Username)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.URLs = NormalizeURLs(c.URLs)
	c.IndexPrefix = strings.TrimSpace(c.IndexPrefix)
	if c.IndexPrefix == "" {
		c.IndexPrefix = d.IndexPrefix
	}
	if c.Timezone == "" {
		c.Timezone = d.Timezone
	}
	if c.RouteNameTemplate == "" {
		c.RouteNameTemplate = d.RouteNameTemplate
	}
	if err := ValidateRuntime(c.runtime()); err != nil {
		var ie *InvalidError
		if errors.As(err, &ie) {
			return errors.New("gatex.log_mirror: " + ie.Message)
		}
		return err
	}
	c.QueueSize = clampInt(c.QueueSize, d.QueueSize, 1, maxQueueSize)
	c.BatchSize = clampInt(c.BatchSize, d.BatchSize, 1, maxBatchSize)
	c.MaxRequestBytes = clampInt(c.MaxRequestBytes, d.MaxRequestBytes, 1, maxBodyCapBytes)
	c.MaxResponseBytes = clampInt(c.MaxResponseBytes, d.MaxResponseBytes, 1, maxBodyCapBytes)
	if c.InflightBudgetBytes <= 0 {
		c.InflightBudgetBytes = d.InflightBudgetBytes
	}
	c.InflightBudgetBytes = min(c.InflightBudgetBytes, maxInflightBytes)
	if c.FlushInterval <= 0 {
		c.FlushInterval = d.FlushInterval
	}
	c.FlushInterval = max(c.FlushInterval, 10*time.Millisecond)
	if c.Timeout <= 0 {
		c.Timeout = d.Timeout
	}
	return nil
}

// runtime is the console-editable part of c.
func (c *Config) runtime() Runtime {
	return Runtime{Enabled: c.Enabled, URLs: c.URLs, IndexPrefix: c.IndexPrefix, Timezone: c.Timezone, RouteNameTemplate: c.RouteNameTemplate}
}

// authMode is the one rule for the deployment credentials: an API key wins;
// else any username or password is Basic auth. hasCredentials (the URL lock),
// the writes and the connectivity check all follow it.
func (c *Config) authMode() string {
	switch {
	case strings.TrimSpace(c.APIKey) != "":
		return "api_key"
	case strings.TrimSpace(c.Username) != "" || c.Password != "":
		return "basic"
	}
	return "none"
}

// hasCredentials: the deployment sends credentials with every write.
func (c *Config) hasCredentials() bool { return c.authMode() != "none" }

// authorization is the Authorization header value of the credentials ("" for
// none).
func (c *Config) authorization() string {
	switch c.authMode() {
	case "api_key":
		return "ApiKey " + strings.TrimSpace(c.APIKey)
	case "basic":
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(c.Username)+":"+c.Password))
	}
	return ""
}

func clampInt(v, def, lo, hi int) int {
	if v <= 0 {
		v = def
	}
	return min(max(v, lo), hi)
}
