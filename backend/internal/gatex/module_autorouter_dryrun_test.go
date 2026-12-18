//go:build unit

package gatex

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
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

	// has_tools applies the tool floor (balanced) to a short prompt.
	res, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: "hi", GroupID: 7, Endpoint: "chat", Model: "auto", HasTools: true,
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
	big := make([]byte, autorouter.MaxDryRunPromptBytes+1)
	for i := range big {
		big[i] = 'x'
	}
	_, err := d.DryRun(context.Background(), autorouter.DryRunInput{
		Prompt: string(big), GroupID: 7, Endpoint: "chat", Model: "auto",
	})
	var ie *autorouter.InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prompt", ie.Field)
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

func TestDryRunShadowFallbackRefused(t *testing.T) {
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
	require.False(t, res.Steps.Step3.Shadow.FallbackAllowed)
	require.Equal(t, autorouter.ReasonNotInAllowlist, res.Steps.Step3.Shadow.FallbackReason)
}

// The fixed-tier profile only evaluates its own tier override plus the global
// pools; a tier override replaces the global pool for that tier.
func TestDryRunTierOverrides(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Profiles = []autorouter.Profile{
		{ID: "default", ModelName: "auto", Builtin: true, Enabled: true, RoutingMode: autorouter.RoutingModeDynamic,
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
	require.Len(t, models, 3)
	byCode := map[string]autorouter.CatalogModel{}
	for _, m := range models {
		byCode[m.Code] = m
	}
	require.Equal(t, []string{"chat", "responses"}, byCode["gpt-4o"].SupportedProtocols)
	require.NotNil(t, byCode["gpt-4o"].Price)
	require.Equal(t, 0.5, *byCode["gpt-4o"].Price.InputPrice)
	require.Equal(t, []string{"messages"}, byCode["claude-x"].SupportedProtocols)
	require.True(t, byCode["fast"].Alias)
	require.Equal(t, []string{"chat", "responses"}, byCode["fast"].SupportedProtocols)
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
