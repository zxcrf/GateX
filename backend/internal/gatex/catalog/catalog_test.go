//go:build unit

package catalog

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func f(v float64) *float64 { return &v }

func TestValidCode(t *testing.T) {
	for _, ok := range []string{"gpt-4o", "claude-sonnet-5-5", "qwen/qwen3-coder", "glm-4.6", "a_b", "a"} {
		require.NoError(t, validCode(ok, "openai"), ok)
	}
	// ':' is refused everywhere (Gemini's models/{model}:method); '/' only on gemini.
	for _, bad := range []string{"", "GPT-4o", "-x", "a b", "模型", strings.Repeat("a", 129), "x*", "deepseek:v3"} {
		require.ErrorIs(t, validCode(bad, "openai"), ErrInvalidInput, bad)
	}
	require.NoError(t, validCode("gemini-2.5-pro", "gemini"))
	require.ErrorIs(t, validCode("google/gemini-2.5-pro", "gemini"), ErrInvalidInput)
	require.NoError(t, validCode("google/gemini-2.5-pro", "openai"))
	require.Equal(t, "gpt-4o", NormalizeCode("  GPT-4o "))
}

func TestValidPlatform(t *testing.T) {
	// Upstream's concrete platforms (domain.platformList), nothing else.
	for _, ok := range []string{"openai", "anthropic", "gemini", "antigravity", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go", "typesafe", "command_code", "cline"} {
		require.NoError(t, validPlatform(ok), ok)
	}
	for _, bad := range []string{"", "composite", "OpenAI", "a", "x-y", "kiro", "bogus_platform"} {
		require.ErrorIs(t, validPlatform(bad), ErrInvalidInput, bad)
	}
}

func TestParsePrices(t *testing.T) {
	p, err := ParsePrices([]byte(`{"input_price":0.0000025,"output_price":null,"cache_read_price":1.25e-7}`))
	require.NoError(t, err)
	require.Equal(t, 0.0000025, *p.InputPrice)
	require.Nil(t, p.OutputPrice)
	require.Equal(t, 1.25e-7, *p.CacheReadPrice)
	for _, empty := range []string{``, `null`, `{}`} {
		p, err = ParsePrices([]byte(empty))
		require.NoError(t, err, empty)
		require.True(t, p.Equal(Prices{}))
	}
	// An unknown key is refused by name, not dropped.
	for raw, field := range map[string]string{
		`{"input_price":1e-6,"cache_write_1h_price":1e-6}`: "prices.cache_write_1h_price",
		`{"input":1}`:              "prices.input",
		`{"input_price":"1"}`:      "prices.input_price",
		`[1]`:                      "prices",
		`{"per_request_price":{}}`: "prices.per_request_price",
	} {
		_, err := ParsePrices([]byte(raw))
		var ie *InputError
		require.True(t, errors.As(err, &ie), raw)
		require.Equal(t, field, ie.Field, raw)
	}
}

func TestSameContent(t *testing.T) {
	v := &Version{DisplayName: "GPT", ModelType: "chat", BillingMode: BillingToken, Prices: Prices{InputPrice: f(1e-6)},
		Sources: []Source{{AccountID: 1, UpstreamModel: "a", Enabled: true}, {AccountID: 2, UpstreamModel: "b"}}}
	in, srcs := inputOf(v)
	require.True(t, sameContent(v, in, srcs))
	// Source order does not matter.
	require.True(t, sameContent(v, in, []SourceInput{srcs[1], srcs[0]}))
	in2 := in
	in2.Prices = Prices{InputPrice: f(2e-6)}
	require.False(t, sameContent(v, in2, srcs))
	require.False(t, sameContent(v, in, srcs[:1]))
	require.False(t, sameContent(v, in, []SourceInput{srcs[0], {AccountID: 2, UpstreamModel: "b", Enabled: true}}))
	require.False(t, sameContent(nil, in, srcs))
}

func TestValidPrices(t *testing.T) {
	require.NoError(t, validPrices(BillingToken, Prices{}))
	require.NoError(t, validPrices(BillingToken, Prices{InputPrice: f(3e-6), OutputPrice: f(15e-6), CacheWritePrice: f(3.75e-6), CacheReadPrice: f(0.3e-6)}))
	require.NoError(t, validPrices(BillingPerRequest, Prices{PerRequestPrice: f(0.04)}))
	require.NoError(t, validPrices(BillingImage, Prices{PerRequestPrice: f(0)}))
	require.NoError(t, validPrices(BillingVideo, Prices{PerRequestPrice: f(0.5)}))

	cases := []struct {
		mode  string
		p     Prices
		field string
	}{
		{BillingToken, Prices{PerRequestPrice: f(1)}, "prices.per_request_price"},
		{BillingToken, Prices{InputPrice: f(-1)}, "prices.input_price"},
		{BillingToken, Prices{OutputPrice: f(math.NaN())}, "prices.output_price"},
		{BillingToken, Prices{CacheReadPrice: f(math.Inf(1))}, "prices.cache_read_price"},
		// 3 USD per million tokens sent as if per token: out of range.
		{BillingToken, Prices{InputPrice: f(3)}, "prices.input_price"},
		{BillingPerRequest, Prices{InputPrice: f(1e-6)}, "prices.input_price"},
		{BillingPerRequest, Prices{PerRequestPrice: f(MaxRequestPrice + 1)}, "prices.per_request_price"},
		{BillingVideo, Prices{OutputPrice: f(1e-6)}, "prices.output_price"},
		{"audio", Prices{}, "billing_mode"},
	}
	for _, c := range cases {
		err := validPrices(c.mode, c.p)
		var ie *InputError
		require.True(t, errors.As(err, &ie), c.field)
		require.Equal(t, c.field, ie.Field)
		require.ErrorIs(t, err, ErrInvalidInput)
	}
}

func TestVersionInputDefaultsAndLimits(t *testing.T) {
	v := VersionInput{DisplayName: "  GPT  "}
	v.normalize()
	require.Equal(t, "GPT", v.DisplayName)
	require.Equal(t, "chat", v.ModelType)
	require.Equal(t, BillingToken, v.BillingMode)
	require.NoError(t, v.validate())

	for field, mut := range map[string]func(*VersionInput){
		"display_name":   func(v *VersionInput) { v.DisplayName = strings.Repeat("名", 101) },
		"vendor":         func(v *VersionInput) { v.Vendor = "a\nb" },
		"description":    func(v *VersionInput) { v.Description = strings.Repeat("x", 2001) },
		"context_window": func(v *VersionInput) { v.ContextWindow = -1 },
		"model_type":     func(v *VersionInput) { v.ModelType = "llm" },
	} {
		x := VersionInput{}
		x.normalize()
		mut(&x)
		var ie *InputError
		require.True(t, errors.As(x.validate(), &ie), field)
		require.Equal(t, field, ie.Field)
	}
}

func TestNormalizeSources(t *testing.T) {
	out, err := normalizeSources([]SourceInput{{AccountID: 1, UpstreamModel: " gpt-4o ", Enabled: true}, {AccountID: 2, UpstreamModel: "x"}})
	require.NoError(t, err)
	require.Equal(t, "gpt-4o", out[0].UpstreamModel)

	_, err = normalizeSources([]SourceInput{{AccountID: 1, UpstreamModel: "a"}, {AccountID: 1, UpstreamModel: "b"}})
	require.ErrorIs(t, err, ErrSourceExists)
	var se *SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 1, se.AccountID)
	_, err = normalizeSources([]SourceInput{{AccountID: 0, UpstreamModel: "a"}})
	require.ErrorIs(t, err, ErrInvalidInput)
	_, err = normalizeSources([]SourceInput{{AccountID: 7, UpstreamModel: "  "}})
	require.ErrorIs(t, err, ErrInvalidInput)
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 7, se.AccountID)
	_, err = normalizeSources([]SourceInput{{AccountID: 1, UpstreamModel: "a b"}})
	require.ErrorIs(t, err, ErrInvalidInput)
	many := make([]SourceInput, MaxSources+1)
	for i := range many {
		many[i] = SourceInput{AccountID: int64(i + 1), UpstreamModel: "m"}
	}
	_, err = normalizeSources(many)
	require.ErrorIs(t, err, ErrTooManySources)
}

func TestMappingModels(t *testing.T) {
	got := mappingModels(map[string]any{"model_mapping": map[string]any{
		"gpt-4o": "gpt-4o-2024-08-06", "gpt-5": "gpt-5", "claude-*": "claude-sonnet", "o3": "", "x": "y*", " ": "z",
	}})
	require.Equal(t, []CandidateModel{{"gpt-4o", "gpt-4o-2024-08-06"}, {"gpt-5", "gpt-5"}, {"o3", "o3"}, {"x", "x"}}, got)
	require.Empty(t, mappingModels(map[string]any{}))
	require.Empty(t, mappingModels(map[string]any{"model_mapping": "nope"}))
}

func TestHealthOf(t *testing.T) {
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)
	require.Equal(t, HealthMissing, HealthOf(nil))
	require.Equal(t, HealthHealthy, HealthOf(&service.Account{Status: "active", Schedulable: true}))
	require.Equal(t, HealthUnschedulable, HealthOf(&service.Account{Status: "active", Schedulable: false}))
	require.Equal(t, HealthUnschedulable, HealthOf(&service.Account{Status: "active", Schedulable: true, RateLimitResetAt: &future}))
	require.Equal(t, HealthError, HealthOf(&service.Account{Status: "error", Schedulable: true}))
	require.Equal(t, HealthDisabled, HealthOf(&service.Account{Status: "inactive", Schedulable: true}))

	limited := &service.Account{
		Status:      "active",
		Schedulable: true,
		Extra: map[string]any{
			"model_rate_limits": map[string]any{
				"deepseek-r1": map[string]any{"rate_limit_reset_at": future.UTC().Format(time.RFC3339)},
				"glm-5.3":     map[string]any{"rate_limit_reset_at": past.UTC().Format(time.RFC3339)},
			},
		},
	}
	require.Equal(t, HealthUnschedulable, HealthOfSource(limited, "deepseek-r1"))
	require.Equal(t, HealthHealthy, HealthOfSource(limited, "glm-5.3"))
	require.Equal(t, HealthHealthy, HealthOfSource(limited, "other-model"))
}

func TestMapPG(t *testing.T) {
	pe := func(code, constraint string) error {
		return fmt.Errorf("exec: %w", &pq.Error{Code: pq.ErrorCode(code), Constraint: constraint})
	}
	require.ErrorIs(t, mapPG(pe("23505", "gatex_models_code_key")), ErrCodeTaken)
	require.ErrorIs(t, mapPG(pe("23505", "gatex_model_sources_version_id_account_id_key")), ErrSourceExists)
	require.ErrorIs(t, mapPG(pe("23001", "gatex_models_code_locked")), ErrCodeLocked)
	require.ErrorIs(t, mapPG(pe("23001", "gatex_model_version_frozen")), ErrVersionFrozen)
	other := pe("23505", "something_else")
	require.Equal(t, other, mapPG(other))
	require.NoError(t, mapPG(nil))
}

func TestNewSources(t *testing.T) {
	cur := []SourceInput{{AccountID: 1}, {AccountID: 2}}
	require.Equal(t, []SourceInput{{AccountID: 3}}, newSources([]SourceInput{{AccountID: 1}, {AccountID: 3}}, cur))
	require.Empty(t, newSources(cur, cur))
}

func TestSourceRoleNormalizationValidationAndComparison(t *testing.T) {
	srcs, err := normalizeSources([]SourceInput{
		{AccountID: 1, UpstreamModel: "m1", Enabled: true},
		{AccountID: 2, UpstreamModel: "m2", Enabled: true, SourceRole: " FALLBACK ", FallbackPriority: 3},
	})
	require.NoError(t, err)
	require.Equal(t, RolePrimary, srcs[0].SourceRole)
	require.Equal(t, RoleFallback, srcs[1].SourceRole)
	require.Equal(t, 3, srcs[1].FallbackPriority)

	_, err = normalizeSources([]SourceInput{{AccountID: 1, UpstreamModel: "m1", SourceRole: "bogus"}})
	require.ErrorIs(t, err, ErrInvalidInput)
	_, err = normalizeSources([]SourceInput{{AccountID: 1, UpstreamModel: "m1", SourceRole: RoleFallback, FallbackPriority: -1}})
	require.ErrorIs(t, err, ErrInvalidInput)

	have := []Source{{AccountID: 1, UpstreamModel: "m1", Enabled: true, SourceRole: RolePrimary, FallbackPriority: 0}}
	require.True(t, sameSources(have, []SourceInput{{AccountID: 1, UpstreamModel: "m1", Enabled: true}}))
	require.False(t, sameSources(have, []SourceInput{{AccountID: 1, UpstreamModel: "m1", Enabled: true, SourceRole: RoleFallback}}))
	require.False(t, sameSources(have, []SourceInput{{AccountID: 1, UpstreamModel: "m1", Enabled: true, FallbackPriority: 1}}))
}

func TestComputeCapacityAndValidQoSMode(t *testing.T) {
	m := &Model{CappedCM: 0}
	v := &Version{Sources: []Source{
		{AccountID: 1, Enabled: true, SourceRole: RolePrimary, Concurrency: 10},
		{AccountID: 2, Enabled: true, SourceRole: RolePrimary, Concurrency: 15},
		{AccountID: 3, Enabled: true, SourceRole: RoleFallback, Concurrency: 50},
		{AccountID: 4, Enabled: false, SourceRole: RolePrimary, Concurrency: 100},
	}}
	computeCapacity(m, v)
	require.Equal(t, 25, m.PrimaryCM)
	require.False(t, m.Passthrough)

	// Unhealthy/error/disabled/unschedulable primary sources are excluded from PrimaryCM,
	// and empty healthy primary sources yield PrimaryCM == 0 without setting Passthrough=true.
	vUnhealthy := &Version{Sources: []Source{
		{AccountID: 1, Enabled: true, SourceRole: RolePrimary, Concurrency: 10, Health: HealthError},
		{AccountID: 2, Enabled: true, SourceRole: RolePrimary, Concurrency: 0, Health: HealthDisabled},
		{AccountID: 3, Enabled: true, SourceRole: RolePrimary, Concurrency: 20, Health: HealthUnschedulable},
	}}
	mZero := &Model{CappedCM: 0}
	computeCapacity(mZero, vUnhealthy)
	require.Equal(t, 0, mZero.PrimaryCM)
	require.False(t, mZero.Passthrough)

	// Partial outage: only healthy primary sources count toward PrimaryCM.
	vUnhealthy.Sources = append(vUnhealthy.Sources, Source{
		AccountID: 4, Enabled: true, SourceRole: RolePrimary, Concurrency: 6, Health: HealthHealthy,
	})
	computeCapacity(mZero, vUnhealthy)
	require.Equal(t, 6, mZero.PrimaryCM)
	require.False(t, mZero.Passthrough)

	// Unlimited primary source sets Passthrough=true when CappedCM == 0.
	v.Sources = append(v.Sources, Source{AccountID: 5, Enabled: true, SourceRole: RolePrimary, Concurrency: 0, Health: HealthHealthy})
	computeCapacity(m, v)
	require.Equal(t, 25, m.PrimaryCM)
	require.True(t, m.Passthrough)

	// Explicit CappedCM disables Passthrough.
	m.CappedCM = 20
	computeCapacity(m, v)
	require.False(t, m.Passthrough)

	for _, ok := range []string{QoSModeInherit, QoSModeOff, QoSModeShadow, QoSModeEnforce} {
		require.True(t, validQoSMode(ok), ok)
	}
	for _, bad := range []string{"", "auto", "ENFORCE"} {
		require.False(t, validQoSMode(bad), bad)
	}
}
