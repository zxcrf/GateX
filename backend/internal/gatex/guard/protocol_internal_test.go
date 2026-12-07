//go:build unit

package guard

// Internal tests for the request-body protocol layer. They live in package
// guard because the caps (maxExtractedFields / maxExtractedAttachments) and the
// route table are unexported, and because the byte-fidelity guarantee is about
// the exact bytes SetField hands back to the gateway.

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const chatBody = `{
  "model": "gpt-4o",
  "temperature": 0.2,
  "stream": true,
  "tools": [{"type": "function", "function": {"name": "lookup", "description": "Look up a record", "parameters": {"type": "object", "properties": {"id": {"type": "string"}}}}}],
  "messages": [
    {"role": "system", "content": "You are a careful assistant."},
    {"role": "user", "content": [
      {"type": "text", "text": "Summarise the attached contract."},
      {"type": "image_url", "image_url": {"url": "data:image/png;base64,iVBORw0KGgo="}},
      {"type": "file", "file": {"filename": "contract.pdf", "file_data": "data:application/pdf;base64,JVBERi0="}},
      {"type": "input_audio", "input_audio": {"data": "AAAA", "format": "wav"}}
    ]}
  ]
}`

const responsesBody = `{
  "model": "gpt-5",
  "instructions": "Answer with citations.",
  "input": [
    {"role": "user", "content": [
      {"type": "input_text", "text": "What changed in the policy?"},
      {"type": "input_file", "filename": "policy.pdf", "file_data": "data:application/pdf;base64,JVBERi0="},
      {"type": "input_image", "image_url": "data:image/jpeg;base64,/9j/4AAQ"}
    ]},
    "and the appendix"
  ]
}`

const anthropicBody = `{
  "model": "claude-sonnet-4",
  "max_tokens": 1024,
  "system": [{"type": "text", "text": "You are a reviewer.", "cache_control": {"type": "ephemeral"}}],
  "messages": [
    {"role": "user", "content": [
      {"type": "text", "text": "Review this invoice."},
      {"type": "document", "title": "invoice.pdf", "source": {"type": "base64", "media_type": "application/pdf", "data": "JVBERi0="}},
      {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}}
    ]}
  ]
}`

const geminiBody = `{
  "systemInstruction": {"parts": [{"text": "Be terse."}]},
  "contents": [
    {"role": "user", "parts": [
      {"text": "Describe this chart."},
      {"inlineData": {"mimeType": "image/png", "data": "iVBORw0KGgo="}},
      {"fileData": {"mimeType": "application/pdf", "fileUri": "gs://bucket/report.pdf"}}
    ]}
  ],
  "generationConfig": {"temperature": 0.1, "topP": 0.9}
}`

func TestExtractRequestProtocols(t *testing.T) {
	cases := []struct {
		name        string
		route       string
		body        string
		protocol    string
		fields      []TextField
		attachments []AttachmentMeta
	}{
		{
			name:     "openai chat",
			route:    "/v1/chat/completions",
			body:     chatBody,
			protocol: ProtocolOpenAIChat,
			// The system prompt stays first; the rest is newest first, so the
			// byte budget is spent on the turn the user just sent.
			fields: []TextField{
				{Path: "messages.0.content", Role: "system", Text: "You are a careful assistant."},
				{Path: "messages.1.content.0.text", Role: "user", Text: "Summarise the attached contract."},
			},
			attachments: []AttachmentMeta{
				{MIMEType: "image/png"},
				{Filename: "contract.pdf"},
				{MIMEType: "audio/wav"},
			},
		},
		{
			name:     "openai responses",
			route:    "/v1/responses",
			body:     responsesBody,
			protocol: ProtocolOpenAIResponses,
			// instructions stay first; the input list is newest first.
			fields: []TextField{
				{Path: "instructions", Role: "system", Text: "Answer with citations."},
				{Path: "input.1", Role: "user", Text: "and the appendix"},
				{Path: "input.0.content.0.text", Role: "user", Text: "What changed in the policy?"},
			},
			attachments: []AttachmentMeta{
				{Filename: "policy.pdf", MIMEType: "application/pdf"},
				{MIMEType: "image/jpeg"},
			},
		},
		{
			name:     "anthropic messages",
			route:    "/v1/messages",
			body:     anthropicBody,
			protocol: ProtocolAnthropic,
			fields: []TextField{
				{Path: "system.0.text", Role: "system", Text: "You are a reviewer."},
				{Path: "messages.0.content.0.text", Role: "user", Text: "Review this invoice."},
			},
			attachments: []AttachmentMeta{
				{Filename: "invoice.pdf", MIMEType: "application/pdf"},
				{MIMEType: "image/png"},
			},
		},
		{
			name:     "gemini generate content",
			route:    "/v1beta/models/gemini-2.5-pro:generateContent",
			body:     geminiBody,
			protocol: ProtocolGemini,
			fields: []TextField{
				{Path: "systemInstruction.parts.0.text", Role: "system", Text: "Be terse."},
				{Path: "contents.0.parts.0.text", Role: "user", Text: "Describe this chart."},
			},
			attachments: []AttachmentMeta{
				{MIMEType: "image/png"},
				{MIMEType: "application/pdf"},
			},
		},
		{
			name:     "openai media embeddings",
			route:    "/v1/embeddings",
			body:     `{"model": "text-embedding-3-small", "input": ["first chunk", "second chunk"], "encoding_format": "float"}`,
			protocol: ProtocolOpenAIMedia,
			fields: []TextField{
				{Path: "input.0", Text: "first chunk"},
				{Path: "input.1", Text: "second chunk"},
			},
		},
		{
			name:     "openai media images",
			route:    "/v1/images/generations",
			body:     `{"model": "gpt-image-1", "prompt": "A lighthouse at dusk", "n": 1, "size": "1024x1024"}`,
			protocol: ProtocolOpenAIMedia,
			fields: []TextField{
				{Path: "prompt", Text: "A lighthouse at dusk"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractRequest(tc.route, []byte(tc.body))
			require.True(t, ok)
			require.Equal(t, tc.protocol, got.Protocol)
			require.Equal(t, tc.fields, got.Fields)
			require.Equal(t, tc.attachments, got.Attachments)
		})
	}
}

func TestProtocolForRoute(t *testing.T) {
	cases := []struct {
		route    string
		protocol string
		ok       bool
	}{
		{"/v1/chat/completions", ProtocolOpenAIChat, true},
		{"/chat/completions", ProtocolOpenAIChat, true},
		{"/v1/responses", ProtocolOpenAIResponses, true},
		{"/v1/responses/compact", ProtocolOpenAIResponses, true},
		{"/responses", ProtocolOpenAIResponses, true},
		{"/backend-api/codex/responses", ProtocolOpenAIResponses, true},
		{"/v1/messages", ProtocolAnthropic, true},
		{"/v1/messages/count_tokens", ProtocolAnthropic, true},
		{"/antigravity/v1/messages", ProtocolAnthropic, true},
		{"/v1beta/models/gemini-2.5-flash:streamGenerateContent", ProtocolGemini, true},
		{"/antigravity/v1beta/models/gemini-2.5-pro:generateContent", ProtocolGemini, true},
		{"/v1beta/cachedContents", ProtocolGemini, true},
		{"/v1/embeddings", ProtocolOpenAIMedia, true},
		{"/embeddings", ProtocolOpenAIMedia, true},
		{"/v1/images/generations", ProtocolOpenAIMedia, true},
		{"/v1/videos/generations", ProtocolOpenAIMedia, true},
		{"/v1/tts", ProtocolOpenAIMedia, true},
		{"/v1/alpha/search", ProtocolOpenAIMedia, true},
		// A query string must not change the protocol.
		{"/v1/chat/completions?stream=true", ProtocolOpenAIChat, true},
		// A longer segment is a different endpoint, not a prefix match.
		{"/v1/responsesXYZ", "", false},
		{"/v1/chat/completionsXYZ", "", false},
		{"/v1/messagesXYZ", "", false},
		{"/v1/unknown", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.route, func(t *testing.T) {
			protocol, ok := protocolForRoute(tc.route)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.protocol, protocol)
		})
	}
}

// TestSetFieldPreservesOtherBytes is the byte-fidelity contract: masking one
// field must not re-encode the rest of the document. The body below carries the
// values a re-marshal would rewrite (1.0 becomes 1, 1e3 becomes 1000, a 20-digit
// integer loses precision) plus the parts the guard does not understand.
func TestSetFieldPreservesOtherBytes(t *testing.T) {
	body := []byte(`{
  "model": "gpt-4o",
  "temperature": 1.0,
  "top_p": 1e3,
  "seed": 12345678901234567890,
  "stream": true,
  "tools": [{"type": "function", "function": {"name": "lookup", "strict": false, "parameters": {"type": "object", "properties": {"id": {"type": "string"}}}}}],
  "metadata": {"trace": {"nested": {"deep": [1, 2, 3]}}},
  "messages": [
    {"role": "system", "content": "You are a careful assistant."},
    {"role": "user", "content": [{"type": "text", "text": "Summarise the attached contract."}]}
  ]
}`)
	masked := "You are a careful assistant. [MASKED]"

	newBody, err := SetField(body, "messages.0.content", masked)
	require.NoError(t, err)
	require.NotEmpty(t, newBody)
	require.True(t, gjson.ValidBytes(newBody))

	require.Equal(t, masked, gjson.GetBytes(newBody, "messages.0.content").String())

	// Numbers keep their original spelling, so the provider sees the same
	// request the client sent.
	require.Equal(t, "1.0", gjson.GetBytes(newBody, "temperature").Raw)
	require.Equal(t, "1e3", gjson.GetBytes(newBody, "top_p").Raw)
	require.Equal(t, "12345678901234567890", gjson.GetBytes(newBody, "seed").Raw)
	require.Equal(t, "true", gjson.GetBytes(newBody, "stream").Raw)

	// Nested objects and booleans survive untouched.
	require.Equal(t, "lookup", gjson.GetBytes(newBody, "tools.0.function.name").String())
	require.Equal(t, "false", gjson.GetBytes(newBody, "tools.0.function.strict").Raw)
	require.Equal(t, "string", gjson.GetBytes(newBody, "tools.0.function.parameters.properties.id.type").String())
	require.Equal(t, int64(3), gjson.GetBytes(newBody, "metadata.trace.nested.deep.2").Int())

	// The sibling text field is not the one that was rewritten.
	require.Equal(t, "Summarise the attached contract.", gjson.GetBytes(newBody, "messages.1.content.0.text").String())

	// The untouched regions are byte-identical, not merely value-identical.
	require.Contains(t, string(newBody), `"temperature": 1.0`)
	require.Contains(t, string(newBody), `"seed": 12345678901234567890`)
}

func TestSetFieldNestedArrayPath(t *testing.T) {
	newBody, err := SetField([]byte(chatBody), "messages.1.content.0.text", "Summarise the attached contract. [MASKED]")
	require.NoError(t, err)
	require.True(t, gjson.ValidBytes(newBody))
	require.Equal(t, "Summarise the attached contract. [MASKED]", gjson.GetBytes(newBody, "messages.1.content.0.text").String())
	require.Equal(t, "You are a careful assistant.", gjson.GetBytes(newBody, "messages.0.content").String())
	require.Equal(t, "contract.pdf", gjson.GetBytes(newBody, "messages.1.content.2.file.filename").String())
}

func TestExtractRequestRejects(t *testing.T) {
	cases := []struct {
		name  string
		route string
		body  string
	}{
		{"invalid json", "/v1/chat/completions", `{"messages": [`},
		{"empty body", "/v1/chat/completions", ""},
		{"unknown route", "/v1/unknown", `{"messages": []}`},
		{"responses suffix", "/v1/responsesXYZ", `{"input": "x"}`},
		{"empty route", "", `{}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractRequest(tc.route, []byte(tc.body))
			require.False(t, ok)
			require.Equal(t, ExtractedRequest{}, got)
		})
	}
}

func TestExtractRequestCapsFields(t *testing.T) {
	var body strings.Builder
	body.WriteString(`{"messages":[`)
	for i := 0; i < maxExtractedFields+44; i++ {
		if i > 0 {
			body.WriteString(",")
		}
		fmt.Fprintf(&body, `{"role":"user","content":"text %d"}`, i)
	}
	body.WriteString(`]}`)

	got, ok := ExtractRequest("/v1/chat/completions", []byte(body.String()))
	require.True(t, ok)
	require.Len(t, got.Fields, maxExtractedFields)
	// The cap keeps the newest messages and drops the oldest, so the first
	// field is the last message of the body.
	require.Equal(t, fmt.Sprintf("text %d", maxExtractedFields+43), got.Fields[0].Text)
	require.Equal(t, "text 44", got.Fields[maxExtractedFields-1].Text)
}

func TestExtractRequestCapsAttachments(t *testing.T) {
	var body strings.Builder
	body.WriteString(`{"messages":[{"role":"user","content":[`)
	for i := 0; i < maxExtractedAttachments+36; i++ {
		if i > 0 {
			body.WriteString(",")
		}
		fmt.Fprintf(&body, `{"type":"file","file":{"filename":"f%d.pdf"}}`, i)
	}
	body.WriteString(`]}]}`)

	got, ok := ExtractRequest("/v1/chat/completions", []byte(body.String()))
	require.True(t, ok)
	require.Len(t, got.Attachments, maxExtractedAttachments)
	require.Equal(t, "f0.pdf", got.Attachments[0].Filename)
	require.Equal(t, fmt.Sprintf("f%d.pdf", maxExtractedAttachments-1), got.Attachments[maxExtractedAttachments-1].Filename)
}

func TestExtractRequestSkipsEmptyText(t *testing.T) {
	body := `{"messages":[{"role":"user","content":""},{"role":"user","content":[{"type":"text","text":""},{"type":"text","text":"kept"}]}]}`
	got, ok := ExtractRequest("/v1/chat/completions", []byte(body))
	require.True(t, ok)
	require.Equal(t, []TextField{{Path: "messages.1.content.1.text", Role: "user", Text: "kept"}}, got.Fields)
}

func TestAggregateResults(t *testing.T) {
	require.Equal(t, EvalResult{}, AggregateResults(nil))
	require.Equal(t, EvalResult{}, AggregateResults([]EvalResult{}))

	first := EvalResult{
		FinalAction:      ActionWarn,
		DataLevel:        2,
		SensitiveContent: true,
		Masked:           true,
		MaskedText:       "masked one",
		HitCount:         60,
		SnapshotVersion:  7,
		PolicyVersion:    3,
		LatencyUS:        11,
		ExemptApplied:    ExemptModeShadowOnly,
	}
	for i := 0; i < 60; i++ {
		first.Hits = append(first.Hits, MatchHit{Offset: i * 2, Length: 1, Action: ActionWarn})
	}
	second := EvalResult{
		FinalAction:     ActionBlock,
		DataLevel:       5,
		AttachmentHit:   true,
		HitCount:        60,
		SnapshotVersion: 9,
		PolicyVersion:   4,
		LatencyUS:       13,
	}
	for i := 0; i < 60; i++ {
		second.Hits = append(second.Hits, MatchHit{Offset: i*2 + 1, Length: 1, Action: ActionBlock})
	}

	got := AggregateResults([]EvalResult{first, second})
	require.Equal(t, ActionBlock, got.FinalAction)
	require.Equal(t, int16(5), got.DataLevel)
	require.True(t, got.SensitiveContent)
	require.True(t, got.AttachmentHit)
	require.True(t, got.Masked)
	// Masking rewrites each field in place, so the merged result has no text.
	require.Empty(t, got.MaskedText)
	require.Equal(t, 120, got.HitCount)
	require.Len(t, got.Hits, maxHitsPerEval)
	for i, hit := range got.Hits {
		require.Equal(t, i, hit.Offset)
	}
	// The first non-zero version wins: both fields ran against one snapshot.
	require.Equal(t, int64(7), got.SnapshotVersion)
	require.Equal(t, int64(3), got.PolicyVersion)
	require.Equal(t, int64(24), got.LatencyUS)
	require.Equal(t, ExemptModeShadowOnly, got.ExemptApplied)
}

func TestAggregateResultsKeepsLessSevereAction(t *testing.T) {
	got := AggregateResults([]EvalResult{
		{FinalAction: ActionAllow, DataLevel: 1},
		{FinalAction: ActionMask, DataLevel: 3},
		{FinalAction: ActionShadow, DataLevel: 2},
	})
	require.Equal(t, ActionMask, got.FinalAction)
	require.Equal(t, int16(3), got.DataLevel)
	require.False(t, got.SensitiveContent)
	require.False(t, got.AttachmentHit)
	require.False(t, got.Masked)
	require.Zero(t, got.HitCount)
	require.Empty(t, got.Hits)
}

// TestExtractRequestNewestMessageFirst is the ordering contract: the byte budget
// is finite, so the standing instruction goes first and the newest turn before
// the history it grew out of. The Path keeps the original index, which is what
// masking splices into.
func TestExtractRequestNewestMessageFirst(t *testing.T) {
	body := `{"messages":[
		{"role":"system","content":"system prompt"},
		{"role":"user","content":"first question"},
		{"role":"assistant","content":"second answer"}
	]}`
	got, ok := ExtractRequest("/v1/chat/completions", []byte(body))
	require.True(t, ok)
	require.Equal(t, []TextField{
		{Path: "messages.0.content", Role: "system", Text: "system prompt"},
		{Path: "messages.2.content", Role: "assistant", Text: "second answer"},
		{Path: "messages.1.content", Role: "user", Text: "first question"},
	}, got.Fields)
}

// TestExtractRequestNewestFirstAcrossProtocols checks the same rule on the other
// body shapes: the standing instruction stays first, the conversation list is
// walked backwards.
func TestExtractRequestNewestFirstAcrossProtocols(t *testing.T) {
	cases := []struct {
		name  string
		route string
		body  string
		paths []string
	}{
		{
			name:  "openai chat",
			route: "/v1/chat/completions",
			body:  `{"messages":[{"content":"m0"},{"content":"m1"},{"content":"m2"}]}`,
			paths: []string{"messages.2.content", "messages.1.content", "messages.0.content"},
		},
		{
			name:  "openai responses",
			route: "/v1/responses",
			body:  `{"instructions":"ins","input":["i0","i1","i2"]}`,
			paths: []string{"instructions", "input.2", "input.1", "input.0"},
		},
		{
			name:  "anthropic messages",
			route: "/v1/messages",
			body:  `{"system":"sys","messages":[{"content":"m0"},{"content":"m1"},{"content":"m2"}]}`,
			paths: []string{"system", "messages.2.content", "messages.1.content", "messages.0.content"},
		},
		{
			name:  "gemini contents",
			route: "/v1beta/models/gemini-2.5-pro:generateContent",
			body: `{"systemInstruction":{"parts":[{"text":"sys"}]},"contents":[
				{"parts":[{"text":"c0"}]},{"parts":[{"text":"c1"}]},{"parts":[{"text":"c2"}]}]}`,
			paths: []string{
				"systemInstruction.parts.0.text",
				"contents.2.parts.0.text",
				"contents.1.parts.0.text",
				"contents.0.parts.0.text",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractRequest(tc.route, []byte(tc.body))
			require.True(t, ok)
			paths := make([]string, len(got.Fields))
			for i, field := range got.Fields {
				paths[i] = field.Path
			}
			require.Equal(t, tc.paths, paths)
		})
	}
}

// TestExtractRequestFlagsTruncatedField covers the per-field scan budget: a
// field over MaxScanBytes is still extracted whole, but it is flagged so the
// caller can say it graded only a prefix.
func TestExtractRequestFlagsTruncatedField(t *testing.T) {
	over := strings.Repeat("a", MaxScanBytes+1)
	got, ok := ExtractRequest("/v1/chat/completions",
		[]byte(fmt.Sprintf(`{"messages":[{"role":"user","content":%q}]}`, over)))
	require.True(t, ok)
	require.Len(t, got.Fields, 1)
	require.True(t, got.Fields[0].Truncated)
	require.Len(t, got.Fields[0].Text, MaxScanBytes+1, "the text is kept whole")

	exact := strings.Repeat("a", MaxScanBytes)
	got, ok = ExtractRequest("/v1/chat/completions",
		[]byte(fmt.Sprintf(`{"messages":[{"role":"user","content":%q}]}`, exact)))
	require.True(t, ok)
	require.Len(t, got.Fields, 1)
	require.False(t, got.Fields[0].Truncated, "exactly at the budget is not truncated")
}

// TestExtractRequestUnpacksOneMiB pins the raised unpacking cap: 300 KiB is over
// the old 256 KiB budget and must now survive extraction.
func TestExtractRequestUnpacksOneMiB(t *testing.T) {
	text := strings.Repeat("b", 300<<10)
	got, ok := ExtractRequest("/v1/chat/completions",
		[]byte(fmt.Sprintf(`{"messages":[{"role":"user","content":%q}]}`, text)))
	require.True(t, ok)
	require.Len(t, got.Fields, 1)
	require.Len(t, got.Fields[0].Text, 300<<10)
	require.True(t, got.Fields[0].Truncated, "over the scan budget, still extracted")
}

// TestTruncateAtRune is the masking contract: a cut inside a multi-byte rune
// would turn the tail into U+FFFD and shift every offset after it.
func TestTruncateAtRune(t *testing.T) {
	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{"empty budget", "安全", 0, ""},
		{"negative budget", "安全", -1, ""},
		{"shorter than budget", "abc", 10, "abc"},
		{"exact ascii", "abc", 3, "abc"},
		{"ascii cut", "abc", 2, "ab"},
		// "安全" is 3 bytes per rune, so a cut at 4 lands inside the second one.
		{"mid rune", "安全", 4, "安"},
		{"rune boundary", "安全", 3, "安"},
		{"whole string", "安全", 6, "安全"},
		// A 4-byte rune cut at 2 bytes yields nothing rather than half a rune.
		{"mid 4-byte rune", "😀", 2, ""},
		{"whole 4-byte rune", "😀", 4, "😀"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TruncateAtRune(tc.in, tc.max)
			require.Equal(t, tc.want, got)
			require.True(t, utf8.ValidString(got), "the prefix stays valid UTF-8")
			require.True(t, strings.HasPrefix(tc.in, got), "the prefix is a prefix")
		})
	}
}

// TestExtractRequestFillsTheRole: the audit excerpt prefers what the user sent
// over the standing instruction, so every walk must carry the role it read.
func TestExtractRequestFillsTheRole(t *testing.T) {
	cases := []struct {
		name  string
		route string
		body  string
		want  map[string]string // path -> role
	}{
		{
			name:  "openai chat",
			route: "/v1/chat/completions",
			body: `{"messages": [
				{"role": "system", "content": "standing"},
				{"role": "user", "content": "question"},
				{"role": "assistant", "content": "answer"},
				{"role": "tool", "content": "tool output"}
			]}`,
			want: map[string]string{
				"messages.0.content": "system",
				"messages.1.content": "user",
				"messages.2.content": "assistant",
				"messages.3.content": "tool",
			},
		},
		{
			name:  "openai responses",
			route: "/v1/responses",
			body: `{"instructions": "standing", "input": [
				{"role": "user", "content": "question"},
				{"role": "assistant", "content": "answer"},
				"bare string"
			]}`,
			want: map[string]string{
				"instructions":    "system",
				"input.0.content": "user",
				"input.1.content": "assistant",
				"input.2":         "user",
			},
		},
		{
			name:  "anthropic messages",
			route: "/v1/messages",
			body: `{"system": "standing", "messages": [
				{"role": "user", "content": "question"},
				{"role": "assistant", "content": "answer"}
			]}`,
			want: map[string]string{
				"system":             "system",
				"messages.0.content": "user",
				"messages.1.content": "assistant",
			},
		},
		{
			name:  "gemini generate content",
			route: "/v1beta/models/gemini-2.5-pro:generateContent",
			body: `{"systemInstruction": {"parts": [{"text": "standing"}]}, "contents": [
				{"role": "user", "parts": [{"text": "question"}]},
				{"role": "model", "parts": [{"text": "answer"}]}
			]}`,
			want: map[string]string{
				"systemInstruction.parts.0.text": "system",
				"contents.0.parts.0.text":        "user",
				"contents.1.parts.0.text":        "model",
			},
		},
		{
			name:  "openai media carries no role",
			route: "/v1/embeddings",
			body:  `{"input": ["first chunk"]}`,
			want:  map[string]string{"input.0": ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ExtractRequest(tc.route, []byte(tc.body))
			require.True(t, ok)
			require.Len(t, got.Fields, len(tc.want))
			for _, f := range got.Fields {
				role, known := tc.want[f.Path]
				require.True(t, known, "unexpected field %s", f.Path)
				require.Equal(t, role, f.Role, f.Path)
			}
		})
	}
}
