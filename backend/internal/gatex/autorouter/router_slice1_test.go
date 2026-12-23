//go:build unit

package autorouter

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestRouterSessionStoreUntouchedWhenDisabled: a profile that is neither sticky
// nor escalating keeps no session state at all, so the hot path performs zero
// store reads and zero store writes.
func TestRouterSessionStoreUntouchedWhenDisabled(t *testing.T) {
	cfg := profileConfig(Profile{Sticky: false, ToolErrorUpgrade: false})
	cfg.ToolErrorUpgrade = false
	store := newFakeStore()
	r := New(cfg, Deps{Store: store, Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
	for i := 0; i < 3; i++ {
		_, err := r.Decide(context.Background(), Input{
			RequestedModel: "auto:p", APIKeyID: 1,
			Signals: Signals{SessionHint: "s1", IsToolTurn: true, HasTools: true, ToolCount: 1},
		})
		require.NoError(t, err)
	}
	require.Zero(t, store.loads, "no store read")
	require.Zero(t, store.saves, "no store write")
}

func TestRouterAllowedGroupIDs(t *testing.T) {
	cfg := profileConfig(Profile{AllowedGroupIDs: []int64{7, 9}})
	r := New(cfg, Deps{})

	for _, gid := range []int64{7, 9} {
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", GroupID: gid, Signals: Signals{TotalChars: 10}})
		require.NoError(t, err, "group %d is allowed", gid)
		require.NotEmpty(t, dec.SelectedModel)
	}

	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", GroupID: 8, Signals: Signals{TotalChars: 10}})
	require.ErrorIs(t, err, ErrNoCandidate)
	require.Equal(t, "group_forbidden", dec.Path)
	require.Equal(t, "group_not_allowed", dec.Reason)
	require.Empty(t, dec.SelectedModel)
}

func TestRouterCanaryGroupSkipsShadow(t *testing.T) {
	cfg := profileConfig(Profile{Mode: ModeShadow, ShadowFallbackModels: []string{"fb-1"}, CanaryGroupIDs: []int64{7}})
	cfg.Mode = ModeActive
	r := New(cfg, Deps{Classifier: &fakeClassifier{scores: scoresFor(TierQuality)}})

	canary, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", GroupID: 7, APIKeyID: 1, Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.False(t, canary.Shadow, "a canary group takes the formal path")
	require.Equal(t, "qual-1", canary.SelectedModel)

	other, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", GroupID: 8, APIKeyID: 1, Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.True(t, other.Shadow, "every other group keeps observing")
	require.Equal(t, "fb-1", other.SelectedModel)

	target, ok := r.ShadowTarget(context.Background(), "auto:p", 7)
	require.False(t, ok, "a canary group has no shadow target")
	require.Empty(t, target)
	target, ok = r.ShadowTarget(context.Background(), "auto:p", 8)
	require.True(t, ok)
	require.Equal(t, "fb-1", target)
}

func TestDecisionFallbackModels(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"eco-1", "eco-2", "eco-3"},
		TierBalanced: {"bal-1", "bal-2"},
		TierQuality:  {"qual-1", "qual-2"},
	}
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, []string{"eco-2", "eco-3", "bal-1", "bal-2", "qual-1", "qual-2"}, dec.FallbackModels)
	require.NotNil(t, dec.FallbackModels)

	// At most 6 entries, and never the selected model.
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"eco-1", "eco-2", "eco-3", "eco-4"},
		TierBalanced: {"bal-1", "bal-2", "bal-3"},
		TierQuality:  {"qual-1", "qual-2", "qual-3"},
	}
	r = New(cfg, Deps{})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Len(t, dec.FallbackModels, maxFallbackModels)
	require.NotContains(t, dec.FallbackModels, dec.SelectedModel)

	// An empty pool set still yields a non-nil slice (JSON never sees null).
	r = New(Config{Mode: ModeActive, TierPools: map[Tier][]string{TierEco: {"only"}}}, Deps{})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.NotNil(t, dec.FallbackModels)
	require.Empty(t, dec.FallbackModels)
}

func TestDecisionFallbackModelsSkipDeniedAndShadowTarget(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModels = []string{"bal-2"}
	allow := &fakeAllowlist{denied: map[string]bool{"eco-2": true}}
	r := New(cfg, Deps{Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "bal-2", dec.SelectedModel, "the shadow target is served")
	require.NotContains(t, dec.FallbackModels, "eco-2", "denied models are not failover candidates")
	require.NotContains(t, dec.FallbackModels, "bal-2", "the served model is not its own failover")
	require.Contains(t, dec.FallbackModels, "qual-1")
}

func TestRouterShadowFallbackListOrder(t *testing.T) {
	cfg := profileConfig(Profile{Mode: ModeShadow, ShadowFallbackModels: []string{"p-1", "p-2"}})
	cfg.Mode = ModeActive
	cfg.ShadowFallbackModel = "global-legacy"
	cfg.ShadowFallbackModels = []string{"global-1"}
	profile := cfg.Profiles[len(cfg.Profiles)-1]
	require.Equal(t, []string{"p-1", "p-2", "global-1", "global-legacy"}, EffectiveShadowFallbacks(cfg, profile))

	// The first allowed entry wins; an unavailable one rolls over.
	denyFirst := &fakeAllowlist{denied: map[string]bool{"p-1": true}}
	r := New(cfg, Deps{Allowlist: denyFirst})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "p-2", dec.SelectedModel)

	r = New(cfg, Deps{})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "p-1", dec.SelectedModel)
}

// TestRouterShadowFixedProfileNever404: a shadow entry with an empty pool for
// its fixed tier still serves a fallback instead of failing the request.
func TestRouterShadowFixedProfileNever404(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.TierPools[TierQuality] = nil
	cfg.Profiles = append(DefaultProfiles(), Profile{
		ID: "p", ModelName: "auto:p", Enabled: true, RoutingMode: RoutingModeFixed, FixedTier: TierQuality,
	})
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.NotEmpty(t, dec.SelectedModel)
	require.NotEqual(t, "auto:p", dec.SelectedModel)
}

// TestRouterShadowBaselinePoolStartsAtQuality: with no configured fallback the
// baseline pool is tried from quality down to eco.
func TestRouterShadowBaselinePoolStartsAtQuality(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
	require.Equal(t, "qual-1", dec.SelectedModel)
}

// TestRouterShadowExplicitFallbackEqualsCandidate: an explicit fallback that
// equals the formal candidate is still the configured target; it must not drift
// to a more expensive tier.
func TestRouterShadowExplicitFallbackEqualsCandidate(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModels = []string{"gpt-4o"}
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"eco-1"},
		TierBalanced: {"gpt-4o"},
		TierQuality:  {"claude-opus-4-1"},
	}
	r := New(cfg, Deps{Classifier: &fakeClassifier{scores: scoresFor(TierBalanced)}})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "gpt-4o", dec.ShadowCandidate, "the formal candidate is the balanced model")
	require.Equal(t, "gpt-4o", dec.SelectedModel, "the explicit fallback wins even when it equals the candidate")
}

// TestRouterShadowRestrictedGroupSingleModel: a caller allowed only one model
// must still be served in shadow mode instead of getting a 404.
func TestRouterShadowRestrictedGroupSingleModel(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"gpt-4o"},
		TierBalanced: {"bal-1"},
		TierQuality:  {"qual-1"},
	}
	allow := &fakeAllowlist{denied: map[string]bool{"bal-1": true, "qual-1": true}}
	r := New(cfg, Deps{Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err, "a restricted caller with one allowed model must not get a 404")
	require.True(t, dec.Shadow)
	require.Equal(t, "gpt-4o", dec.ShadowCandidate)
	require.Equal(t, "gpt-4o", dec.SelectedModel)
}

// TestRouterEscalationCooldownStarts: the escalation writes both the dwell
// deadline and the bounded cooldown counter.
func TestRouterEscalationCooldownStarts(t *testing.T) {
	cfg := testConfig()
	cfg.Escalation.CooldownTurns = 4
	store := newFakeStore()
	sig := Signals{SessionHint: "s1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	key := keyFor(cfg, 1, sig, false)
	r := New(cfg, Deps{Store: store, Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now})
		require.NoError(t, err)
	}
	st := store.states[key]
	require.Equal(t, TierQuality, st.Tier)
	require.Equal(t, 4, st.EscalatedTurnsLeft)
	require.Equal(t, now.Add(cfg.Session.MinDwell), st.MinDwellUntil)
}

type fakePreferencerAllowlist struct {
	denied    map[string]bool
	penalized map[string]bool
}

func (f *fakePreferencerAllowlist) Allows(_ context.Context, code string) bool {
	return !f.denied[code]
}

func (f *fakePreferencerAllowlist) Penalized(_ context.Context, code string) bool {
	return f.penalized[code]
}

func TestFallbackModelsRespectCrossTierFlags(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"eco-1", "eco-2"},
		TierBalanced: {"bal-1"},
		TierQuality:  {"qual-1"},
	}

	// Fixed auto:eco with ExplicitTierFallback=false (default) stays within eco.
	cfg.ExplicitTierFallback = false
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, []string{"eco-2"}, dec.FallbackModels)

	// Fixed auto:eco with ExplicitTierFallback=true includes neighbouring tiers.
	cfg.ExplicitTierFallback = true
	r = New(cfg, Deps{})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto:eco", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, []string{"eco-2", "bal-1", "qual-1"}, dec.FallbackModels)

	// Dynamic auto with AllowTierFallback=false stays within chosen tier.
	cfg.AllowTierFallback = false
	r = New(cfg, Deps{})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, []string{"eco-2"}, dec.FallbackModels)
}

func TestShadowFallbackIsolationAndPenalizedPreference(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModels = []string{"fb-1", "fb-2"}
	cfg.TierPools = map[Tier][]string{
		TierEco:      {"eco-1", "eco-2"},
		TierBalanced: {"bal-1"},
		TierQuality:  {"qual-1"},
	}

	// Configured shadow fallbacks lead; formal eco-2 never leaks ahead of fb-2.
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
	require.Equal(t, "fb-1", dec.SelectedModel)
	require.GreaterOrEqual(t, len(dec.FallbackModels), 1)
	require.Equal(t, "fb-2", dec.FallbackModels[0])

	// Penalized fb-1 is soft-skipped behind healthy fb-2.
	allow := &fakePreferencerAllowlist{penalized: map[string]bool{"fb-1": true}}
	r = New(cfg, Deps{Allowlist: allow})
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "fb-2", dec.SelectedModel)
	require.Contains(t, dec.FallbackModels, "fb-1")
	target, ok := r.ShadowTarget(context.Background(), "auto", 1)
	require.True(t, ok)
	require.Equal(t, "fb-2", target)
}
