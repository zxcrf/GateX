package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/jsoncanon"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func gjsonRaw(body []byte, path string) string { return gjson.GetBytes(body, path).Raw }
func gjsonStr(body []byte, path string) string { return gjson.GetBytes(body, path).String() }

// canonSettingRepoStub is an in-memory SettingRepository for the 对话重排 tests.
type canonSettingRepoStub struct {
	mu       sync.Mutex
	values   map[string]string
	getErr   error
	getCalls int
}

func (r *canonSettingRepoStub) Get(context.Context, string) (*Setting, error) {
	return nil, errors.New("not implemented")
}
func (r *canonSettingRepoStub) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.values[key], nil
}
func (r *canonSettingRepoStub) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.values[key] = value
	return nil
}
func (r *canonSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getCalls++
	if r.getErr != nil {
		return nil, r.getErr
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *canonSettingRepoStub) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}
func (r *canonSettingRepoStub) GetAll(context.Context) (map[string]string, error) {
	return nil, errors.New("not implemented")
}
func (r *canonSettingRepoStub) Delete(context.Context, string) error { return nil }

type canonLogCaptureSink struct {
	mu     sync.Mutex
	events []*logger.LogEvent
}

func (s *canonLogCaptureSink) WriteLogEvent(event *logger.LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *canonLogCaptureSink) matching(msg string) []*logger.LogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*logger.LogEvent
	for _, ev := range s.events {
		if ev != nil && ev.Message == msg {
			out = append(out, ev)
		}
	}
	return out
}

func setupCanonLoggerSink(t *testing.T) *canonLogCaptureSink {
	t.Helper()
	require.NoError(t, logger.Init(logger.InitOptions{Level: "debug", Format: "json", Output: logger.OutputOptions{ToStdout: false}}))
	sink := &canonLogCaptureSink{}
	logger.SetSink(sink)
	t.Cleanup(func() {
		logger.SetSink(nil)
		_ = logger.Init(logger.InitOptions{Level: "info", Format: "json", Output: logger.OutputOptions{ToStdout: false}})
	})
	return sink
}

func newCanonTestService(t *testing.T, values map[string]string) (*OpenAIGatewayService, *canonSettingRepoStub) {
	t.Helper()
	ResetCanonicalizeToolCallArgumentsCacheForTest()
	t.Cleanup(ResetCanonicalizeToolCallArgumentsCacheForTest)
	repo := &canonSettingRepoStub{values: values}
	return &OpenAIGatewayService{settingService: NewSettingService(repo, &config.Config{})}, repo
}

const canonTestBody = `{"model":"m","tools":[{"type":"function","function":{"name":"read","parameters":{"z":1,"a":"secret-param-val"}}}],"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"b\":2,\"a\":\"secret-arg-val\"}"}}]}]}`

func TestCanonicalizeChatCompletionsBodyIfEnabled(t *testing.T) {
	ctx := context.Background()
	body := []byte(canonTestBody)

	t.Run("default off returns the original slice without allocating", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{})
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 178, body)
		require.Same(t, &body[0], &out[0])
		allocs := testing.AllocsPerRun(20, func() {
			_ = svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 178, body)
		})
		require.Zero(t, allocs)
	})

	t.Run("shadow in the database is treated as off", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{
			SettingKeyCanonicalizeToolCallArgumentsMode:      "shadow",
			SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: "178",
		})
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 178, body)
		require.Same(t, &body[0], &out[0])
	})

	t.Run("allowlist rewrites listed keys only", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{
			SettingKeyCanonicalizeToolCallArgumentsMode:      "allowlist",
			SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: "178, 204",
		})
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 178, body)
		require.Contains(t, string(out), `{"a":"secret-param-val","z":1}`)
		require.Contains(t, string(out), `"arguments":"{\"a\":\"secret-arg-val\",\"b\":2}"`)

		other := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 999, body)
		require.Same(t, &body[0], &other[0])
	})

	t.Run("all rewrites every key and logs stats without body content", func(t *testing.T) {
		sink := setupCanonLoggerSink(t)
		svc, _ := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 999, body)
		require.Contains(t, string(out), `{"a":"secret-param-val","z":1}`)

		evs := sink.matching("openai_chat_completions.canonicalize_tool_args")
		require.Len(t, evs, 1)
		require.Equal(t, "debug", evs[0].Level)
		for _, v := range evs[0].Fields {
			s := fmt.Sprint(v)
			require.NotContains(t, s, "secret-param-val")
			require.NotContains(t, s, "secret-arg-val")
		}
	})

	t.Run("bodies without tools are passed through", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})
		plain := []byte(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, plain)
		require.Same(t, &plain[0], &out[0])
	})

	t.Run("invalid JSON fails open", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})
		bad := []byte(`{"tools":[{"function":{"parameters":{"b":1,"a":2}}}]`)
		out := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, bad)
		require.Equal(t, bad, out)
	})
}

func TestCanonicalizeToolCallArgumentsSettings(t *testing.T) {
	ctx := context.Background()

	t.Run("set validates, persists and takes effect locally at once", func(t *testing.T) {
		svc, repo := newCanonTestService(t, map[string]string{})
		settings := svc.settingService

		require.False(t, settings.ShouldCanonicalizeToolCallArguments(ctx, 7))

		_, err := settings.SetCanonicalizeToolCallArgumentsSettings(ctx, &CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeAllowlist})
		require.Error(t, err, "allowlist needs keys")
		_, err = settings.SetCanonicalizeToolCallArgumentsSettings(ctx, &CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeShadow, APIKeyIDs: []int64{1}})
		require.Error(t, err, "shadow is not offered")
		_, err = settings.SetCanonicalizeToolCallArgumentsSettings(ctx, &CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeAll, APIKeyIDs: []int64{-1}})
		require.Error(t, err, "ids must be positive")

		got, err := settings.SetCanonicalizeToolCallArgumentsSettings(ctx, &CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeAllowlist, APIKeyIDs: []int64{9, 7, 9}})
		require.NoError(t, err)
		require.Equal(t, []int64{7, 9}, got.APIKeyIDs)
		require.Equal(t, "allowlist", repo.values[SettingKeyCanonicalizeToolCallArgumentsMode])
		require.Equal(t, "7,9", repo.values[SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs])
		require.True(t, settings.ShouldCanonicalizeToolCallArguments(ctx, 7))
		require.False(t, settings.ShouldCanonicalizeToolCallArguments(ctx, 8))

		read, err := settings.GetCanonicalizeToolCallArgumentsSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, jsoncanon.ModeAllowlist, read.Mode)
		require.Equal(t, []int64{7, 9}, read.APIKeyIDs)

		_, err = settings.SetCanonicalizeToolCallArgumentsSettings(ctx, &CanonicalizeToolCallArgumentsSettings{Mode: jsoncanon.ModeOff})
		require.NoError(t, err)
		require.False(t, settings.ShouldCanonicalizeToolCallArguments(ctx, 7))
	})

	t.Run("hot path reads the database once per TTL", func(t *testing.T) {
		svc, repo := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})
		for i := 0; i < 50; i++ {
			require.True(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, int64(i)))
		}
		require.Equal(t, 1, repo.getCalls)
	})

	t.Run("a database error with no prior value means off", func(t *testing.T) {
		svc, repo := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})
		repo.getErr = errors.New("db down")
		require.False(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 1))
	})

	t.Run("bad list entries are skipped", func(t *testing.T) {
		ids := parseCanonicalizeAPIKeyIDs(" 3, x, -1, ,4")
		require.Equal(t, []int64{3, 4}, sortedCanonicalizeAPIKeyIDs(ids))
		require.Empty(t, strings.TrimSpace(""))
	})

	t.Run("a change written by another instance is picked up once the cache expires", func(t *testing.T) {
		svc, repo := newCanonTestService(t, map[string]string{})
		require.False(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 5))

		// another replica saves "all": this replica still serves its cached "off" ...
		require.NoError(t, repo.SetMultiple(ctx, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"}))
		require.False(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 5))

		// ... until its cache entry expires
		expireCanonicalizeCacheForTest()
		require.True(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 5))
	})

	t.Run("a database error keeps the last known setting", func(t *testing.T) {
		svc, repo := newCanonTestService(t, map[string]string{
			SettingKeyCanonicalizeToolCallArgumentsMode:      "allowlist",
			SettingKeyCanonicalizeToolCallArgumentsAPIKeyIDs: "5",
		})
		require.True(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 5))
		repo.getErr = errors.New("db down")
		expireCanonicalizeCacheForTest()
		require.True(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 5))
		require.False(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 6))
	})

	t.Run("an unknown mode in the database means off", func(t *testing.T) {
		svc, _ := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "ALL!!"})
		require.False(t, svc.settingService.ShouldCanonicalizeToolCallArguments(ctx, 1))
		got, err := svc.settingService.GetCanonicalizeToolCallArgumentsSettings(ctx)
		require.NoError(t, err)
		require.Equal(t, jsoncanon.ModeOff, got.Mode)
		require.Equal(t, []int64{}, got.APIKeyIDs)
	})

	t.Run("a nil service never canonicalizes", func(t *testing.T) {
		var s *SettingService
		require.False(t, s.ShouldCanonicalizeToolCallArguments(ctx, 1))
		_, err := s.GetCanonicalizeToolCallArgumentsSettings(ctx)
		require.Error(t, err)
		var gw *OpenAIGatewayService
		body := []byte(canonTestBody)
		require.Equal(t, body, gw.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, body))
	})
}

func expireCanonicalizeCacheForTest() {
	if cached, ok := canonicalizeToolArgsCache.Load().(*cachedCanonicalizeToolArgsSettings); ok && cached != nil {
		canonicalizeToolArgsCache.Store(&cachedCanonicalizeToolArgsSettings{mode: cached.mode, apiKeyIDs: cached.apiKeyIDs})
	}
}

// TestCanonicalizeChatCompletions_PromptCacheStability is the point of the feature: two turns of
// one conversation whose clients serialized the same tools / arguments with different key orders
// must reach the upstream with byte-identical prefixes, and the rewrite must not change meaning.
func TestCanonicalizeChatCompletions_PromptCacheStability(t *testing.T) {
	ctx := context.Background()
	svc, _ := newCanonTestService(t, map[string]string{SettingKeyCanonicalizeToolCallArgumentsMode: "all"})

	turnA := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"read","description":"d","parameters":{"type":"object","properties":{"path":{"type":"string"},"limit":{"type":"integer"}},"required":["path"]}}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"/a\",\"limit\":10,\"opts\":{\"z\":true,\"a\":[3,1]}}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`)
	turnB := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"read","description":"d","parameters":{"required":["path"],"properties":{"limit":{"type":"integer"},"path":{"type":"string"}},"type":"object"}}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"opts\":{\"a\":[3,1],\"z\":true},\"limit\":10,\"path\":\"/a\"}"}}]},{"role":"tool","tool_call_id":"c1","content":"ok"}]}`)
	require.NotEqual(t, turnA, turnB)

	outA := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, turnA)
	outB := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, turnB)
	require.Equal(t, string(outA), string(outB), "different key orders must produce identical upstream bytes")

	// same meaning: tools and parsed arguments are equal JSON before and after
	require.JSONEq(t, gjsonRaw(turnA, "tools"), gjsonRaw(outA, "tools"))
	require.JSONEq(t, gjsonStr(turnA, "messages.1.tool_calls.0.function.arguments"), gjsonStr(outA, "messages.1.tool_calls.0.function.arguments"))
	// array order is meaningful and is kept
	require.Contains(t, gjsonStr(outA, "messages.1.tool_calls.0.function.arguments"), `[3,1]`)
	// everything outside tools / tool_calls arguments is untouched
	require.Equal(t, gjsonRaw(turnA, "messages.0"), gjsonRaw(outA, "messages.0"))
	require.Equal(t, gjsonRaw(turnA, "messages.2"), gjsonRaw(outA, "messages.2"))
	require.Equal(t, "m", gjsonStr(outA, "model"))

	// idempotent: a canonical body is passed through as is
	again := svc.CanonicalizeChatCompletionsBodyIfEnabled(ctx, 1, outA)
	require.Equal(t, string(outA), string(again))
}
