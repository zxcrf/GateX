//go:build unit

package autorouter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEffectiveProfileMode(t *testing.T) {
	cases := []struct {
		name    string
		force   bool
		global  Mode
		profile Mode
		want    Mode
	}{
		{"force_off wins over active profile", true, ModeActive, ModeActive, ModeOff},
		{"force_off wins over shadow profile", true, ModeShadow, ModeShadow, ModeOff},
		{"global off wins over active profile", false, ModeOff, ModeActive, ModeOff},
		{"global off wins over shadow profile", false, ModeOff, ModeShadow, ModeOff},
		{"global shadow, profile follows", false, ModeShadow, "", ModeShadow},
		{"global shadow, profile shadow", false, ModeShadow, ModeShadow, ModeShadow},
		{"global shadow, profile active", false, ModeShadow, ModeActive, ModeActive},
		{"global active, profile follows", false, ModeActive, "", ModeActive},
		{"global active, profile active", false, ModeActive, ModeActive, ModeActive},
		{"global active, profile shadow", false, ModeActive, ModeShadow, ModeShadow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			cfg.ForceOff = tc.force
			cfg.Mode = tc.global
			require.Equal(t, tc.want, EffectiveProfileMode(cfg, Profile{Mode: tc.profile}))
		})
	}
}

func TestEffectiveShadowFallback(t *testing.T) {
	cfg := testConfig()
	cfg.ShadowFallbackModel = "global-fb"
	require.Equal(t, "global-fb", EffectiveShadowFallback(cfg, Profile{}))
	require.Equal(t, "profile-fb", EffectiveShadowFallback(cfg, Profile{ShadowFallbackModel: "profile-fb"}))
	require.Equal(t, "global-fb", EffectiveShadowFallback(cfg, Profile{ShadowFallbackModel: "  "}))
}

// profileWithMode builds a config with a dynamic auto:p profile carrying mode
// and fallback, over the active test config.
func profileWithMode(mode Mode, fallback string) Config {
	cfg := profileConfig(Profile{Mode: mode, ShadowFallbackModel: fallback})
	cfg.Mode = ModeActive
	return cfg
}

func TestRouterProfileShadowOwnFallback(t *testing.T) {
	cfg := profileWithMode(ModeShadow, "bal-2")
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "bal-2", dec.SelectedModel, "the profile's own fallback wins")
	require.Equal(t, "qual-1", dec.ShadowCandidate)
	require.Equal(t, "shadow", dec.Path)
	require.Equal(t, "classifier", dec.Reason)
	require.Equal(t, TierQuality, dec.Tier)
}

func TestRouterProfileShadowReusesGlobalFallback(t *testing.T) {
	cfg := profileWithMode(ModeShadow, "")
	cfg.ShadowFallbackModel = "bal-1"
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "bal-1", dec.SelectedModel)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
}

func TestRouterProfileActiveUnderGlobalShadow(t *testing.T) {
	cfg := profileWithMode(ModeActive, "")
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.False(t, dec.Shadow, "an active profile is served even while the global mode is shadow")
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, "heuristic", dec.Path)
}

func TestRouterProfileShadowUnderGlobalActive(t *testing.T) {
	cfg := profileWithMode(ModeShadow, "bal-2")
	cfg.Mode = ModeActive
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
}

func TestRouterGlobalOffOverridesProfileActive(t *testing.T) {
	cfg := profileWithMode(ModeActive, "")
	cfg.Mode = ModeOff
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p"})
	require.NoError(t, err)
	require.Equal(t, "passthrough", dec.Path)
	require.Equal(t, "mode_off", dec.Reason)
	require.Equal(t, "auto:p", dec.SelectedModel)
}

func TestRouterForceOffOverridesProfileActive(t *testing.T) {
	cfg := profileWithMode(ModeActive, "")
	cfg.ForceOff = true
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p"})
	require.NoError(t, err)
	require.Equal(t, "passthrough", dec.Path)
	require.Equal(t, "mode_off", dec.Reason)
}

func TestValidateProfileMode(t *testing.T) {
	base := func(p Profile) Config {
		cfg := testConfig()
		cfg.Profiles = append(DefaultProfiles(), p)
		return cfg
	}
	profile := func(mode Mode, fallback string, enabled bool) Profile {
		return Profile{
			ID: "coding", ModelName: "auto:coding", Enabled: enabled,
			RoutingMode: RoutingModeDynamic, Bias: BiasBalanced,
			MinTier: TierEco, MaxTier: TierQuality,
			Mode: mode, ShadowFallbackModel: fallback,
		}
	}

	require.NoError(t, base(profile("", "", true)).Validate(), "empty mode follows the global mode")
	require.NoError(t, base(profile(ModeActive, "", true)).Validate())
	require.NoError(t, base(profile(ModeShadow, "gpt-4o", true)).Validate(), "own fallback")

	// A shadow profile without its own fallback is accepted: the baseline tier
	// pools are the last resort, so the router never answers 404 for it.
	cfg := base(profile(ModeShadow, "", true))
	require.NoError(t, cfg.Validate())

	// A disabled shadow profile needs no fallback either.
	require.NoError(t, base(profile(ModeShadow, "", false)).Validate())

	// "off" is not a profile mode.
	require.ErrorContains(t, base(profile(ModeOff, "gpt-4o", true)).Validate(), "illegal mode")

	// Neither the profile's nor the global fallback may be an auto model.
	require.ErrorContains(t, base(profile(ModeShadow, "auto:eco", true)).Validate(), "must not be an auto model")
	cfg = base(profile(ModeShadow, "", true))
	cfg.ShadowFallbackModel = "auto:eco"
	require.ErrorContains(t, cfg.Validate(), "must not be an auto model")

	// A global fallback is still used first when present.
	cfg = base(profile(ModeShadow, "", true))
	cfg.ShadowFallbackModel = "gpt-4o"
	require.NoError(t, cfg.Validate())
	require.Equal(t, "gpt-4o", EffectiveShadowFallback(cfg, cfg.Profiles[len(cfg.Profiles)-1]))

	// The profile's own list comes before every global setting.
	cfg = base(profile(ModeShadow, "", true))
	cfg.ShadowFallbackModel = "gpt-4o"
	cfg.Profiles[len(cfg.Profiles)-1].ShadowFallbackModels = []string{"fb-1", "fb-2"}
	require.Equal(t, []string{"fb-1", "fb-2", "gpt-4o"}, EffectiveShadowFallbacks(cfg, cfg.Profiles[len(cfg.Profiles)-1]))
}
