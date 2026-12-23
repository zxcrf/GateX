//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func installGatexAutoRouterForModelsTest(t *testing.T, cfg autorouter.Config) {
	t.Helper()
	middleware2.SetGatexAutoRouter(autorouter.New(cfg, autorouter.Deps{}))
	t.Cleanup(func() { middleware2.SetGatexAutoRouter(nil) })
}

func gatexAutoModelsTestConfig(mode autorouter.Mode) autorouter.Config {
	cfg := autorouter.DefaultConfig()
	cfg.Mode = mode
	cfg.ExposeInModelsList = true
	cfg.TierPools = map[autorouter.Tier][]string{
		autorouter.TierEco: {"eco-1", "eco-2"},
	}
	return cfg
}

func TestGatewayModels_AutoEntries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 9101

	newHandler := func() *GatewayHandler {
		return newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{
			byGroup: map[int64][]service.Account{
				groupID: {{
					ID:       1,
					Platform: service.PlatformOpenAI,
					Credentials: map[string]any{
						"model_mapping": map[string]any{"eco-1": "eco-1"},
					},
				}},
			},
		})
	}

	listModels := func(t *testing.T, allowlist []string) []string {
		t.Helper()
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			Group: &service.Group{
				ID:       groupID,
				Platform: service.PlatformOpenAI,
				ModelAllowlist: service.GroupModelAllowlist{
					Enabled: allowlist != nil,
					Models:  allowlist,
				},
			},
		})
		newHandler().Models(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got gatewayModelsResponseForTest
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return modelIDsForTest(got.Data)
	}

	t.Run("exposed_and_not_filtered_by_allowlist", func(t *testing.T) {
		installGatexAutoRouterForModelsTest(t, gatexAutoModelsTestConfig(autorouter.ModeActive))
		ids := listModels(t, []string{"eco-1"})
		require.Contains(t, ids, "eco-1")
		require.Contains(t, ids, "auto")
		require.Contains(t, ids, "auto:eco")
		require.NotContains(t, ids, "eco-2")
	})

	t.Run("hidden_when_expose_disabled", func(t *testing.T) {
		cfg := gatexAutoModelsTestConfig(autorouter.ModeActive)
		cfg.ExposeInModelsList = false
		installGatexAutoRouterForModelsTest(t, cfg)
		ids := listModels(t, []string{"eco-1"})
		require.Equal(t, []string{"eco-1"}, ids)
	})

	t.Run("hidden_when_mode_off", func(t *testing.T) {
		installGatexAutoRouterForModelsTest(t, gatexAutoModelsTestConfig(autorouter.ModeOff))
		ids := listModels(t, []string{"eco-1"})
		require.Equal(t, []string{"eco-1"}, ids)
	})
}

func TestAppendUniqueModelIDs(t *testing.T) {
	require.Equal(t, []string{"a", "b"}, appendUniqueModelIDs([]string{"a", "b"}, nil))
	require.Equal(t, []string{"a", "b", "auto"}, appendUniqueModelIDs([]string{"a", "b"}, []string{"auto", "a", " "}))
	require.Equal(t, []string{"a"}, appendUniqueModelIDs([]string{"a"}, []string{"a"}))
}

func TestAppendGatexAutoModelsToOpenAIManifest(t *testing.T) {
	manifest := &service.OpenAIModelsResponse{
		Body: []byte(`{"object":"list","data":[{"id":"gpt-5.4","object":"model"}]}`),
		ETag: `"abc"`,
	}
	appendGatexAutoModelsToOpenAIManifest(manifest, []string{"auto", "gpt-5.4", "auto:eco"})
	require.Empty(t, manifest.ETag)

	var got struct {
		Object string `json:"object"`
		Data   []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(manifest.Body, &got))
	require.Equal(t, "list", got.Object)
	require.Len(t, got.Data, 3)
	require.Equal(t, []string{"gpt-5.4", "auto", "auto:eco"}, []string{got.Data[0].ID, got.Data[1].ID, got.Data[2].ID})
}

func TestGatewayModels_AutoEntriesPublicCompositeRequiresExplicitRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const groupID int64 = 9102
	installGatexAutoRouterForModelsTest(t, gatexAutoModelsTestConfig(autorouter.ModeActive))

	listModels := func(t *testing.T, routes []service.CompositeModelRoute) []string {
		t.Helper()
		h := newGatewayModelsHandlerForTest(
			&gatewayModelsAccountRepoStub{
				byGroup: map[int64][]service.Account{
					groupID: {{
						ID:       1,
						Platform: service.PlatformOpenAI,
						Credentials: map[string]any{
							"model_mapping": map[string]any{"eco-1": "eco-1"},
						},
					}},
				},
			},
			&gatewayModelsRouteRepoStub{routes: routes},
		)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
			Group: &service.Group{
				ID:       groupID,
				Name:     "gatex-public",
				Platform: service.PlatformComposite,
				Status:   service.StatusActive,
				ModelAllowlist: service.GroupModelAllowlist{
					Enabled: true,
					Models:  []string{"eco-1"},
				},
			},
		})
		h.Models(c)
		require.Equal(t, http.StatusOK, rec.Code)
		var got gatewayModelsResponseForTest
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		return modelIDsForTest(got.Data)
	}

	withoutExplicit := listModels(t, nil)
	require.NotContains(t, withoutExplicit, "auto")
	require.NotContains(t, withoutExplicit, "auto:eco")

	withExplicit := listModels(t, []service.CompositeModelRoute{{
		ID: 1, GroupID: groupID, PublicModel: "eco-1", MatchType: service.CompositeRouteMatchExact,
		TargetPlatform: service.PlatformOpenAI, UpstreamModel: "eco-1",
		Endpoint: service.CompositeRouteEndpointAny, Enabled: true,
	}})
	require.Contains(t, withExplicit, "auto")
	require.Contains(t, withExplicit, "auto:eco")
}
