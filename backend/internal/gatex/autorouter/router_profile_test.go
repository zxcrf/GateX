//go:build unit

package autorouter

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// profileConfig is testConfig plus a dynamic profile with explicit bounds.
func profileConfig(p Profile) Config {
	c := testConfig()
	p.ModelName = "auto:p"
	if p.ID == "" {
		p.ID = "p"
	}
	p.Enabled = true
	p.RoutingMode = RoutingModeDynamic
	if p.MinTier == "" {
		p.MinTier = TierEco
	}
	if p.MaxTier == "" {
		p.MaxTier = TierQuality
	}
	c.Profiles = append(DefaultProfiles(), p)
	return c
}

func TestRouterUnknownProfileRejected(t *testing.T) {
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	for _, model := range []string{"auto:coding", "auto:", "auto:FOO", "auto:a/b"} {
		_, err := r.Decide(context.Background(), Input{RequestedModel: model, APIKeyID: 1})
		require.ErrorIs(t, err, ErrProfileUnavailable, model)
	}
	require.Equal(t, 0, clf.callCount())
	require.Equal(t, 0, store.loads)
	require.False(t, r.HasEnabledProfile("auto:coding"))
}

func TestRouterDisabledProfileRejected(t *testing.T) {
	cfg := testConfig()
	cfg.Profiles = append(DefaultProfiles(), Profile{
		ID: "coding", ModelName: "auto:coding", Enabled: false,
		RoutingMode: RoutingModeDynamic, Bias: BiasBalanced, MinTier: TierEco, MaxTier: TierQuality,
	})
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto:coding", APIKeyID: 1})
	require.ErrorIs(t, err, ErrProfileUnavailable)
	require.Equal(t, 0, clf.callCount())
	require.Equal(t, 0, store.loads)
	require.False(t, r.HasEnabledProfile("auto:coding"))
}

func TestRouterDisabledPresetRejected(t *testing.T) {
	cfg := testConfig()
	cfg.Profiles = DefaultProfiles()
	cfg.Profiles[1].Enabled = false // auto:eco
	r := New(cfg, Deps{})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.ErrorIs(t, err, ErrProfileUnavailable)
}

func TestRouterMaxTierClampBlocksEscalation(t *testing.T) {
	cfg := profileConfig(Profile{
		MaxTier: TierBalanced, Sticky: true, ToolErrorUpgrade: true,
		Bias: BiasBalanced,
	})
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	sig := Signals{SessionHint: "s1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// Three error turns escalate, but the cap keeps the session at balanced.
	for i := 0; i < 3; i++ {
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig, Now: now.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
		require.Equal(t, TierBalanced, dec.Tier, "turn %d", i)
		require.Equal(t, "bal-1", dec.SelectedModel)
	}
}

func TestRouterMaxTierClampBlocksToolFloor(t *testing.T) {
	cfg := profileConfig(Profile{MaxTier: TierEco, Bias: BiasQuality})
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto:p",
		Signals:        Signals{TotalChars: 100, HasTools: true, ToolCount: 3},
	})
	require.NoError(t, err)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-1", dec.SelectedModel)
}

func TestRouterMinTierClamp(t *testing.T) {
	cfg := profileConfig(Profile{MinTier: TierQuality, Bias: BiasCost})
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, "qual-1", dec.SelectedModel)
}

func TestRouterDynamicFallbackStaysInsideBounds(t *testing.T) {
	cfg := profileConfig(Profile{MinTier: TierBalanced, MaxTier: TierQuality, Bias: BiasCost})
	cfg.TierPools[TierQuality] = nil
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, TierBalanced, dec.Tier, "fallback goes down to the floor, never below it")
	require.Equal(t, "bal-1", dec.SelectedModel)
	require.Contains(t, dec.Reason, "tier_fallback:quality->balanced")
}

func TestRouterTierOverridesReplaceWholePool(t *testing.T) {
	cfg := profileConfig(Profile{
		Bias: BiasBalanced,
		TierOverrides: map[Tier][]string{
			TierEco: {"override-eco"},
			// An explicit empty slice reuses the global pool (see below).
			TierQuality: {},
		},
	})
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "override-eco", dec.SelectedModel, "a non-empty override replaces the whole global pool")

	// The global pool never leaks a model back in beside the override.
	require.NotContains(t, r.poolFor(cfg.Profiles[len(cfg.Profiles)-1], TierEco), "eco-2")

	// nil and empty entries both reuse the global pool.
	profile := cfg.Profiles[len(cfg.Profiles)-1]
	require.Equal(t, []string{"eco-1", "eco-2"}, r.poolFor(Profile{TierOverrides: map[Tier][]string{TierEco: nil}}, TierEco))
	require.Equal(t, []string{"qual-1", "qual-2"}, r.poolFor(profile, TierQuality))
}

func TestRouterTierOverrideIsolation(t *testing.T) {
	cfg := profileConfig(Profile{
		Bias:          BiasBalanced,
		TierOverrides: map[Tier][]string{TierEco: {"only-for-p"}},
	})
	r := New(cfg, Deps{})
	// "auto" keeps the global eco pool.
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	// The profile uses its own.
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "only-for-p", dec.SelectedModel)
}

func TestRouterBiasChangesTier(t *testing.T) {
	// The same prompt lands in a different tier per preset: a lower bias is
	// more willing to answer cheaply.
	for _, tt := range []struct {
		score float64
		bias  BiasPreset
		want  string
	}{
		{0.32, BiasCost, "eco-1"},
		{0.32, BiasBalanced, "eco-1"},
		{0.32, BiasQuality, "bal-1"},
		{0.42, BiasCost, "eco-1"},
		{0.42, BiasBalanced, "bal-1"},
		{0.42, BiasQuality, "bal-1"},
		{0.60, BiasCost, "bal-1"},
		{0.60, BiasBalanced, "bal-1"},
		{0.60, BiasQuality, "qual-1"},
		{0.72, BiasCost, "bal-1"},
		{0.72, BiasBalanced, "qual-1"},
		{0.72, BiasQuality, "qual-1"},
	} {
		cfg := profileConfig(Profile{Bias: tt.bias})
		r := New(cfg, Deps{Classifier: &fakeClassifier{scores: Scores{Values: map[string]float64{"complexity": tt.score / 0.30}}}})
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: Signals{TotalChars: 10}})
		require.NoError(t, err)
		require.Equal(t, tt.want, dec.SelectedModel, "score=%v bias=%s", tt.score, tt.bias)
	}
}

// TestRouterHeuristicBiasWithoutClassifier: the local heuristic shares the
// classifier's bias thresholds, so switching the preset changes the tier of
// the same prompt even when no decision service is configured.
func TestRouterHeuristicBiasWithoutClassifier(t *testing.T) {
	// 3000 total chars + 2000 user chars + 5 messages = 0.42.
	sig := Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5}
	for _, tt := range []struct {
		bias BiasPreset
		want string
	}{
		{BiasCost, "eco-1"},
		{BiasBalanced, "bal-1"},
		{BiasQuality, "bal-1"},
	} {
		cfg := profileConfig(Profile{Bias: tt.bias})
		r := New(cfg, Deps{})
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: sig})
		require.NoError(t, err)
		require.Equal(t, tt.want, dec.SelectedModel, "bias=%s", tt.bias)
	}
	// A harder prompt crosses the quality boundary only for the quality preset.
	hard := Signals{TotalChars: 3000, UserChars: 2000, MessageCount: 5, CodeBlocks: 1, HasDiff: true}
	for _, tt := range []struct {
		bias BiasPreset
		want string
	}{
		{BiasCost, "bal-1"},
		{BiasBalanced, "bal-1"},
		{BiasQuality, "qual-1"},
	} {
		cfg := profileConfig(Profile{Bias: tt.bias})
		r := New(cfg, Deps{})
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", Signals: hard})
		require.NoError(t, err)
		require.Equal(t, tt.want, dec.SelectedModel, "bias=%s", tt.bias)
	}
}

func TestRouterToolErrorUpgradeGates(t *testing.T) {
	sig := Signals{SessionHint: "s1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	run := func(t *testing.T, cfg Config) Decision {
		t.Helper()
		r := New(cfg, Deps{Store: newFakeStore(), Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
		var dec Decision
		var err error
		for i := 0; i < 3; i++ {
			dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
		}
		return dec
	}

	dec := run(t, profileConfig(Profile{Bias: BiasBalanced, ToolErrorUpgrade: true}))
	require.Equal(t, "escalated", dec.Path)
	require.Equal(t, TierQuality, dec.Tier)

	dec = run(t, profileConfig(Profile{Bias: BiasBalanced, ToolErrorUpgrade: false}))
	require.NotEqual(t, "escalated", dec.Path)
	require.Equal(t, TierBalanced, dec.Tier)

	cfg := profileConfig(Profile{Bias: BiasBalanced, ToolErrorUpgrade: true})
	cfg.ToolErrorUpgrade = false
	dec = run(t, cfg)
	require.NotEqual(t, "escalated", dec.Path)
	require.Equal(t, TierBalanced, dec.Tier)
}

func TestRouterStickyPerProfileAndGeneration(t *testing.T) {
	cfg := profileConfig(Profile{Bias: BiasBalanced, Sticky: true})
	store := newFakeStore()
	sig := Signals{SessionHint: "s1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}

	r := New(cfg, Deps{Store: store, Classifier: clf})
	first, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "qual-1", first.SelectedModel)

	// The next tool turn on the same profile is sticky.
	sticky, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "sticky", sticky.Path)

	// Another profile does not see that state.
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.NotEqual(t, "sticky", dec.Path, "sticky state is namespaced per profile")

	// A rule change produces a new generation: old sticky state is not reused.
	changed := profileConfig(Profile{Bias: BiasBalanced, Sticky: true})
	changed.ToolFloor = TierQuality
	require.NotEqual(t, r.Generation(), changed.Generation())
	r2 := New(changed, Deps{Store: store, Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
	dec, err = r2.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.NotEqual(t, "sticky", dec.Path, "a new generation must not reuse sticky state")
}

func TestRouterStickyDisabled(t *testing.T) {
	cfg := profileConfig(Profile{Bias: BiasBalanced, Sticky: false})
	store := newFakeStore()
	sig := Signals{SessionHint: "s1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	r := New(cfg, Deps{Store: store, Classifier: &fakeClassifier{scores: scoresFor(TierQuality)}})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:p", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.NotEqual(t, "sticky", dec.Path)
}

func TestRouterFixedProfile(t *testing.T) {
	cfg := testConfig()
	cfg.Profiles = append(DefaultProfiles(), Profile{
		ID: "coding", ModelName: "auto:coding", Enabled: true, RoutingMode: RoutingModeFixed, FixedTier: TierQuality,
	})
	r := New(cfg, Deps{Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:coding", Signals: Signals{TotalChars: 10}})
	require.NoError(t, err)
	require.Equal(t, "qual-1", dec.SelectedModel)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, "fixed_profile", dec.Path)
	require.Equal(t, "auto:coding", dec.Profile)

	// The legacy names keep the Phase 1 path.
	legacy, err := r.Decide(context.Background(), Input{RequestedModel: "auto:quality"})
	require.NoError(t, err)
	require.Equal(t, "explicit_tier", legacy.Path)
	require.Equal(t, "auto:quality", legacy.Profile)
}

func TestRouterFixedProfileIgnoresBounds(t *testing.T) {
	// A fixed profile never validates min/max against fixed_tier.
	cfg := testConfig()
	cfg.Profiles = append(DefaultProfiles(), Profile{
		ID: "c", ModelName: "auto:c", Enabled: true, RoutingMode: RoutingModeFixed, FixedTier: TierQuality,
		MinTier: TierEco, MaxTier: TierEco,
	})
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:c"})
	require.NoError(t, err)
	require.Equal(t, TierQuality, dec.Tier)
}

func TestRouterFixedProfileEmptyPoolStrict(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierQuality] = nil
	cfg.AllowTierFallback = true // the dynamic fallback flag must not apply
	cfg.Profiles = append(DefaultProfiles(), Profile{
		ID: "c", ModelName: "auto:c", Enabled: true, RoutingMode: RoutingModeFixed, FixedTier: TierQuality,
	})
	r := New(cfg, Deps{})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto:c"})
	require.ErrorIs(t, err, ErrNoCandidate, "fixed profiles never cross tiers unless explicit_tier_fallback is on")

	cfg.ExplicitTierFallback = true
	r = New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:c"})
	require.NoError(t, err)
	require.Equal(t, TierBalanced, dec.Tier)
}

// TestRouterHotSwapRace exercises the documented hot-replacement contract: the
// installed router is swapped while requests are being served. It must be
// clean under -race and never return a model outside the active pools.
func TestRouterHotSwapRace(t *testing.T) {
	var installed atomic.Pointer[Router]
	cfgA := testConfig()
	cfgB := testConfig()
	cfgB.TierPools = map[Tier][]string{
		TierEco:      {"a-eco"},
		TierBalanced: {"a-bal"},
		TierQuality:  {"a-qual"},
	}
	installed.Store(New(cfgA, Deps{Store: newFakeStore()}))

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				installed.Store(New(cfgB, Deps{Store: newFakeStore()}))
			} else {
				installed.Store(New(cfgA, Deps{Store: newFakeStore()}))
			}
		}
	}()
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				r := installed.Load()
				dec, err := r.Decide(context.Background(), Input{
					RequestedModel: "auto", APIKeyID: id, Signals: Signals{SessionHint: "s", TotalChars: 10},
				})
				require.NoError(t, err)
				require.NotEmpty(t, dec.SelectedModel)
				require.True(t, r.HasEnabledProfile("auto"))
			}
		}(int64(g))
	}
	time.Sleep(20 * time.Millisecond)
	close(stop)
	wg.Wait()
}
