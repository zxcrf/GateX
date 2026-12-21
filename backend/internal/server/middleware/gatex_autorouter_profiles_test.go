package middleware

// Slice 1b: profiles in the auto namespace go through the gateway, unknown or
// disabled profiles are refused, and admission hands a request over only when
// every candidate names an enabled profile.

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// profileAutoRouterConfig is testAutoRouterConfig plus one custom profile and
// one disabled profile.
func profileAutoRouterConfig(mode autorouter.Mode) autorouter.Config {
	cfg := testAutoRouterConfig(mode)
	cfg.Profiles = append(autorouter.DefaultProfiles(),
		autorouter.Profile{
			ID: "coding", ModelName: "auto:coding", Enabled: true,
			RoutingMode: autorouter.RoutingModeFixed, FixedTier: autorouter.TierQuality,
		},
		autorouter.Profile{
			ID: "off", ModelName: "auto:off", Enabled: false,
			RoutingMode: autorouter.RoutingModeFixed, FixedTier: autorouter.TierEco,
		},
	)
	return cfg
}

func TestGatexAutoRouterCustomProfileServes(t *testing.T) {
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:coding"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "qual-1", seen.model)
	require.Equal(t, "auto:coding", w.Header().Get("X-GateX-Auto-Requested"))
	require.Equal(t, "qual-1", w.Header().Get("X-GateX-Auto-Selected"))
}

func TestGatexAutoRouterUnknownProfileRejected(t *testing.T) {
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	// A group whose allowlist is disabled would admit any concrete model: the
	// router must still refuse an unknown auto:<slug> instead of passing the
	// literal name downstream.
	group := &service.Group{ID: 1, Platform: service.PlatformOpenAI}
	key := autoRouterKey(group)
	var seen autoRouterSeen
	for _, model := range []string{"auto:unknown", "auto:", "auto:FOO", "auto:a/b"} {
		w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"`+model+`"}`)
		require.Equal(t, http.StatusNotFound, w.Code, model)
		require.Contains(t, w.Body.String(), "No model is available", model)
		require.NotContains(t, w.Body.String(), "qual-1", model)
		require.NotContains(t, w.Body.String(), "eco-1", model)
		require.Empty(t, seen.model, "%s must never reach the handler", model)
	}
}

func TestGatexAutoRouterDisabledProfileRejected(t *testing.T) {
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:off"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, seen.model)
}

func TestGatexAutoRouterMixedUnknownAutoRejected(t *testing.T) {
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	// The unknown auto-namespace candidate is refused even beside a concrete
	// model: it must never reach upstream as a literal model name.
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:unknown","MODEL":"gpt-5"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Empty(t, seen.model)
}

func TestGatexAutoRouterMixedEnabledAutoPasses(t *testing.T) {
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	var seen autoRouterSeen
	// A mixed request with only enabled auto candidates keeps the Phase 1
	// passthrough: admission never bypasses for it.
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto","MODEL":"gpt-5"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "auto", seen.model)
}

// TestGatexGrantsHandsOnlyEnabledProfilesToRouter: admission bypasses the group
// allowlist only when every candidate names an enabled profile. An unknown
// auto:<slug> keeps the ordinary allowlist path, so a public group refuses it
// exactly like any other model outside its projection.
func TestGatexGrantsHandsOnlyEnabledProfilesToRouter(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1", "qual-1")
	installGrantSource(t, src)
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})

	key := publicKey(8, 1)
	var seen grantSeen
	engine := grantRouter(key, &seen)

	// Enabled profiles are handed over.
	for _, model := range []string{"auto", "auto:eco", "auto:coding"} {
		w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"`+model+`"}`)
		require.Equal(t, http.StatusOK, w.Code, model)
	}

	// An unknown or disabled profile is not handed over: the public group's
	// exact projection refuses it with the ordinary allowlist answer.
	for _, model := range []string{"auto:unknown", "auto:off"} {
		w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"`+model+`"}`)
		require.Equal(t, http.StatusNotFound, w.Code, model)
		require.Contains(t, w.Body.String(), "is not available for this group", model)
	}
}

func TestGatexGrantsOrdinaryGroupUnknownProfileFallsThrough(t *testing.T) {
	// A group with an enabled allowlist does not hand an unknown profile over:
	// the ordinary allowlist refuses it.
	installTestAutoRouter(t, profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	group := &service.Group{
		ID: 3, Name: "team", Platform: service.PlatformOpenAI,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}},
	}
	key := &service.APIKey{ID: 9, UserID: 4, GroupID: &group.ID, Group: group}
	var seen grantSeen
	engine := grantRouter(key, &seen)

	w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto:coding"}`)
	require.Equal(t, http.StatusOK, w.Code, "an enabled profile is handed over")

	w = doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto:unknown"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "an unknown profile is not")
}

// TestGatexAutoRouterHotSwap is the concurrency contract of admission: the
// router snapshot is read once per request, and a swap mid-flight never admits
// an unknown profile or routes through a torn configuration. Run with -race.
func TestGatexAutoRouterHotSwap(t *testing.T) {
	active := autorouter.New(profileAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	// The second snapshot has no custom profile: every auto:coding request
	// must then be refused.
	withoutCoding := profileAutoRouterConfig(autorouter.ModeActive)
	withoutCoding.Profiles = autorouter.DefaultProfiles()
	narrow := autorouter.New(withoutCoding, autorouter.Deps{})

	SetGatexAutoRouter(active)
	t.Cleanup(func() { SetGatexAutoRouter(nil) })

	key := autoRouterKey(&service.Group{ID: 1, Platform: service.PlatformOpenAI})
	// gin.SetMode is global state: build every chain before the goroutines
	// start, or the race detector rightly blames the test.
	const workers, perWorker = 4, 200
	engines := make([]*gin.Engine, workers)
	for i := range engines {
		engines[i] = autoRouterEngine(key, &autoRouterSeen{})
	}

	type result struct {
		code     int
		selected string
	}
	results := make(chan result, workers*perWorker)

	var workersWG, swapperWG sync.WaitGroup
	stop := make(chan struct{})
	swapperWG.Add(1)
	go func() {
		defer swapperWG.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			if i%2 == 0 {
				SetGatexAutoRouter(narrow)
			} else {
				SetGatexAutoRouter(active)
			}
			runtime.Gosched()
		}
	}()
	for w := 0; w < workers; w++ {
		workersWG.Add(1)
		go func(engine *gin.Engine) {
			defer workersWG.Done()
			for i := 0; i < perWorker; i++ {
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"auto:coding"}`))
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				engine.ServeHTTP(rec, req)
				results <- result{code: rec.Code, selected: rec.Header().Get("X-GateX-Auto-Selected")}
				runtime.Gosched()
			}
		}(engines[w])
	}
	workersWG.Wait()
	close(stop)
	swapperWG.Wait()
	close(results)

	ok, refused := 0, 0
	for r := range results {
		switch r.code {
		case http.StatusOK:
			ok++
			require.Equal(t, "qual-1", r.selected, "a routed request names the model its profile picks")
		case http.StatusNotFound:
			refused++
			require.Empty(t, r.selected)
		default:
			t.Fatalf("unexpected status %d", r.code)
		}
	}
	require.Greater(t, ok, 0, "the wide snapshot must route some requests")
	require.Greater(t, refused, 0, "the narrow snapshot must refuse some requests")
}

func TestAutoRouteCandidateEvaluatorReasons(t *testing.T) {
	// The evaluator reports the stable dry-run reasons: an exact-match refusal
	// on the public group's projection, the messages-dispatch gate, and the
	// confirmed platform mismatch.
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1")
	installGrantSource(t, src)

	publicKey := publicKey(8, 1)
	publicKey.Group.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}}
	ev := NewAutoRouteCandidateEvaluator(publicKey, nil, "/v1/chat/completions", 0)
	allowed, reason := ev.Evaluate(t.Context(), "eco-1")
	require.True(t, allowed)
	require.Equal(t, autorouter.ReasonOK, reason)

	allowed, reason = ev.Evaluate(t.Context(), "qual-1")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonNotInAllowlist, reason)

	// A public group whose composite route does not resolve refuses with the
	// explicit-route reason.
	repo := &fakeCompositeRepo{}
	resolver := service.NewCompositeRouteResolver(repo)
	ev = NewAutoRouteCandidateEvaluator(publicKey, resolver, "/v1/chat/completions", 0)
	allowed, reason = ev.Evaluate(t.Context(), "eco-1")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonMissingExplicitCompositeRoute, reason)

	// An OpenAI-only group without messages dispatch refuses an OpenAI model on
	// /v1/messages with its own reason.
	openAI := &service.Group{ID: 1, Platform: service.PlatformOpenAI}
	key := &service.APIKey{ID: 9, UserID: 4, GroupID: &openAI.ID, Group: openAI}
	ev = NewAutoRouteCandidateEvaluator(key, nil, "/v1/messages", 0)
	allowed, reason = ev.Evaluate(t.Context(), "gpt-5")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonMessagesDispatchDisabled, reason)

	// A platform mismatch (an Anthropic model on an OpenAI group) is refused.
	ev = NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 0)
	allowed, reason = ev.Evaluate(t.Context(), "claude-sonnet-4-5")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonEndpointIncompatible, reason)
}

func TestAutoRouteCandidateEvaluatorNilKeyFailsClosed(t *testing.T) {
	ev := NewAutoRouteCandidateEvaluator(nil, nil, "/v1/chat/completions", 0)
	allowed, reason := ev.Evaluate(t.Context(), "eco-1")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonNotInAllowlist, reason)
}

// TestGatewaySelectionMatchesEvaluator is the parity test the dry-run service
// leans on: the model the gateway rewrites to is exactly the first candidate
// of the chosen tier's pool that the shared evaluator accepts.
func TestGatewaySelectionMatchesEvaluator(t *testing.T) {
	// Both models are in the pool, but the group is OpenAI-only: the Anthropic
	// model is refused for the endpoint and the next candidate must win.
	cfg := testAutoRouterConfig(autorouter.ModeActive)
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"claude-sonnet-4-5", "gpt-5"},
	}
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	group := &service.Group{ID: 1, Platform: service.PlatformOpenAI}
	key := autoRouterKey(group)
	var seen autoRouterSeen
	w := doJSON(t, autoRouterEngine(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto:eco"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "gpt-5", seen.model)

	// The same evaluator answers the same way when asked directly.
	ev := NewAutoRouteCandidateEvaluator(key, nil, "/v1/chat/completions", 0)
	allowed, reason := ev.Evaluate(t.Context(), "claude-sonnet-4-5")
	require.False(t, allowed)
	require.Equal(t, autorouter.ReasonEndpointIncompatible, reason)
	allowed, reason = ev.Evaluate(t.Context(), "gpt-5")
	require.True(t, allowed)
	require.Equal(t, autorouter.ReasonOK, reason)
}

// TestPublicProjectionSelectionMatchesEvaluator: with the public group's exact
// projection, the gateway never serves a model the evaluator would refuse.
func TestPublicProjectionSelectionMatchesEvaluator(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "eco-1")
	installGrantSource(t, src)

	cfg := testAutoRouterConfig(autorouter.ModeActive)
	// bal-1 comes first in its pool but is not granted.
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierBalanced: {"bal-1", "eco-2"},
	}
	cfg.TierPools[autorouter.TierEco] = []string{"eco-1"}
	installTestAutoRouter(t, cfg, autorouter.Deps{})

	engine := autoRouterChain(t, publicKey(8, 1), &autoRouterSeen{})
	w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions",
		`{"model":"auto","messages":[{"role":"user","content":"hi"}]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	ev := NewAutoRouteCandidateEvaluator(publicKey(8, 1), nil, "/v1/chat/completions", 0)
	allowed, _ := ev.Evaluate(t.Context(), "eco-2")
	require.False(t, allowed, "the ungranted pool model stays refused")
}
