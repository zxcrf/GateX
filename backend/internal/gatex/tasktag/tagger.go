package tasktag

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config keys (config.yaml gatex.task_tag.*, or env GATEX_TASK_TAG_*). They are
// read once at startup.
const (
	keyPrefix = "gatex.task_tag."

	KeyEnabled = keyPrefix + "enabled"

	// Stage 2 (reserved: read and validated, not acted on in this version).
	KeyLLMEnabled         = keyPrefix + "llm.enabled"
	KeyLLMSampleRate      = keyPrefix + "llm.sample_rate"
	KeyLLMBaseURL         = keyPrefix + "llm.base_url"
	KeyLLMModel           = keyPrefix + "llm.model"
	KeyLLMAPIKey          = keyPrefix + "llm.api_key"
	KeyLLMMaxPerMinute    = keyPrefix + "llm.max_per_minute"
	KeyLLMTimeout         = keyPrefix + "llm.timeout"
	KeyLLMSessionCacheTTL = keyPrefix + "llm.session_cache_ttl"
	KeyLLMMaxInputChars   = keyPrefix + "llm.max_input_chars"
)

// LLMConfig is stage 2: an asynchronous small-model classifier for the requests
// stage 1 left unknown. Reserved: this version reads and validates it, and the
// module logs that it is not built yet when Enabled is set.
type LLMConfig struct {
	// Enabled turns stage 2 on (default false).
	Enabled bool
	// SampleRate is the share of the unknown requests (after the session
	// dedup) sent to the model, 0 to 1 (default 0.1).
	SampleRate float64
	// BaseURL, Model and APIKey name an OpenAI-compatible endpoint. Empty
	// BaseURL and Model reuse the model of the usage audit (用量审计) settings.
	BaseURL string
	Model   string
	APIKey  string
	// MaxPerMinute caps the classification calls (default 60).
	MaxPerMinute int
	// Timeout bounds one classification call (default 10s).
	Timeout time.Duration
	// SessionCacheTTL: a conversation (Features.SessionKey) is classified once
	// and its label reused for this long (default 6h).
	SessionCacheTTL time.Duration
	// MaxInputChars cuts the system prompt and the user text sent (default 1000 each).
	MaxInputChars int
}

// Config is the task tagging configuration. It holds a credential (LLM.APIKey):
// never log it.
type Config struct {
	// Enabled turns stage 1 on (default true).
	Enabled bool
	LLM     LLMConfig
}

// DefaultConfig: stage 1 on, stage 2 off.
func DefaultConfig() Config {
	return Config{Enabled: true, LLM: LLMConfig{SampleRate: 0.1, MaxPerMinute: 60, Timeout: 10 * time.Second,
		SessionCacheTTL: 6 * time.Hour, MaxInputChars: 1000}}
}

// LoadConfig reads the configuration from v over the defaults.
func LoadConfig(v *viper.Viper) Config {
	c := DefaultConfig()
	if v == nil {
		return c
	}
	if v.IsSet(KeyEnabled) {
		c.Enabled = v.GetBool(KeyEnabled)
	}
	c.LLM.Enabled = v.GetBool(KeyLLMEnabled)
	if v.IsSet(KeyLLMSampleRate) {
		c.LLM.SampleRate = v.GetFloat64(KeyLLMSampleRate)
	}
	c.LLM.BaseURL = strings.TrimSpace(v.GetString(KeyLLMBaseURL))
	c.LLM.Model = strings.TrimSpace(v.GetString(KeyLLMModel))
	c.LLM.APIKey = strings.TrimSpace(v.GetString(KeyLLMAPIKey))
	if v.IsSet(KeyLLMMaxPerMinute) {
		c.LLM.MaxPerMinute = v.GetInt(KeyLLMMaxPerMinute)
	}
	if v.IsSet(KeyLLMTimeout) {
		c.LLM.Timeout = v.GetDuration(KeyLLMTimeout)
	}
	if v.IsSet(KeyLLMSessionCacheTTL) {
		c.LLM.SessionCacheTTL = v.GetDuration(KeyLLMSessionCacheTTL)
	}
	if v.IsSet(KeyLLMMaxInputChars) {
		c.LLM.MaxInputChars = v.GetInt(KeyLLMMaxInputChars)
	}
	return c
}

// Validate checks the stage 2 settings. Stage 1 has nothing to check.
func (c Config) Validate() error {
	l := c.LLM
	switch {
	case l.SampleRate < 0 || l.SampleRate > 1:
		return fmt.Errorf("%s must be between 0 and 1", KeyLLMSampleRate)
	case l.MaxPerMinute < 1:
		return fmt.Errorf("%s must be positive", KeyLLMMaxPerMinute)
	case l.Timeout <= 0:
		return fmt.Errorf("%s must be positive", KeyLLMTimeout)
	case l.SessionCacheTTL < 0:
		return fmt.Errorf("%s must not be negative", KeyLLMSessionCacheTTL)
	case l.MaxInputChars < 100:
		return fmt.Errorf("%s must be at least 100", KeyLLMMaxInputChars)
	case l.BaseURL != "" && !strings.HasPrefix(l.BaseURL, "http://") && !strings.HasPrefix(l.BaseURL, "https://"):
		return fmt.Errorf("%s must be an http(s) URL", KeyLLMBaseURL)
	}
	return nil
}

// Candidate is a request stage 1 left unknown, or one from a client the
// catalog cannot vouch for (Features.Sample, Features.ClientName), as handed
// to stage 2. The texts
// are already cut; it is held in memory only.
type Candidate struct {
	RequestID string // usage_logs.request_id form
	APIKeyID  int64
	At        time.Time
	Label     Label
	Features  Features
}

// Escalator is stage 2: it receives the requests stage 1 left unknown or
// marked for sampling (Candidate) and may
// label them later (gatex_response_ids, task_source = "llm"). Offer must never
// block. No implementation ships in this version.
type Escalator interface {
	Offer(Candidate)
}

// Tagger labels requests. A nil Tagger labels nothing.
type Tagger struct {
	escalate Escalator
}

// New returns the tagger of cfg: nil when stage 1 is off. esc may be nil.
func New(cfg Config, esc Escalator) *Tagger {
	if !cfg.Enabled {
		return nil
	}
	return &Tagger{escalate: esc}
}

// Tag labels one finished request: its URL path, headers and the body the
// gateway already read (nil when none). requestID, apiKeyID and at only travel
// to stage 2.
func (t *Tagger) Tag(path string, header http.Header, body []byte, requestID string, apiKeyID int64, at time.Time) Label {
	if t == nil {
		return Label{}
	}
	f := Extract(path, header, body)
	l := Classify(f)
	// Offered: what the rules could not name, and what came from a client
	// the catalog cannot vouch for (Features.Sample), so a sample of it is
	// looked at instead of trusting a guess from the User-Agent.
	if t.escalate != nil && (!l.Known() || f.Sample) {
		t.escalate.Offer(Candidate{RequestID: requestID, APIKeyID: apiKeyID, At: at, Label: l, Features: f})
	}
	return l
}
