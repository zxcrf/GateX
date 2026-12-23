//go:build unit

package autorouter

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

func intPtr(v int) *int { return &v }

func strPtr(v string) *string { return &v }

func strSlicePtr(v ...string) *[]string {
	if v == nil {
		empty := []string{}
		return &empty
	}
	return &v
}

func TestApplyDBConfigDefaults(t *testing.T) {
	base := DefaultConfig()
	base.Mode = ModeActive
	base.DecisionPath = "/v1/classify"
	base.Session.RedisTimeout = 25 * time.Millisecond
	base.Session.MemoryEntries = 256
	base.Session.KeyPrefix = "custom:"
	base.Escalation.Threshold = 5
	base.Breaker = BreakerConfig{Failures: 9, OpenFor: 30 * time.Second, HalfOpenMax: 3}
	base.ResponseHeaders = false

	c := ApplyDBConfig(base, DBConfig{})

	// DB fields take their documented defaults.
	require.Equal(t, ModeActive, c.Mode, "an omitted mode keeps the base")
	require.True(t, c.ExposeInModelsList)
	require.True(t, c.AllowTierFallback)
	require.False(t, c.ExplicitTierFallback)
	require.Equal(t, BiasBalanced, c.Bias)
	require.Equal(t, TierBalanced, c.ToolFloor)
	require.True(t, c.ToolErrorUpgrade)
	require.Equal(t, 30*time.Minute, c.Session.TTL)
	require.Equal(t, 250*time.Millisecond, c.DecisionTimeout)
	require.Len(t, c.Profiles, 4)

	// YAML-only fields are untouched.
	require.Equal(t, "/v1/classify", c.DecisionPath)
	require.Equal(t, 25*time.Millisecond, c.Session.RedisTimeout)
	require.Equal(t, 256, c.Session.MemoryEntries)
	require.Equal(t, "custom:", c.Session.KeyPrefix)
	require.Equal(t, 60*time.Second, c.Session.MinDwell)
	require.Equal(t, 5, c.Escalation.Threshold)
	require.Equal(t, BreakerConfig{Failures: 9, OpenFor: 30 * time.Second, HalfOpenMax: 3}, c.Breaker)
	require.False(t, c.ResponseHeaders)
}

func TestApplyDBConfigOverrides(t *testing.T) {
	base := DefaultConfig()
	base.Mode = ModeOff

	c := ApplyDBConfig(base, DBConfig{
		Mode:                 ModeShadow,
		ShadowFallbackModel:  strPtr("gpt-4o-mini"),
		ExposeInModelsList:   boolPtr(false),
		AllowTierFallback:    boolPtr(false),
		ExplicitTierFallback: boolPtr(true),
		Bias:                 BiasCost,
		ToolFloor:            TierQuality,
		ToolErrorUpgrade:     boolPtr(false),
		SessionTTLSec:        intPtr(600),
		DecisionServiceURL:   strPtr("http://decision-service:8000"),
		DecisionTimeoutMS:    intPtr(400),
		TierPools:            map[Tier][]string{TierEco: {"eco-1"}},
		Profiles:             []Profile{{ID: "auto", ModelName: "auto", Builtin: true, Enabled: true, RoutingMode: RoutingModeDynamic, Bias: BiasCost, MinTier: TierEco, MaxTier: TierQuality}},
	})

	require.Equal(t, ModeShadow, c.Mode)
	require.Equal(t, "gpt-4o-mini", c.ShadowFallbackModel)
	require.False(t, c.ExposeInModelsList)
	require.False(t, c.AllowTierFallback)
	require.True(t, c.ExplicitTierFallback)
	require.Equal(t, BiasCost, c.Bias)
	require.Equal(t, TierQuality, c.ToolFloor)
	require.False(t, c.ToolErrorUpgrade)
	require.Equal(t, 10*time.Minute, c.Session.TTL)
	require.Equal(t, "http://decision-service:8000", c.DecisionServiceURL)
	require.Equal(t, 400*time.Millisecond, c.DecisionTimeout)
	require.Equal(t, []string{"eco-1"}, c.TierPools[TierEco])
	require.Len(t, c.Profiles, 1)
	require.NoError(t, c.Validate())
}

// TestApplyDBConfigDeepCopies proves the effective config cannot alias the
// caller's slices and maps: a later PUT must not mutate a live router.
func TestApplyDBConfigDeepCopies(t *testing.T) {
	pools := map[Tier][]string{TierEco: {"eco-1"}}
	profiles := DefaultProfiles()
	profiles[0].TierOverrides = map[Tier][]string{TierBalanced: {"bal-1"}}
	c := ApplyDBConfig(DefaultConfig(), DBConfig{TierPools: pools, Profiles: profiles})

	pools[TierEco][0] = "mutated"
	profiles[0].ModelName = "mutated"
	profiles[0].TierOverrides[TierBalanced][0] = "mutated"

	require.Equal(t, "eco-1", c.TierPools[TierEco][0])
	require.Equal(t, "auto", c.Profiles[0].ModelName)
	require.Equal(t, "bal-1", c.Profiles[0].TierOverrides[TierBalanced][0])
}

func TestApplyDBConfigOmittedKeepsBase(t *testing.T) {
	base := DefaultConfig()
	base.ShadowFallbackModel = "gpt-4o-mini"
	base.DecisionServiceURL = "http://decision-service:8000"
	c := ApplyDBConfig(base, DBConfig{})
	require.Equal(t, "gpt-4o-mini", c.ShadowFallbackModel)
	require.Equal(t, "http://decision-service:8000", c.DecisionServiceURL)
}

func TestApplyDBConfigExplicitClear(t *testing.T) {
	base := DefaultConfig()
	base.ShadowFallbackModel = "gpt-4o-mini"
	base.DecisionServiceURL = "http://decision-service:8000"
	c := ApplyDBConfig(base, DBConfig{
		ShadowFallbackModel: strPtr(""),
		DecisionServiceURL:  strPtr(""),
	})
	require.Empty(t, c.ShadowFallbackModel)
	require.Empty(t, c.DecisionServiceURL)
}

func TestDBConfigValidate(t *testing.T) {
	base := DefaultConfig()
	require.NoError(t, DBConfig{}.Validate(base))
	require.NoError(t, DBConfig{Mode: ModeActive}.Validate(base))

	require.ErrorContains(t, DBConfig{Mode: "bogus"}.Validate(base), "illegal mode")
	require.ErrorContains(t, DBConfig{Bias: "bogus"}.Validate(base), "illegal bias")
	require.ErrorContains(t, DBConfig{ToolFloor: "ultra"}.Validate(base), "illegal tool floor")
	// Shadow mode without a configured fallback is legal now: the baseline
	// pools provide the fallback.
	require.NoError(t, DBConfig{Mode: ModeShadow}.Validate(base))
	require.ErrorContains(t, DBConfig{TierPools: map[Tier][]string{"ultra": {"x"}}}.Validate(base), "illegal tier pool key")
	require.ErrorContains(t, DBConfig{Profiles: []Profile{{ID: "p", ModelName: "auto:p", Enabled: true, RoutingMode: RoutingModeFixed, FixedTier: TierEco}}}.Validate(base),
		"must contain the builtin auto profile")
	require.ErrorContains(t, DBConfig{ShadowFallbackModels: strSlicePtr("auto:eco")}.Validate(base), "must not be an auto model")
}

// TestDBConfigValidateUsesBase: a value the router would refuse must be
// refused at save time, against the deployment configuration and not only
// against the defaults.
func TestDBConfigValidateUsesBase(t *testing.T) {
	base := DefaultConfig()
	base.Mode = ModeShadow
	base.ShadowFallbackModel = "gpt-4o-mini"
	require.NoError(t, DBConfig{}.Validate(base), "the YAML fallback satisfies the shadow rule")

	// Turning shadow on without a fallback anywhere is refused at save time.
	off := DefaultConfig()
	require.NoError(t, DBConfig{Mode: ModeShadow}.Validate(off))

	// The DB value may also be the one that breaks the rule.
	require.ErrorContains(t, DBConfig{Mode: ModeShadow, ShadowFallbackModel: strPtr("auto:coding")}.Validate(base), "must not be an auto model")
}

func TestDBConfigSizeLimit(t *testing.T) {
	base := DefaultConfig()
	db := DBConfig{}
	big := make([]string, maxPoolModels)
	for i := range big {
		big[i] = "model-code-with-a-long-name-" + string(rune('a'+i%26))
	}
	db.TierPools = map[Tier][]string{TierEco: big, TierBalanced: big, TierQuality: big}
	require.NoError(t, db.Validate(base))

	// A stored payload beyond 32 KiB is refused.
	huge := DBConfig{ShadowFallbackModel: strPtr(string(make([]byte, maxDBConfigBytes)))}
	require.ErrorContains(t, huge.Validate(base), "max")
}

func TestStoredConfigJSON(t *testing.T) {
	raw := []byte(`{"version":3,"config":{"mode":"active","bias":"cost","profiles":[]}}`)
	var sc StoredConfig
	require.NoError(t, json.Unmarshal(raw, &sc))
	require.Equal(t, 3, sc.Version)
	require.Equal(t, ModeActive, sc.Config.Mode)
	require.Equal(t, BiasCost, sc.Config.Bias)
	require.Empty(t, sc.Config.Profiles)

	out, err := json.Marshal(StoredConfig{Version: 4, Config: DBConfig{Mode: ModeOff}})
	require.NoError(t, err)
	require.JSONEq(t, `{"version":4,"config":{"mode":"off"}}`, string(out))
}

func TestDBConfigShadowFallbackModelsEmptyClearPersists(t *testing.T) {
	base := DefaultConfig()
	base.Mode = ModeShadow
	base.ShadowFallbackModel = "legacy-yaml-fb"
	base.ShadowFallbackModels = []string{"yaml-fb-1", "yaml-fb-2"}

	// Explicitly clearing the list persists `"shadow_fallback_models":[]` and
	// supersedes both YAML multi-model and legacy singular fallbacks.
	cleared := StoredConfig{
		Version: 2,
		Config: DBConfig{
			Mode:                 ModeShadow,
			ShadowFallbackModels: strSlicePtr(),
		},
	}
	raw, err := json.Marshal(cleared)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"shadow_fallback_models":[]`)

	var reloaded StoredConfig
	require.NoError(t, json.Unmarshal(raw, &reloaded))
	require.NotNil(t, reloaded.Config.ShadowFallbackModels)
	require.Empty(t, *reloaded.Config.ShadowFallbackModels)

	eff := ApplyDBConfig(base, reloaded.Config)
	require.Empty(t, eff.ShadowFallbackModels)
	require.Empty(t, eff.ShadowFallbackModel)

	// Omitting the field (nil) still inherits YAML base.
	inherited := ApplyDBConfig(base, DBConfig{Mode: ModeShadow})
	require.Equal(t, []string{"yaml-fb-1", "yaml-fb-2"}, inherited.ShadowFallbackModels)
	require.Equal(t, "legacy-yaml-fb", inherited.ShadowFallbackModel)
}
