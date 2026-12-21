//go:build unit

package autorouter

import (
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	require.Equal(t, ModeOff, c.Mode)
	require.Equal(t, "/v1/classify", c.DecisionPath)
	require.Equal(t, 250*time.Millisecond, c.DecisionTimeout)
	require.True(t, c.AllowTierFallback)
	require.False(t, c.ExplicitTierFallback)
	require.True(t, c.ResponseHeaders)
	require.NotNil(t, c.TierPools)
	require.Empty(t, c.TierPools)
	require.Equal(t, 30*time.Minute, c.Session.TTL)
	require.Equal(t, 60*time.Second, c.Session.MinDwell)
	require.Equal(t, 15*time.Millisecond, c.Session.RedisTimeout)
	require.Equal(t, 4096, c.Session.MemoryEntries)
	require.Equal(t, "gatex:ar:sess:", c.Session.KeyPrefix)
	require.Equal(t, 3, c.Escalation.Threshold)
	require.Equal(t, 3, c.Escalation.CooldownTurns)
	require.Equal(t, 5, c.Breaker.Failures)
	require.Equal(t, 10*time.Second, c.Breaker.OpenFor)
	require.Equal(t, 1, c.Breaker.HalfOpenMax)
	require.False(t, c.ForceOff)
	require.True(t, c.ExposeInModelsList)
	require.Equal(t, BiasBalanced, c.Bias)
	require.Equal(t, TierBalanced, c.ToolFloor)
	require.True(t, c.ToolErrorUpgrade)
	require.Len(t, c.Profiles, 4)
	require.NoError(t, c.Validate())
}

func TestLoadConfigNil(t *testing.T) {
	c, err := LoadConfig(nil)
	require.NoError(t, err)
	require.Equal(t, DefaultConfig(), c)
}

func TestLoadConfigValues(t *testing.T) {
	v := viper.New()
	v.Set("gatex.auto_router.mode", "active")
	v.Set("gatex.auto_router.decision_service.url", " http://decision-service:8000 ")
	v.Set("gatex.auto_router.decision_service.path", "/v1/classify")
	v.Set("gatex.auto_router.decision_service.timeout", "300ms")
	v.Set("gatex.auto_router.shadow_fallback_model", "gpt-4o-mini")
	v.Set("gatex.auto_router.allow_tier_fallback", false)
	v.Set("gatex.auto_router.explicit_tier_fallback", true)
	v.Set("gatex.auto_router.tiers.eco", "eco-a, eco-b,eco-a")
	v.Set("gatex.auto_router.tiers.balanced", []string{"bal-a", "bal-b"})
	v.Set("gatex.auto_router.tiers.quality", "qual-a")
	v.Set("gatex.auto_router.session.ttl", "45m")
	v.Set("gatex.auto_router.session.min_dwell", "90s")
	v.Set("gatex.auto_router.session.redis_timeout", "20ms")
	v.Set("gatex.auto_router.session.memory_entries", 128)
	v.Set("gatex.auto_router.session.key_prefix", "custom:")
	v.Set("gatex.auto_router.escalation.threshold", 4)
	v.Set("gatex.auto_router.escalation.cooldown_turns", 5)
	v.Set("gatex.auto_router.circuit_breaker.failures", 7)
	v.Set("gatex.auto_router.circuit_breaker.open_for", "20s")
	v.Set("gatex.auto_router.circuit_breaker.half_open_max", 2)
	v.Set("gatex.auto_router.response_headers", false)

	c, err := LoadConfig(v)
	require.NoError(t, err)
	require.Equal(t, ModeActive, c.Mode)
	require.Equal(t, "http://decision-service:8000", c.DecisionServiceURL)
	require.Equal(t, "/v1/classify", c.DecisionPath)
	require.Equal(t, 300*time.Millisecond, c.DecisionTimeout)
	require.Equal(t, "gpt-4o-mini", c.ShadowFallbackModel)
	require.False(t, c.AllowTierFallback)
	require.True(t, c.ExplicitTierFallback)
	require.Equal(t, []string{"eco-a", "eco-b"}, c.TierPools[TierEco])
	require.Equal(t, []string{"bal-a", "bal-b"}, c.TierPools[TierBalanced])
	require.Equal(t, []string{"qual-a"}, c.TierPools[TierQuality])
	require.Equal(t, 45*time.Minute, c.Session.TTL)
	require.Equal(t, 90*time.Second, c.Session.MinDwell)
	require.Equal(t, 20*time.Millisecond, c.Session.RedisTimeout)
	require.Equal(t, 128, c.Session.MemoryEntries)
	require.Equal(t, "custom:", c.Session.KeyPrefix)
	require.Equal(t, 4, c.Escalation.Threshold)
	require.Equal(t, 5, c.Escalation.CooldownTurns)
	require.Equal(t, 7, c.Breaker.Failures)
	require.Equal(t, 20*time.Second, c.Breaker.OpenFor)
	require.Equal(t, 2, c.Breaker.HalfOpenMax)
	require.False(t, c.ResponseHeaders)
}

func TestLoadConfigErrors(t *testing.T) {
	tests := []struct {
		name string
		set  func(v *viper.Viper)
	}{
		{"illegal mode", func(v *viper.Viper) { v.Set("gatex.auto_router.mode", "bogus") }},
		{"empty mode", func(v *viper.Viper) { v.Set("gatex.auto_router.mode", "") }},
		{"zero timeout", func(v *viper.Viper) { v.Set("gatex.auto_router.decision_service.timeout", "0s") }},
		{"negative timeout", func(v *viper.Viper) { v.Set("gatex.auto_router.decision_service.timeout", "-1s") }},
		{"timeout too large", func(v *viper.Viper) { v.Set("gatex.auto_router.decision_service.timeout", "31s") }},
		{"zero redis timeout", func(v *viper.Viper) { v.Set("gatex.auto_router.session.redis_timeout", "0s") }},
		{"redis timeout too large", func(v *viper.Viper) { v.Set("gatex.auto_router.session.redis_timeout", "2s") }},
		{"zero ttl", func(v *viper.Viper) { v.Set("gatex.auto_router.session.ttl", "0s") }},
		{"negative min dwell", func(v *viper.Viper) { v.Set("gatex.auto_router.session.min_dwell", "-1s") }},
		{"zero threshold", func(v *viper.Viper) { v.Set("gatex.auto_router.escalation.threshold", 0) }},
		{"zero failures", func(v *viper.Viper) { v.Set("gatex.auto_router.circuit_breaker.failures", 0) }},
		{"zero open_for", func(v *viper.Viper) { v.Set("gatex.auto_router.circuit_breaker.open_for", "0s") }},
		{"zero half_open_max", func(v *viper.Viper) { v.Set("gatex.auto_router.circuit_breaker.half_open_max", 0) }},
		{"zero memory entries", func(v *viper.Viper) { v.Set("gatex.auto_router.session.memory_entries", 0) }},
		{"illegal tier key", func(v *viper.Viper) { v.Set("gatex.auto_router.tiers.ultra", "x") }},
		{"illegal bias", func(v *viper.Viper) { v.Set("gatex.auto_router.bias", "bogus") }},
		{"illegal tool floor", func(v *viper.Viper) { v.Set("gatex.auto_router.tool_floor", "ultra") }},
		{"shadow fallback auto", func(v *viper.Viper) {
			v.Set("gatex.auto_router.mode", "shadow")
			v.Set("gatex.auto_router.shadow_fallback_model", "auto:eco")
		}},
		{"shadow fallback list auto", func(v *viper.Viper) {
			v.Set("gatex.auto_router.shadow_fallback_models", "gpt-4o,auto:eco")
		}},
		{"negative cooldown", func(v *viper.Viper) { v.Set("gatex.auto_router.escalation.cooldown_turns", -1) }},
		{"illegal allowed host", func(v *viper.Viper) {
			v.Set("gatex.auto_router.decision_service.allowed_hosts", "bad host,10.0.0.0/8")
		}},
		{"profiles missing auto", func(v *viper.Viper) {
			v.Set("gatex.auto_router.profiles", []map[string]any{
				{"id": "eco", "model_name": "auto:eco", "enabled": true, "routing_mode": "fixed", "fixed_tier": "eco"},
			})
		}},
		{"profiles forged builtin", func(v *viper.Viper) {
			v.Set("gatex.auto_router.profiles", []map[string]any{
				{"id": "auto", "model_name": "auto", "builtin": true, "enabled": true, "routing_mode": "dynamic", "min_tier": "eco", "max_tier": "quality"},
				{"id": "eco", "model_name": "auto:eco", "builtin": true, "enabled": true, "routing_mode": "fixed", "fixed_tier": "eco"},
			})
		}},
		{"profiles illegal slug", func(v *viper.Viper) {
			v.Set("gatex.auto_router.profiles", []map[string]any{
				{"id": "auto", "model_name": "auto", "builtin": true, "enabled": true, "routing_mode": "dynamic", "min_tier": "eco", "max_tier": "quality"},
				{"id": "x", "model_name": "auto:UPPER", "enabled": true, "routing_mode": "fixed", "fixed_tier": "eco"},
			})
		}},
		{"profiles min above max", func(v *viper.Viper) {
			v.Set("gatex.auto_router.profiles", []map[string]any{
				{"id": "auto", "model_name": "auto", "builtin": true, "enabled": true, "routing_mode": "dynamic", "min_tier": "quality", "max_tier": "eco"},
			})
		}},
		{"profiles unknown override tier", func(v *viper.Viper) {
			v.Set("gatex.auto_router.profiles", []map[string]any{
				{"id": "auto", "model_name": "auto", "builtin": true, "enabled": true, "routing_mode": "dynamic", "min_tier": "eco", "max_tier": "quality",
					"tier_overrides": map[string]any{"ultra": []string{"x"}}},
			})
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := viper.New()
			tt.set(v)
			_, err := LoadConfig(v)
			require.Error(t, err)
		})
	}
}

func TestLoadConfigPhase2Values(t *testing.T) {
	v := viper.New()
	v.Set("gatex.auto_router.force_off", true)
	v.Set("gatex.auto_router.expose_in_models_list", false)
	v.Set("gatex.auto_router.bias", "cost")
	v.Set("gatex.auto_router.tool_floor", "quality")
	v.Set("gatex.auto_router.tool_error_upgrade", false)
	v.Set("gatex.auto_router.profiles", []map[string]any{
		{"id": "auto", "model_name": "auto", "builtin": true, "enabled": true, "routing_mode": "dynamic",
			"bias": "cost", "min_tier": "eco", "max_tier": "quality", "sticky": true, "tool_error_upgrade": true},
		{"id": "eco", "model_name": "auto:eco", "enabled": true, "routing_mode": "fixed", "fixed_tier": "eco"},
	})

	c, err := LoadConfig(v)
	require.NoError(t, err)
	require.True(t, c.ForceOff)
	require.False(t, c.ExposeInModelsList)
	require.Equal(t, BiasCost, c.Bias)
	require.Equal(t, TierQuality, c.ToolFloor)
	require.False(t, c.ToolErrorUpgrade)
	require.Len(t, c.Profiles, 2)
	require.Equal(t, "auto", c.Profiles[0].ModelName)
	require.Equal(t, BiasCost, c.Profiles[0].Bias)
	require.Equal(t, TierEco, c.Profiles[1].FixedTier)
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(c *Config)
	}{
		{"illegal mode", func(c *Config) { c.Mode = "bogus" }},
		{"empty mode", func(c *Config) { c.Mode = "" }},
		{"zero timeout", func(c *Config) { c.DecisionTimeout = 0 }},
		{"timeout too large", func(c *Config) { c.DecisionTimeout = 31 * time.Second }},
		{"zero redis timeout", func(c *Config) { c.Session.RedisTimeout = 0 }},
		{"redis timeout too large", func(c *Config) { c.Session.RedisTimeout = 2 * time.Second }},
		{"zero ttl", func(c *Config) { c.Session.TTL = 0 }},
		{"negative min dwell", func(c *Config) { c.Session.MinDwell = -time.Second }},
		{"zero threshold", func(c *Config) { c.Escalation.Threshold = 0 }},
		{"negative cooldown", func(c *Config) { c.Escalation.CooldownTurns = -1 }},
		{"zero failures", func(c *Config) { c.Breaker.Failures = 0 }},
		{"zero open_for", func(c *Config) { c.Breaker.OpenFor = 0 }},
		{"zero half_open_max", func(c *Config) { c.Breaker.HalfOpenMax = 0 }},
		{"zero memory entries", func(c *Config) { c.Session.MemoryEntries = 0 }},
		{"illegal tier key", func(c *Config) { c.TierPools[Tier("ultra")] = []string{"x"} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := DefaultConfig()
			tt.mutate(&c)
			require.Error(t, c.Validate())
		})
	}

	// Boundary values that are legal.
	c := DefaultConfig()
	c.DecisionTimeout = 30 * time.Second
	c.Session.RedisTimeout = time.Second
	c.Session.MinDwell = 0
	c.Escalation.Threshold = 1
	c.Breaker.Failures = 1
	c.Breaker.OpenFor = time.Nanosecond
	c.Breaker.HalfOpenMax = 1
	c.Session.MemoryEntries = 1
	require.NoError(t, c.Validate())
}
