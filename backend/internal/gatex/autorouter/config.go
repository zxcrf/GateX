package autorouter

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config keys (config.yaml gatex.auto_router.*, or env GATEX_AUTO_ROUTER_*).
const configKeyPrefix = "gatex.auto_router."

const (
	keyMode                 = configKeyPrefix + "mode"
	keyDecisionServiceURL   = configKeyPrefix + "decision_service.url"
	keyDecisionServicePath  = configKeyPrefix + "decision_service.path"
	keyDecisionTimeout      = configKeyPrefix + "decision_service.timeout"
	keyDecisionAllowedHosts = configKeyPrefix + "decision_service.allowed_hosts"
	keyShadowFallbackModel  = configKeyPrefix + "shadow_fallback_model"
	keyShadowFallbackModels = configKeyPrefix + "shadow_fallback_models"
	keyAllowTierFallback    = configKeyPrefix + "allow_tier_fallback"
	keyExplicitTierFallback = configKeyPrefix + "explicit_tier_fallback"
	keyTiersPrefix          = configKeyPrefix + "tiers."
	keySessionTTL           = configKeyPrefix + "session.ttl"
	keySessionMinDwell      = configKeyPrefix + "session.min_dwell"
	keySessionRedisTimeout  = configKeyPrefix + "session.redis_timeout"
	keySessionMemoryEntries = configKeyPrefix + "session.memory_entries"
	keySessionKeyPrefix     = configKeyPrefix + "session.key_prefix"
	keyEscalationThreshold  = configKeyPrefix + "escalation.threshold"
	keyEscalationCooldown   = configKeyPrefix + "escalation.cooldown_turns"
	keyBreakerFailures      = configKeyPrefix + "circuit_breaker.failures"
	keyBreakerOpenFor       = configKeyPrefix + "circuit_breaker.open_for"
	keyBreakerHalfOpenMax   = configKeyPrefix + "circuit_breaker.half_open_max"
	keyResponseHeaders      = configKeyPrefix + "response_headers"
	keyForceOff             = configKeyPrefix + "force_off"
	keyExposeInModelsList   = configKeyPrefix + "expose_in_models_list"
	keyBias                 = configKeyPrefix + "bias"
	keyToolFloor            = configKeyPrefix + "tool_floor"
	keyToolErrorUpgrade     = configKeyPrefix + "tool_error_upgrade"
	keyProfiles             = configKeyPrefix + "profiles"
)

// Config is the auto-router configuration.
type Config struct {
	Mode               Mode
	DecisionServiceURL string        // e.g. http://decision-service:8000
	DecisionPath       string        // default "/v1/classify"
	DecisionTimeout    time.Duration // default 250ms
	// DecisionServiceAllowedHosts is YAML-only: when non-empty, the probe
	// client (POST /test-classifier and the health probe) may only reach these
	// domains or CIDRs.
	DecisionServiceAllowedHosts []string
	ShadowFallbackModel         string
	// ShadowFallbackModels is the multi-model shadow fallback list. It is
	// tried before the legacy singular ShadowFallbackModel.
	ShadowFallbackModels []string
	AllowTierFallback    bool              // dynamic auto tier fallback, default true
	ExplicitTierFallback bool              // explicit tier fallback, default false
	TierPools            map[Tier][]string // candidate model codes per tier, preference order
	Session              SessionConfig
	Escalation           EscalationConfig
	Breaker              BreakerConfig
	ResponseHeaders      bool // default true
	// Phase 2 business-policy fields (DB-overridable).
	ExposeInModelsList bool       // default true
	Bias               BiasPreset // default balanced
	ToolFloor          Tier       // default balanced
	ToolErrorUpgrade   bool       // default true
	Profiles           []Profile  // empty => the four presets
	// ForceOff is YAML-only: when true the runtime router stays nil.
	ForceOff bool
}

// SessionConfig configures the per-session state store.
type SessionConfig struct {
	TTL           time.Duration // default 30m
	MinDwell      time.Duration // default 60s
	RedisTimeout  time.Duration // default 15ms
	MemoryEntries int           // default 4096
	KeyPrefix     string        // default "gatex:ar:sess:"
}

// EscalationConfig configures tool-error escalation.
type EscalationConfig struct {
	Threshold     int // default 3
	CooldownTurns int // default 3; no-error turns the escalated tier is kept
}

// BreakerConfig configures the classifier circuit breaker.
type BreakerConfig struct {
	Failures    int           // default 5
	OpenFor     time.Duration // default 10s
	HalfOpenMax int           // default 1
}

// DefaultConfig is the configuration with nothing set: the router is off.
func DefaultConfig() Config {
	return Config{
		Mode:                 ModeOff,
		DecisionPath:         "/v1/classify",
		DecisionTimeout:      250 * time.Millisecond,
		AllowTierFallback:    true,
		ExplicitTierFallback: false,
		TierPools:            map[Tier][]string{},
		Session: SessionConfig{
			TTL:           30 * time.Minute,
			MinDwell:      60 * time.Second,
			RedisTimeout:  15 * time.Millisecond,
			MemoryEntries: 4096,
			KeyPrefix:     "gatex:ar:sess:",
		},
		Escalation:         EscalationConfig{Threshold: 3, CooldownTurns: 3},
		Breaker:            BreakerConfig{Failures: 5, OpenFor: 10 * time.Second, HalfOpenMax: 1},
		ResponseHeaders:    true,
		ExposeInModelsList: true,
		Bias:               BiasBalanced,
		ToolFloor:          TierBalanced,
		ToolErrorUpgrade:   true,
		Profiles:           DefaultProfiles(),
	}
}

// LoadConfig reads gatex.auto_router.* from v; unset keys keep their defaults.
// A nil viper returns the defaults. Illegal values are returned as errors,
// never silently ignored.
func LoadConfig(v *viper.Viper) (Config, error) {
	c := DefaultConfig()
	if v == nil {
		return c, c.Validate()
	}
	if v.IsSet(keyMode) {
		raw := v.GetString(keyMode)
		m, ok := ParseMode(raw)
		if !ok {
			return c, fmt.Errorf("gatex.auto_router.mode: illegal mode %q", raw)
		}
		c.Mode = m
	}
	if v.IsSet(keyDecisionServiceURL) {
		c.DecisionServiceURL = strings.TrimSpace(v.GetString(keyDecisionServiceURL))
	}
	if v.IsSet(keyDecisionServicePath) {
		c.DecisionPath = strings.TrimSpace(v.GetString(keyDecisionServicePath))
	}
	if v.IsSet(keyDecisionTimeout) {
		c.DecisionTimeout = v.GetDuration(keyDecisionTimeout)
	}
	if v.IsSet(keyDecisionAllowedHosts) {
		c.DecisionServiceAllowedHosts = stringList(v, keyDecisionAllowedHosts)
	}
	if v.IsSet(keyShadowFallbackModel) {
		c.ShadowFallbackModel = strings.TrimSpace(v.GetString(keyShadowFallbackModel))
	}
	if v.IsSet(keyShadowFallbackModels) {
		c.ShadowFallbackModels = stringList(v, keyShadowFallbackModels)
	}
	if v.IsSet(keyAllowTierFallback) {
		c.AllowTierFallback = v.GetBool(keyAllowTierFallback)
	}
	if v.IsSet(keyExplicitTierFallback) {
		c.ExplicitTierFallback = v.GetBool(keyExplicitTierFallback)
	}
	// Reject unknown tier keys instead of silently ignoring them.
	for _, key := range v.AllKeys() {
		if !strings.HasPrefix(key, keyTiersPrefix) {
			continue
		}
		name := strings.TrimPrefix(key, keyTiersPrefix)
		if _, ok := ParseTier(name); !ok {
			return c, fmt.Errorf("gatex.auto_router.tiers.%s: illegal tier", name)
		}
	}
	for _, t := range []Tier{TierEco, TierBalanced, TierQuality} {
		key := keyTiersPrefix + string(t)
		if v.IsSet(key) {
			c.TierPools[t] = stringList(v, key)
		}
	}
	if v.IsSet(keySessionTTL) {
		c.Session.TTL = v.GetDuration(keySessionTTL)
	}
	if v.IsSet(keySessionMinDwell) {
		c.Session.MinDwell = v.GetDuration(keySessionMinDwell)
	}
	if v.IsSet(keySessionRedisTimeout) {
		c.Session.RedisTimeout = v.GetDuration(keySessionRedisTimeout)
	}
	if v.IsSet(keySessionMemoryEntries) {
		c.Session.MemoryEntries = v.GetInt(keySessionMemoryEntries)
	}
	if v.IsSet(keySessionKeyPrefix) {
		c.Session.KeyPrefix = v.GetString(keySessionKeyPrefix)
	}
	if v.IsSet(keyEscalationThreshold) {
		c.Escalation.Threshold = v.GetInt(keyEscalationThreshold)
	}
	if v.IsSet(keyEscalationCooldown) {
		c.Escalation.CooldownTurns = v.GetInt(keyEscalationCooldown)
	}
	if v.IsSet(keyBreakerFailures) {
		c.Breaker.Failures = v.GetInt(keyBreakerFailures)
	}
	if v.IsSet(keyBreakerOpenFor) {
		c.Breaker.OpenFor = v.GetDuration(keyBreakerOpenFor)
	}
	if v.IsSet(keyBreakerHalfOpenMax) {
		c.Breaker.HalfOpenMax = v.GetInt(keyBreakerHalfOpenMax)
	}
	if v.IsSet(keyResponseHeaders) {
		c.ResponseHeaders = v.GetBool(keyResponseHeaders)
	}
	if v.IsSet(keyForceOff) {
		c.ForceOff = v.GetBool(keyForceOff)
	}
	if v.IsSet(keyExposeInModelsList) {
		c.ExposeInModelsList = v.GetBool(keyExposeInModelsList)
	}
	if v.IsSet(keyBias) {
		raw := v.GetString(keyBias)
		b, ok := ParseBiasPreset(raw)
		if !ok {
			return c, fmt.Errorf("gatex.auto_router.bias: illegal bias %q", raw)
		}
		c.Bias = b
	}
	if v.IsSet(keyToolFloor) {
		raw := v.GetString(keyToolFloor)
		t, ok := ParseTier(raw)
		if !ok {
			return c, fmt.Errorf("gatex.auto_router.tool_floor: illegal tier %q", raw)
		}
		c.ToolFloor = t
	}
	if v.IsSet(keyToolErrorUpgrade) {
		c.ToolErrorUpgrade = v.GetBool(keyToolErrorUpgrade)
	}
	if v.IsSet(keyProfiles) {
		var profiles []Profile
		if err := v.UnmarshalKey(keyProfiles, &profiles); err != nil {
			return c, fmt.Errorf("gatex.auto_router.profiles: %w", err)
		}
		c.Profiles = profiles
	}
	c = canonicalizeConfig(c)
	if err := c.Validate(); err != nil {
		return c, err
	}
	return c, nil
}

// stringList reads a list key: a YAML list, or a comma separated string (the
// environment). Values are trimmed, empties and duplicates dropped, and the
// original case is kept (model codes are case-sensitive).
func stringList(v *viper.Viper, key string) []string {
	var raw []string
	if s, ok := v.Get(key).(string); ok {
		raw = strings.Split(s, ",")
	} else {
		raw = v.GetStringSlice(key)
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, r := range raw {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if _, ok := seen[r]; ok {
			continue
		}
		seen[r] = struct{}{}
		out = append(out, r)
	}
	return out
}

// Validate checks the configuration. It never mutates c.
func (c Config) Validate() error {
	c = canonicalizeConfig(c)
	if _, ok := ParseMode(string(c.Mode)); !ok {
		return fmt.Errorf("autorouter: illegal mode %q", c.Mode)
	}
	if c.DecisionTimeout <= 0 || c.DecisionTimeout > 30*time.Second {
		return fmt.Errorf("autorouter: decision timeout %s must be within (0, 30s]", c.DecisionTimeout)
	}
	if c.Session.RedisTimeout <= 0 || c.Session.RedisTimeout > time.Second {
		return fmt.Errorf("autorouter: session redis timeout %s must be within (0, 1s]", c.Session.RedisTimeout)
	}
	if c.Session.TTL <= 0 {
		return fmt.Errorf("autorouter: session ttl %s must be > 0", c.Session.TTL)
	}
	if c.Session.MinDwell < 0 {
		return fmt.Errorf("autorouter: session min dwell %s must be >= 0", c.Session.MinDwell)
	}
	if c.Escalation.Threshold < 1 {
		return fmt.Errorf("autorouter: escalation threshold %d must be >= 1", c.Escalation.Threshold)
	}
	if c.Escalation.CooldownTurns < 0 {
		return fmt.Errorf("autorouter: escalation cooldown_turns %d must be >= 0", c.Escalation.CooldownTurns)
	}
	if c.Breaker.Failures < 1 {
		return fmt.Errorf("autorouter: circuit breaker failures %d must be >= 1", c.Breaker.Failures)
	}
	if c.Breaker.OpenFor <= 0 {
		return fmt.Errorf("autorouter: circuit breaker open_for %s must be > 0", c.Breaker.OpenFor)
	}
	if c.Breaker.HalfOpenMax < 1 {
		return fmt.Errorf("autorouter: circuit breaker half_open_max %d must be >= 1", c.Breaker.HalfOpenMax)
	}
	if c.Session.MemoryEntries < 1 {
		return fmt.Errorf("autorouter: session memory entries %d must be >= 1", c.Session.MemoryEntries)
	}
	if c.Bias != "" {
		if _, ok := ParseBiasPreset(string(c.Bias)); !ok {
			return fmt.Errorf("autorouter: illegal bias %q", c.Bias)
		}
	}
	if c.ToolFloor != "" {
		if _, ok := ParseTier(string(c.ToolFloor)); !ok {
			return fmt.Errorf("autorouter: illegal tool floor %q", c.ToolFloor)
		}
	}
	if err := validateAllowedHosts(c.DecisionServiceAllowedHosts); err != nil {
		return fmt.Errorf("autorouter: decision_service.allowed_hosts: %w", err)
	}
	if fb := strings.TrimSpace(c.ShadowFallbackModel); fb != "" && IsAutoNamespace(fb) {
		return fmt.Errorf("autorouter: shadow_fallback_model %q must not be an auto model", fb)
	}
	for _, fb := range c.ShadowFallbackModels {
		if IsAutoNamespace(fb) {
			return fmt.Errorf("autorouter: shadow_fallback_models %q must not be an auto model", fb)
		}
	}
	if err := validateTierPools(c.TierPools); err != nil {
		return err
	}
	if err := validateProfiles(c.Profiles); err != nil {
		return err
	}
	return nil
}
