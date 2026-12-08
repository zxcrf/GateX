//go:build unit

package catalog

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

func TestPlanAccountWritesNothingAndChecksTheProviderMapping(t *testing.T) {
	cur := map[string]string{"qwen": "qwen3-235b", "other": "x", "gpt-*": "gpt-5"}
	p := planAccount(cur, true, map[string]string{"qwen": "qwen3-235b", "missing": "m", "wrong": "y", "gpt-x": "gpt-5"})
	require.Equal(t, map[string]string{"qwen": "qwen3-235b"}, p.sum.Uses)
	require.ErrorIs(t, p.failed["missing"], ErrNotInProviderMapping)
	require.ErrorIs(t, p.failed["wrong"], ErrNotInProviderMapping, "another upstream model is not this source")
	require.ErrorIs(t, p.failed["gpt-x"], ErrNotInProviderMapping, "a wildcard key does not name the code")
	require.Len(t, p.failed, 3)

	// An account without a provider row serves nothing.
	p = planAccount(cur, false, map[string]string{"qwen": "qwen3-235b"})
	require.ErrorIs(t, p.failed["qwen"], ErrAccountNotProvider)
	require.Nil(t, p.sum.Uses)

	// Nothing wanted: nothing used, nothing failed.
	p = planAccount(cur, true, nil)
	require.Empty(t, p.failed)
	require.Nil(t, p.sum.Uses)
}

func TestCandidateForms(t *testing.T) {
	require.True(t, candidateForms("qwen3-thinking", "qwen3"), "the -thinking suffix")
	require.True(t, candidateForms("qwen3", "qwen3-thinking"), "either direction")
	require.True(t, candidateForms("gpt-5.4-high", "gpt-5.4"), "an OpenAI reasoning-effort suffix")
	require.True(t, candidateForms("models/qwen3", "qwen3"), "the models/ prefix")
	require.False(t, candidateForms("gpt-5", "gpt-5-mini"))
	require.False(t, candidateForms("qwen3", "qwen3-coder"))
}

func TestStuckWatch(t *testing.T) {
	var w stuckWatch
	ok := &GatewayState{DesiredRev: 3, AppliedRev: 3}
	stuck := &GatewayState{DesiredRev: 4, AppliedRev: 3, PendingModels: 1}
	require.False(t, w.observe(ok))
	require.False(t, w.observe(stuck), "one check is not longer than one interval")
	require.True(t, w.observe(stuck))
	require.True(t, w.observe(stuck))
	require.False(t, w.observe(&GatewayState{DesiredRev: 5, AppliedRev: 4, PendingModels: 1}), "progress restarts the clock")
	require.False(t, w.observe(ok))
	require.False(t, w.observe(stuck))
}

func TestTruncateKeepsRunes(t *testing.T) {
	require.Equal(t, "ab", truncate("ab模型", 4))
	require.Equal(t, "ab模", truncate("ab模型", 5))
}

func TestTargetAllowlistAndPricing(t *testing.T) {
	tg := Target{Models: []TargetModel{
		{Code: "b", Platform: "openai", Access: AccessAll, BillingMode: BillingToken, Prices: Prices{InputPrice: f(1e-6), OutputPrice: f(2e-6)},
			Sources: []TargetSource{{AccountID: 1, Upstream: "b-up"}}},
		{Code: "a", Platform: "anthropic", Access: AccessGranted, BillingMode: BillingPerRequest, Prices: Prices{PerRequestPrice: f(0.1)},
			Sources: []TargetSource{{AccountID: 1, Upstream: "a"}, {AccountID: 2, Upstream: "a"}}},
	}}
	require.Equal(t, []string{"b"}, tg.Allowlist(), "only the codes open to everybody: a granted code is not on the group allowlist")
	require.Equal(t, []string{"a", "b"}, tg.Codes())
	require.Equal(t, map[int64]map[string]string{1: {"b": "b-up", "a": "a"}, 2: {"a": "a"}}, tg.AccountWants())
	p := tg.Pricing()
	require.Len(t, p, 2)
	// One entry per priced name, by name.
	require.Equal(t, "anthropic", p[0].Platform)
	require.Equal(t, []string{"a"}, p[0].Models)
	require.Equal(t, 0.1, *p[0].PerRequestPrice)
	require.Equal(t, "openai", p[1].Platform)
	require.Equal(t, []string{"b"}, p[1].Models)
	require.Equal(t, []string{NoModelsSentinel}, Target{}.Allowlist())
	require.Error(t, validCode(NoModelsSentinel, "openai"), "no catalog code can equal the closed-allowlist sentinel")
}

func TestTargetServesAliasesWithTheirModel(t *testing.T) {
	tg := Target{Models: []TargetModel{
		{ModelID: 1, Code: "glm-5.3", Platform: "zhipu", Access: AccessAll, BillingMode: BillingToken,
			Prices: Prices{InputPrice: f(1e-6), OutputPrice: f(2e-6)}, Aliases: []string{"GLM-5.3", "glm5"},
			Sources: []TargetSource{{AccountID: 1, Upstream: "glm-5.3-0901"}}},
		{ModelID: 2, Code: "qwen3-27b", Platform: "openai", Access: AccessGranted, BillingMode: BillingPerRequest,
			Prices: Prices{PerRequestPrice: f(0.1)}, Aliases: []string{"Qwen38-27b"},
			Sources: []TargetSource{{AccountID: 2, Upstream: "qwen3-27b"}}},
	}}
	// The allowlist: open names only; the case variant of its own code is
	// admitted by the code (upstream compares without case and keeps one).
	require.Equal(t, []string{"glm-5.3", "glm5"}, tg.Allowlist())
	// Routes: every name, with case; an alias's route sends its model's code on.
	require.Equal(t, map[string]RouteWant{
		"glm-5.3":    {Platform: "zhipu", Upstream: "glm-5.3"},
		"GLM-5.3":    {Platform: "zhipu", Upstream: "glm-5.3"},
		"glm5":       {Platform: "zhipu", Upstream: "glm-5.3"},
		"qwen3-27b":  {Platform: "openai", Upstream: "qwen3-27b"},
		"Qwen38-27b": {Platform: "openai", Upstream: "qwen3-27b"},
	}, tg.RouteWants())
	require.Equal(t, map[string]string{"GLM-5.3": "glm-5.3", "glm5": "glm-5.3", "Qwen38-27b": "qwen3-27b"}, tg.AliasesOf())
	// Prices: the model's price under every name, except a case variant of a
	// priced name (upstream looks prices up without case and refuses both).
	pw := tg.PricingWants()
	require.Len(t, pw, 4)
	require.NotContains(t, pw, "GLM-5.3")
	require.Equal(t, pw["glm-5.3"], pw["glm5"])
	require.Equal(t, pw["qwen3-27b"], pw["Qwen38-27b"])
	require.Equal(t, 0.1, *pw["Qwen38-27b"].Prices.PerRequestPrice)
	// Accounts are asked for codes only: an alias needs nothing of a provider.
	require.Equal(t, map[int64]map[string]string{1: {"glm-5.3": "glm-5.3-0901"}, 2: {"qwen3-27b": "qwen3-27b"}}, tg.AccountWants())
}

func TestDropConflictsComparesAliases(t *testing.T) {
	open := TargetModel{ModelID: 1, Code: "qwen3", Access: AccessAll}
	granted := TargetModel{ModelID: 2, Code: "secret", Access: AccessGranted, Aliases: []string{"qwen3-thinking"}}
	out, bad := dropConflicts(Target{Models: []TargetModel{open, granted}})
	require.Len(t, out.Models, 1, "the granted side is dropped: failing closed")
	var ac *AccessConflictError
	require.ErrorAs(t, bad[2], &ac)
	require.Equal(t, "qwen3-thinking", ac.Code)
	require.Equal(t, "qwen3", ac.Other)
}

// Two granted models whose names are candidate forms of each other: the
// holders of one would pass admission for the other. Both are dropped. Two
// open models may share candidate forms (anybody may call either).
func TestDropConflictsBetweenGrantedModels(t *testing.T) {
	x := TargetModel{ModelID: 1, Code: "glm-5.3", Access: AccessGranted}
	z := TargetModel{ModelID: 2, Code: "glm-5.3-pro", Access: AccessGranted, Aliases: []string{"GLM-5.3-thinking"}}
	other := TargetModel{ModelID: 3, Code: "kimi-k2", Access: AccessGranted}
	out, bad := dropConflicts(Target{Models: []TargetModel{x, z, other}})
	require.Equal(t, []string{"kimi-k2"}, out.Codes())
	var ac *AccessConflictError
	require.ErrorAs(t, bad[1], &ac)
	require.Equal(t, AccessConflictError{Code: "glm-5.3", Other: "GLM-5.3-thinking"}, *ac)
	require.ErrorAs(t, bad[2], &ac)
	require.Equal(t, AccessConflictError{Code: "GLM-5.3-thinking", Other: "glm-5.3"}, *ac)

	a := TargetModel{ModelID: 4, Code: "qwen3", Access: AccessAll}
	b := TargetModel{ModelID: 5, Code: "qwen3-thinking", Access: AccessAll}
	out, bad = dropConflicts(Target{Models: []TargetModel{a, b}})
	require.Len(t, out.Models, 2)
	require.Empty(t, bad)
}

// nameKey is upstream's channel pricing key: claude-* spellings with '.' and
// '-' are one name; others only fold case.
func TestNameKeyIsThePricingKey(t *testing.T) {
	require.Equal(t, "claude-sonnet-4-5", nameKey(" Claude-Sonnet-4.5 "))
	require.Equal(t, nameKey("claude-sonnet-4-5"), nameKey("claude-sonnet-4.5"))
	require.Equal(t, "glm-5.3", nameKey("GLM-5.3"))
	require.NotEqual(t, nameKey("gpt-5.1"), nameKey("gpt-5-1"))

	_, err := normalizeAliasNames([]string{"claude-sonnet-4.5", "Claude-Sonnet-4-5"})
	require.ErrorIs(t, err, ErrAliasInvalid, "one key twice")

	// Another spelling of its own code is priced by the code: one entry per key.
	m := TargetModel{ModelID: 1, Code: "claude-sonnet-4-5", Platform: "anthropic", Access: AccessAll,
		Aliases: []string{"claude-sonnet-4.5", "Claude-Sonnet-4-5", "sonnet-old"}}
	require.Equal(t, []string{"claude-sonnet-4-5", "sonnet-old"}, sortedKeys(Target{Models: []TargetModel{m}}.PricingWants()))
	require.ElementsMatch(t, []string{"claude-sonnet-4-5", "claude-sonnet-4.5", "Claude-Sonnet-4-5", "sonnet-old"},
		keysOf(Target{Models: []TargetModel{m}}.RouteWants()), "every spelling has its own route (routes compare exactly)")
	require.Equal(t, []string{"claude-sonnet-4-5", "claude-sonnet-4.5", "sonnet-old"}, Target{Models: []TargetModel{m}}.Allowlist(),
		"the allowlist still folds case only")
}

// An alias moving to another model keeps a price entry no lower than either
// model's until its route moves; across billing modes its route goes first.
func TestRetargetsFrom(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	perReq := func(v float64) PricingSummary {
		return PricingSummary{Platform: "openai", BillingMode: BillingPerRequest, Prices: Prices{PerRequestPrice: f(v)}}
	}
	token := func(in, out float64) PricingSummary {
		return PricingSummary{Platform: "openai", BillingMode: BillingToken, Prices: Prices{InputPrice: f(in), OutputPrice: f(out),
			CacheWritePrice: f(in), CacheReadPrice: f(in / 10)}}
	}
	prev := Summary{
		Routes:  map[string]string{"a": "openai", "b": "openai", "c": "openai", "d": "openai", "cheap": "openai", "dear": "openai", "tok": "openai"},
		Aliases: map[string]string{"a": "dear", "b": "cheap", "c": "tok", "d": "cheap"},
		Pricing: map[string]PricingSummary{"a": perReq(0.5), "b": perReq(0.01), "c": token(1e-4, 1e-5), "d": perReq(0.01)},
	}
	tg := Target{Models: []TargetModel{
		{ModelID: 1, Code: "cheap", Platform: "openai", BillingMode: BillingPerRequest, Prices: perReq(0.01).Prices, Aliases: []string{"a", "d", "new"}},
		{ModelID: 2, Code: "dear", Platform: "openai", BillingMode: BillingPerRequest, Prices: perReq(0.5).Prices, Aliases: []string{"b"}},
		{ModelID: 3, Code: "tok", Platform: "openai", BillingMode: BillingToken, Prices: token(2e-4, 1e-6).Prices},
		{ModelID: 4, Code: "tok2", Platform: "openai", BillingMode: BillingToken, Prices: token(2e-4, 1e-6).Prices, Aliases: []string{"c"}},
	}}
	rt := tg.RetargetsFrom(prev)
	require.Equal(t, map[string]PricingSummary{"a": perReq(0.5), "b": perReq(0.5), "c": token(2e-4, 1e-5)}, map[string]PricingSummary{
		"a": rt.Hold["a"], "b": rt.Hold["b"], "c": rt.Hold["c"]}, "the higher of the two, price by price")
	require.Len(t, rt.Hold, 3, "d stays on cheap; new was never routed")
	require.Empty(t, rt.Unroute)

	// cheap's alias a moving to a per-token model: no entry is above both.
	tg.Models[2].Aliases = []string{"a"}
	tg.Models[0].Aliases = []string{"d"}
	rt = tg.RetargetsFrom(prev)
	require.Equal(t, map[string]bool{"a": true}, rt.Unroute)
	require.NotContains(t, rt.Hold, "a")
}

func keysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestAliasNames(t *testing.T) {
	for _, ok := range []string{"GLM-5.3", "deepseek-v4", "Qwen38-27b", "a", "vendor/Model_1.2"} {
		require.NoError(t, validAlias(ok, "openai"), ok)
	}
	for _, bad := range []string{"", "-x", "qwen3:32b", "gpt*", "has space", "中文", "gatex:none"} {
		var ae *AliasError
		require.ErrorAs(t, validAlias(bad, "openai"), &ae, bad)
		require.ErrorIs(t, ae, ErrAliasInvalid)
	}
	require.ErrorIs(t, validAlias("google/Gemini-X", "gemini"), ErrAliasInvalid, "no / on gemini, as for codes")
	names, err := normalizeAliasNames([]string{" GLM-5.3 ", "", "glm5"})
	require.NoError(t, err)
	require.Equal(t, []string{"GLM-5.3", "glm5"}, names)
	_, err = normalizeAliasNames([]string{"GLM-5.3", "glm-5.3"})
	require.ErrorIs(t, err, ErrAliasInvalid, "twice without regard to case")
	_, err = normalizeAliasNames([]string{" "})
	require.ErrorIs(t, err, ErrAliasInvalid)
	require.Equal(t, "glm-5.3", Summary{Aliases: map[string]string{"GLM-5.3": "glm-5.3"}}.routeUpstream("GLM-5.3"))
	require.Equal(t, "glm-5.3", Summary{}.routeUpstream("glm-5.3"))
}

func TestPublicMessageHidesInternals(t *testing.T) {
	raw := errors.New("pq: connection refused to 10.1.2.3:5432 password=hunter2")
	require.Equal(t, "create route gpt-4o: upstream error", PublicMessage(stepErr("create route gpt-4o", raw)))
	typed := infraerrors.New(http.StatusBadRequest, "INVALID_MODEL_ALLOWLIST", "model allowlist cannot be enabled with an empty model list")
	require.Equal(t, "group allowlist (open): model allowlist cannot be enabled with an empty model list",
		PublicMessage(stepErr("group allowlist (open)", typed)))
	require.Equal(t, "account 7: update account: upstream error", PublicMessage(sourceErr(7, stepErr("update account", raw))))
	require.Contains(t, PublicMessage(sourceErr(7, ErrNotInProviderMapping)), "provider account's model mapping")
	// A variant conflict names the other side (last_publish_error of a model a
	// reconciliation dropped).
	require.Equal(t, "gatex catalog: glm-5.3 and GLM-5.3-thinking are variants of one model name, and their models are not both open",
		PublicMessage(&AccessConflictError{Code: "glm-5.3", Other: "GLM-5.3-thinking"}))
}

// The preview catalog as it is (correctness re-review N1): an open code and
// two granted codes, one a longer name of the other. None is a candidate form
// of another, so the tightened rule (granted x granted conflicts too) drops
// nothing.
func TestDropConflictsKeepsThePreviewCatalog(t *testing.T) {
	ds := TargetModel{ModelID: 1, Code: "deepseek-v4.1-flash-1017", Access: AccessAll}
	glm := TargetModel{ModelID: 2, Code: "glm-5.3", Access: AccessGranted}
	flash := TargetModel{ModelID: 3, Code: "glm-5.3-flash", Access: AccessGranted}
	out, bad := dropConflicts(Target{Models: []TargetModel{ds, glm, flash}})
	require.Empty(t, bad)
	require.Equal(t, []string{"deepseek-v4.1-flash-1017", "glm-5.3", "glm-5.3-flash"}, out.Codes())
	for _, p := range [][2]string{{"glm-5.3", "glm-5.3-flash"}, {"glm-5.3", "deepseek-v4.1-flash-1017"}, {"glm-5.3-flash", "deepseek-v4.1-flash-1017"}} {
		require.False(t, candidateForms(p[0], p[1]), "%s / %s", p[0], p[1])
	}
}
