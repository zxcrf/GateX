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
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func newDiagnoseForTest(t *testing.T, cfg autorouter.Config, group *service.Group, cat *fakeDryRunCatalog) *autoRouterDryRun {
	t.Helper()
	return newDryRunForTest(t, cfg, group, cat)
}

func TestDiagnoseMatrixCoversTwelveScenariosTimesThreeProtocols(t *testing.T) {
	d := newDiagnoseForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Equal(t, autorouter.ModeActive, res.Mode)
	require.Equal(t, autorouter.ModeActive, res.SimulatedMode)
	require.Equal(t, "auto", res.Model)
	require.Equal(t, []string{"chat", "responses", "messages"}, res.Protocols)
	require.Len(t, res.Matrix, 12)
	require.Equal(t, 36, res.Summary.Calls)
	require.Equal(t, 12, res.Summary.Scenarios)
	require.Zero(t, res.Summary.RiskCount, "every cell of a fully allowed config routes")
	for _, scenario := range res.Matrix {
		require.NotEmpty(t, scenario.Key)
		require.NotEmpty(t, scenario.Label)
		require.Len(t, scenario.Cells, 3, scenario.Key)
		for _, cell := range scenario.Cells {
			require.Equal(t, autorouter.DiagnoseStatusOK, cell.Status, scenario.Key+" "+cell.Protocol+": "+cell.Error)
			require.NotEmpty(t, cell.SelectedModel, scenario.Key+" "+cell.Protocol)
			require.Contains(t, []string{"chat", "responses", "messages"}, cell.Protocol)
		}
	}
	require.NotEmpty(t, res.Recommendations)
	require.Equal(t, 36, res.Summary.TierCounts.Eco+res.Summary.TierCounts.Balanced+
		res.Summary.TierCounts.Quality+res.Summary.TierCounts.None)
}

// A config whose pools are entirely outside the group's allowlist makes every
// scenario unroutable: the diagnosis reports it instead of failing the request.
func TestDiagnoseDetects404Risk(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1"}
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"qual-1"},
		autorouter.TierBalanced: {"qual-1"},
		autorouter.TierQuality:  {"qual-1"},
	}
	d := newDiagnoseForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Len(t, res.Matrix, 12)
	require.Equal(t, 36, res.Summary.RiskCount)
	cellCount := 0
	for _, scenario := range res.Matrix {
		for _, cell := range scenario.Cells {
			require.Equal(t, autorouter.DiagnoseStatusNoCandidate, cell.Status, scenario.Key+" "+cell.Protocol)
			require.NotEmpty(t, cell.Error)
			require.Empty(t, cell.SelectedModel)
			cellCount++
		}
	}
	require.Equal(t, 36, cellCount)
	advice := strings.Join(res.Recommendations, "\n")
	require.True(t,
		strings.Contains(advice, "无法路由") || strings.Contains(advice, "候选池"),
		"recommendations must name the empty candidate pools: %s", advice)
}

// An OpenAI group that refuses /v1/messages dispatch routes chat but risks 404
// on the messages protocol.
func TestDiagnoseMessages404(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.AllowMessagesDispatch = false
	group.ModelAllowlist.Models = []string{"gpt-4o-mini"}
	cfg := dryRunActiveConfig()
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco:      {"gpt-4o-mini"},
		autorouter.TierBalanced: {"gpt-4o-mini"},
		autorouter.TierQuality:  {"gpt-4o-mini"},
	}
	d := newDiagnoseForTest(t, cfg, group, &fakeDryRunCatalog{})
	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Len(t, res.Matrix, 12)
	for _, scenario := range res.Matrix {
		for _, cell := range scenario.Cells {
			switch cell.Protocol {
			case "messages":
				require.NotEqual(t, autorouter.DiagnoseStatusOK, cell.Status,
					scenario.Key+": messages dispatch is off")
			default:
				require.Equal(t, autorouter.DiagnoseStatusOK, cell.Status,
					scenario.Key+" "+cell.Protocol+": "+cell.Error)
			}
		}
	}
	require.Equal(t, 12, res.Summary.RiskCount)
	require.Contains(t, strings.Join(res.Recommendations, "\n"), "messages")
}

// Diagnose only ever runs through DryRun: it must not write shadow samples.
func TestDiagnoseDoesNotTouchShadowStore(t *testing.T) {
	cfg := dryRunActiveConfig()
	cfg.Mode = autorouter.ModeShadow
	cfg.ShadowFallbackModel = "fb-1"
	settings := dryRunSettings(t, cfg)
	rec := autorouter.NewShadowRecorder()
	d := newAutoRouterDryRun(settings, &fakeDryRunCatalog{}, &fakeGroupLoader{group: dryRunTestGroup("openai")}, slog.New(slog.DiscardHandler))
	m := &Module{log: slog.New(slog.DiscardHandler), shadowRecorder: rec, autoRouterDryRun: d}

	res, err := m.autoRouterDryRun.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Len(t, res.Matrix, 12)
	require.Zero(t, m.shadowRecorder.Stats("", 20).Summary.Total, "diagnose must never write shadow samples")
}

// A catalogue without input/output prices leaves the estimate incomplete
// instead of guessing a unit.
func TestDiagnosePriceIncomplete(t *testing.T) {
	cat := &fakeDryRunCatalog{items: []catalog.ListItem{
		{Model: catalog.Model{Code: "eco-1", Platform: "openai", Status: catalog.StatusPublished},
			Version: &catalog.Version{DisplayName: "eco"}},
		{Model: catalog.Model{Code: "bal-1", Platform: "openai", Status: catalog.StatusPublished},
			Version: &catalog.Version{DisplayName: "bal"}},
		{Model: catalog.Model{Code: "qual-1", Platform: "openai", Status: catalog.StatusPublished},
			Version: &catalog.Version{DisplayName: "qual"}},
	}}
	d := newDiagnoseForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), cat)
	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Zero(t, res.Summary.RiskCount)
	require.True(t, res.Summary.Cost.PriceIncomplete)
	require.Zero(t, res.Summary.Cost.EstimatedCost)
	require.Zero(t, res.Summary.Cost.PricedCalls)
	require.Equal(t, 36, res.Summary.Cost.UnpricedCalls)
	require.Zero(t, res.Summary.Cost.SavingRatio)
	require.Contains(t, strings.Join(res.Recommendations, "\n"), "单价")
}

// The draft layer replaces the saved pools for this diagnosis only.
func TestDiagnoseDraftConfig(t *testing.T) {
	group := dryRunTestGroup("openai")
	group.ModelAllowlist.Models = []string{"eco-1", "bal-1", "qual-1", "override-eco"}
	d := newDiagnoseForTest(t, dryRunActiveConfig(), group, &fakeDryRunCatalog{})
	draft, err := json.Marshal(autorouter.DBConfig{TierPools: map[autorouter.Tier][]string{
		autorouter.TierEco:      {"override-eco"},
		autorouter.TierBalanced: {"bal-1"},
		autorouter.TierQuality:  {"qual-1"},
	}})
	require.NoError(t, err)
	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7, DraftConfig: draft})
	require.NoError(t, err)
	require.True(t, res.Draft)
	require.Zero(t, res.Summary.RiskCount)
	selected := map[string]bool{}
	for _, scenario := range res.Matrix {
		for _, cell := range scenario.Cells {
			selected[cell.SelectedModel] = true
		}
	}
	require.True(t, selected["override-eco"], "the drafted eco pool serves the cheap scenes: %v", selected)
	require.False(t, selected["eco-1"], "the saved eco pool is replaced by the draft")
}

func TestDiagnoseInputValidation(t *testing.T) {
	d := newDiagnoseForTest(t, dryRunActiveConfig(), dryRunTestGroup("openai"), &fakeDryRunCatalog{})
	_, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{})
	var ie *autorouter.InvalidError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "group_id", ie.Field)

	_, err = d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7, Model: "gpt-4o"})
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "model", ie.Field)

	// An oversized draft is refused through the shared dry-run validation.
	oversized := append([]byte(`{"shadow_fallback_model":"`), make([]byte, autorouter.MaxDraftConfigBytes)...)
	_, err = d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7, DraftConfig: oversized})
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "draft_config", ie.Field)
}

func TestDiagnoseUnavailable(t *testing.T) {
	d := newAutoRouterDryRun(nil, nil, nil, slog.New(slog.DiscardHandler))
	_, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.ErrorIs(t, err, autorouter.ErrDryRunUnavailable)
}

// The scenarios cover the declared contract: keys, protocol count and the
// long-context input stays inside the dry-run caps.
func TestDiagnoseScenarioDefinitions(t *testing.T) {
	require.Len(t, diagnoseScenarios, 12)
	keys := map[string]bool{}
	for _, def := range diagnoseScenarios {
		require.NotEmpty(t, def.Label, def.Key)
		require.False(t, keys[def.Key], "duplicate scenario key %s", def.Key)
		keys[def.Key] = true
		require.LessOrEqual(t, len(def.Input.Prompt), autorouter.MaxDryRunPromptBytes, def.Key)
		require.LessOrEqual(t, len(def.Input.SystemPrompt), autorouter.MaxDryRunSystemPromptBytes, def.Key)
		require.LessOrEqual(t, len(def.Input.Messages), 32, def.Key)
		require.Positive(t, def.EstimatedInputTokens, def.Key)
	}
	long := keys["long_context_32k"]
	require.True(t, long)
	require.Contains(t, keys, "stack_debug")
	require.Contains(t, keys, "json_extract")
}

// A diagnosis must be deterministic: it never consults the decision service
// unless the caller asks for it, so 36 cells cannot burn the request's budget
// and a mid-way fallback to the heuristic cannot make the matrix lie.
func TestDiagnoseDoesNotCallClassifierByDefault(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"scores":{"complexity":0.9,"reasoning":0.9},"truncated":false,"latency_ms":1,"backend":"test"}`))
	}))
	defer srv.Close()

	cfg := dryRunActiveConfig()
	cfg.DecisionServiceURL = srv.URL
	cfg.DecisionTimeout = 500 * time.Millisecond
	d := newDiagnoseForTest(t, cfg, dryRunTestGroup("openai"), &fakeDryRunCatalog{})

	res, err := d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7})
	require.NoError(t, err)
	require.Zero(t, hits.Load(), "the default diagnosis never asks the decision service")
	for _, scenario := range res.Matrix {
		for _, cell := range scenario.Cells {
			require.Equal(t, autorouter.DiagnoseStatusOK, cell.Status, scenario.Key+" "+cell.Protocol)
			require.Empty(t, cell.DegradedReason, "no classifier, no degradation")
		}
	}

	// The classifier is opt-in: asking for it does reach the service.
	on := true
	_, err = d.Diagnose(context.Background(), autorouter.DiagnoseInput{GroupID: 7, UseClassifier: &on})
	require.NoError(t, err)
	require.Positive(t, hits.Load(), "use_classifier: true asks the decision service")
}
