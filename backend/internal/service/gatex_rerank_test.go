package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func forwardRerankForTest(t *testing.T, baseURL, upstreamResp string) (*OpenAIForwardResult, *httpUpstreamRecorder, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	reqBody := []byte(`{"model":"my-reranker","query":"apple","documents":["apple pie","car"],"top_n":1}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/rerank", bytes.NewReader(reqBody))
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{"rr-rid"}},
		Body:       io.NopCloser(strings.NewReader(upstreamResp)),
	}}
	svc := &OpenAIGatewayService{cfg: &config.Config{}, httpUpstream: upstream}
	account := &Account{ID: 7, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{
		"api_key": "sk-test", "base_url": baseURL,
		"model_mapping": map[string]any{"my-reranker": "Qwen/Qwen3-Reranker-0.6B"},
	}}
	result, err := svc.ForwardOpenAITextEndpoint(context.Background(), c, account, reqBody, "", OpenAITextEndpointRerank)
	require.NoError(t, err)
	return result, upstream, rec
}

func TestForwardRerank_CohereShapeUsage(t *testing.T) {
	result, upstream, rec := forwardRerankForTest(t, "https://api.siliconflow.cn/v1",
		`{"id":"x","results":[{"index":0,"relevance_score":0.98}],"meta":{"billed_units":{"input_tokens":11,"output_tokens":0},"tokens":{"input_tokens":12,"output_tokens":0}}}`)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "https://api.siliconflow.cn/v1/rerank", upstream.lastReq.URL.String())
	require.Equal(t, "Qwen/Qwen3-Reranker-0.6B", gjson.GetBytes(upstream.lastBody, "model").String())
	require.Equal(t, "apple", gjson.GetBytes(upstream.lastBody, "query").String())
	require.Equal(t, int64(2), gjson.GetBytes(upstream.lastBody, "documents.#").Int())
	require.Equal(t, int64(1), gjson.GetBytes(upstream.lastBody, "top_n").Int())
	require.Equal(t, 12, result.Usage.InputTokens)
	require.Equal(t, "my-reranker", result.Model)
	require.Equal(t, "rr-rid", result.RequestID)
	require.Equal(t, 0.98, gjson.GetBytes(rec.Body.Bytes(), "results.0.relevance_score").Float())
}

func TestForwardRerank_UsageShape(t *testing.T) {
	result, upstream, _ := forwardRerankForTest(t, "https://vllm.example.com",
		`{"id":"x","model":"Qwen/Qwen3-Reranker-0.6B","usage":{"total_tokens":9},"results":[{"index":0,"relevance_score":0.9}]}`)

	require.Equal(t, "https://vllm.example.com/v1/rerank", upstream.lastReq.URL.String())
	require.Equal(t, 9, result.Usage.InputTokens)
}

func TestOpenAITextEndpointName(t *testing.T) {
	require.Equal(t, "embeddings", OpenAITextEndpointEmbeddings.Name())
	require.Equal(t, "rerank", OpenAITextEndpointRerank.Name())
}
