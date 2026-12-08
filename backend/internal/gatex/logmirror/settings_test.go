//go:build unit

package logmirror

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

// Ported from AIStack service/body_log_mirror_settings_test.go and
// config/body_log_mirror_test.go.

func TestValidateRuntime(t *testing.T) {
	ok := Runtime{Enabled: true, URLs: []string{"http://es:9200"}, IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai"}
	if err := ValidateRuntime(ok); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Runtime){
		"no urls when enabled": func(r *Runtime) { r.URLs = nil },
		"bad scheme":           func(r *Runtime) { r.URLs = []string{"ftp://es"} },
		"userinfo":             func(r *Runtime) { r.URLs = []string{"http://u:p@es"} },
		"query":                func(r *Runtime) { r.URLs = []string{"http://es:9200?x=1"} },
		"no host":              func(r *Runtime) { r.URLs = []string{"http://"} },
		"uppercase index":      func(r *Runtime) { r.IndexPrefix = "AI_" },
		"index leading dash":   func(r *Runtime) { r.IndexPrefix = "-x" },
		"index with star":      func(r *Runtime) { r.IndexPrefix = "ai*" },
		"empty index":          func(r *Runtime) { r.IndexPrefix = " " },
		"bad timezone":         func(r *Runtime) { r.Timezone = "Mars/Base" },
		"empty timezone":       func(r *Runtime) { r.Timezone = " " },
		"long template":        func(r *Runtime) { r.RouteNameTemplate = strings.Repeat("x", 129) },
		"too many urls": func(r *Runtime) {
			r.URLs = make([]string, MaxURLs+1)
			for i := range r.URLs {
				r.URLs[i] = "http://es"
			}
		},
	}
	for name, mutate := range cases {
		r := ok
		mutate(&r)
		if err := ValidateRuntime(NormalizeRuntime(r)); err == nil {
			t.Fatalf("%s: expected validation error", name)
		}
	}
	disabled := Runtime{IndexPrefix: "ai_model_log_", Timezone: "UTC"}
	if err := ValidateRuntime(disabled); err != nil {
		t.Fatalf("disabled without urls must be allowed: %v", err)
	}
	// The message never repeats the URL (it may carry a secret).
	err := ValidateRuntime(Runtime{Enabled: true, URLs: []string{"http://u:SECRET@es"}, IndexPrefix: "x"})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
}

func TestNormalizeRuntime(t *testing.T) {
	got := NormalizeRuntime(Runtime{URLs: []string{" http://es:9200/ ", "", "https://b/"}, IndexPrefix: " p ", Timezone: " UTC ", RouteNameTemplate: " {group} "})
	if len(got.URLs) != 2 || got.URLs[0] != "http://es:9200" || got.URLs[1] != "https://b" || got.IndexPrefix != "p" || got.Timezone != "UTC" || got.RouteNameTemplate != "{group}" {
		t.Fatalf("normalized = %+v", got)
	}
}

func TestConfigValidate(t *testing.T) {
	valid := DefaultConfig()
	valid.Enabled, valid.URLs = true, []string{"http://es:9200"}
	if err := valid.validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	off := DefaultConfig()
	if err := off.validate(); err != nil {
		t.Fatalf("disabled config must pass: %v", err)
	}
	for name, mutate := range map[string]func(*Config){
		"urls":   func(c *Config) { c.URLs = nil },
		"scheme": func(c *Config) { c.URLs = []string{"es:9200"} },
		"index":  func(c *Config) { c.IndexPrefix = "UPPER" },
		"zone":   func(c *Config) { c.Timezone = "Nowhere/City" },
	} {
		cfg := valid
		cfg.URLs = append([]string{}, valid.URLs...)
		mutate(&cfg)
		if err := cfg.validate(); err == nil {
			t.Fatalf("%s: invalid config accepted", name)
		}
	}
	// Sizes are bounded and defaulted.
	c := DefaultConfig()
	c.QueueSize, c.BatchSize, c.MaxRequestBytes, c.MaxResponseBytes, c.InflightBudgetBytes, c.FlushInterval, c.Timeout = -1, 0, 1<<40, 0, 0, time.Microsecond, 0
	if err := c.validate(); err != nil {
		t.Fatal(err)
	}
	if c.QueueSize != 4096 || c.BatchSize != 200 || c.MaxRequestBytes != maxBodyCapBytes || c.MaxResponseBytes != DefaultBodyCapBytes ||
		c.InflightBudgetBytes != DefaultInflightBudgetBytes || c.FlushInterval != 10*time.Millisecond || c.Timeout != 10*time.Second {
		t.Fatalf("bounded = %+v", c)
	}
}

// Sites deploy with environment variables: every key must be reachable
// through AutomaticEnv, the URL list comma separated.
func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("GATEX_LOG_MIRROR_ENABLED", "true")
	t.Setenv("GATEX_LOG_MIRROR_URLS", "http://es-a:9200, http://es-b:9200/")
	t.Setenv("GATEX_LOG_MIRROR_USERNAME", "elastic")
	t.Setenv("GATEX_LOG_MIRROR_PASSWORD", "pw")
	t.Setenv("GATEX_LOG_MIRROR_API_KEY", "ak")
	t.Setenv("GATEX_LOG_MIRROR_INSECURE_SKIP_VERIFY", "true")
	t.Setenv("GATEX_LOG_MIRROR_RAW_CREDENTIALS", "true")
	t.Setenv("GATEX_LOG_MIRROR_INDEX_PREFIX", "ai_model_log_test_")
	t.Setenv("GATEX_LOG_MIRROR_ROUTE_NAME_TEMPLATE", "ai-route-{group}.internal")
	t.Setenv("GATEX_LOG_MIRROR_FLUSH_INTERVAL", "2s")
	t.Setenv("GATEX_LOG_MIRROR_BATCH_SIZE", "50")
	v := viper.New()
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	m := LoadConfig(v)
	if !m.Enabled || len(m.URLs) != 2 || m.URLs[1] != "http://es-b:9200" || m.Username != "elastic" || m.Password != "pw" ||
		m.APIKey != "ak" || !m.InsecureSkipVerify || !m.RawCredentials || m.IndexPrefix != "ai_model_log_test_" ||
		m.Timezone != "Asia/Shanghai" || m.RouteNameTemplate != "ai-route-{group}.internal" || m.BatchSize != 50 ||
		m.FlushInterval != 2*time.Second || m.QueueSize != 4096 {
		t.Fatalf("mirror config from env = %+v", m)
	}
}

func TestLoadConfigFromYAML(t *testing.T) {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(strings.NewReader("gatex:\n  log_mirror:\n    enabled: true\n    urls: [\"http://a:9200\", \"http://b:9200\"]\n    timeout: 3s\n")); err != nil {
		t.Fatal(err)
	}
	m := LoadConfig(v)
	if !m.Enabled || len(m.URLs) != 2 || m.Timeout != 3*time.Second || m.IndexPrefix != DefaultIndexPrefix {
		t.Fatalf("yaml config = %+v", m)
	}
	if d := LoadConfig(viper.New()); d.Enabled || len(d.URLs) != 0 || d.RouteNameTemplate != "{group}" {
		t.Fatalf("defaults = %+v", d)
	}
}

// An unusable deployment configuration is logged without its credentials
// and leaves the deployment side off.
func TestNewWithUnusableDeploymentConfig(t *testing.T) {
	var logs bytes.Buffer
	cfg := DefaultConfig()
	cfg.Enabled, cfg.URLs, cfg.Password = true, []string{"http://user:SECRET@es:9200"}, "SECRET"
	m := New(cfg, nil, slog.New(slog.NewTextHandler(&logs, nil)))
	m.Start(t.Context())
	defer m.Stop(t.Context())
	if m.Active() {
		t.Fatal("an unusable deployment configuration must stay off")
	}
	if !strings.Contains(logs.String(), "level=ERROR") || strings.Contains(logs.String(), "SECRET") {
		t.Fatalf("logs = %s", logs.String())
	}
}
