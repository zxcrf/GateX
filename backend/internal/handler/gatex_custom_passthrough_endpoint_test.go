package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// A fixed passthrough path may contain a standard endpoint's segment
// (/qwen3/v1/embeddings): the call is still recorded on its own path, and the
// configured model becomes the route's model parameter.
func TestGatexFixedPassthroughRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	var model, inbound string
	r.POST("/qwen3/v1/embeddings", InboundEndpointMiddleware(), GatexFixedPassthroughRoute("/qwen3/v1/embeddings", "qwen3-embedding-0.6b"), func(c *gin.Context) {
		model = c.Param("model")
		inbound = GetInboundEndpoint(c)
		c.Status(http.StatusNoContent)
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/qwen3/v1/embeddings", nil))
	require.Equal(t, "qwen3-embedding-0.6b", model)
	require.Equal(t, "/qwen3/v1/embeddings", inbound, "not the standard /v1/embeddings entry")
	require.Equal(t, EndpointEmbeddings, NormalizeInboundEndpoint("/v1/embeddings"), "standard entries unchanged")
}
