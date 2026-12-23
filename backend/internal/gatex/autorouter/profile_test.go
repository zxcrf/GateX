//go:build unit

package autorouter

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDefaultProfiles(t *testing.T) {
	profiles := DefaultProfiles()
	require.Len(t, profiles, 4)

	auto := profiles[0]
	require.Equal(t, "auto", auto.ModelName)
	require.Equal(t, "auto", auto.ID)
	require.True(t, auto.Builtin)
	require.True(t, auto.Enabled)
	require.Equal(t, RoutingModeDynamic, auto.RoutingMode)
	require.Empty(t, auto.Bias, "main auto entry inherits the global bias by default")
	require.Equal(t, BiasBalanced, effectiveBias(auto, DefaultConfig()))
	require.Equal(t, BiasCost, effectiveBias(auto, Config{Bias: BiasCost}))
	require.Equal(t, TierEco, auto.MinTier)
	require.Equal(t, TierQuality, auto.MaxTier)
	require.True(t, auto.Sticky)
	require.True(t, auto.ToolErrorUpgrade)

	for i, want := range []struct {
		name string
		id   string
		tier Tier
	}{
		{"auto:eco", "eco", TierEco},
		{"auto:balanced", "balanced", TierBalanced},
		{"auto:quality", "quality", TierQuality},
	} {
		p := profiles[i+1]
		require.Equal(t, want.name, p.ModelName)
		require.Equal(t, want.id, p.ID)
		require.False(t, p.Builtin)
		require.True(t, p.Enabled)
		require.Equal(t, RoutingModeFixed, p.RoutingMode)
		require.Equal(t, want.tier, p.FixedTier)
		require.False(t, p.Sticky)
		require.False(t, p.ToolErrorUpgrade)
	}

	// A fresh slice every call: callers cannot alias the presets by accident.
	fresh := DefaultProfiles()
	fresh[0].ModelName = "mutated"
	require.Equal(t, "auto", DefaultProfiles()[0].ModelName)
}

func TestEffectiveProfilesPresetsWhenEmpty(t *testing.T) {
	c := DefaultConfig()
	c.Profiles = nil
	require.Len(t, effectiveProfiles(c.Profiles), 4)
	require.True(t, c.HasEnabledProfile("auto"))
	require.True(t, c.HasEnabledProfile("auto:eco"))
	require.False(t, c.HasEnabledProfile("auto:unknown"))
	require.False(t, c.HasEnabledProfile("gpt-4o"))
}

func TestProfileLookup(t *testing.T) {
	c := DefaultConfig()
	p, ok := c.Profile("auto:balanced")
	require.True(t, ok)
	require.Equal(t, TierBalanced, p.FixedTier)

	_, ok = c.Profile("auto:coding")
	require.False(t, ok)
}

func TestValidateProfilesRejects(t *testing.T) {
	dynamic := func() Profile {
		return Profile{ID: "p", ModelName: "auto:p", Enabled: true, RoutingMode: RoutingModeDynamic,
			Bias: BiasBalanced, MinTier: TierEco, MaxTier: TierQuality}
	}
	tests := []struct {
		name    string
		mutate  func(*[]Profile)
		wantErr string
	}{
		{
			name:    "missing auto",
			mutate:  func(ps *[]Profile) { *ps = []Profile{dynamic()} },
			wantErr: "must contain the builtin auto profile",
		},
		{
			name:    "auto not builtin",
			mutate:  func(ps *[]Profile) { (*ps)[0].Builtin = false },
			wantErr: "auto must be builtin",
		},
		{
			name:    "auto disabled",
			mutate:  func(ps *[]Profile) { (*ps)[0].Enabled = false },
			wantErr: "auto must be enabled",
		},
		{
			name:    "auto not dynamic",
			mutate:  func(ps *[]Profile) { (*ps)[0].RoutingMode = RoutingModeFixed; (*ps)[0].FixedTier = TierEco },
			wantErr: "auto must be dynamic",
		},
		{
			name:    "client forged builtin",
			mutate:  func(ps *[]Profile) { (*ps)[1].Builtin = true },
			wantErr: "only auto may be builtin",
		},
		{
			name:    "duplicate id",
			mutate:  func(ps *[]Profile) { (*ps)[1].ID = (*ps)[0].ID },
			wantErr: "duplicate profile id",
		},
		{
			name:    "duplicate model name",
			mutate:  func(ps *[]Profile) { (*ps)[1].ModelName = (*ps)[0].ModelName },
			wantErr: "duplicate profile model_name",
		},
		{
			name:    "empty id",
			mutate:  func(ps *[]Profile) { (*ps)[1].ID = "" },
			wantErr: "id is required",
		},
		{
			name:    "empty model name",
			mutate:  func(ps *[]Profile) { (*ps)[1].ModelName = "" },
			wantErr: "model_name is required",
		},
		{
			name:    "model outside auto namespace",
			mutate:  func(ps *[]Profile) { (*ps)[1].ModelName = "gpt-4o" },
			wantErr: "must be auto or auto:<slug>",
		},
		{
			name:    "illegal slug",
			mutate:  func(ps *[]Profile) { (*ps)[1].ModelName = "auto:UPPER" },
			wantErr: "illegal slug",
		},
		{
			name:    "illegal routing mode",
			mutate:  func(ps *[]Profile) { (*ps)[1].RoutingMode = "bogus" },
			wantErr: "illegal routing_mode",
		},
		{
			name:    "illegal bias",
			mutate:  func(ps *[]Profile) { (*ps)[0].Bias = "bogus" },
			wantErr: "illegal bias",
		},
		{
			name:    "illegal min tier",
			mutate:  func(ps *[]Profile) { (*ps)[0].MinTier = "ultra" },
			wantErr: "illegal min_tier",
		},
		{
			name:    "illegal fixed tier",
			mutate:  func(ps *[]Profile) { (*ps)[1].FixedTier = "ultra" },
			wantErr: "illegal fixed_tier",
		},
		{
			name:    "min above max",
			mutate:  func(ps *[]Profile) { (*ps)[0].MinTier = TierQuality; (*ps)[0].MaxTier = TierEco },
			wantErr: "min_tier",
		},
		{
			name: "illegal tier override key",
			mutate: func(ps *[]Profile) {
				(*ps)[0].TierOverrides = map[Tier][]string{"ultra": {"x"}}
			},
			wantErr: "illegal tier_overrides key",
		},
		{
			name: "empty model code in override",
			mutate: func(ps *[]Profile) {
				(*ps)[0].TierOverrides = map[Tier][]string{TierEco: {" "}}
			},
			wantErr: "empty model code",
		},
		{
			name:    "too many profiles",
			mutate:  func(ps *[]Profile) { *ps = append(*ps, make([]Profile, maxProfiles)...) },
			wantErr: "exceeds",
		},
		{
			name:    "auto id must be auto",
			mutate:  func(ps *[]Profile) { (*ps)[0].ID = "default" },
			wantErr: "auto profile id must be auto",
		},
		{
			name:    "custom id must match model name",
			mutate:  func(ps *[]Profile) { (*ps)[1].ID = "coding" },
			wantErr: "must be auto:coding",
		},
		{
			name:    "auto must not restrict groups",
			mutate:  func(ps *[]Profile) { (*ps)[0].AllowedGroupIDs = []int64{7} },
			wantErr: "auto must not set allowed_group_ids",
		},
		{
			name:    "illegal allowed group id",
			mutate:  func(ps *[]Profile) { (*ps)[1].AllowedGroupIDs = []int64{0} },
			wantErr: "illegal allowed_group_ids entry",
		},
		{
			name:    "illegal canary group id",
			mutate:  func(ps *[]Profile) { (*ps)[1].CanaryGroupIDs = []int64{-3} },
			wantErr: "illegal canary_group_ids entry",
		},
		{
			name: "shadow fallback list may not carry an auto model",
			mutate: func(ps *[]Profile) {
				(*ps)[1].ShadowFallbackModels = []string{"gpt-4o", "auto:eco"}
			},
			wantErr: "shadow_fallback_models",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profiles := DefaultProfiles()
			tt.mutate(&profiles)
			err := validateProfiles(profiles)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestValidateProfilesAcceptsSlugs(t *testing.T) {
	for _, id := range []string{"a", "coding", "9-lives", "a_b-c"} {
		profiles := DefaultProfiles()
		profiles = append(profiles, Profile{ID: id, ModelName: "auto:" + id, Enabled: true,
			RoutingMode: RoutingModeFixed, FixedTier: TierEco})
		require.NoError(t, validateProfiles(profiles), id)
	}
}

func TestValidateTierPools(t *testing.T) {
	require.NoError(t, validateTierPools(map[Tier][]string{TierEco: {"a"}}))
	require.ErrorContains(t, validateTierPools(map[Tier][]string{"ultra": {"a"}}), "illegal tier pool key")
	require.ErrorContains(t, validateTierPools(map[Tier][]string{TierEco: {""}}), "empty model code")
	tooMany := make([]string, maxPoolModels+1)
	for i := range tooMany {
		tooMany[i] = "m"
	}
	require.ErrorContains(t, validateTierPools(map[Tier][]string{TierEco: tooMany}), "max")
}

func TestTierForScoreBiases(t *testing.T) {
	tests := []struct {
		bias  BiasPreset
		score float64
		want  Tier
	}{
		// cost: eco < 0.45, balanced < 0.80, else quality.
		{BiasCost, 0.0, TierEco},
		{BiasCost, 0.4499, TierEco},
		{BiasCost, 0.45, TierBalanced},
		{BiasCost, 0.7999, TierBalanced},
		{BiasCost, 0.80, TierQuality},
		// balanced: eco < 0.35, balanced < 0.65, else quality.
		{BiasBalanced, 0.0, TierEco},
		{BiasBalanced, 0.3499, TierEco},
		{BiasBalanced, 0.35, TierBalanced},
		{BiasBalanced, 0.6499, TierBalanced},
		{BiasBalanced, 0.65, TierQuality},
		// quality: eco < 0.25, balanced < 0.55, else quality.
		{BiasQuality, 0.0, TierEco},
		{BiasQuality, 0.2499, TierEco},
		{BiasQuality, 0.25, TierBalanced},
		{BiasQuality, 0.5499, TierBalanced},
		{BiasQuality, 0.55, TierQuality},
		// An unknown bias falls back to balanced thresholds.
		{BiasPreset("bogus"), 0.65, TierQuality},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, tierForScore(tt.score, tt.bias), "bias=%s score=%v", tt.bias, tt.score)
	}
}

func TestTierFromScoresMatchesPhase1Balanced(t *testing.T) {
	// A single weighted dimension makes the score easy to aim at without
	// landing exactly on a boundary (see TestTierForScoreBiases for those).
	require.Equal(t, TierEco, tierFromScores(Scores{Values: map[string]float64{"complexity": 1.0}}, BiasBalanced))
	require.Equal(t, TierBalanced, tierFromScores(Scores{Values: map[string]float64{"complexity": 1.5}}, BiasBalanced))
	require.Equal(t, TierQuality, tierFromScores(Scores{Values: map[string]float64{"complexity": 2.5}}, BiasBalanced))

	// A lower bias keeps easy prompts in the cheaper tier for longer.
	mid := Scores{Values: map[string]float64{"complexity": 1.4}} // 0.42
	require.Equal(t, TierBalanced, tierFromScores(mid, BiasBalanced))
	require.Equal(t, TierEco, tierFromScores(mid, BiasCost))
}

func TestClampTier(t *testing.T) {
	require.Equal(t, TierBalanced, clampTier(TierQuality, TierEco, TierBalanced))
	require.Equal(t, TierBalanced, clampTier(TierEco, TierBalanced, TierQuality))
	require.Equal(t, TierQuality, clampTier(TierQuality, TierEco, TierQuality))
	// Invalid bounds leave the tier alone.
	require.Equal(t, TierQuality, clampTier(TierQuality, TierQuality, TierEco))
	require.Equal(t, TierQuality, clampTier(TierQuality, "ultra", TierEco))
}

func TestProfileTierRange(t *testing.T) {
	min, max := profileTierRange(Profile{MinTier: TierBalanced, MaxTier: TierQuality})
	require.Equal(t, 1, min)
	require.Equal(t, 2, max)
	min, max = profileTierRange(Profile{})
	require.Equal(t, 0, min)
	require.Equal(t, 2, max)
}

func TestEffectiveBias(t *testing.T) {
	cfg := DefaultConfig()
	require.Equal(t, BiasBalanced, effectiveBias(Profile{}, cfg))
	require.Equal(t, BiasCost, effectiveBias(Profile{Bias: BiasCost}, cfg))
	cfg.Bias = BiasQuality
	require.Equal(t, BiasQuality, effectiveBias(Profile{}, cfg))
	require.Equal(t, BiasCost, effectiveBias(Profile{Bias: BiasCost}, cfg), "profile bias wins")
	require.Equal(t, BiasCost, effectiveBias(Profile{Bias: "COST"}, cfg), "case-insensitive input is canonicalized")
}

func TestCanonicalizeConfig(t *testing.T) {
	c := DefaultConfig()
	c.Mode = "SHADOW"
	c.Bias = "COST"
	c.ToolFloor = "QUALITY"
	c.TierPools = map[Tier][]string{"ECO": {"m"}}
	c.Profiles[0].RoutingMode = "DYNAMIC"
	c.Profiles[0].MinTier = "ECO"
	c.Profiles[0].MaxTier = "QUALITY"
	c.Profiles[0].Bias = "COST"
	c.Profiles[0].TierOverrides = map[Tier][]string{"BALANCED": {"m"}}

	c = canonicalizeConfig(c)
	require.Equal(t, ModeShadow, c.Mode)
	require.Equal(t, BiasCost, c.Bias)
	require.Equal(t, TierQuality, c.ToolFloor)
	require.Equal(t, []string{"m"}, c.TierPools[TierEco])
	require.Equal(t, RoutingModeDynamic, c.Profiles[0].RoutingMode)
	require.Equal(t, TierEco, c.Profiles[0].MinTier)
	require.Equal(t, TierQuality, c.Profiles[0].MaxTier)
	require.Equal(t, BiasCost, c.Profiles[0].Bias)
	require.Equal(t, []string{"m"}, c.Profiles[0].TierOverrides[TierBalanced])
}

func TestCanonicalizeConfigTrimsProfileNames(t *testing.T) {
	c := testConfig()
	c.Profiles[0].ModelName = " auto "
	c.Profiles[0].ID = " auto "
	c.Profiles[1].ModelName = " auto:eco "
	c = canonicalizeConfig(c)
	require.Equal(t, "auto", c.Profiles[0].ModelName)
	require.Equal(t, "auto", c.Profiles[0].ID)
	require.Equal(t, "auto:eco", c.Profiles[1].ModelName)
	require.True(t, c.HasEnabledProfile("auto"))
	require.True(t, c.HasEnabledProfile("auto:eco"))
	require.NoError(t, c.Validate())

	// The router sees the trimmed name too.
	r := New(c, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.NoError(t, err)
	require.Equal(t, "auto:eco", dec.Profile)
}

func TestGeneration(t *testing.T) {
	base := DefaultConfig()
	gen := base.Generation()
	require.Len(t, gen, 12)
	require.Equal(t, gen, DefaultConfig().Generation(), "generation must be stable")

	// Cosmetic changes do not change the generation.
	cosmetic := DefaultConfig()
	cosmetic.Profiles[0].Label = "另一种标签"
	cosmetic.Profiles[0].Description = "changed"
	require.Equal(t, gen, cosmetic.Generation())

	// Serving mode and the shadow fallback do not change it either.
	mode := DefaultConfig()
	mode.Mode = ModeShadow
	mode.ShadowFallbackModel = "gpt-4o-mini"
	require.Equal(t, gen, mode.Generation())

	// Neither does the infrastructure layer: a new decision-service address,
	// a longer timeout or a different breaker must not drop live sessions.
	infra := DefaultConfig()
	infra.DecisionServiceURL = "http://other:8000"
	infra.DecisionPath = "/v2/classify"
	infra.DecisionTimeout = 900 * time.Millisecond
	infra.Breaker = BreakerConfig{Failures: 9, OpenFor: time.Minute, HalfOpenMax: 3}
	infra.Session.TTL = time.Hour
	infra.Session.MinDwell = 5 * time.Minute
	infra.Escalation.Threshold = 7
	require.Equal(t, gen, infra.Generation())

	// Routing rule changes do.
	for name, mutate := range map[string]func(*Config){
		"tier pool":           func(c *Config) { c.TierPools = map[Tier][]string{TierEco: {"m1"}} },
		"bias":                func(c *Config) { c.Profiles[0].Bias = BiasCost },
		"max tier":            func(c *Config) { c.Profiles[0].MaxTier = TierBalanced },
		"enabled":             func(c *Config) { c.Profiles[3].Enabled = false },
		"override":            func(c *Config) { c.Profiles[0].TierOverrides = map[Tier][]string{TierEco: {"m2"}} },
		"tool floor":          func(c *Config) { c.ToolFloor = TierQuality },
		"tool error upgrade":  func(c *Config) { c.ToolErrorUpgrade = false },
		"allow tier fallback": func(c *Config) { c.AllowTierFallback = false },
		"fixed tier":          func(c *Config) { c.Profiles[1].FixedTier = TierQuality },
	} {
		c := DefaultConfig()
		mutate(&c)
		require.NotEqual(t, gen, c.Generation(), name)
	}
}

func TestParseRoutingModeAndBias(t *testing.T) {
	for in, want := range map[string]RoutingMode{"dynamic": RoutingModeDynamic, " FIXED ": RoutingModeFixed} {
		got, ok := ParseRoutingMode(in)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	_, ok := ParseRoutingMode("bogus")
	require.False(t, ok)

	for in, want := range map[string]BiasPreset{"cost": BiasCost, " Balanced ": BiasBalanced, "QUALITY": BiasQuality} {
		got, ok := ParseBiasPreset(in)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	_, ok = ParseBiasPreset("bogus")
	require.False(t, ok)
}

func TestConfigValidateShadowFallback(t *testing.T) {
	c := DefaultConfig()
	c.Mode = ModeShadow
	// Shadow mode no longer requires a configured fallback: the baseline tier
	// pools always provide one, so a shadow entry never answers 404.
	require.NoError(t, c.Validate())

	c.ShadowFallbackModel = "auto"
	require.ErrorContains(t, c.Validate(), "must not be an auto model")

	c.ShadowFallbackModel = "auto:eco"
	require.ErrorContains(t, c.Validate(), "must not be an auto model")

	c.ShadowFallbackModel = "gpt-4o-mini"
	require.NoError(t, c.Validate())

	// The multi-model list follows the same rule.
	c.ShadowFallbackModels = []string{"gpt-4o-mini", "auto:quality"}
	require.ErrorContains(t, c.Validate(), "shadow_fallback_models")
	c.ShadowFallbackModels = []string{"gpt-4o-mini", "claude-sonnet-4-5"}
	require.NoError(t, c.Validate())
}

func TestConfigValidateProfilesAndPools(t *testing.T) {
	c := DefaultConfig()
	c.Profiles = nil
	require.NoError(t, c.Validate())

	c = DefaultConfig()
	c.Profiles[0].Builtin = false
	require.ErrorContains(t, c.Validate(), "auto must be builtin")

	c = DefaultConfig()
	c.TierPools = map[Tier][]string{"ultra": {"x"}}
	require.ErrorContains(t, c.Validate(), "illegal tier pool key")

	c = DefaultConfig()
	c.Bias = "bogus"
	require.ErrorContains(t, c.Validate(), "illegal bias")

	c = DefaultConfig()
	c.ToolFloor = "ultra"
	require.ErrorContains(t, c.Validate(), "illegal tool floor")
}
