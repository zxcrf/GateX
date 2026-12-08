package routes

// GateX: on a composite group (the public group gatex-public is one) an
// OpenAI-only endpoint (embeddings, rerank) answers a call without a readable
// model with the handler's 400, not the platform gate's 404 "… is not supported
// for this platform" (the marked line of isOpenAIOnlyEndpointGatewayPlatform;
// middleware.GatexCompositeModelUnreadable).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// gatexEmbeddingsRouter: a key on a plain group of the platform given (not
// the public group, whose member model grants need a snapshot).
func gatexEmbeddingsRouter(t *testing.T, platform string) *gin.Engine {
	t.Helper()
	return gatexEmbeddingsRouterFor(t, &service.Group{ID: 7, Name: "composite-test", Platform: platform})
}

// gatexEmbeddingsRouterFor registers the real gateway routes, for a key on
// group, with an OpenAI handler whose dependencies are present but empty:
// every case here must be answered before any of them is used (a call that
// got further would panic or answer 5xx, and fail its assertion).
func gatexEmbeddingsRouterFor(t *testing.T, group *service.Group) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxBodySize: 1 << 20, TextMaxBodySize: 1 << 20}}
	r := gin.New()
	RegisterGatewayRoutes(
		r,
		&handler.Handlers{
			Gateway: &handler.GatewayHandler{},
			OpenAIGateway: handler.NewOpenAIGatewayHandler(&service.OpenAIGatewayService{}, service.NewConcurrencyService(nil),
				&service.BillingCacheService{}, &service.APIKeyService{}, nil, nil, nil, nil, cfg),
			AsyncImage: handler.NewAsyncImageHandler(nil, nil),
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
			gid := group.ID
			c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 3, UserID: 10, GroupID: &gid, Group: group})
			c.Set(string(servermiddleware.ContextKeyUser), servermiddleware.AuthSubject{UserID: 10, Concurrency: 1})
			c.Next()
		}),
		nil, nil, nil, nil, nil,
		cfg,
	)
	return r
}

func gatexEmbeddingsCall(r *gin.Engine, path, body string) (int, string) {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var out struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out.Error.Message
}

func TestGatexCompositeEmbeddingsWithoutReadableModelAnswer400(t *testing.T) {
	r := gatexEmbeddingsRouter(t, service.PlatformComposite)
	for _, path := range []string{"/v1/embeddings", "/embeddings", "/v1/rerank"} {
		for _, tc := range []struct {
			name, body, message string
		}{
			{"no model", `{"input":"你好","query":"q","documents":["a"]}`, "model is required"},
			{"blank model", `{"model":"  ","input":"你好","query":"q","documents":["a"]}`, "model is required"},
			{"model not a string", `{"model":123,"input":"你好","query":"q","documents":["a"]}`, "model is required"},
			{"not JSON", `this is not json{`, "Failed to parse request body"},
			{"empty body", ``, "Request body is empty"},
		} {
			code, msg := gatexEmbeddingsCall(r, path, tc.body)
			require.Equal(t, http.StatusBadRequest, code, "%s %s", path, tc.name)
			require.Equal(t, tc.message, msg, "%s %s", path, tc.name)
		}
	}
}

// A composite call whose model resolved to another platform keeps the gate's
// 404, as do the other groups without a model: only the unresolved composite
// call changed.
func TestGatexCompositeEmbeddingsGateUnchangedOtherwise(t *testing.T) {
	composite := gatexEmbeddingsRouter(t, service.PlatformComposite)
	code, msg := gatexEmbeddingsCall(composite, "/v1/embeddings", `{"model":"gemini-2.5-pro","input":"hello"}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "Embeddings API is not supported for this platform", msg)
	code, msg = gatexEmbeddingsCall(composite, "/v1/rerank", `{"model":"gemini-2.5-pro","query":"q","documents":["a"]}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "Rerank API is not supported for this platform", msg)

	anthropic := gatexEmbeddingsRouter(t, service.PlatformAnthropic)
	code, msg = gatexEmbeddingsCall(anthropic, "/v1/embeddings", `{"input":"hello"}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "Embeddings API is not supported for this platform", msg)
	code, msg = gatexEmbeddingsCall(anthropic, "/v1/rerank", `{"query":"q","documents":["a"]}`)
	require.Equal(t, http.StatusNotFound, code)
	require.Equal(t, "Rerank API is not supported for this platform", msg)

	openai := gatexEmbeddingsRouter(t, service.PlatformOpenAI)
	code, msg = gatexEmbeddingsCall(openai, "/v1/embeddings", `{"input":"hello"}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "model is required", msg)
}

// The cases the preview instance showed (e2e F3/F5, G3): a member's key on the
// public group, which is composite, behind the member model grants.
func TestGatexPublicGroupEmbeddingsWithoutModelAnswer400(t *testing.T) {
	installRoutesGrants(t, &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{10: {"pub-emb"}}})
	r := gatexEmbeddingsRouterFor(t, &service.Group{ID: grantsPublicGroupID, Name: "gatex-public", Platform: service.PlatformComposite,
		Status: service.StatusActive, Hydrated: true, ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"pub-emb"}}})

	code, msg := gatexEmbeddingsCall(r, "/v1/embeddings", `{"input":"你好"}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "model is required", msg)
	code, msg = gatexEmbeddingsCall(r, "/v1/embeddings", `this is not json{`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "Failed to parse request body", msg)
	code, msg = gatexEmbeddingsCall(r, "/v1/rerank", `{"query":"苹果是什么颜色","documents":["a","b"]}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Equal(t, "model is required", msg)

	// A model the member may not call is still refused by admission, as before.
	code, _ = gatexEmbeddingsCall(r, "/v1/embeddings", `{"model":"e2e1206-nope","input":"你好"}`)
	require.Equal(t, http.StatusNotFound, code)
}
