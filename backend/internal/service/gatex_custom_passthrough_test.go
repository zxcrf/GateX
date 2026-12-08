//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func passthroughTestAccount(baseURL, apiKey string) *Account {
	creds := map[string]any{
		"base_url":            baseURL,
		"openai_capabilities": []string{"passthrough"},
		"model_mapping":       map[string]any{"whisper-asr": "whisper-asr"},
	}
	if apiKey != "" {
		creds["api_key"] = apiKey
	}
	return &Account{ID: 31, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: creds}
}

func passthroughTestService(upstream HTTPUpstream) *OpenAIGatewayService {
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	return &OpenAIGatewayService{httpUpstream: upstream, cfg: cfg}
}

func TestBuildCustomPassthroughURL(t *testing.T) {
	cases := []struct {
		name, base, subpath, query, want string
	}{
		{"full service address, no subpath", "http://192.0.2.35:8001/gc_tele/asr", "", "", "http://192.0.2.35:8001/gc_tele/asr"},
		{"bare slash subpath keeps base", "http://192.0.2.35:8001/gc_tele/asr", "/", "", "http://192.0.2.35:8001/gc_tele/asr"},
		{"host base plus upstream path", "http://192.0.2.12:33720", "/tuling/asrc/v3/process", "", "http://192.0.2.12:33720/tuling/asrc/v3/process"},
		{"trailing slash on base", "http://192.0.2.7:8910/", "/qwen3/v1/embeddings", "", "http://192.0.2.7:8910/qwen3/v1/embeddings"},
		{"caller query appended", "http://h:1/a?k=1", "/b", "x=2&y=3", "http://h:1/a/b?k=1&x=2&y=3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildCustomPassthroughURL(tc.base, tc.subpath, tc.query)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
	for _, bad := range []string{"/../admin", "/a/./b", "/a//b", `/a\b`} {
		_, err := BuildCustomPassthroughURL("http://h:1/base", bad, "")
		require.ErrorIs(t, err, ErrCustomPassthroughPath, bad)
	}
	_, err := BuildCustomPassthroughURL("not a url", "", "")
	require.Error(t, err)
}

func TestCustomPassthroughCapabilityIsolation(t *testing.T) {
	passthrough := passthroughTestAccount("http://192.0.2.35:8001/gc_tele/asr", "")
	require.True(t, passthrough.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityPassthrough))
	require.False(t, passthrough.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityChatCompletions), "a passthrough-only account must not serve chat")
	require.False(t, passthrough.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityEmbeddings), "a passthrough-only account must not serve embeddings")

	ordinary := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k", "base_url": "https://api.example.com"}}
	require.False(t, ordinary.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityPassthrough), "passthrough must be opted into explicitly")

	noBase := passthroughTestAccount("", "")
	require.False(t, noBase.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityPassthrough))

	oauth := passthroughTestAccount("http://h:1", "")
	oauth.Type = AccountTypeOAuth
	require.False(t, oauth.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilityPassthrough))
}

func TestForwardCustomPassthroughSendsRequestUnchanged(t *testing.T) {
	upstreamBody := `{"lattices":[{"onebest":"喂你好"}],"state":{"code":0,"success":true}}`
	upstream := &grokMediaContentUpstreamStub{response: grokMediaContentStatusResponse(upstreamBody)}
	svc := passthroughTestService(upstream)
	c, w := grokMediaContentTestContext(http.MethodPost, "/x/asr-process/tuling/asrc/v3/process?trace=1", map[string]string{
		"Authorization":   "Bearer sk-platform-key",
		"X-Api-Key":       "sk-platform-key",
		"Cookie":          "JSESSIONID=abc",
		"Content-Type":    "application/json",
		"Accept-Encoding": "gzip",
		"X-Biz-Trace":     "t-1",
	})
	body := []byte(`{"id":"157904474_05","audio":{"aid":"Oa","uri":"http://10.30.184.99:29010/a.mp3"}}`)

	result, err := svc.ForwardCustomPassthrough(context.Background(), c, passthroughTestAccount("http://192.0.2.12:33720", ""), "asr-process", "/tuling/asrc/v3/process", body)
	require.NoError(t, err)

	req := upstream.request
	require.Equal(t, http.MethodPost, req.Method)
	require.Equal(t, "http://192.0.2.12:33720/tuling/asrc/v3/process?trace=1", req.URL.String())
	forwarded, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, forwarded, "body must be forwarded byte for byte")
	require.Empty(t, req.Header.Get("Authorization"), "the platform key must never reach the upstream")
	require.Empty(t, req.Header.Get("X-Api-Key"))
	require.Empty(t, req.Header.Get("Accept-Encoding"))
	require.Equal(t, "JSESSIONID=abc", req.Header.Get("Cookie"))
	require.Equal(t, "t-1", req.Header.Get("X-Biz-Trace"))

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, upstreamBody, w.Body.String())
	require.Equal(t, "asr-process", result.Model)
	require.Zero(t, result.Usage.InputTokens)
	require.Equal(t, "/tuling/asrc/v3/process", GetActualOpenAIUpstreamEndpoint(c))
}

func TestForwardCustomPassthroughUpstreamKeyAndErrorStatus(t *testing.T) {
	upstream := &grokMediaContentUpstreamStub{response: &http.Response{
		StatusCode: http.StatusUnprocessableEntity,
		Header:     http.Header{"Content-Type": []string{"text/plain"}},
		Body:       io.NopCloser(bytes.NewReader([]byte("bad audio"))),
	}}
	svc := passthroughTestService(upstream)
	c, w := grokMediaContentTestContext(http.MethodPost, "/x/qwen3-reranker-0.6b", map[string]string{"Authorization": "Bearer sk-platform-key"})

	_, err := svc.ForwardCustomPassthrough(context.Background(), c, passthroughTestAccount("http://192.0.2.7:8911/qwen3/v1/rerank", "upstream-key"), "qwen3-reranker-0.6b", "", []byte(`{}`))
	require.NoError(t, err, "an upstream answer is the caller's, error statuses included")
	require.Equal(t, "Bearer upstream-key", upstream.request.Header.Get("Authorization"), "the account key replaces the platform key")
	require.Equal(t, "http://192.0.2.7:8911/qwen3/v1/rerank", upstream.request.URL.String())
	require.Equal(t, http.StatusUnprocessableEntity, w.Code)
	require.Equal(t, "bad audio", w.Body.String())
	require.Equal(t, "text/plain", w.Header().Get("Content-Type"))
}

type passthroughFailingUpstream struct{ grokMediaContentUpstreamStub }

func (s *passthroughFailingUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	s.request = req
	return nil, errors.New("dial tcp 192.0.2.35:8001: connect: connection refused")
}

func TestForwardCustomPassthroughTransportFailureFailsOver(t *testing.T) {
	svc := passthroughTestService(&passthroughFailingUpstream{})
	c, w := grokMediaContentTestContext(http.MethodPost, "/x/whisper-asr", nil)
	_, err := svc.ForwardCustomPassthrough(context.Background(), c, passthroughTestAccount("http://192.0.2.35:8001/gc_tele/asr", ""), "whisper-asr", "", []byte(`{}`))
	var failover *UpstreamFailoverError
	require.ErrorAs(t, err, &failover)
	require.Equal(t, 0, w.Body.Len(), "nothing is written before failover")
}

func TestForwardCustomPassthroughRejectsNonPassthroughAccount(t *testing.T) {
	svc := passthroughTestService(&grokMediaContentUpstreamStub{})
	c, _ := grokMediaContentTestContext(http.MethodPost, "/x/m", nil)
	ordinary := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "k", "base_url": "http://h:1"}}
	_, err := svc.ForwardCustomPassthrough(context.Background(), c, ordinary, "m", "", nil)
	require.Error(t, err)
}
