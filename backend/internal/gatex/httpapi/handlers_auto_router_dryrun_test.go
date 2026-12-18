//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

type fakeDryRunService struct {
	result      autorouter.DryRunResult
	err         error
	models      []autorouter.CatalogModel
	modelsErr   error
	gotInput    *autorouter.DryRunInput
	dryRunCalls int
}

func (f *fakeDryRunService) DryRun(_ context.Context, in autorouter.DryRunInput) (autorouter.DryRunResult, error) {
	f.dryRunCalls++
	f.gotInput = &in
	if f.err != nil {
		return autorouter.DryRunResult{}, f.err
	}
	return f.result, nil
}

func (f *fakeDryRunService) CatalogModels(context.Context) ([]autorouter.CatalogModel, error) {
	if f.modelsErr != nil {
		return nil, f.modelsErr
	}
	return f.models, nil
}

func dryRunTestRouter(f *fakeDryRunService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{DryRun: f}}
	r := gin.New()
	r.POST("/dry-run", a.autoRouterDryRun)
	r.GET("/catalog-models", a.autoRouterCatalogModels)
	return r
}

func TestAutoRouterDryRunHandler(t *testing.T) {
	f := &fakeDryRunService{result: autorouter.DryRunResult{
		Mode:          autorouter.ModeActive,
		SimulatedMode: autorouter.ModeActive,
		Generation:    "abc123",
		Steps: autorouter.DryRunSteps{
			Step1: autorouter.DryRunStep1{Path: "heuristic", Reason: "heuristic", Tier: autorouter.TierBalanced},
			Step2: []autorouter.DryRunCandidate{{Code: "m1", Allowed: true, Reason: autorouter.ReasonOK}},
			Step3: autorouter.DryRunStep3{Profile: "auto", SelectedModel: "m1", Tier: autorouter.TierBalanced},
		},
	}}
	r := dryRunTestRouter(f)
	body := `{"prompt":"hello","group_id":7,"user_id":42,"endpoint":"chat","model":"auto","has_tools":true}`
	code, env := serveJSON(t, r, "POST", "/dry-run", body)
	require.Equal(t, http.StatusOK, code)
	require.NotNil(t, f.gotInput)
	require.Equal(t, int64(7), f.gotInput.GroupID)
	require.Equal(t, int64(42), f.gotInput.UserID, "the optional user_id reaches the service")
	require.Equal(t, "chat", f.gotInput.Endpoint)
	require.True(t, f.gotInput.HasTools)

	var got struct {
		Mode                 string `json:"mode"`
		SimulatedMode        string `json:"simulated_mode"`
		Generation           string `json:"generation"`
		PublicGroupProjected bool   `json:"public_group_projected"`
		Steps                struct {
			Step1 struct {
				Path string `json:"path"`
				Tier string `json:"tier"`
			} `json:"step1"`
			Step2 []struct {
				Code    string `json:"code"`
				Allowed bool   `json:"allowed"`
				Reason  string `json:"reason"`
			} `json:"step2"`
			Step3 struct {
				Profile       string `json:"profile"`
				SelectedModel string `json:"selected_model"`
			} `json:"step3"`
		} `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "active", got.Mode)
	require.False(t, got.PublicGroupProjected)
	require.Equal(t, "abc123", got.Generation)
	require.Equal(t, "heuristic", got.Steps.Step1.Path)
	require.Equal(t, "balanced", got.Steps.Step1.Tier)
	require.Len(t, got.Steps.Step2, 1)
	require.Equal(t, "ok", got.Steps.Step2[0].Reason)
	require.Equal(t, "auto", got.Steps.Step3.Profile)
	require.Equal(t, "m1", got.Steps.Step3.SelectedModel)
}

func TestAutoRouterDryRunHandlerUnknownField(t *testing.T) {
	f := &fakeDryRunService{}
	r := dryRunTestRouter(f)
	code, _ := serveJSON(t, r, "POST", "/dry-run", `{"prompt":"x","group_id":7,"endpoint":"chat","model":"auto","bogus":1}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Zero(t, f.dryRunCalls)
}

func TestAutoRouterDryRunHandlerErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
	}{
		{"invalid", &autorouter.InvalidError{Field: "model", Message: "required"}, http.StatusBadRequest},
		{"not found", domain.ErrNotFound, http.StatusNotFound},
		{"unavailable", autorouter.ErrDryRunUnavailable, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDryRunService{err: tc.err}
			r := dryRunTestRouter(f)
			code, _ := serveJSON(t, r, "POST", "/dry-run", `{"prompt":"x","group_id":7,"endpoint":"chat","model":"auto"}`)
			require.Equal(t, tc.code, code)
		})
	}
}

func TestAutoRouterCatalogModelsHandler(t *testing.T) {
	input := 1.5
	f := &fakeDryRunService{models: []autorouter.CatalogModel{
		{Code: "gpt-4o", Platform: "openai", SupportedProtocols: []string{"chat", "responses"},
			Price: &autorouter.Price{InputPrice: &input}},
		{Code: "claude-x", Platform: "anthropic", SupportedProtocols: []string{"chat", "messages"}},
	}}
	r := dryRunTestRouter(f)
	code, env := serveJSON(t, r, "GET", "/catalog-models", "")
	require.Equal(t, http.StatusOK, code)
	var got struct {
		Models []struct {
			Code               string   `json:"code"`
			Platform           string   `json:"platform"`
			SupportedProtocols []string `json:"supported_protocols"`
			Price              *struct {
				InputPrice *float64 `json:"input_price"`
			} `json:"price"`
		} `json:"models"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Len(t, got.Models, 2)
	require.Equal(t, "gpt-4o", got.Models[0].Code)
	require.Equal(t, []string{"chat", "responses"}, got.Models[0].SupportedProtocols)
	require.NotNil(t, got.Models[0].Price)
	require.Equal(t, 1.5, *got.Models[0].Price.InputPrice)
	require.Equal(t, "claude-x", got.Models[1].Code)
	require.Equal(t, []string{"chat", "messages"}, got.Models[1].SupportedProtocols)
}

func TestAutoRouterCatalogModelsEmpty(t *testing.T) {
	f := &fakeDryRunService{}
	r := dryRunTestRouter(f)
	code, env := serveJSON(t, r, "GET", "/catalog-models", "")
	require.Equal(t, http.StatusOK, code)
	var got struct {
		Models []any `json:"models"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Empty(t, got.Models)
}

func TestAutoRouterCatalogModelsUnavailable(t *testing.T) {
	f := &fakeDryRunService{modelsErr: autorouter.ErrDryRunUnavailable}
	r := dryRunTestRouter(f)
	code, _ := serveJSON(t, r, "GET", "/catalog-models", "")
	require.Equal(t, http.StatusServiceUnavailable, code)
}
