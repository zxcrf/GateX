package jsoncanon

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestParseMode(t *testing.T) {
	cases := []struct {
		in     string
		want   Mode
		wantOK bool
	}{
		{"", ModeOff, true},
		{"off", ModeOff, true},
		{" OFF ", ModeOff, true},
		{"shadow", ModeShadow, true},
		{" allowlist ", ModeAllowlist, true},
		{"all", ModeAll, true},
		{"ALL", ModeAll, true},
		{"invalid_mode", ModeOff, false},
		{"partial", ModeOff, false},
	}
	for _, tc := range cases {
		got, ok := ParseMode(tc.in)
		require.Equal(t, tc.want, got, "input=%q", tc.in)
		require.Equal(t, tc.wantOK, ok, "input=%q", tc.in)
	}
}

func TestCanonicalizeJSON_SemanticsAndFidelity(t *testing.T) {
	t.Run("sorts object keys recursively and preserves array order", func(t *testing.T) {
		a := []byte(`{"limit":30,"items":[{"z":1,"a":2},{"y":3,"b":4}],"meta":{"k2":true,"k1":false},"file_path":"a.go","offset":0}`)
		b := []byte(`{ "offset" : 0 , "file_path" : "a.go" , "meta" : { "k1" : false , "k2" : true } , "items" : [ { "a" : 2 , "z" : 1 } , { "b" : 4 , "y" : 3 } ] , "limit" : 30 }`)

		outA, changedA, okA := CanonicalizeJSON(a)
		outB, changedB, okB := CanonicalizeJSON(b)
		require.True(t, okA && okB)
		require.True(t, changedA && changedB)
		require.Equal(t, `{"file_path":"a.go","items":[{"a":2,"z":1},{"b":4,"y":3}],"limit":30,"meta":{"k1":false,"k2":true},"offset":0}`, string(outA))
		require.Equal(t, outA, outB)

		// Idempotency
		outA2, changedA2, okA2 := CanonicalizeJSON(outA)
		require.True(t, okA2)
		require.False(t, changedA2)
		require.Equal(t, outA, outA2)
	})

	t.Run("preserves 64-bit integer and float literals", func(t *testing.T) {
		in := []byte(`{"z":1E+2,"f":1.0,"e":1e5,"neg":-0.0,"big":9007199254740993}`)
		out, changed, ok := CanonicalizeJSON(in)
		require.True(t, ok)
		require.True(t, changed)
		require.Equal(t, `{"big":9007199254740993,"e":1e5,"f":1.0,"neg":-0.0,"z":1E+2}`, string(out))
	})

	t.Run("disables HTML escaping", func(t *testing.T) {
		in := []byte(`{"b":"a & b","a":"<tag>foo</tag>"}`)
		out, changed, ok := CanonicalizeJSON(in)
		require.True(t, ok)
		require.True(t, changed)
		require.Equal(t, `{"a":"<tag>foo</tag>","b":"a & b"}`, string(out))
	})

	t.Run("handles depth 64 pass and depth 65 fail-open", func(t *testing.T) {
		makeNested := func(depth int) []byte {
			var sb strings.Builder
			for i := 0; i < depth; i++ {
				sb.WriteByte('[')
			}
			sb.WriteByte('1')
			for i := 0; i < depth; i++ {
				sb.WriteByte(']')
			}
			return []byte(sb.String())
		}

		out64, _, ok64 := CanonicalizeJSON(makeNested(64))
		require.True(t, ok64)
		require.NotNil(t, out64)

		out65, changed65, ok65 := CanonicalizeJSON(makeNested(65))
		require.False(t, ok65)
		require.False(t, changed65)
		require.Nil(t, out65)
	})

	t.Run("fail-open on duplicate keys, trailing garbage, invalid JSON, invalid UTF-8 and lone surrogates", func(t *testing.T) {
		bads := [][]byte{
			[]byte(`{"a":1,"a":2}`),
			[]byte(`{"b":{"x":1,"x":2},"a":1}`),
			[]byte(`{"a":1}trailing`),
			[]byte(`{"file_path":`),
			[]byte(``),
			[]byte{'{', '"', 'a', '"', ':', '"', 0xff, '"', '}'},
			[]byte(`{"a":"\ud800"}`),
			[]byte(`{"a":"hi\udc00"}`),
		}
		for _, bad := range bads {
			out, changed, ok := CanonicalizeJSON(bad)
			require.False(t, ok, "expected fail-open for %q", bad)
			require.False(t, changed, "expected unchanged for %q", bad)
			require.Nil(t, out, "expected nil out for %q", bad)
		}
	})

	t.Run("preserves legitimate U+FFFD without false positive", func(t *testing.T) {
		rawUTF8 := []byte("{\"b\":1,\"a\":\"ok\uFFFD\"}")
		out, changed, ok := CanonicalizeJSON(rawUTF8)
		require.True(t, ok)
		require.True(t, changed)
		require.Equal(t, "{\"a\":\"ok\uFFFD\",\"b\":1}", string(out))

		rawEscaped := []byte(`{"b":1,"a":"ok\ufffd"}`)
		out2, changed2, ok2 := CanonicalizeJSON(rawEscaped)
		require.True(t, ok2)
		require.True(t, changed2)
		require.Equal(t, "{\"a\":\"ok\uFFFD\",\"b\":1}", string(out2))
	})
}

func TestGjsonValidBytes_StrictnessGate(t *testing.T) {
	inv := string([]byte{0xff})
	samples := []struct {
		name string
		doc  string
	}{
		{"trailing comma array", `{"a":[1,2,],"b":1}`},
		{"trailing comma object", `{"a":1,"b":2,}`},
		{"unquoted key", `{a:1}`},
		{"single quotes", `{'a':1}`},
		{"NaN", `{"a":NaN}`},
		{"Infinity", `{"a":Infinity}`},
		{"leading plus", `{"a":+1}`},
		{"leading zero", `{"a":01}`},
		{"hex number", `{"a":0x10}`},
		{"trailing garbage", `{"a":1}x`},
		{"two top-level values", `{"a":1}{"b":2}`},
		{"comment", `{"a":1/*c*/}`},
		{"unterminated string", `{"a":"b`},
		{"invalid escape", `{"a":"\x41"}`},
		{"literal tab in string", "{\"a\":\"\t\"}"},
		{"literal newline in string", "{\"a\":\"\n\"}"},
		{"invalid UTF-8 in string", "{\"a\":\"" + inv + "\"}"},
		{"lone surrogate", `{"a":"\ud800"}`},
		{"leading .5", `{"a":.5}`},
		{"1. trailing dot", `{"a":1.}`},
		{"missing comma", `[1 2]`},
		{"empty", ``},
		{"whitespace only", `   `},
		{"BOM prefix", "\ufeff{\"a\":1}"},
		{"duplicate key", `{"a":1,"a":2}`},
	}

	for _, s := range samples {
		b := []byte(s.doc)
		require.Equal(t, json.Valid(b), gjson.ValidBytes(b), "strictness mismatch on %s", s.name)
	}

	// Verify the 3 cases accepted by both json.Valid and gjson.ValidBytes are safely fail-opened by jsoncanon.
	bodyWithRawInvalidUTF8 := []byte(`{"messages":[{"role":"assistant","tool_calls":[` +
		`{"id":"c1","type":"function","function":{"name":"f","arguments":"{\"a\":\"` + inv + `\"}"}},` +
		`{"id":"c2","type":"function","function":{"name":"f","arguments":"{\"b\":1,\"a\":2}"}}` +
		`]}]}`)
	require.True(t, gjson.ValidBytes(bodyWithRawInvalidUTF8))
	out, stats := CanonicalizeChatCompletionsBody(bodyWithRawInvalidUTF8, 0)
	require.Equal(t, 1, stats.SkippedInvalidUTF8)
	require.Equal(t, 1, stats.RewrittenCalls)
	require.Contains(t, string(out), `"arguments":"{\"a\":2,\"b\":1}"`)

	bodyCleanOuter := []byte(`{
		"tools":[{"type":"function","function":{"name":"t1","parameters":{"x":1,"x":2}}}],
		"messages":[
			{"role":"assistant","tool_calls":[
				{"id":"c1","type":"function","function":{"name":"f","arguments":"{\"a\":\"\\ud800\"}"}},
				{"id":"c2","type":"function","function":{"name":"f","arguments":"{\"a\":1,\"a\":2}"}},
				{"id":"c3","type":"function","function":{"name":"f","arguments":"{\"b\":1,\"a\":2}"}}
			]}
		]
	}`)
	out2, stats2 := CanonicalizeChatCompletionsBody(bodyCleanOuter, 0)
	require.Equal(t, 0, stats2.SkippedInvalidBody)
	require.Equal(t, 2, stats2.SkippedDuplicateKey)
	require.Equal(t, 1, stats2.SkippedInvalidUTF8)
	require.Equal(t, 1, stats2.RewrittenCalls)
	require.Contains(t, string(out2), `"arguments":"{\"a\":2,\"b\":1}"`)
	require.Contains(t, string(out2), `"arguments":"{\"a\":\"\\ud800\"}"`)
	require.Contains(t, string(out2), `"arguments":"{\"a\":1,\"a\":2}"`)
}

func TestCanonicalizeChatCompletionsBody_FirstTurnToolsOnlyAndEscapeDrift(t *testing.T) {
	// First turn: tools only, no tool_calls yet.
	req1 := []byte(`{"model":"m","tools":[{"function":{"parameters":{"b":1,"a":2},"name":"Read"},"type":"function"}],"messages":[{"role":"user","content":"hi"}]}`)
	req2 := []byte(`{"model":"m","tools":[{"function":{"name":"Read","parameters":{"a":2,"b":1}},"type":"function"}],"messages":[{"role":"user","content":"hi"}]}`)

	out1, s1 := CanonicalizeChatCompletionsBody(req1, 0)
	out2, s2 := CanonicalizeChatCompletionsBody(req2, 0)
	require.Equal(t, 1, s1.TotalTools)
	require.Equal(t, 1, s1.RewrittenTools)
	require.Equal(t, 1, s2.TotalTools)
	require.Equal(t, 0, s2.RewrittenTools)
	require.Equal(t, string(out1), string(out2))

	// Escape drift on already-key-sorted arguments (\u00e9 vs é, \/ vs /).
	esc1 := []byte(`{"messages":[{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"f","arguments":"{\"a\":\"\u00e9\\/x\"}"}}]}]}`)
	esc2 := []byte(`{"messages":[{"role":"assistant","tool_calls":[{"id":"1","type":"function","function":{"name":"f","arguments":"{\"a\":\"é/x\"}"}}]}]}`)
	eOut1, es1 := CanonicalizeChatCompletionsBody(esc1, 0)
	eOut2, es2 := CanonicalizeChatCompletionsBody(esc2, 0)
	require.Equal(t, 1, es1.RewrittenCalls)
	require.Equal(t, 0, es2.RewrittenCalls)
	require.Equal(t, string(eOut1), string(eOut2))
}

func TestCanonicalizeChatCompletionsBody_GjsonOffsetsAndOrdering(t *testing.T) {
	// messages placed BEFORE tools, leading whitespace, multi-byte UTF-8, duplicate identical values, non-assistant ignored.
	doc := []byte("  \n{\n" +
		`  "model": "m",` + "\n" +
		`  "messages": [` + "\n" +
		`    {"role": "user", "content": "{\"b\":1,\"a\":2}"},` + "\n" +
		`    {"role": "assistant", "content": " Café \"x\" ", "tool_calls": [` + "\n" +
		`      {"id": "c1", "type": "function", "function": {"name": "Read", "arguments": "{\"b\":1,\"a\":2}"}},` + "\n" +
		`      {"id": "c2", "type": "function", "function": {"name": "Read", "arguments": "{\"b\":1,\"a\":2}"}},` + "\n" +
		`      {"id": "c3", "type": "function", "function": {"name": "Write", "arguments": "{\"z\":\"中文\",\"a\":\"<x>&\"}"}}` + "\n" +
		`    ]},` + "\n" +
		`    {"role": "tool", "tool_call_id": "c1", "content": "{\"b\":1,\"a\":2}"}` + "\n" +
		`  ],` + "\n" +
		`  "tools": [` + "\n" +
		`    {"type": "function", "function": {"parameters": {"b": 1, "a": 2}, "name": "Read"}},` + "\n" +
		`    {"type": "function", "function": {"parameters": {"b": 1, "a": 2}, "name": "Read"}}` + "\n" +
		`  ]` + "\n" +
		"}")

	out, stats := CanonicalizeChatCompletionsBody(doc, 0)
	require.True(t, gjson.ValidBytes(out))
	require.Equal(t, 0, stats.SkippedOffsetMismatch)
	require.Equal(t, 2, stats.TotalTools)
	require.Equal(t, 2, stats.RewrittenTools)
	require.Equal(t, 3, stats.TotalCalls)
	require.Equal(t, 3, stats.RewrittenCalls)
	require.Equal(t, `{"b":1,"a":2}`, gjson.GetBytes(out, "messages.0.content").String())
	require.Equal(t, `{"a":2,"b":1}`, gjson.GetBytes(out, "messages.1.tool_calls.0.function.arguments").String())
	require.Equal(t, `{"a":2,"b":1}`, gjson.GetBytes(out, "messages.1.tool_calls.1.function.arguments").String())
	require.Equal(t, `{"a":"<x>&","z":"中文"}`, gjson.GetBytes(out, "messages.1.tool_calls.2.function.arguments").String())
	require.Equal(t, `{"function":{"name":"Read","parameters":{"a":2,"b":1}},"type":"function"}`, gjson.GetBytes(out, "tools.0").Raw)
	require.Equal(t, `{"function":{"name":"Read","parameters":{"a":2,"b":1}},"type":"function"}`, gjson.GetBytes(out, "tools.1").Raw)

	// Re-running must be strict no-op returning original slice.
	out2, stats2 := CanonicalizeChatCompletionsBody(out, 0)
	require.Equal(t, 0, stats2.RewrittenTools)
	require.Equal(t, 0, stats2.RewrittenCalls)
	require.Equal(t, &out[0], &out2[0])
}

func TestCanonicalizeChatCompletionsBody_FailOpenGuards(t *testing.T) {
	t.Run("invalid body", func(t *testing.T) {
		bad := []byte(`{"tools":[{"a":1}],"messages":[`)
		out, stats := CanonicalizeChatCompletionsBody(bad, 0)
		require.Equal(t, 1, stats.SkippedInvalidBody)
		require.Equal(t, &bad[0], &out[0])
	})

	t.Run("oversized body skipped with 0 allocs", func(t *testing.T) {
		big := []byte(`{"tools":[{"b":1,"a":2}]}`)
		out, stats := CanonicalizeChatCompletionsBody(big, 10)
		require.Equal(t, 1, stats.SkippedTooLarge)
		require.Equal(t, &big[0], &out[0])
	})

	t.Run("partial malformed arg does not block other calls", func(t *testing.T) {
		body := []byte(`{"messages":[{"role":"assistant","tool_calls":[` +
			`{"id":"1","type":"function","function":{"name":"f","arguments":"{\"broken\":"}},` +
			`{"id":"2","type":"function","function":{"name":"f","arguments":"{\"a\":1}trailing"}},` +
			`{"id":"3","type":"function","function":{"name":"f","arguments":"{\"b\":2,\"a\":1}"}}` +
			`]}]}`)
		out, stats := CanonicalizeChatCompletionsBody(body, 0)
		require.Equal(t, 3, stats.TotalCalls)
		require.Equal(t, 2, stats.SkippedInvalidArg)
		require.Equal(t, 1, stats.RewrittenCalls)
		require.Equal(t, `{"broken":`, gjson.GetBytes(out, "messages.0.tool_calls.0.function.arguments").String())
		require.Equal(t, `{"a":1}trailing`, gjson.GetBytes(out, "messages.0.tool_calls.1.function.arguments").String())
		require.Equal(t, `{"a":1,"b":2}`, gjson.GetBytes(out, "messages.0.tool_calls.2.function.arguments").String())
	})
}

// buildSyntheticLongPair generates two semantically identical Chat Completions payloads
// mirroring the 2026-12-09 incident profile:
// - 17 tools (15 with differing key order)
// - 1326 / 1328 messages (203 overlapping tool_calls with randomized key order, plus large 50KB+ payloads)
// - plus an appended user turn on the second request.
func buildSyntheticLongPair(includeLargeWrite bool, targetBodyBytes int) (req1, req2 []byte) {
	type toolSpec struct {
		name string
	}
	var tools1, tools2 []string
	for i := 0; i < 17; i++ {
		name := fmt.Sprintf("Tool_%02d", i)
		if i < 15 {
			t1 := fmt.Sprintf(`{"type":"function","function":{"description":"tool %d","parameters":{"required":["path"],"properties":{"limit":{"type":"integer"},"file_path":{"type":"string"},"offset":{"type":"integer"}},"type":"object"},"name":%q}}`, i, name)
			t2 := fmt.Sprintf(`{"function":{"name":%q,"parameters":{"type":"object","properties":{"offset":{"type":"integer"},"file_path":{"type":"string"},"limit":{"type":"integer"}},"required":["path"]},"description":"tool %d"},"type":"function"}`, name, i)
			tools1 = append(tools1, t1)
			tools2 = append(tools2, t2)
		} else {
			tc := fmt.Sprintf(`{"function":{"description":"tool %d","name":%q,"parameters":{"properties":{"file_path":{"type":"string"},"limit":{"type":"integer"},"offset":{"type":"integer"}},"required":["path"],"type":"object"}},"type":"function"}`, i, name)
			tools1 = append(tools1, tc)
			tools2 = append(tools2, tc)
		}
	}

	paddingContent := strings.Repeat("ctx_token_padding_", 95)                     // ~1.7 KB per turn => ~2.7 MB across 1326 msgs
	largeCode := strings.Repeat("func sampleLine() { return \"<ok>&é\" }\n", 1400) // ~53 KB

	var msgs1, msgs2 []string
	// First 15 messages (0..14) identical
	msgs1 = append(msgs1, `{"role":"system","content":"You are a coding assistant."}`)
	msgs2 = append(msgs2, `{"role":"system","content":"You are a coding assistant."}`)
	for i := 1; i < 15; i++ {
		m := fmt.Sprintf(`{"role":"user","content":"prefix turn %d %s"}`, i, paddingContent[:256])
		msgs1 = append(msgs1, m)
		msgs2 = append(msgs2, m)
	}

	// Remaining overlapping messages up to 1326 total
	callIdx := 0
	for i := 15; i < 1326; i++ {
		if i%6 == 3 && callIdx < 203 {
			var a1, a2 string
			if includeLargeWrite && callIdx < 4 {
				b1, _ := json.Marshal(fmt.Sprintf(`{"content":%q,"file_path":"/repo/file_%d.go"}`, largeCode, callIdx))
				b2, _ := json.Marshal(fmt.Sprintf(`{"file_path":"/repo/file_%d.go","content":%q}`, callIdx, largeCode))
				a1 = string(b1)
				a2 = string(b2)
			} else if callIdx%10 == 0 {
				a1 = fmt.Sprintf(`"{\"limit\":30,\"file_path\":\"/repo/src/%d.go\",\"note\":\"\u00e9\\/x\",\"offset\":0}"`, callIdx)
				a2 = fmt.Sprintf(`"{\"offset\":0,\"note\":\"é/x\",\"file_path\":\"/repo/src/%d.go\",\"limit\":30}"`, callIdx)
			} else {
				a1 = fmt.Sprintf(`"{\"limit\":30,\"file_path\":\"/repo/src/%d.go\",\"offset\":%d}"`, callIdx, callIdx*10)
				a2 = fmt.Sprintf(`"{\"file_path\":\"/repo/src/%d.go\",\"offset\":%d,\"limit\":30}"`, callIdx, callIdx*10)
			}
			m1 := fmt.Sprintf(`{"role":"assistant","tool_calls":[{"id":"call_%d","type":"function","function":{"name":"Read","arguments":%s}}]}`, callIdx, a1)
			m2 := fmt.Sprintf(`{"role":"assistant","tool_calls":[{"id":"call_%d","type":"function","function":{"name":"Read","arguments":%s}}]}`, callIdx, a2)
			msgs1 = append(msgs1, m1)
			msgs2 = append(msgs2, m2)
			callIdx++
		} else if i%6 == 4 && callIdx > 0 && len(msgs1)%2 == 0 {
			m := fmt.Sprintf(`{"role":"tool","tool_call_id":"call_%d","content":%q}`, callIdx-1, paddingContent)
			msgs1 = append(msgs1, m)
			msgs2 = append(msgs2, m)
		} else {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			m := fmt.Sprintf(`{"role":%q,"content":"msg %d %s"}`, role, i, paddingContent)
			msgs1 = append(msgs1, m)
			msgs2 = append(msgs2, m)
		}
	}

	if targetBodyBytes > 0 {
		approx := len(strings.Join(msgs1, ","))
		if approx < targetBodyBytes {
			extra := targetBodyBytes - approx
			blob := strings.Repeat("Z", extra)
			// Pad an early user turn rather than adding messages so counts stay 1326 / 1328.
			padded := fmt.Sprintf(`{"role":"user","content":"prefix turn 14 padding %s"}`, blob)
			msgs1[14] = padded
			msgs2[14] = padded
		}
	}

	// Second request adds 2 trailing messages.
	msgs2 = append(msgs2,
		`{"role":"assistant","content":"Acknowledged."}`,
		`{"role":"user","content":"Summarize in 40 chars."}`,
	)

	req1 = []byte(fmt.Sprintf(`{"model":"deepseek-v4.1-flash-1017","stream":true,"tools":[%s],"messages":[%s]}`,
		strings.Join(tools1, ","), strings.Join(msgs1, ",")))
	req2 = []byte(fmt.Sprintf(`{"model":"deepseek-v4.1-flash-1017","stream":true,"tools":[%s],"messages":[%s]}`,
		strings.Join(tools2, ","), strings.Join(msgs2, ",")))
	return req1, req2
}

func TestSyntheticGolden_IncidentProfile(t *testing.T) {
	req1, req2 := buildSyntheticLongPair(false, 2_726_671)
	require.Greater(t, len(req1), 2_700_000)

	out1, s1 := CanonicalizeChatCompletionsBody(req1, 0)
	out2, s2 := CanonicalizeChatCompletionsBody(req2, 0)

	require.Equal(t, 17, s1.TotalTools)
	require.Equal(t, 15, s1.RewrittenTools)
	require.Equal(t, 203, s1.TotalCalls)
	require.Equal(t, 203, s1.RewrittenCalls)
	require.Equal(t, 0, s1.SkippedInvalidBody)
	require.Equal(t, 0, s1.SkippedOffsetMismatch)

	require.Equal(t, 17, s2.TotalTools)
	require.Equal(t, 15, s2.RewrittenTools)
	require.Equal(t, 203, s2.TotalCalls)
	require.Equal(t, 203, s2.RewrittenCalls)

	// Tools must be byte-for-byte identical.
	require.Equal(t, gjson.GetBytes(out1, "tools").Raw, gjson.GetBytes(out2, "tools").Raw)

	// All 1326 overlapping messages must be byte-for-byte identical.
	m1 := gjson.GetBytes(out1, "messages").Array()
	m2 := gjson.GetBytes(out2, "messages").Array()
	require.Len(t, m1, 1326)
	require.Len(t, m2, 1328)
	for i := 0; i < 1326; i++ {
		require.Equal(t, m1[i].Raw, m2[i].Raw, "message %d diverged", i)
	}

	// Idempotency check on output.
	out1Again, s1Again := CanonicalizeChatCompletionsBody(out1, 0)
	require.Equal(t, 0, s1Again.RewrittenTools)
	require.Equal(t, 0, s1Again.RewrittenCalls)
	require.Equal(t, &out1[0], &out1Again[0])
}

func TestZeroAllocFastPathsAndZeroRewriteNoCopy(t *testing.T) {
	noTools := []byte(`{"model":"gpt-5","stream":true,"messages":[{"role":"user","content":"hello world"}]}`)
	allocsNoTools := testing.AllocsPerRun(100, func() {
		out, stats := CanonicalizeChatCompletionsBody(noTools, 0)
		if stats.RewrittenCalls != 0 || stats.RewrittenTools != 0 || &out[0] != &noTools[0] {
			t.Fatalf("unexpected rewrite or copy on no-tools path")
		}
	})
	require.Equal(t, float64(0), allocsNoTools, "no-tools fast path must have 0 allocs")

	tooLarge := []byte(`{"tools":[{"a":1}],"messages":[{"role":"user","content":"abcdef"}]}`)
	allocsTooLarge := testing.AllocsPerRun(100, func() {
		out, stats := CanonicalizeChatCompletionsBody(tooLarge, 16)
		if stats.SkippedTooLarge != 1 || &out[0] != &tooLarge[0] {
			t.Fatalf("unexpected state on too-large fast path")
		}
	})
	require.Equal(t, float64(0), allocsTooLarge, "too-large fast path must have 0 allocs")

	req1, _ := buildSyntheticLongPair(false, 0)
	canonReq1, _ := CanonicalizeChatCompletionsBody(req1, 0)
	outZero, statsZero := CanonicalizeChatCompletionsBody(canonReq1, 0)
	require.Equal(t, 0, statsZero.RewrittenTools)
	require.Equal(t, 0, statsZero.RewrittenCalls)
	require.Equal(t, &canonReq1[0], &outZero[0], "zero-rewrite path must not copy whole body slice")
}

func TestMayNeedCanonicalizationAndHasAssistantHistory(t *testing.T) {
	noTools := []byte(`{"model":"m","messages":[{"role":"system","content":"s"},{"role":"user","content":"hello"}]}`)
	withToolsNoAssist := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"system","content":"s"},{"role":"user","content":"talk about \"assistant\" role"}]}`)
	withAssist := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"user","content":"hi"},{"role":"assistant","content":"ok"}]}`)

	require.False(t, MayNeedCanonicalization(noTools))
	require.True(t, MayNeedCanonicalization(withToolsNoAssist))
	require.True(t, MayNeedCanonicalization(withAssist))

	require.False(t, HasAssistantHistory(nil))
	require.False(t, HasAssistantHistory(noTools))
	require.False(t, HasAssistantHistory(withToolsNoAssist))
	require.True(t, HasAssistantHistory(withAssist))

	allocsNoAssistMarker := testing.AllocsPerRun(50, func() {
		if HasAssistantHistory(noTools) {
			t.Fatal("unexpected assistant history")
		}
	})
	require.Zero(t, allocsNoAssistMarker)

	allocsNoTools := testing.AllocsPerRun(50, func() {
		if MayNeedCanonicalization(noTools) {
			t.Fatal("unexpected tools marker")
		}
	})
	require.Zero(t, allocsNoTools)
}

func TestCanonicalizeChatCompletionsBody_ReorderedVsFormattingOnly(t *testing.T) {
	t.Run("whitespace and HTML escaping only sets Rewritten without Reordered", func(t *testing.T) {
		body := []byte(`{
			"model": "m",
			"tools": [
				{
					"function": {
						"description": "a < b",
						"name": "read",
						"parameters": { "a": 1, "b": 2 }
					},
					"type": "function"
				}
			],
			"messages": [
				{
					"role": "assistant",
					"tool_calls": [
						{
							"id": "call_1",
							"type": "function",
							"function": {
								"name": "read",
								"arguments": "{ \"a\": 1, \"b\": \"x\u003cy\" }"
							}
						}
					]
				}
			]
		}`)

		out, stats := CanonicalizeChatCompletionsBody(body, 0)
		require.NotEqual(t, string(body), string(out))
		require.Equal(t, 1, stats.TotalTools)
		require.Equal(t, 1, stats.RewrittenTools)
		require.Equal(t, 0, stats.ReorderedTools)
		require.Equal(t, 1, stats.TotalCalls)
		require.Equal(t, 1, stats.RewrittenCalls)
		require.Equal(t, 0, stats.ReorderedCalls)
		require.False(t, stats.HasKeyOrderChange())
	})

	t.Run("unsorted keys at top level or nested objects set Reordered", func(t *testing.T) {
		body := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"read","parameters":{"a":1,"nested":{"z":9,"b":2}}}}],"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"b\":2,\"a\":1}"}}]}]}`)

		out, stats := CanonicalizeChatCompletionsBody(body, 0)
		require.NotEqual(t, string(body), string(out))
		require.Equal(t, 1, stats.RewrittenTools)
		require.Equal(t, 1, stats.ReorderedTools)
		require.Equal(t, 1, stats.RewrittenCalls)
		require.Equal(t, 1, stats.ReorderedCalls)
		require.True(t, stats.HasKeyOrderChange())
	})

	t.Run("duplicate key or max depth fail-open does not increment Reordered", func(t *testing.T) {
		dupBody := []byte(`{"model":"m","tools":[{"type":"function","function":{"name":"read","parameters":{"z":1,"z":2}}}],"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{\"b\":1,\"b\":2}"}}]}]}`)
		outDup, statsDup := CanonicalizeChatCompletionsBody(dupBody, 0)
		require.Equal(t, dupBody, outDup)
		require.Equal(t, 0, statsDup.ReorderedTools)
		require.Equal(t, 0, statsDup.ReorderedCalls)
		require.False(t, statsDup.HasKeyOrderChange())

		deep := `{"z":1,"a":` + strings.Repeat(`{"k":`, MaxCanonicalJSONDepth+2) + `1` + strings.Repeat(`}`, MaxCanonicalJSONDepth+2) + `}`
		deepBody := []byte(fmt.Sprintf(`{"model":"m","tools":[%s],"messages":[]}`, deep))
		outDeep, statsDeep := CanonicalizeChatCompletionsBody(deepBody, 0)
		require.Equal(t, deepBody, outDeep)
		require.Equal(t, 1, statsDeep.SkippedDepth)
		require.Equal(t, 0, statsDeep.ReorderedTools)
		require.False(t, statsDeep.HasKeyOrderChange())
	})
}

func BenchmarkCanonicalize_2_7MB_Rewrite(b *testing.B) {
	req1, _ := buildSyntheticLongPair(false, 2_726_671)
	b.SetBytes(int64(len(req1)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, stats := CanonicalizeChatCompletionsBody(req1, 0)
		if stats.RewrittenCalls == 0 || len(out) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCanonicalize_2_7MB_Rewrite_Parallel(b *testing.B) {
	req1, _ := buildSyntheticLongPair(false, 2_726_671)
	b.SetBytes(int64(len(req1)))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			out, stats := CanonicalizeChatCompletionsBody(req1, 0)
			if stats.RewrittenCalls == 0 || len(out) == 0 {
				b.Fatal("unexpected empty result")
			}
		}
	})
}

func BenchmarkCanonicalize_2_7MB_ZeroRewrite(b *testing.B) {
	req1, _ := buildSyntheticLongPair(false, 2_726_671)
	canon, _ := CanonicalizeChatCompletionsBody(req1, 0)
	b.SetBytes(int64(len(canon)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, stats := CanonicalizeChatCompletionsBody(canon, 0)
		if stats.RewrittenCalls != 0 || &out[0] != &canon[0] {
			b.Fatal("expected zero-rewrite no-copy")
		}
	}
}

func BenchmarkCanonicalize_LargeWriteArgs(b *testing.B) {
	req1, _ := buildSyntheticLongPair(true, 2_726_671)
	b.SetBytes(int64(len(req1)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, stats := CanonicalizeChatCompletionsBody(req1, 0)
		if stats.RewrittenCalls == 0 || len(out) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCanonicalize_32MiB_Limit(b *testing.B) {
	req32, _ := buildSyntheticLongPair(true, 31*1024*1024)
	if int64(len(req32)) > DefaultMaxCanonicalBodyBytes {
		b.Fatalf("fixture exceeded 32 MiB: %d", len(req32))
	}
	b.SetBytes(int64(len(req32)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, stats := CanonicalizeChatCompletionsBody(req32, 0)
		if stats.RewrittenCalls == 0 || len(out) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func BenchmarkCanonicalize_32MiB_Limit_Parallel(b *testing.B) {
	req32, _ := buildSyntheticLongPair(true, 31*1024*1024)
	if int64(len(req32)) > DefaultMaxCanonicalBodyBytes {
		b.Fatalf("fixture exceeded 32 MiB: %d", len(req32))
	}
	b.SetBytes(int64(len(req32)))
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			out, stats := CanonicalizeChatCompletionsBody(req32, 0)
			if stats.RewrittenCalls == 0 || len(out) == 0 {
				b.Fatal("unexpected empty result")
			}
		}
	})
}
