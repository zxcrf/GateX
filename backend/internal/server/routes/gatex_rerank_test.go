package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestGatewayRoutesRerankOnlyOnOpenAIGroups(t *testing.T) {
	body := `{"model":"qwen3-reranker-0.6b","query":"q","documents":["a","b"]}`

	router := newGatewayRoutesTestRouter(service.PlatformAnthropic)
	req := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "Rerank API is not supported")

	router = newGatewayRoutesTestRouter(service.PlatformOpenAI)
	req = httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.NotEqual(t, http.StatusNotFound, w.Code)
}

func TestCompositeRouteEndpointForRerank(t *testing.T) {
	require.Equal(t, service.CompositeRouteEndpointEmbeddings, compositeRouteEndpointForPath("/v1/rerank"))
}
