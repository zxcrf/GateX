package handler

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type canonHandlerSettingRepoStub struct {
	mu     sync.Mutex
	values map[string]string
}

func (s *canonHandlerSettingRepoStub) Get(_ context.Context, key string) (*service.Setting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.values[key]; ok {
		return &service.Setting{Key: key, Value: v}, nil
	}
	return nil, service.ErrSettingNotFound
}

func (s *canonHandlerSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (s *canonHandlerSettingRepoStub) Set(context.Context, string, string) error {
	return nil
}

func (s *canonHandlerSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := s.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (s *canonHandlerSettingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.values == nil {
		s.values = make(map[string]string, len(settings))
	}
	for k, v := range settings {
		s.values[k] = v
	}
	return nil
}

func (s *canonHandlerSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	panic("unexpected GetAll")
}

func (s *canonHandlerSettingRepoStub) Delete(context.Context, string) error {
	panic("unexpected Delete")
}

type canonCapturedRequest struct {
	accountID int64
	path      string
	body      []byte
}

type canonFailoverUpstream struct {
	service.HTTPUpstream
	mu       sync.Mutex
	requests []canonCapturedRequest
	failID   int64
}

func (u *canonFailoverUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	u.requests = append(u.requests, canonCapturedRequest{
		accountID: accountID,
		path:      req.URL.Path,
		body:      bytes.Clone(body),
	})
	u.mu.Unlock()

	if accountID == u.failID {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"upstream temporary 502","type":"server_error"}}`)),
		}, nil
	}

	okPayload := `{"id":"chatcmpl_canon_test","object":"chat.completion","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(okPayload)),
	}, nil
}

type canonSink struct {
	mu     sync.Mutex
	events []*logger.LogEvent
}

func (s *canonSink) WriteLogEvent(ev *logger.LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
}

func (s *canonSink) countMessage(msg string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ev := range s.events {
		if ev != nil && ev.Message == msg {
			n++
		}
	}
	return n
}

type canonFallbackRoutingEngine struct {
	fallbackModels []string
}

func (f *canonFallbackRoutingEngine) RankCandidates(_ context.Context, in service.GatexRoutingInput) service.GatexRoutingOutput {
	ids := make([]int64, 0, len(in.Candidates))
	for _, c := range in.Candidates {
		ids = append(ids, c.AccountID)
	}
	return service.GatexRoutingOutput{OrderedIDs: ids}
}

func (f *canonFallbackRoutingEngine) AllowSticky(string, int64, int64, bool, bool, bool, int) (bool, bool) {
	return true, false
}

func (f *canonFallbackRoutingEngine) ReleaseProbes([]int64) {}

func (f *canonFallbackRoutingEngine) ModelFallbackEnabled(int64) bool {
	return len(f.fallbackModels) > 0
}

func (f *canonFallbackRoutingEngine) ResolveFallbackModels(string, int64) []string {
	return append([]string(nil), f.fallbackModels...)
}

func (f *canonFallbackRoutingEngine) RecordOutcome(int64, bool, *int, int, int) {}

func newCanonHandlerHarness(t *testing.T, settings map[string]string, failAccountID int64) (*OpenAIGatewayHandler, *canonFailoverUpstream, *service.APIKey, *canonSink) {
	h, upstream, key, sink, _ := newCanonHandlerHarnessWithSettings(t, settings, failAccountID)
	return h, upstream, key, sink
}

func newCanonHandlerHarnessWithSettings(t *testing.T, settings map[string]string, failAccountID int64) (*OpenAIGatewayHandler, *canonFailoverUpstream, *service.APIKey, *canonSink, *service.SettingService) {
	t.Helper()
	service.ResetCanonicalizeToolCallArgumentsCacheForTest()
	t.Cleanup(service.ResetCanonicalizeToolCallArgumentsCacheForTest)

	require.NoError(t, logger.Init(logger.InitOptions{
		Level:  "debug",
		Format: "json",
		Output: logger.OutputOptions{ToStdout: false},
	}))
	sink := &canonSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.MaxAccountSwitches = 2

	accounts := []service.Account{
		{
			ID:          1,
			Name:        "raw-cc-1",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Priority:    1,
			Credentials: map[string]any{
				"api_key":       "test-key-1",
				"base_url":      "https://upstream-1.example.test",
				"model_mapping": map[string]any{"gpt-test": "gpt-test"},
			},
			Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
		},
		{
			ID:          2,
			Name:        "raw-cc-2",
			Platform:    service.PlatformOpenAI,
			Type:        service.AccountTypeAPIKey,
			Status:      service.StatusActive,
			Schedulable: true,
			Priority:    2,
			Credentials: map[string]any{
				"api_key":       "test-key-2",
				"base_url":      "https://upstream-2.example.test",
				"model_mapping": map[string]any{"gpt-test": "gpt-test", "gpt-fallback": "gpt-fallback"},
			},
			Extra: map[string]any{openai_compat.ExtraKeyResponsesMode: string(openai_compat.ResponsesSupportModeForceChatCompletions)},
		},
	}

	repo := &openAIWSFailoverHandlerAccountRepoStub{accounts: accounts}
	upstream := &canonFailoverUpstream{failID: failAccountID}
	billing := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billing.Stop)

	settingRepo := &canonHandlerSettingRepoStub{values: settings}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	var cache service.GatewayCache
	gatewaySvc := service.NewOpenAIGatewayService(
		repo, nil, nil, nil, nil, nil, cache, cfg,
		nil, nil, service.NewBillingService(cfg, nil), nil, billing,
		upstream, &service.DeferredService{}, nil, nil, nil, nil, nil, settingSvc, nil,
	)

	h := NewOpenAIGatewayHandler(
		gatewaySvc,
		service.NewConcurrencyService(nil),
		billing,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg),
		nil, nil, nil, nil, cfg,
	)

	groupID := int64(7)
	apiKey := &service.APIKey{
		ID:      178,
		GroupID: &groupID,
		User:    &service.User{ID: 1001, Status: service.StatusActive},
		Group:   &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
	}
	return h, upstream, apiKey, sink, settingSvc
}

func newCanonChatRequestContext(apiKey *service.APIKey, rawBody []byte) (*gin.Context, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(rawBody))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(string(middleware.ContextKeyAPIKey), apiKey)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: apiKey.User.ID, Concurrency: 0})
	return c, rec
}

func TestOpenAIChatCompletions_Canonicalize(t *testing.T) {
	gin.SetMode(gin.TestMode)

	inboundOriginal := []byte(`{"model":"gpt-test","stream":false,"tools":[{"type":"function","function":{"name":"read","parameters":{"z":1,"a":2}}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"z\":9,\"a\":1}"}}]}]}`)
	inboundBackup := bytes.Clone(inboundOriginal)

	t.Run("off forwards the body untouched", func(t *testing.T) {
		h, upstream, key, sink := newCanonHandlerHarness(t, map[string]string{}, 0)
		c, rec := newCanonChatRequestContext(key, bytes.Clone(inboundOriginal))
		h.ChatCompletions(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.requests, 1)
		require.Equal(t, gjson.GetBytes(inboundBackup, "tools").Raw, gjson.GetBytes(upstream.requests[0].body, "tools").Raw)
		require.Equal(t, gjson.GetBytes(inboundBackup, "messages").Raw, gjson.GetBytes(upstream.requests[0].body, "messages").Raw)
		require.Zero(t, sink.countMessage("openai_chat_completions.canonicalize_tool_args"))
	})

	t.Run("allowlist key not listed forwards the body untouched", func(t *testing.T) {
		h, upstream, key, _ := newCanonHandlerHarness(t, map[string]string{
			service.SettingKeyCanonicalizeToolCallArgumentsMode:      "allowlist",
			service.SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: "999",
		}, 0)
		c, rec := newCanonChatRequestContext(key, bytes.Clone(inboundOriginal))
		h.ChatCompletions(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, gjson.GetBytes(inboundBackup, "tools").Raw, gjson.GetBytes(upstream.requests[0].body, "tools").Raw)
	})

	t.Run("allowlist canonicalizes once outside the failover loop and reuses it across retries", func(t *testing.T) {
		h, upstream, key, sink := newCanonHandlerHarness(t, map[string]string{
			service.SettingKeyCanonicalizeToolCallArgumentsMode:      "allowlist",
			service.SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: "178",
		}, 1)

		reqBody := bytes.Clone(inboundOriginal)
		c, rec := newCanonChatRequestContext(key, reqBody)
		h.ChatCompletions(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.requests, 2, "1 failure + 1 failover retry")
		require.NotEqual(t, upstream.requests[0].accountID, upstream.requests[1].accountID)
		for idx, req := range upstream.requests {
			require.Contains(t, gjson.GetBytes(req.body, "tools").Raw, `"parameters":{"a":2,"z":1}`, "attempt %d", idx)
			require.Contains(t, gjson.GetBytes(req.body, "messages").Raw, `"arguments":"{\"a\":1,\"z\":9}"`, "attempt %d", idx)
		}
		require.Equal(t, 1, sink.countMessage("openai_chat_completions.canonicalize_tool_args"))
		require.Equal(t, inboundBackup, reqBody, "the inbound body must stay untouched")
	})

	t.Run("all mode passes a body without tools through byte for byte", func(t *testing.T) {
		h, upstream, key, _ := newCanonHandlerHarness(t, map[string]string{
			service.SettingKeyCanonicalizeToolCallArgumentsMode: "all",
		}, 0)
		plain := []byte(`{"model":"gpt-test","stream":false,"messages":[{"role":"user","content":"hi"}],"temperature":0.2}`)
		c, rec := newCanonChatRequestContext(key, bytes.Clone(plain))
		h.ChatCompletions(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.requests, 1)
		require.Equal(t, gjson.GetBytes(plain, "messages").Raw, gjson.GetBytes(upstream.requests[0].body, "messages").Raw)
		require.Equal(t, 0.2, gjson.GetBytes(upstream.requests[0].body, "temperature").Float())
	})

	t.Run("a setting saved at runtime applies to the next request", func(t *testing.T) {
		h, upstream, key, _, settingSvc := newCanonHandlerHarnessWithSettings(t, map[string]string{}, 0)
		c, _ := newCanonChatRequestContext(key, bytes.Clone(inboundOriginal))
		h.ChatCompletions(c)
		require.Equal(t, gjson.GetBytes(inboundBackup, "tools").Raw, gjson.GetBytes(upstream.requests[0].body, "tools").Raw)

		_, err := settingSvc.SetCanonicalizeToolCallArgumentsSettings(context.Background(), &service.CanonicalizeToolCallArgumentsSettings{
			Mode: "allowlist", APIKeyIDs: []int64{key.ID},
		})
		require.NoError(t, err)
		c, _ = newCanonChatRequestContext(key, bytes.Clone(inboundOriginal))
		h.ChatCompletions(c)
		require.Contains(t, gjson.GetBytes(upstream.requests[1].body, "tools").Raw, `"parameters":{"a":2,"z":1}`)

		_, err = settingSvc.SetCanonicalizeToolCallArgumentsSettings(context.Background(), &service.CanonicalizeToolCallArgumentsSettings{Mode: "off"})
		require.NoError(t, err)
		c, _ = newCanonChatRequestContext(key, bytes.Clone(inboundOriginal))
		h.ChatCompletions(c)
		require.Equal(t, gjson.GetBytes(inboundBackup, "tools").Raw, gjson.GetBytes(upstream.requests[2].body, "tools").Raw)
	})

	t.Run("cross-model fallback preserves canonicalized tools and arguments", func(t *testing.T) {
		service.SetGatexRoutingEngine(&canonFallbackRoutingEngine{fallbackModels: []string{"gpt-fallback"}})
		t.Cleanup(func() { service.SetGatexRoutingEngine(nil) })

		h, upstream, key, _ := newCanonHandlerHarness(t, map[string]string{
			service.SettingKeyCanonicalizeToolCallArgumentsMode: "all",
		}, 0)

		missingModelReq := []byte(`{"model":"gpt-missing","stream":false,"tools":[{"type":"function","function":{"name":"read","parameters":{"z":1,"a":2}}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"z\":9,\"a\":1}"}}]}]}`)
		origBackup := bytes.Clone(missingModelReq)
		c, rec := newCanonChatRequestContext(key, missingModelReq)
		h.ChatCompletions(c)

		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Len(t, upstream.requests, 1)
		require.Equal(t, "gpt-fallback", gjson.GetBytes(upstream.requests[0].body, "model").String())
		require.Contains(t, gjson.GetBytes(upstream.requests[0].body, "tools").Raw, `"parameters":{"a":2,"z":1}`)
		require.Contains(t, gjson.GetBytes(upstream.requests[0].body, "messages").Raw, `"arguments":"{\"a\":1,\"z\":9}"`)
		require.Equal(t, origBackup, missingModelReq)
	})
}
