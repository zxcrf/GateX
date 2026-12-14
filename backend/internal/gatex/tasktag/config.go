package tasktag

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config keys (config.yaml gatex.task_tag.*, or env GATEX_TASK_TAG_*; lists
// are comma separated in the environment). They are read once at startup and
// are the defaults of the runtime settings (settings.go), which the platform
// administrator may change in 系统设置 without a restart. The credential
// (llm.api_key) and the queue size exist only here.
const (
	keyPrefix = "gatex.task_tag."

	KeyEnabled = keyPrefix + "enabled"

	KeyTitleHeaders   = keyPrefix + "attribution.title_headers"
	KeyRefererHeaders = keyPrefix + "attribution.referer_headers"

	KeySampleRate         = keyPrefix + "sample.rate"
	KeySampleMaxPerMinute = keyPrefix + "sample.max_per_minute"
	KeySampleTurnChars    = keyPrefix + "sample.turn_chars"
	KeySampleTotalChars   = keyPrefix + "sample.total_chars"
	KeySampleMinSamples   = keyPrefix + "sample.min_samples"
	KeySampleQueueSize    = keyPrefix + "sample.queue_size"

	KeyLLMBaseURL = keyPrefix + "llm.base_url"
	KeyLLMModel   = keyPrefix + "llm.model"
	KeyLLMAPIKey  = keyPrefix + "llm.api_key"
	KeyLLMTimeout = keyPrefix + "llm.timeout"
)

// Defaults (docs/gatex/design/task-sampling-attribution.md 6.1).
var (
	DefaultTitleHeaders   = []string{"X-AIStack-Title", "X-Title"}
	DefaultRefererHeaders = []string{"HTTP-Referer", "Referer"}
)

const (
	// DefaultSampleRate: 0.25% of every call, as OpenRouter's rankings.
	DefaultSampleRate         = 0.0025
	DefaultSampleMaxPerMinute = 60
	DefaultSampleTurnChars    = 1000
	DefaultSampleTotalChars   = 8000
	// DefaultSampleMinSamples: an application with fewer samples in the
	// window gets no estimate (样本不足).
	DefaultSampleMinSamples = 30
	DefaultSampleQueueSize  = 256
	DefaultLLMTimeout       = 10 * time.Second
)

// Limits of the settings (deployment and runtime alike).
const (
	maxHeaderNames     = 8
	maxHeaderNameLen   = 64
	maxSampleRPM       = 6000
	minTurnChars       = 100
	maxTurnChars       = 20000
	minTotalChars      = 500
	maxTotalChars      = 100000
	maxMinSamples      = 100000
	maxQueueSize       = 1 << 14
	maxLLMTimeout      = 2 * time.Minute
	maxModelNameLen    = 200
	maxLLMBaseURLBytes = 2048
)

// SampleConfig is stage 2: a share of every call, classified asynchronously
// by a small model (sampler.go).
type SampleConfig struct {
	// Rate is the share of the calls sampled, 0 to 1 (0: none).
	Rate float64
	// MaxPerMinute caps the classification calls; beyond it a sample is
	// dropped.
	MaxPerMinute int
	// TurnChars cuts every turn of the text sent to the model; TotalChars
	// the whole text.
	TurnChars  int
	TotalChars int
	// MinSamples: an application with fewer samples gets no estimate.
	MinSamples int
	// QueueSize bounds the samples waiting for the model (deployment only).
	QueueSize int
}

// LLMConfig is the model stage 2 asks: an OpenAI-compatible endpoint called
// directly (not through the gateway). Empty BaseURL and Model use the model
// of the usage audit (用量审计) settings, with its key.
type LLMConfig struct {
	BaseURL string
	Model   string
	// APIKey is the credential of BaseURL (deployment only, never answered).
	APIKey  string
	Timeout time.Duration
}

// Config is the deployment configuration of task tagging. It holds a
// credential (LLM.APIKey): never log it.
type Config struct {
	// Enabled turns stage 1 (the rules) on; attribution and sampling ride on
	// it.
	Enabled bool
	// TitleHeaders name the request headers an application declares its name
	// in, RefererHeaders its address; the first non-empty one counts.
	TitleHeaders   []string
	RefererHeaders []string
	Sample         SampleConfig
	LLM            LLMConfig
	// set lists the keys the deployment configuration sets (the others are
	// defaults): the settings view tells the two apart.
	set map[string]bool
}

// DefaultConfig: stage 1 on, 0.25% sampled (classified only once a model is
// set here or in the usage audit settings).
func DefaultConfig() Config {
	return Config{
		Enabled:        true,
		TitleHeaders:   append([]string{}, DefaultTitleHeaders...),
		RefererHeaders: append([]string{}, DefaultRefererHeaders...),
		Sample: SampleConfig{Rate: DefaultSampleRate, MaxPerMinute: DefaultSampleMaxPerMinute, TurnChars: DefaultSampleTurnChars,
			TotalChars: DefaultSampleTotalChars, MinSamples: DefaultSampleMinSamples, QueueSize: DefaultSampleQueueSize},
		LLM: LLMConfig{Timeout: DefaultLLMTimeout},
	}
}

// LoadConfig reads the configuration from v over the defaults.
func LoadConfig(v *viper.Viper) Config {
	c := DefaultConfig()
	if v == nil {
		return c
	}
	c.set = map[string]bool{}
	has := func(k string) bool {
		if v.IsSet(k) {
			c.set[k] = true
			return true
		}
		return false
	}
	if has(KeyEnabled) {
		c.Enabled = v.GetBool(KeyEnabled)
	}
	if has(KeyTitleHeaders) {
		c.TitleHeaders = stringList(v, KeyTitleHeaders)
	}
	if has(KeyRefererHeaders) {
		c.RefererHeaders = stringList(v, KeyRefererHeaders)
	}
	if has(KeySampleRate) {
		c.Sample.Rate = v.GetFloat64(KeySampleRate)
	}
	if has(KeySampleMaxPerMinute) {
		c.Sample.MaxPerMinute = v.GetInt(KeySampleMaxPerMinute)
	}
	if has(KeySampleTurnChars) {
		c.Sample.TurnChars = v.GetInt(KeySampleTurnChars)
	}
	if has(KeySampleTotalChars) {
		c.Sample.TotalChars = v.GetInt(KeySampleTotalChars)
	}
	if has(KeySampleMinSamples) {
		c.Sample.MinSamples = v.GetInt(KeySampleMinSamples)
	}
	if has(KeySampleQueueSize) {
		c.Sample.QueueSize = v.GetInt(KeySampleQueueSize)
	}
	if has(KeyLLMBaseURL) {
		c.LLM.BaseURL = strings.TrimRight(strings.TrimSpace(v.GetString(KeyLLMBaseURL)), "/")
	}
	if has(KeyLLMModel) {
		c.LLM.Model = strings.TrimSpace(v.GetString(KeyLLMModel))
	}
	c.LLM.APIKey = strings.TrimSpace(v.GetString(KeyLLMAPIKey))
	if has(KeyLLMTimeout) {
		c.LLM.Timeout = v.GetDuration(KeyLLMTimeout)
	}
	return c
}

// stringList reads a list key: a YAML list, or a comma separated string (the
// environment).
func stringList(v *viper.Viper, key string) []string {
	var raw []string
	if s, ok := v.Get(key).(string); ok {
		raw = strings.Split(s, ",")
	} else {
		raw = v.GetStringSlice(key)
	}
	return NormalizeHeaders(raw)
}

// NormalizeHeaders trims header names, drops empty ones and duplicates (case
// insensitive), and writes them in canonical form. Never nil.
func NormalizeHeaders(names []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, n := range names {
		n = http.CanonicalHeaderKey(strings.TrimSpace(n))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// Validate checks the configuration.
func (c Config) Validate() error {
	if err := validateHeaders(KeyTitleHeaders, c.TitleHeaders); err != nil {
		return err
	}
	if err := validateHeaders(KeyRefererHeaders, c.RefererHeaders); err != nil {
		return err
	}
	if err := c.Sample.validate(); err != nil {
		return err
	}
	if c.Sample.QueueSize < 1 || c.Sample.QueueSize > maxQueueSize {
		return fmt.Errorf("%s must be between 1 and %d", KeySampleQueueSize, maxQueueSize)
	}
	return c.LLM.validate()
}

func validateHeaders(key string, names []string) error {
	if len(names) > maxHeaderNames {
		return fmt.Errorf("%s: at most %d headers", key, maxHeaderNames)
	}
	for _, n := range names {
		if len(n) > maxHeaderNameLen || !validHeaderName(n) {
			return fmt.Errorf("%s: %q is not a header name", key, n)
		}
	}
	return nil
}

// validHeaderName: an HTTP token (RFC 9110).
func validHeaderName(n string) bool {
	if n == "" {
		return false
	}
	for i := 0; i < len(n); i++ {
		ch := n[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", ch) >= 0:
		default:
			return false
		}
	}
	return true
}

func (s SampleConfig) validate() error {
	switch {
	case s.Rate < 0 || s.Rate > 1 || s.Rate != s.Rate:
		return fmt.Errorf("%s must be between 0 and 1", KeySampleRate)
	case s.MaxPerMinute < 1 || s.MaxPerMinute > maxSampleRPM:
		return fmt.Errorf("%s must be between 1 and %d", KeySampleMaxPerMinute, maxSampleRPM)
	case s.TurnChars < minTurnChars || s.TurnChars > maxTurnChars:
		return fmt.Errorf("%s must be between %d and %d", KeySampleTurnChars, minTurnChars, maxTurnChars)
	case s.TotalChars < minTotalChars || s.TotalChars > maxTotalChars:
		return fmt.Errorf("%s must be between %d and %d", KeySampleTotalChars, minTotalChars, maxTotalChars)
	case s.MinSamples < 1 || s.MinSamples > maxMinSamples:
		return fmt.Errorf("%s must be between 1 and %d", KeySampleMinSamples, maxMinSamples)
	}
	return nil
}

func (l LLMConfig) validate() error {
	if err := validateBaseURL(l.BaseURL); err != nil {
		return err
	}
	switch {
	case len(l.Model) > maxModelNameLen || strings.ContainsAny(l.Model, "\r\n"):
		return fmt.Errorf("%s is invalid", KeyLLMModel)
	case l.Timeout <= 0 || l.Timeout > maxLLMTimeout:
		return fmt.Errorf("%s must be between 0 and %s", KeyLLMTimeout, maxLLMTimeout)
	}
	return nil
}

// validateBaseURL accepts "" or http(s)://host[:port][/path] without
// credentials, query or fragment.
func validateBaseURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxLLMBaseURLBytes || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be an http(s) URL without credentials, query or fragment", KeyLLMBaseURL)
	}
	return nil
}
