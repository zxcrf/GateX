//go:build unit

package providers

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/reasoning"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func ip(v int) *int { return &v }

func selfHosted() CreateInput {
	return CreateInput{Kind: KindSelfHosted, Name: " Qwen3 内部 ", Platform: "openai", BaseURL: "http://10.0.0.5:8000/v1", APIKey: "sk-x",
		Models: []ModelInput{{Code: " Qwen3-32B ", Upstream: " Qwen/Qwen3-32B ", ContextWindow: 32768}}}
}

func vendor() CreateInput {
	return CreateInput{Kind: KindVendor, Name: "DeepSeek 主账号", Platform: "deepseek", Vendor: "deepseek", VendorName: "DeepSeek",
		BaseURL: "https://api.deepseek.com", APIKey: "sk-y",
		Models: []ModelInput{{Code: "deepseek-chat", Upstream: "deepseek-chat"}, {Code: "deepseek-r1", Upstream: "deepseek-reasoner", ModelType: "chat"}}}
}

func field(t *testing.T, err error) string {
	t.Helper()
	var ie *InputError
	require.True(t, errors.As(err, &ie), "%v", err)
	require.ErrorIs(t, err, ErrInvalidInput)
	return ie.Field
}

func TestNormalizeCreate(t *testing.T) {
	in := selfHosted()
	mode, err := in.normalize()
	require.NoError(t, err)
	require.Empty(t, mode)
	require.Equal(t, "Qwen3 内部", in.Name)
	require.Equal(t, []ModelInput{{Code: "qwen3-32b", Upstream: "Qwen/Qwen3-32B", ModelType: "chat", ContextWindow: 32768}}, in.Models)

	v := vendor()
	mode, err = v.normalize()
	require.NoError(t, err)
	require.Equal(t, ModePayG, mode, "native CN platforms default to pay-as-you-go")

	cases := []struct {
		name  string
		edit  func(*CreateInput)
		field string
	}{
		{"kind", func(c *CreateInput) { c.Kind = "external" }, "kind"},
		{"self-hosted on a CN platform", func(c *CreateInput) { c.Platform = "deepseek" }, "platform"},
		{"two models self-hosted", func(c *CreateInput) { c.Models = append(c.Models, ModelInput{Code: "b", Upstream: "b"}) }, "models"},
		{"no models", func(c *CreateInput) { c.Models = nil }, "models"},
		{"name", func(c *CreateInput) { c.Name = " " }, "name"},
		{"vendor on self-hosted", func(c *CreateInput) { c.Vendor = "x" }, "vendor"},
		{"base url", func(c *CreateInput) { c.BaseURL = "ftp://x" }, "base_url"},
		{"base url with user", func(c *CreateInput) { c.BaseURL = "https://u:p@x" }, "base_url"},
		{"api key", func(c *CreateInput) { c.APIKey = "" }, "api_key"},
		{"api key spaces", func(c *CreateInput) { c.APIKey = "a b" }, "api_key"},
		{"metrics", func(c *CreateInput) { c.MetricsURL = "host:9000/metrics" }, "metrics_url"},
		{"code", func(c *CreateInput) { c.Models[0].Code = "a:b" }, "models.0.code"},
		{"upstream", func(c *CreateInput) { c.Models[0].Upstream = "a b" }, "models.0.upstream"},
		{"upstream wildcard", func(c *CreateInput) { c.Models[0].Upstream = "gpt-*" }, "models.0.upstream"},
		{"type", func(c *CreateInput) { c.Models[0].ModelType = "tts" }, "models.0.model_type"},
		{"context", func(c *CreateInput) { c.Models[0].ContextWindow = -1 }, "models.0.context_window"},
		{"concurrency", func(c *CreateInput) { c.Schedule.Concurrency = ip(0) }, "concurrency"},
		{"load factor", func(c *CreateInput) { c.Schedule.LoadFactor = ip(10001) }, "load_factor"},
		{"mode off CN", func(c *CreateInput) { c.AccountMode = "payg" }, "account_mode"},
	}
	for _, tc := range cases {
		in := selfHosted()
		tc.edit(&in)
		_, err := in.normalize()
		require.Equal(t, tc.field, field(t, err), tc.name)
	}

	vcases := []struct {
		name  string
		edit  func(*CreateInput)
		field string
	}{
		{"vendor id", func(c *CreateInput) { c.Vendor = "Deep Seek" }, "vendor"},
		{"duplicate code", func(c *CreateInput) { c.Models[1].Code = "DeepSeek-Chat" }, "models.1.code"},
		{"deepseek coding", func(c *CreateInput) { c.AccountMode = "coding" }, "account_mode"},
		{"gemini slash", func(c *CreateInput) { c.Platform = "gemini"; c.Models[0].Code = "google/gemini" }, "models.0.code"},
	}
	for _, tc := range vcases {
		in := vendor()
		tc.edit(&in)
		_, err := in.normalize()
		require.Equal(t, tc.field, field(t, err), tc.name)
	}
	z := vendor()
	z.Platform, z.AccountMode = "zhipu", "coding"
	mode, err = z.normalize()
	require.NoError(t, err)
	require.Equal(t, ModeCoding, mode)
}

// An edit replaces the codes GateX manages and keeps every other key
// (publication may add its own).
func TestMergeMapping(t *testing.T) {
	current := map[string]any{"a": "up-a", "b": "up-b", "published-x": "up-b"}
	got := mergeMapping(current, []ModelMeta{{Code: "a"}, {Code: "b"}}, []ModelInput{{Code: "b", Upstream: "up-b2"}, {Code: "c", Upstream: "up-c"}})
	require.Equal(t, map[string]any{"b": "up-b2", "c": "up-c", "published-x": "up-b"}, got)
	require.Equal(t, map[string]any{"a": "up-a", "b": "up-b", "published-x": "up-b"}, current, "the input is not changed")
}

func TestModelsOf(t *testing.T) {
	creds := map[string]any{"model_mapping": map[string]any{"m1": "up-1", "gpt-*": "gpt-4o", "plain": "", "m2": "up-2"}}
	row := &Row{Kind: KindVendor, Models: []ModelMeta{{Code: "m2", ModelType: "embedding", ContextWindow: 8192}, {Code: "gone", ModelType: "chat"}}}
	require.Equal(t, []Model{{Code: "m2", Upstream: "up-2", ModelType: "embedding", ContextWindow: 8192}, {Code: "gone", ModelType: "chat"}}, modelsOf(row, creds),
		"the managed codes only, in the row's order; a key removed upstream shows no upstream model")
}

func TestPublishedConflicts(t *testing.T) {
	pub := map[string]string{"a": "up-a", "b": "up-b", "x": "up-x"}
	current := map[string]string{"a": "up-a", "b": "up-b", "x": "up-x", "c": "up-c"}
	prev := []ModelMeta{{Code: "a"}, {Code: "b"}, {Code: "c"}}
	// x is published but unmanaged (an entry the catalog wrote earlier): the
	// edit keeps it, so it is no conflict.
	require.Empty(t, publishedConflicts(pub, current, prev, []ModelInput{{Code: "a", Upstream: "up-a"}, {Code: "b", Upstream: "up-b"}}))
	require.Empty(t, publishedConflicts(pub, current, prev, []ModelInput{{Code: "a", Upstream: "up-a"}, {Code: "b", Upstream: "up-b"}, {Code: "d", Upstream: "up-d"}}),
		"other codes are free")
	require.Equal(t, []string{"a", "b"}, publishedConflicts(pub, current, prev, []ModelInput{{Code: "b", Upstream: "up-b2"}}),
		"a removed, b sent elsewhere")
	require.Equal(t, []string{"x"}, publishedConflicts(pub, current, prev, []ModelInput{{Code: "a", Upstream: "up-a"}, {Code: "b", Upstream: "up-b"}, {Code: "x", Upstream: "other"}}),
		"taking over a published key with another upstream changes it")
}

func TestOpenAIExtra(t *testing.T) {
	in := map[string]any{"keep": 1, extraResponsesMode: modeChatOnly, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}
	official := openAIExtra(in, ProtocolResponses, "https://api.openai.com/v1")
	require.Equal(t, map[string]any{"keep": 1, extraResponsesMode: modeResponses, extraWSv2: true}, official)
	compat := openAIExtra(official, ProtocolChat, "http://10.0.0.5:8000/v1")
	require.Equal(t, map[string]any{"keep": 1, extraResponsesMode: modeChatOnly, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}, compat,
		"chat-only: out of WS, the WS flag gone")
	vllmResponses := openAIExtra(nil, ProtocolResponses, "http://10.0.0.5:8000/v1")
	require.Equal(t, map[string]any{extraResponsesMode: modeResponses, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}, vllmResponses,
		"a Responses server other than OpenAI's own: out of WS too")
	officialChat := openAIExtra(official, ProtocolChat, "https://api.openai.com/v1")
	require.Equal(t, map[string]any{"keep": 1, extraResponsesMode: modeChatOnly, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}, officialChat,
		"OpenAI's own API on Chat Completions: no WS")
	moved := openAIExtra(official, ProtocolResponses, "https://gateway.example.com/v1")
	require.Equal(t, vllmResponses[extraWSForceHTTP], moved[extraWSForceHTTP], "a base URL moved off api.openai.com leaves WS")
	require.NotContains(t, moved, extraWSv2)
	require.Equal(t, map[string]any{"keep": 1, extraResponsesMode: modeChatOnly, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}, in, "the input is not changed")

	require.Equal(t, ProtocolResponses, defaultProtocol("https://api.openai.com/v1"))
	require.Equal(t, ProtocolChat, defaultProtocol("http://10.0.0.5:8000/v1"))
	require.Equal(t, ProtocolChat, protocolOf("openai", nil, compat))
	require.Equal(t, ProtocolResponses, protocolOf("openai", nil, official))
	require.Equal(t, ProtocolResponses, protocolOf("openai", nil, nil), "unprobed: Responses, as upstream routes it")
	require.Equal(t, ProtocolChat, protocolOf("openai", nil, map[string]any{"openai_responses_supported": false}), "the probe said no")
	require.Equal(t, "", protocolOf("deepseek", nil, compat))

	passthrough := openAIExtra(nil, ProtocolPassthrough, "http://192.0.2.35:8001/gc_tele/asr")
	require.Equal(t, map[string]any{extraResponsesMode: modeChatOnly, extraWSForceHTTP: true, extraWSv2Mode: wsModeOff}, passthrough,
		"passthrough: no Responses, out of WS")
	require.Equal(t, ProtocolPassthrough, protocolOf("openai", map[string]any{capabilitiesKey: []any{"passthrough"}}, passthrough),
		"read back from the capabilities as stored (JSON: []any)")
	require.Equal(t, "", protocolOf("deepseek", map[string]any{capabilitiesKey: []any{"passthrough"}}, nil))
}

func TestWithProtocolCreds(t *testing.T) {
	creds := map[string]any{"base_url": "http://h:1"}
	withProtocolCreds(creds, ProtocolPassthrough)
	require.Equal(t, []string{"passthrough"}, creds[capabilitiesKey])
	require.True(t, isPassthroughCreds(creds))

	withProtocolCreds(creds, ProtocolChat)
	require.NotContains(t, creds, capabilitiesKey, "leaving passthrough restores the default capabilities")

	other := map[string]any{capabilitiesKey: []any{"chat_completions", "embeddings"}}
	withProtocolCreds(other, ProtocolChat)
	require.Equal(t, []any{"chat_completions", "embeddings"}, other[capabilitiesKey], "capabilities set elsewhere are kept")
}

func TestPassthroughAPIKeyOptional(t *testing.T) {
	in := selfHosted()
	in.APIKey = ""
	_, err := in.normalize()
	require.ErrorIs(t, err, ErrInvalidInput, "a key is still required for the standard protocols")

	in = selfHosted()
	in.APIKey = ""
	in.OpenAIProtocol = ProtocolPassthrough
	_, err = in.normalize()
	require.NoError(t, err)

	in = selfHosted()
	in.Platform = "anthropic"
	in.OpenAIProtocol = ProtocolPassthrough
	_, err = in.normalize()
	require.ErrorIs(t, err, ErrInvalidInput, "passthrough is an openai-platform protocol")
}

func TestFillMissingUser(t *testing.T) {
	in := selfHosted()
	in.FillMissingUser = true
	_, err := in.normalize()
	require.NoError(t, err)
	v := vendor()
	v.FillMissingUser = true
	_, err = v.normalize()
	require.Equal(t, "fill_missing_user", field(t, err), "only on openai")
	v.FillMissingUser = false
	_, err = v.normalize()
	require.NoError(t, err)

	extra := openAIExtra(nil, ProtocolChat, "http://10.0.0.5:8000/v1")
	withFillMissingUser(extra, ProtocolChat, true)
	require.Equal(t, true, extra[service.AccountExtraFillMissingUser])
	require.True(t, fillMissingUserOf(extra))
	withFillMissingUser(extra, ProtocolResponses, false)
	require.NotContains(t, extra, service.AccountExtraFillMissingUser, "off removes the key")
	require.False(t, fillMissingUserOf(extra))
	withFillMissingUser(extra, ProtocolPassthrough, true)
	require.NotContains(t, extra, service.AccountExtraFillMissingUser, "passthrough has no Chat Completions path")
	require.False(t, fillMissingUserOf(nil))
	require.False(t, fillMissingUserOf(map[string]any{service.AccountExtraFillMissingUser: "true"}))
}

func TestProtocolAndVersionInput(t *testing.T) {
	in := selfHosted()
	in.OpenAIProtocol = "grpc"
	_, err := in.normalize()
	require.Equal(t, "openai_protocol", field(t, err))
	v := vendor()
	v.OpenAIProtocol = ProtocolChat
	_, err = v.normalize()
	require.Equal(t, "openai_protocol", field(t, err), "only on openai")
	in = selfHosted()
	in.Schedule.ProxyID = new(int64)
	*in.Schedule.ProxyID = -1
	_, err = in.normalize()
	require.Equal(t, "proxy_id", field(t, err))

	_, err = parseVersion("")
	require.Equal(t, "version", field(t, err))
	_, err = parseVersion("yesterday")
	require.Equal(t, "version", field(t, err))
	ts := time.Date(2026, 11, 26, 8, 0, 0, 123456000, time.FixedZone("CST", 8*3600))
	got, err := parseVersion(versionOf(ts))
	require.NoError(t, err)
	require.True(t, got.Equal(ts), "the version round-trips to the microsecond")
}

func TestSortProviders(t *testing.T) {
	t1 := time.Unix(100, 0)
	mk := func(id int64, name string, prio int, used *time.Time) *Provider {
		return &Provider{Account: &service.Account{ID: id, Name: name, Priority: prio, LastUsedAt: used}}
	}
	ps := []*Provider{mk(3, "b", 2, nil), mk(1, "B", 1, &t1), mk(2, "a", 2, nil)}
	sortProviders(ps, "name", false)
	require.Equal(t, []int64{2, 1, 3}, []int64{ps[0].Account.ID, ps[1].Account.ID, ps[2].Account.ID}, "case-insensitive, ties by id")
	sortProviders(ps, "priority", true)
	require.Equal(t, []int64{2, 3, 1}, []int64{ps[0].Account.ID, ps[1].Account.ID, ps[2].Account.ID})
	sortProviders(ps, "last_used_at", false)
	require.Equal(t, int64(1), ps[2].Account.ID, "never used first")
}

func TestNeedsRecovery(t *testing.T) {
	now := time.Now()
	soon, past := now.Add(time.Hour), now.Add(-time.Hour)
	active := func(edit func(*service.Account)) *service.Account {
		a := &service.Account{Status: service.StatusActive, Schedulable: true}
		if edit != nil {
			edit(a)
		}
		return a
	}
	require.False(t, needsRecovery(active(nil), now))
	require.True(t, needsRecovery(&service.Account{Status: service.StatusError}, now), "a failed test")
	require.False(t, needsRecovery(active(func(a *service.Account) { a.Schedulable = false }), now), "a manual pause is the switch's")
	require.False(t, needsRecovery(&service.Account{Status: "inactive"}, now), "disabled")
	require.False(t, needsRecovery(&service.Account{Status: "inactive", RateLimitResetAt: &soon}, now), "disabled, whatever else")
	require.True(t, needsRecovery(active(func(a *service.Account) { a.RateLimitResetAt = &soon }), now))
	require.False(t, needsRecovery(active(func(a *service.Account) { a.RateLimitResetAt = &past }), now), "a limit that ended")
	require.True(t, needsRecovery(active(func(a *service.Account) { a.OverloadUntil = &soon }), now))
	require.True(t, needsRecovery(active(func(a *service.Account) { a.TempUnschedulableUntil = &soon }), now))
	require.True(t, needsRecovery(active(func(a *service.Account) {
		a.Extra = map[string]any{"model_rate_limits": map[string]any{"m": map[string]any{"rate_limit_reset_at": soon.UTC().Format(time.RFC3339)}}}
	}), now))
	require.False(t, needsRecovery(active(func(a *service.Account) {
		a.Extra = map[string]any{"model_rate_limits": map[string]any{"m": map[string]any{"rate_limit_reset_at": past.UTC().Format(time.RFC3339)}}}
	}), now))
	require.True(t, isDisabled(&service.Account{Status: "inactive"}))
	require.True(t, isDisabled(&service.Account{Status: "disabled"}))
	require.False(t, isDisabled(&service.Account{Status: service.StatusError}))
}

func TestPublishedError(t *testing.T) {
	err := error(&PublishedError{Codes: []string{"a", "b"}})
	require.ErrorIs(t, err, ErrCodePublished)
	require.Contains(t, err.Error(), "a, b")
}

func TestCredsWithoutSecrets(t *testing.T) {
	in := map[string]any{"api_key": "sk", "base_url": "http://x", "model_mapping": map[string]any{"a": "b"}}
	out := credsWithoutSecrets(in)
	require.Equal(t, map[string]any{"base_url": "http://x", "model_mapping": map[string]any{"a": "b"}}, out)
	require.Equal(t, "sk", in["api_key"], "the input is not changed")
}

func TestNormalizeCreate_ReasoningMappings(t *testing.T) {
	validCfg := reasoning.Config{
		Rules: map[string]reasoning.Rule{
			reasoning.ConditionDisabled: {
				Mode: reasoning.ModeReplace,
				Params: []reasoning.Parameter{
					{Path: "chat_template_kwargs.enable_thinking", Type: reasoning.TypeBoolean, Value: false},
				},
			},
			reasoning.ConditionLow: {Mode: reasoning.ModeDefault},
		},
	}

	// OpenAI self-hosted: accepted and default rules pruned
	in := selfHosted()
	in.ReasoningMappings = map[string]reasoning.Config{"Qwen/Qwen3-32B": validCfg}
	_, err := in.normalize()
	require.NoError(t, err)
	require.Equal(t, 1, len(in.ReasoningMappings["Qwen/Qwen3-32B"].Rules))
	require.Contains(t, in.ReasoningMappings["Qwen/Qwen3-32B"].Rules, reasoning.ConditionDisabled)

	// DeepSeek vendor: accepted
	v := vendor()
	v.ReasoningMappings = map[string]reasoning.Config{"deepseek-reasoner": {Rules: map[string]reasoning.Rule{reasoning.ConditionDisabled: {Mode: reasoning.ModeStrip}}}}
	_, err = v.normalize()
	require.NoError(t, err)

	// Rejected on passthrough
	pt := selfHosted()
	pt.OpenAIProtocol = ProtocolPassthrough
	pt.ReasoningMappings = map[string]reasoning.Config{"Qwen/Qwen3-32B": validCfg}
	_, err = pt.normalize()
	require.Equal(t, "reasoning_mappings", field(t, err))

	// Rejected on gemini
	gm := selfHosted()
	gm.Platform = "gemini"
	gm.ReasoningMappings = map[string]reasoning.Config{"Qwen/Qwen3-32B": validCfg}
	_, err = gm.normalize()
	require.Equal(t, "reasoning_mappings", field(t, err))

	// Rejected for non-chat model
	emb := selfHosted()
	emb.Models[0].ModelType = "embedding"
	emb.ReasoningMappings = map[string]reasoning.Config{"Qwen/Qwen3-32B": validCfg}
	_, err = emb.normalize()
	require.Equal(t, "reasoning_mappings", field(t, err))

	// Rejected for unknown upstream model
	unk := selfHosted()
	unk.ReasoningMappings = map[string]reasoning.Config{"other-model": validCfg}
	_, err = unk.normalize()
	require.Equal(t, "reasoning_mappings", field(t, err))

	// Default-only map is pruned cleanly even on gemini
	gmEmpty := selfHosted()
	gmEmpty.Platform = "gemini"
	gmEmpty.ReasoningMappings = map[string]reasoning.Config{"Qwen/Qwen3-32B": {Rules: map[string]reasoning.Rule{reasoning.ConditionLow: {Mode: reasoning.ModeDefault}}}}
	_, err = gmEmpty.normalize()
	require.NoError(t, err)
	require.Nil(t, gmEmpty.ReasoningMappings)
}
