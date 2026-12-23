//go:build unit

package autorouter

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type fakeStore struct {
	mu        sync.Mutex
	states    map[string]State
	loads     int
	saves     int
	savedKeys []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{states: map[string]State{}}
}

func (s *fakeStore) Load(ctx context.Context, key string) (State, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loads++
	st, ok := s.states[key]
	return st, ok
}

func (s *fakeStore) Save(ctx context.Context, key string, st State, ttl time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	s.savedKeys = append(s.savedKeys, key)
	s.states[key] = st
}

type fakeClassifier struct {
	mu     sync.Mutex
	calls  int
	scores Scores
	err    error
	block  bool
}

func (c *fakeClassifier) Classify(ctx context.Context, text string) (Scores, error) {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	if c.block {
		<-ctx.Done()
		return Scores{}, ctx.Err()
	}
	if c.err != nil {
		return Scores{}, c.err
	}
	return c.scores, nil
}

func (c *fakeClassifier) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type fakeAllowlist struct {
	mu     sync.Mutex
	denied map[string]bool
	calls  int
}

func (a *fakeAllowlist) Allows(ctx context.Context, code string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	return !a.denied[code]
}

func testConfig() Config {
	c := DefaultConfig()
	c.Mode = ModeActive
	c.TierPools = map[Tier][]string{
		TierEco:      {"eco-1", "eco-2"},
		TierBalanced: {"bal-1", "bal-2"},
		TierQuality:  {"qual-1", "qual-2"},
	}
	return c
}

// keyFor is the session key a router built from cfg writes for the "auto"
// profile.
func keyFor(cfg Config, apiKeyID int64, sig Signals, shadow bool) string {
	return SessionKey(apiKeyID, sig, shadow, "auto", cfg.Generation())
}

func scoresFor(tier Tier) Scores {
	switch tier {
	case TierEco:
		return Scores{Values: map[string]float64{"complexity": 0.1, "reasoning": 0.1}}
	case TierBalanced:
		return Scores{Values: map[string]float64{"complexity": 0.7, "reasoning": 0.7}}
	case TierQuality:
		return Scores{Values: map[string]float64{
			"complexity":           0.9,
			"reasoning":            0.9,
			"constraints":          0.8,
			"domain_knowledge":     0.8,
			"contextual_knowledge": 0.8,
			"task_code_generation": 0.8,
		}}
	}
	return Scores{}
}

func TestRouterExplicitTier(t *testing.T) {
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "explicit_tier", dec.Path)
	require.Equal(t, 0, clf.callCount())
	require.Equal(t, 0, store.loads)
	require.Equal(t, 0, store.saves)
}

func TestRouterExplicitTierEmptyNoFallback(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierEco] = nil
	r := New(cfg, Deps{})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.ErrorIs(t, err, ErrNoCandidate)
}

func TestRouterExplicitTierFallback(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierEco] = nil
	cfg.ExplicitTierFallback = true
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.NoError(t, err)
	require.Equal(t, "bal-1", dec.SelectedModel)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, "explicit_tier", dec.Path)
	require.Contains(t, dec.Reason, "tier_fallback:eco->balanced")
}

func TestRouterExplicitTierFallbackPrefersCheaper(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierQuality] = nil
	cfg.ExplicitTierFallback = true
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:quality"})
	require.NoError(t, err)
	require.Equal(t, "bal-1", dec.SelectedModel)
	require.Equal(t, TierBalanced, dec.Tier)
}

func TestRouterExplicitTierAllowlist(t *testing.T) {
	allow := &fakeAllowlist{denied: map[string]bool{"eco-1": true}}
	r := New(testConfig(), Deps{Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.NoError(t, err)
	require.Equal(t, "eco-2", dec.SelectedModel)
}

func TestRouterDynamicClassifier(t *testing.T) {
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	sig := Signals{TotalChars: 100}
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 7, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "qual-1", dec.SelectedModel)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, "classifier", dec.Path)
	require.Empty(t, dec.DegradedReason)
	require.Equal(t, 1, clf.callCount())
	require.Equal(t, 1, store.loads)
	require.Equal(t, 1, store.saves)
	require.NotNil(t, dec.Scores)
	require.Equal(t, "auto", dec.Profile)

	cfg := testConfig()
	key := keyFor(cfg, 7, sig, false)
	st, ok := store.states[key]
	require.True(t, ok)
	require.Equal(t, "qual-1", st.ModelCode)
	require.Equal(t, TierQuality, st.Tier)
}

func TestRouterClassifierTimeout(t *testing.T) {
	cfg := testConfig()
	cfg.DecisionTimeout = 20 * time.Millisecond
	clf := &fakeClassifier{block: true}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "heuristic", dec.Path)
	require.Equal(t, "classifier_timeout", dec.DegradedReason)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-1", dec.SelectedModel)
}

func TestRouterClassifierError(t *testing.T) {
	clf := &fakeClassifier{err: errors.New("boom")}
	r := New(testConfig(), Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "heuristic", dec.Path)
	require.Equal(t, "classifier_error", dec.DegradedReason)
}

func TestRouterCircuitOpen(t *testing.T) {
	cfg := testConfig()
	cfg.Breaker.Failures = 2
	cfg.Breaker.OpenFor = 10 * time.Second
	clf := &fakeClassifier{err: errors.New("boom")}
	r := New(cfg, Deps{Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}, Now: now})
		require.NoError(t, err)
		require.Equal(t, "classifier_error", dec.DegradedReason)
	}
	require.Equal(t, 2, clf.callCount())

	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}, Now: now})
	require.NoError(t, err)
	require.Equal(t, "heuristic", dec.Path)
	require.Equal(t, "circuit_open", dec.DegradedReason)
	require.Equal(t, 2, clf.callCount(), "classifier not called while open")

	// After OpenFor, a half-open probe is allowed.
	_, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}, Now: now.Add(10 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, 3, clf.callCount())
}

func TestRouterTimeoutOpensBreaker(t *testing.T) {
	cfg := testConfig()
	cfg.DecisionTimeout = 10 * time.Millisecond
	cfg.Breaker.Failures = 2
	clf := &fakeClassifier{block: true}
	r := New(cfg, Deps{Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 2; i++ {
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}, Now: now})
		require.NoError(t, err)
		require.Equal(t, "classifier_timeout", dec.DegradedReason)
	}
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}, Now: now})
	require.NoError(t, err)
	require.Equal(t, "circuit_open", dec.DegradedReason)
	require.Equal(t, 2, clf.callCount())
}

func TestRouterToolFloor(t *testing.T) {
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto",
		Signals:        Signals{TotalChars: 100, UserChars: 120, HasTools: true, ToolCount: 1},
	})
	require.NoError(t, err)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, "bal-1", dec.SelectedModel)
	require.Equal(t, "classifier", dec.Path)
}

// A request that only carries tool definitions while the user says hello must
// not be lifted to the tool floor: the local score keeps it in eco.
func TestRouterToolFloorSkipsShortChatWithTools(t *testing.T) {
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto",
		Signals:        Signals{TotalChars: 2, UserChars: 2, HasTools: true, ToolCount: 20},
	})
	require.NoError(t, err)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-1", dec.SelectedModel)
}

func TestRouterSticky(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	store.states[key] = State{ModelCode: "bal-2", Tier: TierBalanced, ToolErrorStreak: 2}
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "sticky", dec.Path)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, 0, clf.callCount())
	require.Equal(t, 1, store.saves)
	require.Equal(t, 0, store.states[key].ToolErrorStreak, "sticky turn resets the streak")
}

func TestRouterStickyRevalidationFailure(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	store.states[key] = State{ModelCode: "bal-1", Tier: TierBalanced}
	allow := &fakeAllowlist{denied: map[string]bool{"bal-1": true}}
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf, Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "sticky", dec.Path)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, 0, clf.callCount())
	st := store.states[key]
	require.Equal(t, "bal-2", st.ModelCode)
	require.Equal(t, TierBalanced, st.Tier)
}

func TestRouterStickyRevalidationFallback(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	cfg.TierPools[TierBalanced] = nil
	key := keyFor(cfg, 1, sig, false)
	store.states[key] = State{ModelCode: "bal-1", Tier: TierBalanced}
	allow := &fakeAllowlist{denied: map[string]bool{"bal-1": true}}
	r := New(cfg, Deps{Store: store, Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "sticky", dec.Path)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, TierEco, dec.Tier)
	require.Contains(t, dec.Reason, "sticky_reselect:tier_fallback:balanced->eco")
}

func TestRouterMultiErrorSingleTurn(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now})
	require.NoError(t, err)
	require.Equal(t, "classifier", dec.Path)
	require.Equal(t, 1, store.states[key].ToolErrorStreak, "one increment per turn")
}

func TestRouterEscalation(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now})
	require.NoError(t, err)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, 1, store.states[key].ToolErrorStreak)

	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now.Add(time.Second)})
	require.NoError(t, err)
	require.Equal(t, TierBalanced, dec.Tier)
	require.Equal(t, 2, store.states[key].ToolErrorStreak)

	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now.Add(2 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, "escalated", dec.Path)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, "qual-1", dec.SelectedModel)
	st := store.states[key]
	require.Equal(t, 0, st.ToolErrorStreak)
	require.Equal(t, TierQuality, st.Tier)
	require.Equal(t, now.Add(2*time.Second).Add(60*time.Second), st.MinDwellUntil)
}

// TestRouterNoPermanentTierLock: a stored tier only holds the session while a
// tool-error cooldown is running. Without one, the tier follows this turn's
// difficulty again, so a simple follow-up is served cheaply.
func TestRouterNoPermanentTierLock(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1"}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	store.states[key] = State{ModelCode: "qual-1", Tier: TierQuality}
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, "classifier", dec.Path)
}

// TestRouterCooldownIsBounded: the escalated tier survives the cooldown window
// and then falls back to this turn's own difficulty even during an agent loop
// of tool turns (no permanent lock, no leaky counter).
func TestRouterCooldownIsBounded(t *testing.T) {
	store := newFakeStore()
	errSig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	okSig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	plain := Signals{SessionHint: "sess-1", UserChars: 10, TotalChars: 10}
	cfg := testConfig()
	cfg.Session.MinDwell = 0
	cfg.Escalation.CooldownTurns = 2
	key := keyFor(cfg, 1, errSig, false)
	r := New(cfg, Deps{Store: store, Classifier: &fakeClassifier{scores: scoresFor(TierEco)}})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
		if i < 2 {
			require.Equal(t, TierBalanced, dec.Tier, "turn %d", i)
		} else {
			require.Equal(t, TierQuality, dec.Tier, "turn %d escalates", i)
		}
	}
	st := store.states[key]
	require.Equal(t, TierQuality, st.Tier)
	require.Equal(t, 2, st.EscalatedTurnsLeft)

	// Cooldown turn 1 (a successful tool turn, hence sticky) keeps the tier.
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: okSig, Now: now.Add(4 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, 1, store.states[key].EscalatedTurnsLeft)

	// Cooldown turn 2 (a plain follow-up) still keeps the tier and consumes
	// the last cooldown turn.
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: plain, Now: now.Add(5 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, TierQuality, dec.Tier)
	require.Zero(t, store.states[key].EscalatedTurnsLeft)

	// The cooldown is over: the next simple follow-up drops to eco.
	dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: plain, Now: now.Add(6 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "eco-1", dec.SelectedModel)
}

func TestRouterMinDwell(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	for i := 0; i < 3; i++ {
		_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
	}
	require.Equal(t, TierQuality, store.states[key].Tier)

	// Immediate re-escalation is suppressed by MinDwell.
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now.Add(10 * time.Second)})
	require.NoError(t, err)
	require.NotEqual(t, "escalated", dec.Path)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, 1, store.states[key].ToolErrorStreak)

	// After MinDwell, two more error turns reach the threshold and escalate.
	base := now.Add(2*time.Second + 60*time.Second)
	for i := 0; i < 2; i++ {
		dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: base.Add(time.Duration(i) * time.Second)})
		require.NoError(t, err)
	}
	require.Equal(t, "escalated", dec.Path)
	require.Equal(t, TierQuality, dec.Tier)
}

func TestRouterEscalationQualityStays(t *testing.T) {
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, sig, false)
	store.states[key] = State{ModelCode: "qual-1", Tier: TierQuality, ToolErrorStreak: 2}
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig, Now: now})
	require.NoError(t, err)
	require.Equal(t, "escalated", dec.Path)
	require.Equal(t, TierQuality, dec.Tier)
	require.Equal(t, "qual-1", dec.SelectedModel)
	require.Equal(t, 0, store.states[key].ToolErrorStreak)
}

func TestRouterToolErrorStreakReset(t *testing.T) {
	store := newFakeStore()
	errSig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasToolError: true, HasTools: true, ToolCount: 1}
	okSig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	cfg := testConfig()
	key := keyFor(cfg, 1, errSig, false)
	clf := &fakeClassifier{scores: scoresFor(TierEco)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now})
	require.NoError(t, err)
	require.Equal(t, 1, store.states[key].ToolErrorStreak)

	// A successful tool turn is sticky and resets the streak.
	_, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: okSig, Now: now.Add(time.Second)})
	require.NoError(t, err)
	require.Equal(t, 0, store.states[key].ToolErrorStreak)
}

func TestRouterStickyHoldsThroughSubThresholdToolErrors(t *testing.T) {
	userSig := Signals{SessionHint: "sess-1", UserChars: 100, TotalChars: 100, HasTools: true, ToolCount: 1}
	errSig := Signals{
		SessionHint:   "sess-1",
		IsToolTurn:    true,
		HasToolError:  true,
		HasStacktrace: true,
		HasTools:      true,
		ToolCount:     1,
		TotalChars:    12000,
	}
	okSig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	t.Run("heuristic balanced floor holds then escalates to quality", func(t *testing.T) {
		store := newFakeStore()
		cfg := testConfig()
		key := keyFor(cfg, 1, userSig, false)
		r := New(cfg, Deps{Store: store})

		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: userSig, Now: now})
		require.NoError(t, err)
		require.Equal(t, TierBalanced, dec.Tier)
		require.Equal(t, "bal-1", dec.SelectedModel)

		for i := 1; i <= 2; i++ {
			dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
			require.Equal(t, "sticky", dec.Path)
			require.Equal(t, TierBalanced, dec.Tier)
			require.Equal(t, "bal-1", dec.SelectedModel)
			require.Equal(t, i, store.states[key].ToolErrorStreak)
		}

		dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(3 * time.Second)})
		require.NoError(t, err)
		require.Equal(t, "escalated", dec.Path)
		require.Equal(t, TierQuality, dec.Tier)
		require.Equal(t, "qual-1", dec.SelectedModel)
		require.Equal(t, 0, store.states[key].ToolErrorStreak)
	})

	t.Run("heuristic eco floor steps up exactly one tier to balanced", func(t *testing.T) {
		store := newFakeStore()
		cfg := testConfig()
		cfg.ToolFloor = TierEco
		key := keyFor(cfg, 1, userSig, false)
		r := New(cfg, Deps{Store: store})

		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: userSig, Now: now})
		require.NoError(t, err)
		require.Equal(t, TierEco, dec.Tier)
		require.Equal(t, "eco-1", dec.SelectedModel)

		for i := 1; i <= 2; i++ {
			dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
			require.Equal(t, "sticky", dec.Path)
			require.Equal(t, TierEco, dec.Tier)
			require.Equal(t, "eco-1", dec.SelectedModel)
			require.Equal(t, i, store.states[key].ToolErrorStreak)
		}

		dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(3 * time.Second)})
		require.NoError(t, err)
		require.Equal(t, "escalated", dec.Path)
		require.Equal(t, TierBalanced, dec.Tier)
		require.Equal(t, "bal-1", dec.SelectedModel)
		require.Equal(t, 0, store.states[key].ToolErrorStreak)
	})

	t.Run("external classifier not re-called during tool errors or escalation", func(t *testing.T) {
		store := newFakeStore()
		cfg := testConfig()
		clf := &fakeClassifier{scores: scoresFor(TierEco)}
		r := New(cfg, Deps{Store: store, Classifier: clf})

		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: userSig, Now: now})
		require.NoError(t, err)
		require.Equal(t, TierBalanced, dec.Tier)
		require.Equal(t, 1, clf.callCount())

		for i := 1; i <= 2; i++ {
			dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
			require.Equal(t, "sticky", dec.Path)
			require.Equal(t, "bal-1", dec.SelectedModel)
			require.Equal(t, 1, clf.callCount())
		}

		dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(3 * time.Second)})
		require.NoError(t, err)
		require.Equal(t, "escalated", dec.Path)
		require.Equal(t, TierQuality, dec.Tier)
		require.Equal(t, "qual-1", dec.SelectedModel)
		require.Equal(t, 1, clf.callCount())
	})

	t.Run("clean tool turn resets streak mid-sequence", func(t *testing.T) {
		store := newFakeStore()
		cfg := testConfig()
		key := keyFor(cfg, 1, userSig, false)
		r := New(cfg, Deps{Store: store})

		_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: userSig, Now: now})
		require.NoError(t, err)

		for i := 1; i <= 2; i++ {
			dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
			require.Equal(t, "sticky", dec.Path)
			require.Equal(t, i, store.states[key].ToolErrorStreak)
		}

		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: okSig, Now: now.Add(3 * time.Second)})
		require.NoError(t, err)
		require.Equal(t, "sticky", dec.Path)
		require.Equal(t, 0, store.states[key].ToolErrorStreak)

		dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(4 * time.Second)})
		require.NoError(t, err)
		require.Equal(t, "sticky", dec.Path)
		require.Equal(t, "bal-1", dec.SelectedModel)
		require.Equal(t, 1, store.states[key].ToolErrorStreak)
	})

	t.Run("upgrade disabled keeps sticky on repeated tool errors", func(t *testing.T) {
		store := newFakeStore()
		cfg := testConfig()
		cfg.ToolErrorUpgrade = false
		r := New(cfg, Deps{Store: store})

		dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: userSig, Now: now})
		require.NoError(t, err)
		require.Equal(t, TierBalanced, dec.Tier)
		require.Equal(t, "bal-1", dec.SelectedModel)

		for i := 1; i <= 5; i++ {
			dec, err = r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: errSig, Now: now.Add(time.Duration(i) * time.Second)})
			require.NoError(t, err)
			require.Equal(t, "sticky", dec.Path)
			require.Equal(t, TierBalanced, dec.Tier)
			require.Equal(t, "bal-1", dec.SelectedModel)
		}
	})
}

func TestRouterShadow(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	sig := Signals{SessionHint: "sess-1", TotalChars: 100}
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, "qual-1", dec.ShadowCandidate)
	require.Equal(t, "shadow", dec.Path)
	require.Equal(t, "classifier", dec.Reason)
	require.Equal(t, TierQuality, dec.Tier)

	shadowKey := keyFor(cfg, 1, sig, true)
	require.Contains(t, store.states, shadowKey)
	require.NotContains(t, store.states, keyFor(cfg, 1, sig, false))
}

func TestRouterShadowSticky(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	store := newFakeStore()
	sig := Signals{SessionHint: "sess-1", IsToolTurn: true, HasTools: true, ToolCount: 1}
	shadowKey := keyFor(cfg, 1, sig, true)
	store.states[shadowKey] = State{ModelCode: "bal-1", Tier: TierBalanced}
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", APIKeyID: 1, Signals: sig})
	require.NoError(t, err)
	require.Equal(t, "shadow", dec.Path)
	require.Equal(t, "sticky", dec.Reason)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, "bal-1", dec.ShadowCandidate)
	require.Equal(t, 0, clf.callCount())
}

func TestRouterShadowExplicitTier(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto:eco"})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
	require.Equal(t, "shadow", dec.Path)
	require.Equal(t, "explicit_tier", dec.Reason)
	require.Equal(t, TierEco, dec.Tier)
}

func TestRouterShadowFallbackNotAllowed(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	allow := &fakeAllowlist{denied: map[string]bool{"bal-2": true}}
	r := New(cfg, Deps{Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err, "an unavailable fallback rolls over to the baseline pool")
	require.True(t, dec.Shadow)
	require.NotEqual(t, "bal-2", dec.SelectedModel)
	require.NotEmpty(t, dec.SelectedModel)
}

func TestRouterShadowFallbackNotInPoolIsAllowed(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "not-in-pool"
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "not-in-pool", dec.SelectedModel)
	require.Equal(t, "eco-1", dec.ShadowCandidate)
}

func TestRouterShadowFallbackEmpty(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	r := New(cfg, Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err, "no configured fallback: the baseline pool answers, never a 404")
	require.True(t, dec.Shadow)
	require.Equal(t, "qual-1", dec.SelectedModel, "the baseline pool starts at quality")
	require.Equal(t, "eco-1", dec.ShadowCandidate)
}

// TestRouterShadowNever404: as long as the caller has one allowed model in any
// of the three tiers, shadow mode serves it.
func TestRouterShadowNever404(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "gone"
	allow := &fakeAllowlist{denied: map[string]bool{"gone": true, "qual-1": true, "qual-2": true, "bal-1": true, "bal-2": true}}
	r := New(cfg, Deps{Allowlist: allow})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.True(t, dec.Shadow)
	require.Equal(t, "eco-1", dec.SelectedModel, "the only allowed model is served even when it is also the formal candidate")

	// Nothing is allowed at all: the request is refused, exactly once.
	denyAll := &fakeAllowlist{denied: map[string]bool{"gone": true, "eco-1": true, "eco-2": true, "bal-1": true, "bal-2": true, "qual-1": true, "qual-2": true}}
	r = New(cfg, Deps{Allowlist: denyAll})
	_, err = r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.ErrorIs(t, err, ErrNoCandidate)
}

func TestRouterResponseHeaders(t *testing.T) {
	dec := Decision{RequestedModel: "auto", SelectedModel: "eco-1", Tier: TierEco, Reason: "heuristic:simple"}
	cfg := DefaultConfig()
	h := dec.ResponseHeaders(cfg)
	require.Equal(t, "auto", h["X-GateX-Auto-Requested"])
	require.Equal(t, "eco-1", h["X-GateX-Auto-Selected"])
	require.Equal(t, "eco", h["X-GateX-Auto-Tier"])
	require.Equal(t, "heuristic:simple", h["X-GateX-Auto-Reason"])

	cfg.ResponseHeaders = false
	require.Empty(t, dec.ResponseHeaders(cfg))
}

func TestRouterNonAutoNoCalls(t *testing.T) {
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "gpt-4o", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "passthrough", dec.Path)
	require.Equal(t, "gpt-4o", dec.SelectedModel)
	require.Equal(t, 0, store.loads)
	require.Equal(t, 0, store.saves)
	require.Equal(t, 0, clf.callCount())
}

func TestRouterModeOff(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeOff
	store := newFakeStore()
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Store: store, Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "passthrough", dec.Path)
	require.Equal(t, "auto", dec.SelectedModel)
	require.Equal(t, 0, store.loads)
	require.Equal(t, 0, store.saves)
	require.Equal(t, 0, clf.callCount())
}

func TestRouterNoCandidate(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools = map[Tier][]string{}
	r := New(cfg, Deps{})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.ErrorIs(t, err, ErrNoCandidate)
}

func TestRouterAllowTierFallback(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierBalanced] = nil
	clf := &fakeClassifier{scores: scoresFor(TierBalanced)}
	r := New(cfg, Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel)
	require.Equal(t, TierEco, dec.Tier)
	require.Equal(t, "classifier", dec.Path)
	require.Contains(t, dec.Reason, "tier_fallback:balanced->eco")
}

func TestRouterAllowTierFallbackDisabled(t *testing.T) {
	cfg := testConfig()
	cfg.TierPools[TierBalanced] = nil
	cfg.AllowTierFallback = false
	clf := &fakeClassifier{scores: scoresFor(TierBalanced)}
	r := New(cfg, Deps{Classifier: clf})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.ErrorIs(t, err, ErrNoCandidate)
}

func TestRouterClassifierNil(t *testing.T) {
	r := New(testConfig(), Deps{})
	dec, err := r.Decide(context.Background(), Input{RequestedModel: "auto", Signals: Signals{TotalChars: 100}})
	require.NoError(t, err)
	require.Equal(t, "heuristic", dec.Path)
	require.Empty(t, dec.DegradedReason)
	require.Equal(t, "eco-1", dec.SelectedModel)
}

func TestRouterStickyNoState(t *testing.T) {
	clf := &fakeClassifier{scores: scoresFor(TierBalanced)}
	r := New(testConfig(), Deps{Classifier: clf})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto",
		Signals:        Signals{IsToolTurn: true, HasTools: true, ToolCount: 1},
	})
	require.NoError(t, err)
	require.Equal(t, "classifier", dec.Path)
	require.Equal(t, 1, clf.callCount())
}

func TestRouterLogging(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(testConfig(), Deps{Classifier: clf, Logger: logger})
	_, err := r.Decide(context.Background(), Input{
		RequestedModel:  "auto",
		ClientRequestID: "req-1",
		Signals:         Signals{PromptText: "SECRET PROMPT TEXT", TotalChars: 100},
	})
	require.NoError(t, err)
	line := buf.String()
	require.Contains(t, line, `"client_request_id":"req-1"`)
	require.Contains(t, line, `"auto_requested":"auto"`)
	require.Contains(t, line, `"auto_selected":"qual-1"`)
	require.Contains(t, line, `"tier":"quality"`)
	require.Contains(t, line, `"decision_path":"classifier"`)
	require.Contains(t, line, `"degraded_reason":""`)
	require.Contains(t, line, `"shadow":false`)
	require.Contains(t, line, `"shadow_selected":""`)
	require.Contains(t, line, `"latency_ms":`)
	require.NotContains(t, line, "SECRET PROMPT TEXT")
	require.NotContains(t, line, "complexity")
}

func TestRouterShadowLoggingKeepsCandidate(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cfg := testConfig()
	cfg.Mode = ModeShadow
	cfg.ShadowFallbackModel = "bal-2"
	clf := &fakeClassifier{scores: scoresFor(TierQuality)}
	r := New(cfg, Deps{Classifier: clf, Logger: logger})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel:  "auto",
		ClientRequestID: "req-shadow",
		Signals:         Signals{TotalChars: 100},
	})
	require.NoError(t, err)
	require.Equal(t, "bal-2", dec.SelectedModel)
	require.Equal(t, "qual-1", dec.ShadowCandidate)
	line := buf.String()
	require.Contains(t, line, `"shadow":true`)
	require.Contains(t, line, `"shadow_selected":"qual-1"`)
	require.Contains(t, line, `"auto_selected":"bal-2"`)
}

func TestRouterPerRequestAllowlist(t *testing.T) {
	cfg := testConfig()
	cfg.Mode = ModeActive
	routerAllow := &fakeAllowlist{denied: map[string]bool{"eco-1": true}}
	requestAllow := &fakeAllowlist{denied: map[string]bool{"eco-2": true}}
	r := New(cfg, Deps{Allowlist: routerAllow})
	dec, err := r.Decide(context.Background(), Input{
		RequestedModel: "auto:eco",
		Allowlist:      requestAllow,
	})
	require.NoError(t, err)
	require.Equal(t, "eco-1", dec.SelectedModel, "request allowlist overrides router allowlist")
}

func TestRouterLoggingPassthroughIsDebug(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	r := New(testConfig(), Deps{Logger: logger})
	_, err := r.Decide(context.Background(), Input{RequestedModel: "gpt-4o"})
	require.NoError(t, err)
	require.Empty(t, buf.String(), "passthrough logs at debug, below info")
}

func TestRouterConfig(t *testing.T) {
	cfg := testConfig()
	r := New(cfg, Deps{})
	require.Equal(t, cfg, r.Config())
}
