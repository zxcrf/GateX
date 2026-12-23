//go:build unit

package gatex

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeGroupLoader answers one group.
type fakeGroupLoader struct {
	group *service.Group
	err   error
	calls atomic.Int64
}

func (f *fakeGroupLoader) GetGroup(context.Context, int64) (*service.Group, error) {
	f.calls.Add(1)
	return f.group, f.err
}

// fakeDryRunCatalog answers a fixed catalog page.
type fakeDryRunCatalog struct {
	items []catalog.ListItem
	f     catalog.ListFilter
}

func (f *fakeDryRunCatalog) List(_ context.Context, filter catalog.ListFilter, _ catalog.Page) ([]catalog.ListItem, int, error) {
	f.f = filter
	return f.items, len(f.items), nil
}

func dryRunTestGroup(platform string) *service.Group {
	g := &service.Group{ID: 7, Name: "team", Platform: platform}
	g.ModelAllowlist = service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1", "bal-1", "qual-1", "fb-1"}}
	return g
}

func dryRunSettings(t *testing.T, cfg autorouter.Config) *autorouter.Settings {
	t.Helper()
	s := autorouter.NewSettings(cfg, nil, slog.New(slog.DiscardHandler))
	s.Start(context.Background())
	t.Cleanup(s.Stop)
	return s
}

func dryRunActiveConfig() autorouter.Config {
	c := autorouter.DefaultConfig()
	c.Mode = autorouter.ModeActive
	c.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	return c
}

func newDryRunForTest(t *testing.T, cfg autorouter.Config, group *service.Group, cat *fakeDryRunCatalog) *autoRouterDryRun {
	t.Helper()
	settings := dryRunSettings(t, cfg)
	return newAutoRouterDryRun(settings, cat, &fakeGroupLoader{group: group}, slog.New(slog.DiscardHandler))
}

func TestDryRunActiveDecision(t *testing.T) {
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, dryRunActiveConfig(), group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "/v1/chat/completions", Model: "auto",
	})
	require.NoError(t, err)
	require.Empty(t, res.Error)
	require.Equal(t, autorouter.ModeActive, res.Mode)
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
	require.False(t, res.Draft)
	require.NotEmpty(t, res.Generation)
	require.NotEmpty(t, res.Steps.Step1.Path)
	require.NotEmpty(t, res.Steps.Step3.SelectedModel)
	require.Equal(t, "auto", res.Steps.Step3.Profile)

	// Step 2 evaluates every pool model with the shared evaluator.
	codes := map[string]autorouter.RejectReason{}
	for _, c := range res.Steps.Step2 {
		codes[c.Code] = c.Reason
	}
	require.Equal(t, autorouter.ReasonOK, codes["eco-1"])
	require.Equal(t, autorouter.ReasonOK, codes["bal-1"])
	require.Equal(t, autorouter.ReasonOK, codes["qual-1"])
}

func TestDryRunDoesNotRecordShadowSamples(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	settings := dryRunSettings(t, cfg)
	rec := autorouter.NewShadowRecorder()
	d := newAutoRouterDryRun(settings, &fakeDryRunCatalog{}, &fakeGroupLoader{group: dryRunTestGroup("openai")}, slog.New(slog.DiscardHandler))
	m := &Module{log: slog.New(slog.DiscardHandler), shadowRecorder: rec, autoRouterDryRun: d}

	res, err := m.autoRouterDryRun.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, 0, m.shadowRecorder.Stats("", 20).Summary.Total, "dry-run must never write shadow samples")
}

func TestDryRunOffModeIsPassthrough(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeOff
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Equal(t, "passthrough", res.Steps.Step1.Path)
	require.Equal(t, "mode_off", res.Steps.Step1.Reason)
}

func TestDryRunModeOverride(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeOff
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto", ModeOverride: autorouter.ModeActive,
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.ModeOff, res.Mode)
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
	require.NotEqual(t, "passthrough", res.Steps.Step1.Path)
	require.NotEmpty(t, res.Steps.Step3.SelectedModel)
}

// The allowlist is the group's: a pool model outside it is rejected with the
// stable reason, so the console sees the same answer the gateway would give.
func TestDryRunCandidateRejections(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1"}
	cfg := dryRunActiveConfig()
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	reasons := map[string]autorouter.RejectReason{}
	for _, c := range res.Steps.Step2 {
		reasons[c.Code] = c.Reason
	}
	require.Equal(t, autorouter.ReasonOK, reasons["eco-1"])
	require.Equal(t, autorouter.ReasonNotInAllowlist, reasons["bal-1"])
	require.Equal(t, autorouter.ReasonNotInAllowlist, reasons["qual-1"])
}

// A public group without an explicit composite route refuses candidates, and a
// /v1/messages request to an OpenAI model without dispatch permission is
// refused with its own reason.
func TestDryRunMessagesDispatchReason(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.AllowMessagesDispatch = false
	// DetectModelPlatform resolves these to OpenAI; unknown prefixes are not
	// refused (only a confirmed mismatch is).
	group.ModelAllowlist.Models = []string{"gpt-4o-mini", "gpt-4o"}
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"gpt-4o-mini"},
	}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "/v1/messages", Model: "auto",
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.Steps.Step2)
	for _, c := range res.Steps.Step2 {
		require.Equal(t, autorouter.ReasonMessagesDispatchDisabled, c.Reason, c.Code)
	}
	require.Contains(t, res.Error, "no candidate")
}

func TestDryRunDraftConfig(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeOff
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	draft, err := json.Marshal(autorouter.DBConfig{Mode: autorouter.ModeActive})
	require.NoError(t, err)
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto", DraftConfig: draft,
	})
	require.NoError(t, err)
	require.True(t, res.Draft)
	require.Equal(t, autorouter.ModeOff, res.Mode, "the saved mode is reported unchanged")
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
	require.NotEqual(t, "passthrough", res.Steps.Step1.Path)
}

func TestDryRunToolFlags(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Escalation.Threshold = 1
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})

	// A very short greeting that merely carries tool definitions keeps its own
	// (cheap) tier: the tool floor only protects real tool work.
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto", HasTools: true,
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierEco, res.Steps.Step1.Tier)

	// A non-trivial prompt with tools is lifted to the tool floor (balanced).
	res, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: strings.Repeat("x", 80), GroupID: 7, Endpoint: "chat", Model: "auto", HasTools: true,
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierBalanced, res.Steps.Step1.Tier)

	// has_tool_error escalates one tier (threshold 1).
	res, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto", HasToolError: true,
	})
	require.NoError(t, err)
	require.Equal(t, "escalated", res.Steps.Step1.Path)
	require.Equal(t, autorouter.TierQuality, res.Steps.Step1.Tier)
}

func TestDryRunNullDraftIsAbsent(t *testing.T) {
	cfg := dryRunActiveConfig()
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto", DraftConfig: json.RawMessage("null"),
	})
	require.NoError(t, err)
	require.False(t, res.Draft)
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
}

func TestDryRunDraftRejections(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	cases := []struct {
		name  string
		draft []byte
		field string
	}{
		{"oversized", append([]byte(`{"shadow_fallback_model":"`), make([]byte, autorouter.MaxDraftConfigBytes)...), "draft_config"},
		{"unknown field", []byte(`{"bogus":1}`), "draft_config"},
		{"invalid value", []byte(`{"mode":"bogus"}`), "draft_config"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.DryRun(context.Background(), autorouter.DryRunInput{
				Prompt: "x", GroupID: 7, Endpoint: "chat", Model: "auto", DraftConfig: tc.draft,
			})
			var ie *autorouter.InvalidError
			require.ErrorAs(t, err, &ie)
			require.Equal(t, tc.field, ie.Field)
		})
	}
}

func TestDryRunInputValidation(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	cases := []struct {
		name  string
		in    autorouter.DryRunInput
		field string
	}{
		{"no model", autorouter.DryRunInput{GroupID: 7, Endpoint: "chat", Prompt: "x"}, "model"},
		{"not auto", autorouter.DryRunInput{GroupID: 7, Endpoint: "chat", Model: "gpt-4o", Prompt: "x"}, "model"},
		{"no group", autorouter.DryRunInput{Endpoint: "chat", Model: "auto", Prompt: "x"}, "group_id"},
		{"bad endpoint", autorouter.DryRunInput{GroupID: 7, Endpoint: "/v1/embeddings", Model: "auto", Prompt: "x"}, "endpoint"},
		{"bad mode override", autorouter.DryRunInput{GroupID: 7, Endpoint: "chat", Model: "auto", Prompt: "x", ModeOverride: "bogus"}, "mode_override"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := d.DryRun(context.Background(), tc.in)
			var ie *autorouter.InvalidError
			require.ErrorAs(t, err, &ie)
			require.Equal(t, tc.field, ie.Field)
		})
	}
}

func TestDryRunPromptTooLarge(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	// Exactly at the budget passes; one byte over is refused.
	atLimit := strings.Repeat("x", autorouter.MaxDryRunPromptBytes)
	_, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: atLimit, GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)

	_, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: atLimit + "x", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	var ie *autorouter.InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prompt", ie.Field)
}

func TestDryRunSystemPromptTooLarge(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	atLimit := strings.Repeat("x", autorouter.MaxDryRunSystemPromptBytes)
	_, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		SystemPrompt: atLimit, Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)

	_, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		SystemPrompt: atLimit + "x", Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	var ie *autorouter.InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "system_prompt", ie.Field)
}

// The whole simulation is bounded: a classifier that never answers cannot hold
// the request past MaxDryRunTimeout.
func TestDryRunOverallTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	cfg := dryRunActiveConfig()
	cfg.DecisionServiceURL = srv.URL
	cfg.DecisionTimeout = 10 * time.Second // the header timeout cap still applies
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	start := time.Now()
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Less(t, time.Since(start), 2*autorouter.MaxDryRunTimeout, "the simulation is bounded")
	require.NotEmpty(t, res.Steps.Step1.DegradedReason, "a timed-out classifier degrades to the heuristic")
}

// The classifier is only asked at the SAVED address, never the draft's, and
// never when use_classifier is false.
func TestDryRunClassifierUsesSavedURLOnly(t *testing.T) {
	var savedHits, draftHits atomic.Int64
	saved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		savedHits.Add(1)
		_, _ = w.Write([]byte(`{"scores":{"complexity":0.9,"reasoning":0.9},"truncated":false,"latency_ms":1,"backend":"test"}`))
	}))
	defer saved.Close()
	draft := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		draftHits.Add(1)
		_, _ = w.Write([]byte(`{"scores":{"complexity":0.1}}`))
	}))
	defer draft.Close()

	cfg := dryRunActiveConfig()
	cfg.DecisionServiceURL = saved.URL
	cfg.DecisionTimeout = 5e9
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	draftURL := draft.URL
	raw, err := json.Marshal(autorouter.DBConfig{Mode: autorouter.ModeActive, DecisionServiceURL: &draftURL})
	require.NoError(t, err)
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto", DraftConfig: raw,
	})
	require.NoError(t, err)
	require.Greater(t, savedHits.Load(), int64(0), "the saved classifier is asked")
	require.Zero(t, draftHits.Load(), "the draft address is never asked")
	require.NotEmpty(t, res.Steps.Step1.Scores)

	// use_classifier false: no classifier call at all.
	before := savedHits.Load()
	off := false
	_, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto", UseClassifier: &off,
	})
	require.NoError(t, err)
	require.Equal(t, before, savedHits.Load(), "use_classifier false skips the classifier")
}

// The dry-run never touches the session store: two identical simulations give
// the same answer, and a sticky state from the gateway is not reused.
func TestDryRunStateless(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	in := autorouter.DryRunInput{Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto"}
	first, err := d.DryRun(context.Background(), in)
	require.NoError(t, err)
	second, err := d.DryRun(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, first.Steps.Step3.SelectedModel, second.Steps.Step3.SelectedModel)
	require.NotEqual(t, "sticky", second.Steps.Step1.Path)
}

func TestDryRunNoGroupLoader(t *testing.T) {
	settings := dryRunSettings(t, dryRunActiveConfig())
	d := newAutoRouterDryRun(settings, nil, nil, slog.New(slog.DiscardHandler))
	_, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "x", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.ErrorIs(t, err, autorouter.ErrDryRunUnavailable)
}

func TestDryRunShadow(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "fb-1", res.Steps.Step3.Shadow.FallbackModel)
	require.True(t, res.Steps.Step3.Shadow.FallbackAllowed)
	require.Equal(t, autorouter.ReasonOK, res.Steps.Step3.Shadow.FallbackReason)
	require.Equal(t, "fb-1", res.Steps.Step3.SelectedModel, "shadow serves the fallback")
	require.NotEmpty(t, res.Steps.Step3.Shadow.ShadowSelected)
}

func TestDryRunShadowFallbackRollsOver(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1", "qual-1"} // fb-1 not allowed
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.True(t, res.Steps.Step3.Shadow.Active)
	// The configured fallback is refused, so the baseline pool answers instead
	// of failing the request: shadow mode never returns 404 while a model is
	// available.
	require.Equal(t, "qual-1", res.Steps.Step3.Shadow.FallbackModel)
	require.True(t, res.Steps.Step3.Shadow.FallbackAllowed)
	require.Equal(t, autorouter.ReasonOK, res.Steps.Step3.Shadow.FallbackReason)
}

// The fixed-tier profile only evaluates its own tier override plus the global
// pools; a tier override replaces the global pool for that tier.
func TestDryRunTierOverrides(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Profiles = []autorouter.Profile{
		{ID: "auto", ModelName: "auto", Builtin: true, Enabled: true, RoutingMode: autorouter.RoutingModeDynamic,
			Bias: autorouter.BiasBalanced, MinTier: autorouter.TierEco, MaxTier: autorouter.TierQuality, Sticky: true,
			TierOverrides: map[autorouter.Tier][]string{autorouter.TierEco: {"override-eco"}}},
	}
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1", "qual-1", "override-eco"}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	codes := map[string]bool{}
	for _, c := range res.Steps.Step2 {
		codes[c.Code] = true
	}
	require.True(t, codes["override-eco"], "the override pool is evaluated")
	require.True(t, codes["bal-1"])
}

// dryRunPublicGrantSource is the middleware's grant projection for a public
// group, installed for the dry-run tests.
type dryRunPublicGrantSource struct {
	groupID int64
	users   map[int64][]string
}

func (f *dryRunPublicGrantSource) PublicGroup() (int64, string, bool) {
	return f.groupID, "gatex-public", true
}

func (f *dryRunPublicGrantSource) Allowlist(userID int64) ([]string, bool) {
	return f.users[userID], true
}

func (f *dryRunPublicGrantSource) PublicNames() ([]string, bool) { return f.Allowlist(0) }

// A public group is evaluated through the member's projection when a user_id
// is given, and through the group's own allowlist when it is not.
func TestDryRunPublicGroupProjection(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.Name = servermiddleware.GatexPublicGroupName
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1", "qual-1"} // the group-wide projection
	servermiddleware.SetGatexModelGrantSource(&dryRunPublicGrantSource{
		groupID: group.ID,
		users:   map[int64][]string{42: {"bal-1"}}, // this member was granted one code
	})
	t.Cleanup(func() { servermiddleware.SetGatexModelGrantSource(nil) })

	d := newDryRunForTest(t, dryRunActiveConfig(), group, &fakeDryRunCatalog{})

	// Without a user_id the group's raw allowlist applies: nothing projected.
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: group.ID, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.False(t, res.PublicGroupProjected)
	for _, c := range res.Steps.Step2 {
		require.Equal(t, autorouter.ReasonOK, c.Reason, c.Code)
	}

	// With a user_id the member's projection applies: only bal-1 survives.
	res, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: group.ID, Endpoint: "chat", Model: "auto", UserID: 42,
	})
	require.NoError(t, err)
	require.True(t, res.PublicGroupProjected)
	reasons := map[string]autorouter.RejectReason{}
	for _, c := range res.Steps.Step2 {
		reasons[c.Code] = c.Reason
	}
	require.Equal(t, autorouter.ReasonOK, reasons["bal-1"])
	require.Equal(t, autorouter.ReasonNotInAllowlist, reasons["eco-1"])
	require.Equal(t, autorouter.ReasonNotInAllowlist, reasons["qual-1"])
	require.Equal(t, "bal-1", res.Steps.Step3.SelectedModel)
}

// A non-public group is never projected, even with a user_id.
func TestDryRunNonPublicGroupIsNotProjected(t *testing.T) {
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, dryRunActiveConfig(), group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: group.ID, Endpoint: "chat", Model: "auto", UserID: 42,
	})
	require.NoError(t, err)
	require.False(t, res.PublicGroupProjected)
}

func TestDryRunCatalogModels(t *testing.T) {
	input := 0.5
	cat := &fakeDryRunCatalog{items: []catalog.ListItem{
		{Model: catalog.Model{Code: "gpt-4o", Platform: "openai", Status: catalog.StatusPublished},
			Version: &catalog.Version{DisplayName: "GPT-4o", Prices: catalog.Prices{InputPrice: &input}}},
		{Model: catalog.Model{Code: "claude-x", Platform: "anthropic", Status: catalog.StatusPublished},
			Version: &catalog.Version{DisplayName: "Claude X"}},
		{Alias: &catalog.Alias{Alias: "fast", TargetPlatform: "openai", TargetStatus: catalog.StatusPublished, TargetDisplayName: "Fast"}},
	}}
	settings := dryRunSettings(t, dryRunActiveConfig())
	d := newAutoRouterDryRun(settings, cat, &fakeGroupLoader{}, slog.New(slog.DiscardHandler))
	models, err := d.CatalogModels(context.Background())
	require.NoError(t, err)
	require.Equal(t, catalog.StatusPublished, cat.f.Status, "only published rows are listed")
	require.Len(t, models, 2, "aliases are skipped: only canonical model codes are returned")
	byCode := map[string]autorouter.CatalogModel{}
	for _, m := range models {
		byCode[m.Code] = m
	}
	require.Equal(t, []string{"chat", "responses"}, byCode["gpt-4o"].SupportedProtocols)
	require.NotNil(t, byCode["gpt-4o"].Price)
	require.Equal(t, 0.5, *byCode["gpt-4o"].Price.InputPrice)
	require.Equal(t, []string{"chat", "messages"}, byCode["claude-x"].SupportedProtocols)
	_, hasAlias := byCode["fast"]
	require.False(t, hasAlias, "an alias is not a canonical code")
}

func TestDryRunCatalogUnavailable(t *testing.T) {
	settings := dryRunSettings(t, dryRunActiveConfig())
	d := newAutoRouterDryRun(settings, nil, &fakeGroupLoader{}, slog.New(slog.DiscardHandler))
	_, err := d.CatalogModels(context.Background())
	require.ErrorIs(t, err, autorouter.ErrDryRunUnavailable)
}

func TestNormalizeDryRunEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"chat":                 "/v1/chat/completions",
		"messages":             "/v1/messages",
		"responses":            "/v1/responses",
		"/v1/chat/completions": "/v1/chat/completions",
		"/v1/messages":         "/v1/messages",
	} {
		got, err := normalizeDryRunEndpoint(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	_, err := normalizeDryRunEndpoint("/v1/embeddings")
	require.Error(t, err)
}

// dryRunProfileConfig adds a dynamic auto:coding profile with the given mode
// and fallback over the active test config.
func dryRunProfileConfig(mode autorouter.Mode, fallback string) autorouter.Config {
	cfg := dryRunActiveConfig()
	cfg.Profiles = append(autorouter.DefaultProfiles(), autorouter.Profile{
		ID: "coding", ModelName: "auto:coding", Label: "编码", Enabled: true,
		RoutingMode: autorouter.RoutingModeDynamic, Bias: autorouter.BiasBalanced,
		MinTier: autorouter.TierEco, MaxTier: autorouter.TierQuality,
		Mode: mode, ShadowFallbackModel: fallback,
	})
	return cfg
}

func TestDryRunProfileShadowOwnFallback(t *testing.T) {
	cfg := dryRunProfileConfig(autorouter.ModeShadow, "fb-1")
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:coding",
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.ModeActive, res.Mode)
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "fb-1", res.Steps.Step3.Shadow.FallbackModel)
	require.Equal(t, "fb-1", res.Steps.Step3.SelectedModel, "the profile's shadow serves its fallback")
	require.NotEmpty(t, res.Steps.Step3.Shadow.ShadowSelected)
}

func TestDryRunProfileShadowReusesGlobalFallback(t *testing.T) {
	cfg := dryRunProfileConfig(autorouter.ModeShadow, "")
	cfg.ShadowFallbackModel = "fb-1"
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:coding",
	})
	require.NoError(t, err)
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "fb-1", res.Steps.Step3.Shadow.FallbackModel)
	require.Equal(t, "fb-1", res.Steps.Step3.SelectedModel)
}

func TestDryRunProfileActiveUnderGlobalShadow(t *testing.T) {
	cfg := dryRunProfileConfig(autorouter.ModeActive, "")
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:coding",
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.ModeShadow, res.Mode)
	require.Equal(t, autorouter.ModeShadow, res.SimulatedMode)
	require.False(t, res.Steps.Step3.Shadow.Active, "an active profile is served even under global shadow")
	require.NotEqual(t, "fb-1", res.Steps.Step3.SelectedModel)
	require.NotEmpty(t, res.Steps.Step3.SelectedModel)
}

func TestDryRunForceOffOverridesProfile(t *testing.T) {
	cfg := dryRunProfileConfig(autorouter.ModeActive, "")
	cfg.ForceOff = true
	group := dryRunTestGroup("openai")
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:coding",
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.ModeOff, res.Mode)
	require.Equal(t, autorouter.ModeOff, res.SimulatedMode)
	require.False(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "passthrough", res.Steps.Step1.Path)
	require.Equal(t, "mode_off", res.Steps.Step1.Reason)
}

// The prior turns of the conversation are part of the simulated body: a long
// first message moves the tier of the same short prompt, which can only happen
// when the prompt is not the only message the decision sees.
func TestDryRunMultiTurnMessages(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	single, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "继续", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierEco, single.Steps.Step1.Tier)

	multi, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Messages: []autorouter.DryRunMessage{
			{Role: "user", Content: strings.Repeat("x", 5000)},
			{Role: "assistant", Content: "好"},
		},
		Prompt: "继续", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Empty(t, multi.Error)
	require.Equal(t, autorouter.TierBalanced, multi.Steps.Step1.Tier,
		"the long prior turn is scored, so the prompt is not the only message")
	require.Greater(t, multi.Steps.Step1.Tier.Rank(), single.Steps.Step1.Tier.Rank())
	require.Contains(t, multi.Steps.Step1.Reason, "long_user", "the prior user turn carries user chars")
	require.NotEmpty(t, multi.Steps.Step2)
	require.NotEmpty(t, multi.Steps.Step3.SelectedModel)
}

// The message and tool-count budgets are validated and reported on their own
// field, so the console can point at the offending input.
func TestDryRunMessagesValidation(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	tooMany := make([]autorouter.DryRunMessage, maxDryRunMessages+1)
	for i := range tooMany {
		tooMany[i] = autorouter.DryRunMessage{Role: "user", Content: "x"}
	}
	cases := []struct {
		name  string
		in    autorouter.DryRunInput
		field string
	}{
		{"too many messages", autorouter.DryRunInput{Messages: tooMany}, "messages"},
		{"message too large", autorouter.DryRunInput{
			Messages: []autorouter.DryRunMessage{{Role: "user", Content: strings.Repeat("x", maxDryRunMessageBytes+1)}},
		}, "messages"},
		{"illegal role", autorouter.DryRunInput{
			Messages: []autorouter.DryRunMessage{{Role: "robot", Content: "x"}},
		}, "messages"},
		{"tool count over the cap", autorouter.DryRunInput{ToolCount: maxDryRunToolCount + 1}, "tool_count"},
		{"negative tool count", autorouter.DryRunInput{ToolCount: -1}, "tool_count"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.in
			in.Prompt, in.GroupID, in.Endpoint, in.Model = "x", 7, "chat", "auto"
			_, err := d.DryRun(context.Background(), in)
			var ie *autorouter.InvalidError
			require.ErrorAs(t, err, &ie)
			require.Equal(t, tc.field, ie.Field)
		})
	}

	// Exactly at the budgets still simulates, including an empty role (a user
	// turn) and a developer turn.
	atLimit := make([]autorouter.DryRunMessage, maxDryRunMessages)
	for i := range atLimit {
		role := "user"
		switch i {
		case 0:
			role = "" // an empty role is a user turn
		case 1:
			role = "developer"
		}
		atLimit[i] = autorouter.DryRunMessage{Role: role, Content: strings.Repeat("y", maxDryRunMessageBytes)}
	}
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Messages: atLimit, Prompt: "x", GroupID: 7, Endpoint: "chat", Model: "auto",
		ToolCount: maxDryRunToolCount,
	})
	require.NoError(t, err)
	require.Empty(t, res.Error)
}

// The tool count is a real signal: many tool definitions alone stay cheap, and
// the tool floor lifts real work, so a 20-tool greeting is eco and a 20-tool
// 100-char prompt is balanced.
func TestDryRunToolCountDrivesSignals(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "你好", GroupID: 7, Endpoint: "chat", Model: "auto", HasTools: true, ToolCount: 20,
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierEco, res.Steps.Step1.Tier,
		"many tools without real work stay under the balanced threshold")

	res, err = d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: strings.Repeat("x", 100), GroupID: 7, Endpoint: "chat", Model: "auto",
		HasTools: true, ToolCount: 20,
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierBalanced, res.Steps.Step1.Tier, "the tool floor lifts real work")
}

// Step 2 lists the candidates in the order the entry really tries them and says
// where each pool came from.
func TestDryRunPoolOrderAndSource(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1", "eco-2"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1", "eco-2", "bal-1", "qual-1"}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	codes := make([]string, 0, len(res.Steps.Step2))
	selected := 0
	for i, c := range res.Steps.Step2 {
		codes = append(codes, c.Code)
		require.Equal(t, i+1, c.Priority, "priority is the 1-based position in the effective order")
		require.Equal(t, "global", c.Source)
		if c.Selected {
			selected++
			require.Equal(t, res.Steps.Step3.SelectedModel, c.Code)
		}
	}
	require.Equal(t, []string{"eco-1", "eco-2", "bal-1", "qual-1"}, codes)
	require.Equal(t, 1, selected, "exactly the served model is marked selected")
}

// A tier the entry overrides is served from the override pool; the other tiers
// still come from the deployment's global pools.
func TestDryRunOverrideSource(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Profiles = []autorouter.Profile{{
		ID: "auto", ModelName: "auto", Builtin: true, Enabled: true,
		RoutingMode: autorouter.RoutingModeDynamic, Bias: autorouter.BiasBalanced,
		MinTier: autorouter.TierEco, MaxTier: autorouter.TierQuality,
		TierOverrides: map[autorouter.Tier][]string{autorouter.TierEco: {"override-eco"}},
	}}
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"override-eco", "bal-1", "qual-1"}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Len(t, res.Steps.Step2, 3)
	require.Equal(t, "override-eco", res.Steps.Step2[0].Code)
	require.Equal(t, "override", res.Steps.Step2[0].Source, "the override replaces the global eco pool")
	require.Equal(t, []autorouter.Tier{autorouter.TierEco}, res.Steps.Step2[0].Tiers)
	require.Equal(t, "bal-1", res.Steps.Step2[1].Code)
	require.Equal(t, "global", res.Steps.Step2[1].Source)
	require.Equal(t, "qual-1", res.Steps.Step2[2].Code)
	require.Equal(t, "global", res.Steps.Step2[2].Source)
	for _, c := range res.Steps.Step2 {
		require.NotEqual(t, "eco-1", c.Code, "the overridden tier does not also list the global pool")
	}
}

// Shadow mode keeps the real decision: Path/Reason describe the shadow hop and
// the pre-shadow answer stays available.
func TestDryRunShadowKeepsPreShadowReason(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.Equal(t, "shadow", res.Steps.Step1.Path)
	require.NotEmpty(t, res.Steps.Step1.ShadowPath)
	require.Equal(t, "heuristic", res.Steps.Step1.ShadowPath)
	require.NotEmpty(t, res.Steps.Step1.ShadowReason)
	require.True(t, strings.HasPrefix(res.Steps.Step1.ShadowReason, "heuristic:"))
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "fb-1", res.Steps.Step3.SelectedModel)
}

// The modality and reasoning flags reach the decision: on their own they never
// lower the tier, and together they lift a medium prompt across the balanced
// threshold.
func TestDryRunVisionAndReasoningSignals(t *testing.T) {
	d := newDryRunForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	run := func(in autorouter.DryRunInput) autorouter.DryRunResult {
		t.Helper()
		in.GroupID, in.Endpoint, in.Model = 7, "chat", "auto"
		res, err := d.DryRun(context.Background(), in)
		require.NoError(t, err)
		require.Empty(t, res.Error)
		require.NotEmpty(t, res.Steps.Step2)
		return res
	}

	plain := run(autorouter.DryRunInput{Prompt: "hello"})
	vision := run(autorouter.DryRunInput{Prompt: "hello", HasVision: true})
	reasoning := run(autorouter.DryRunInput{Prompt: "hello", HasReasoning: true})
	require.GreaterOrEqual(t, vision.Steps.Step1.Tier.Rank(), plain.Steps.Step1.Tier.Rank())
	require.GreaterOrEqual(t, reasoning.Steps.Step1.Tier.Rank(), plain.Steps.Step1.Tier.Rank())

	// A 2000-char prompt scores 0.20; reasoning adds 0.10 and vision 0.05, so
	// neither alone reaches the 0.35 threshold but both together exactly do.
	medium := strings.Repeat("x", 2000)
	base := run(autorouter.DryRunInput{Prompt: medium})
	require.Equal(t, autorouter.TierEco, base.Steps.Step1.Tier)
	require.Equal(t, autorouter.TierEco, run(autorouter.DryRunInput{Prompt: medium, HasReasoning: true}).Steps.Step1.Tier)
	require.Equal(t, autorouter.TierEco, run(autorouter.DryRunInput{Prompt: medium, HasVision: true}).Steps.Step1.Tier)
	both := run(autorouter.DryRunInput{Prompt: medium, HasVision: true, HasReasoning: true})
	require.Equal(t, autorouter.TierBalanced, both.Steps.Step1.Tier,
		"vision and reasoning both add score")
}

// A fixed entry with explicit_tier_fallback on really tries the neighbouring
// tiers: the candidate list must follow the router's order (fixed tier first,
// then by distance, cheaper before dearer) and the selected model must be one
// of the listed candidates.
func TestDryRunFixedProfileExplicitFallbackListsEveryTier(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	cfg.ExplicitTierFallback = true
	cfg.Profiles = []autorouter.Profile{{
		ID: "fixed-quality", ModelName: "auto:fixed-quality", Enabled: true,
		RoutingMode: autorouter.RoutingModeFixed, FixedTier: autorouter.TierQuality,
	}}
	group := dryRunTestGroup("openai")
	// The fixed tier's only candidate is not granted: the entry falls back.
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1"}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:fixed-quality",
	})
	require.NoError(t, err)
	require.Equal(t, autorouter.TierBalanced, res.Steps.Step1.Tier, "the refused quality pool falls back to balanced")
	require.False(t, res.Steps.Step2[0].Allowed)
	require.Equal(t, autorouter.ReasonNotInAllowlist, res.Steps.Step2[0].Reason)
	require.Len(t, res.Steps.Step2, 3, "every tier the fallback may reach is listed")
	require.Equal(t, []string{"qual-1", "bal-1", "eco-1"},
		[]string{res.Steps.Step2[0].Code, res.Steps.Step2[1].Code, res.Steps.Step2[2].Code},
		"quality first, then the nearer cheaper tier, then the farther one")

	selected := 0
	for i, cand := range res.Steps.Step2 {
		require.Equal(t, i+1, cand.Priority, "the listed order is the priority")
		if cand.Selected {
			selected++
			require.Equal(t, res.Steps.Step3.SelectedModel, cand.Code)
		}
	}
	require.Equal(t, 1, selected, "exactly one candidate is marked as served")
	require.Equal(t, "bal-1", res.Steps.Step3.SelectedModel)
}

// Without explicit_tier_fallback a fixed entry never leaves its tier: the list
// stays single-tier and matches the strict selection.
func TestDryRunFixedProfileWithoutFallbackKeepsItsTier(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	cfg.Profiles = []autorouter.Profile{{
		ID: "fixed-eco", ModelName: "auto:fixed-eco", Enabled: true,
		RoutingMode: autorouter.RoutingModeFixed, FixedTier: autorouter.TierEco,
	}}
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1", "qual-1"}
	d := newDryRunForTest(t, cfg, group, &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto:fixed-eco",
	})
	require.NoError(t, err)
	require.Len(t, res.Steps.Step2, 1)
	require.Equal(t, "eco-1", res.Steps.Step2[0].Code)
	require.True(t, res.Steps.Step2[0].Selected)
}

func TestDryRunShadowMarksSuggestedCandidateInStep2(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"eco-1"},
		autorouter.TierBalanced: {"fb-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	d := newDryRunForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hello", GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	require.NoError(t, err)
	require.True(t, res.Steps.Step3.Shadow.Active)
	require.Equal(t, "eco-1", res.Steps.Step3.Shadow.ShadowSelected)
	require.Equal(t, "fb-1", res.Steps.Step3.Shadow.FallbackModel)

	selected := map[string]bool{}
	for _, cand := range res.Steps.Step2 {
		if cand.Selected {
			selected[cand.Code] = true
		}
	}
	require.Equal(t, map[string]bool{"eco-1": true}, selected, "Step2 must highlight the formal shadow suggestion, not the fallback")
}
