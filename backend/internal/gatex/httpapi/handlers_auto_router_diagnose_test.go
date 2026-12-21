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
)

type fakeDiagnoseService struct {
	result   autorouter.DiagnoseResult
	err      error
	gotInput *autorouter.DiagnoseInput
	calls    int
}

func (f *fakeDiagnoseService) Diagnose(_ context.Context, in autorouter.DiagnoseInput) (autorouter.DiagnoseResult, error) {
	f.calls++
	f.gotInput = &in
	if f.err != nil {
		return autorouter.DiagnoseResult{}, f.err
	}
	return f.result, nil
}

func diagnoseTestAPI(f *fakeDiagnoseService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	a := &API{d: Deps{Diagnose: f}}
	r := gin.New()
	r.POST("/diagnose", a.autoRouterDiagnose)
	return r
}

func diagnoseTestResult() autorouter.DiagnoseResult {
	return autorouter.DiagnoseResult{
		Mode:          autorouter.ModeActive,
		SimulatedMode: autorouter.ModeActive,
		Generation:    "gen-1",
		Model:         "auto",
		Protocols:     []string{"chat", "responses", "messages"},
		Matrix: []autorouter.DiagnoseScenario{
			{Key: "greeting", Label: "简单问候", Cells: []autorouter.DiagnoseCell{
				{Protocol: "chat", Tier: autorouter.TierEco, SelectedModel: "eco-1", Status: autorouter.DiagnoseStatusOK},
			}},
		},
		Summary: autorouter.DiagnoseSummary{
			Scenarios:  1,
			Calls:      3,
			RiskCount:  0,
			TierCounts: autorouter.DiagnoseTierCounts{Eco: 1},
			Cost:       autorouter.DiagnoseCost{Currency: "catalog_unit"},
		},
		Recommendations: []string{"当前配置在 12 个典型场景 × 3 种协议下均可稳定路由。"},
	}
}

func TestAutoRouterDiagnoseOK(t *testing.T) {
	f := &fakeDiagnoseService{result: diagnoseTestResult()}
	r := diagnoseTestAPI(f)
	code, env := serveJSON(t, r, "POST", "/diagnose", `{"group_id":7}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, 1, f.calls)
	require.NotNil(t, f.gotInput)
	require.Equal(t, int64(7), f.gotInput.GroupID)

	var got struct {
		Model     string   `json:"model"`
		Protocols []string `json:"protocols"`
		Matrix    []struct {
			Key   string `json:"key"`
			Label string `json:"label"`
			Cells []struct {
				Protocol      string  `json:"protocol"`
				Tier          string  `json:"tier"`
				SelectedModel string  `json:"selected_model"`
				Status        string  `json:"status"`
				LatencyMS     float64 `json:"latency_ms"`
			} `json:"cells"`
		} `json:"matrix"`
		Summary struct {
			Calls      int `json:"calls"`
			RiskCount  int `json:"risk_count"`
			TierCounts struct {
				Eco int `json:"eco"`
			} `json:"tier_counts"`
			Cost struct {
				Currency string `json:"currency"`
			} `json:"cost"`
		} `json:"summary"`
		Recommendations []string `json:"recommendations"`
	}
	require.NoError(t, json.Unmarshal(env.Data, &got))
	require.Equal(t, "auto", got.Model)
	require.Equal(t, []string{"chat", "responses", "messages"}, got.Protocols)
	require.Len(t, got.Matrix, 1)
	require.Equal(t, "greeting", got.Matrix[0].Key)
	require.Len(t, got.Matrix[0].Cells, 1)
	require.Equal(t, "eco", got.Matrix[0].Cells[0].Tier)
	require.Equal(t, "eco-1", got.Matrix[0].Cells[0].SelectedModel)
	require.Equal(t, "ok", got.Matrix[0].Cells[0].Status)
	require.Equal(t, 3, got.Summary.Calls)
	require.Equal(t, 1, got.Summary.TierCounts.Eco)
	require.Equal(t, "catalog_unit", got.Summary.Cost.Currency)
	require.NotEmpty(t, got.Recommendations)
}

// An unknown field is refused before the service is called, exactly like the
// dry-run endpoint.
func TestAutoRouterDiagnoseUnknownField(t *testing.T) {
	f := &fakeDiagnoseService{result: diagnoseTestResult()}
	r := diagnoseTestAPI(f)
	code, _ := serveJSON(t, r, "POST", "/diagnose", `{"group_id":7,"bogus":1}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Zero(t, f.calls)
}

func TestAutoRouterDiagnoseErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
	}{
		{"invalid group", &autorouter.InvalidError{Field: "group_id", Message: "group_id is required"}, http.StatusBadRequest},
		{"invalid model", &autorouter.InvalidError{Field: "model", Message: "model must be in the auto namespace"}, http.StatusBadRequest},
		{"unavailable", autorouter.ErrDryRunUnavailable, http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeDiagnoseService{err: tc.err}
			r := diagnoseTestAPI(f)
			code, _ := serveJSON(t, r, "POST", "/diagnose", `{"group_id":7}`)
			require.Equal(t, tc.code, code)
		})
	}
}
