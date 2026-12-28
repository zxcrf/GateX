//go:build unit

package reasoning

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNormalizeEffortAlias(t *testing.T) {
	cases := []struct {
		raw   string
		want  string
		known bool
	}{
		{"none", "none", true},
		{"off", "none", true},
		{" OFF ", "none", true},
		{"disabled", "none", true},
		{"NONE", "none", true},
		{"minimal", "minimal", true},
		{"LOW", "low", true},
		{"medium", "medium", true},
		{"high", "high", true},
		{"xhigh", "xhigh", true},
		{"x-high", "xhigh", true},
		{"x_high", "xhigh", true},
		{"extra_high", "xhigh", true},
		{"extra-high", "xhigh", true},
		{"extrahigh", "xhigh", true},
		{"ultra", "ultra", true},
		{"max", "max", true},
		{"custom", "custom", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, known := NormalizeEffortAlias(tc.raw)
		require.Equal(t, tc.want, got, tc.raw)
		require.Equal(t, tc.known, known, tc.raw)
	}
}

func TestNormalizeOpenAIBody(t *testing.T) {
	// Standard alias rewrite on chat reasoning_effort
	out, changed := NormalizeOpenAIBody([]byte(`{"model":"qwen","reasoning_effort":"off"}`))
	require.True(t, changed)
	require.Equal(t, "none", gjson.GetBytes(out, "reasoning_effort").String())

	// Nested alias rewrite on responses reasoning.effort
	out, changed = NormalizeOpenAIBody([]byte(`{"model":"qwen","reasoning":{"effort":"x-high","summary":"auto"}}`))
	require.True(t, changed)
	require.Equal(t, "xhigh", gjson.GetBytes(out, "reasoning.effort").String())
	require.Equal(t, "auto", gjson.GetBytes(out, "reasoning.summary").String())

	// Untouched cases: ultra, max, numeric float, bool, null, unknown string, omitted
	untouched := []string{
		`{"model":"m","reasoning_effort":"ultra"}`,
		`{"model":"m","reasoning_effort":"max"}`,
		`{"model":"m","reasoning_effort":0.5}`,
		`{"model":"m","reasoning":{"effort":0.75}}`,
		`{"model":"m","reasoning_effort":true}`,
		`{"model":"m","reasoning_effort":null}`,
		`{"model":"m","reasoning_effort":"custom_value"}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}]}`,
	}
	for _, raw := range untouched {
		got, ch := NormalizeOpenAIBody([]byte(raw))
		require.False(t, ch, raw)
		require.Equal(t, raw, string(got), raw)
	}
}

func TestParse(t *testing.T) {
	require.Equal(t, Intent{Explicit: true, Condition: ConditionDisabled}, Parse([]byte(`{"reasoning_effort":"off"}`), "openai"))
	require.Equal(t, Intent{Explicit: true, Condition: ConditionDisabled}, Parse([]byte(`{"reasoning":{"effort":"disabled"}}`), "openai"))
	require.Equal(t, Intent{Explicit: true, Condition: ConditionXHigh}, Parse([]byte(`{"reasoning_effort":"extra_high"}`), "openai"))
	require.Equal(t, Intent{Explicit: false}, Parse([]byte(`{"reasoning_effort":"ultra"}`), "openai"))
	require.Equal(t, Intent{Explicit: false}, Parse([]byte(`{"reasoning_effort":0.5}`), "openai"))
	require.Equal(t, Intent{Explicit: false}, Parse([]byte(`{"model":"m"}`), "openai"))

	// Messages protocol
	require.Equal(t, Intent{Explicit: true, Condition: ConditionDisabled},
		Parse([]byte(`{"thinking":{"type":"disabled"},"output_config":{"effort":"high"}}`), "messages"))
	require.Equal(t, Intent{Explicit: true, Condition: ConditionHigh},
		Parse([]byte(`{"thinking":{"type":"enabled"},"output_config":{"effort":"high"}}`), "messages"))
	require.Equal(t, Intent{Explicit: true, Condition: ConditionEnabled},
		Parse([]byte(`{"thinking":{"type":"adaptive"}}`), "messages"))
	require.Equal(t, Intent{Explicit: true, Condition: ConditionEnabled},
		Parse([]byte(`{"thinking":{"type":"enabled"},"output_config":{"effort":"unknown"}}`), "messages"))
	require.Equal(t, Intent{Explicit: false}, Parse([]byte(`{"model":"claude"}`), "messages"))
}

func TestValidate(t *testing.T) {
	valid := Config{
		SchemaVersion: 1,
		Rules: map[string]Rule{
			ConditionDisabled: {
				Mode: ModeReplace,
				Params: []Parameter{
					{Path: "chat_template_kwargs.enable_thinking", Type: TypeBoolean, Value: false},
				},
			},
			ConditionLow: {Mode: ModeStrip},
			ConditionMax: {Mode: ModeDefault},
		},
	}
	require.NoError(t, Validate(valid))

	badCases := []struct {
		name string
		cfg  Config
	}{
		{"bad schema", Config{SchemaVersion: 2}},
		{"unknown condition", Config{Rules: map[string]Rule{"ultra": {Mode: ModeStrip}}}},
		{"strip with params", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeStrip, Params: []Parameter{{Path: "a", Type: TypeBoolean, Value: true}}}}}},
		{"empty replace", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace}}}},
		{"protected root", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "messages.role", Type: TypeString, Value: "x"}}}}}},
		{"proto segment", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a.__proto__", Type: TypeBoolean, Value: true}}}}}},
		{"constructor segment", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "constructor.x", Type: TypeBoolean, Value: true}}}}}},
		{"prototype segment", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a.prototype", Type: TypeBoolean, Value: true}}}}}},
		{"invalid chars", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a-b", Type: TypeBoolean, Value: true}}}}}},
		{"too deep", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a.b.c.d.e.f.g.h.i", Type: TypeBoolean, Value: true}}}}}},
		{"too long path", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: strings.Repeat("a", MaxPathLen+1), Type: TypeBoolean, Value: true}}}}}},
		{"ancestor conflict", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{
			{Path: "thinking", Type: TypeBoolean, Value: true},
			{Path: "thinking.type", Type: TypeString, Value: "enabled"},
		}}}}},
		{"duplicate path", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{
			{Path: "a.b", Type: TypeBoolean, Value: true},
			{Path: "a.b", Type: TypeBoolean, Value: false},
		}}}}},
		{"empty string", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a", Type: TypeString, Value: "  "}}}}}},
		{"nan number", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a", Type: TypeNumber, Value: math.NaN()}}}}}},
		{"inf number", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a", Type: TypeNumber, Value: math.Inf(1)}}}}}},
		{"string as number", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a", Type: TypeNumber, Value: "123"}}}}}},
		{"bool as string", Config{Rules: map[string]Rule{ConditionDisabled: {Mode: ModeReplace, Params: []Parameter{{Path: "a", Type: TypeString, Value: true}}}}}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.cfg)
			require.ErrorIs(t, err, ErrInvalidConfig)
		})
	}

	// Too many params
	tooMany := make([]Parameter, MaxParamsPerRule+1)
	for i := range tooMany {
		tooMany[i] = Parameter{Path: "p" + string(rune('a'+i)), Type: TypeBoolean, Value: true}
	}
	require.ErrorIs(t, Validate(Config{Rules: map[string]Rule{ConditionHigh: {Mode: ModeReplace, Params: tooMany}}}), ErrInvalidConfig)

	// Exceeds 64 KiB
	huge := Config{Rules: map[string]Rule{ConditionHigh: {Mode: ModeReplace, Params: []Parameter{{Path: "big", Type: TypeString, Value: strings.Repeat("x", MaxConfigBytes+10)}}}}}
	require.ErrorIs(t, Validate(huge), ErrInvalidConfig)
}

func TestApply(t *testing.T) {
	cfg := Config{
		SchemaVersion: 1,
		Rules: map[string]Rule{
			ConditionDisabled: {
				Mode: ModeReplace,
				Params: []Parameter{
					{Path: "chat_template_kwargs.enable_thinking", Type: TypeBoolean, Value: false},
				},
			},
			ConditionLow: {Mode: ModeStrip},
			ConditionHigh: {
				Mode: ModeReplace,
				Params: []Parameter{
					{Path: "thinking.type", Type: TypeString, Value: "enabled"},
					{Path: "thinking.budget_tokens", Type: TypeNumber, Value: json.Number("16000")},
				},
			},
		},
	}

	// No explicit intent -> no-op
	body := []byte(`{"model":"qwen","temperature":0.10,"reasoning_effort":"none"}`)
	out, changed, err := Apply(body, Intent{Explicit: false}, cfg)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, body, out)

	// Replace on disabled strips conflicting standard fields and injects nested bool
	respBody := []byte(`{"model":"qwen","reasoning":{"effort":"none","summary":"auto"},"thinking":{"type":"enabled","budget_tokens":4096},"max_tokens":1024}`)
	out, changed, err = Apply(respBody, Intent{Explicit: true, Condition: ConditionDisabled}, cfg)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, gjson.GetBytes(out, "reasoning.effort").Exists())
	require.Equal(t, "auto", gjson.GetBytes(out, "reasoning.summary").String())
	require.False(t, gjson.GetBytes(out, "thinking").Exists())
	require.False(t, gjson.GetBytes(out, "chat_template_kwargs.enable_thinking").Bool())
	require.Equal(t, int64(1024), gjson.GetBytes(out, "max_tokens").Int())

	// Strip removes standard leaves and preserves empty parent pruning & reasoning.summary
	stripBody := []byte(`{"model":"qwen","reasoning_effort":"low","reasoning":{"effort":"low","summary":"concise"},"output_config":{"effort":"low"},"thinking":{"type":"enabled","budget_tokens":1024},"temperature":0.10}`)
	out, changed, err = Apply(stripBody, Intent{Explicit: true, Condition: ConditionLow}, cfg)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, gjson.GetBytes(out, "reasoning_effort").Exists())
	require.False(t, gjson.GetBytes(out, "reasoning.effort").Exists())
	require.Equal(t, "concise", gjson.GetBytes(out, "reasoning.summary").String())
	require.False(t, gjson.GetBytes(out, "output_config").Exists())
	require.False(t, gjson.GetBytes(out, "thinking").Exists())
	require.Contains(t, string(out), "0.10")

	// Replace on high injects budget_tokens number cleanly
	out, changed, err = Apply([]byte(`{"model":"qwen","reasoning_effort":"high"}`), Intent{Explicit: true, Condition: ConditionHigh}, cfg)
	require.NoError(t, err)
	require.True(t, changed)
	require.False(t, gjson.GetBytes(out, "reasoning_effort").Exists())
	require.Equal(t, "enabled", gjson.GetBytes(out, "thinking.type").String())
	require.Equal(t, int64(16000), gjson.GetBytes(out, "thinking.budget_tokens").Int())

	// Shape conflict when parent path is a scalar
	_, _, err = Apply([]byte(`{"model":"qwen","chat_template_kwargs":"scalar"}`), Intent{Explicit: true, Condition: ConditionDisabled}, cfg)
	require.True(t, errors.Is(err, ErrShapeConflict))
}

func TestEncodeDecodeRead(t *testing.T) {
	all := map[string]Config{
		"Qwen/Qwen3-32B": {
			Rules: map[string]Rule{
				ConditionDisabled: {Mode: ModeStrip},
				ConditionMedium:   {Mode: ModeDefault},
			},
		},
		"default-only": {
			Rules: map[string]Rule{
				ConditionLow: {Mode: ModeDefault},
			},
		},
	}
	encoded, err := EncodeAll(all)
	require.NoError(t, err)
	require.NotNil(t, encoded)
	require.NotContains(t, encoded, "default-only")

	extra := map[string]any{ExtraKey: encoded}
	cfg, found, err := Read(extra, "Qwen/Qwen3-32B")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, CurrentSchemaVersion, cfg.SchemaVersion)
	require.Equal(t, ModeStrip, cfg.Rules[ConditionDisabled].Mode)
	require.NotContains(t, cfg.Rules, ConditionMedium)

	decoded, err := DecodeAll(extra)
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	require.True(t, HasActive(decoded["Qwen/Qwen3-32B"]))
}
