//go:build unit

package autorouter

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestSupportedEndpoint(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/v1/chat/completions", true},
		{"/chat/completions", true},
		{"/v1/messages", true},
		{"/v1/responses", true},
		{"/responses", true},
		{"/backend-api/codex/responses", true},
		{"/v1/chat/completions/extra", false},
		{"/v1/chat/completionsX", false},
		{"/foo/v1/messages", false},
		{"/v1/messages/count_tokens", false},
		{"/v1/embeddings", false},
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			require.Equal(t, tt.want, SupportedEndpoint(tt.path))
		})
	}
}

func TestExtractSignalsChat(t *testing.T) {
	body := []byte(`{
		"model": "gpt-4o",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi"},
			{"role": "tool", "tool_call_id": "1", "content": "Error: boom"}
		],
		"tools": [
			{"type": "function", "function": {"name": "get_weather"}},
			{"type": "function", "function": {"name": "search"}}
		]
	}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.Equal(t, EndpointChat, sig.Endpoint)
	require.True(t, sig.HasTools)
	require.Equal(t, 2, sig.ToolCount)
	require.True(t, sig.IsToolTurn)
	// A bare "Error:" line is not a failure: only structured flags and
	// unambiguous markers count.
	require.False(t, sig.HasToolError)
	require.Equal(t, 4, sig.MessageCount)
	require.Equal(t, 5, sig.UserChars)
	require.Equal(t, 34, sig.TotalChars)
	require.Equal(t, 0, sig.CodeBlocks)
	require.False(t, sig.HasDiff)
	require.False(t, sig.HasStacktrace)
	require.Equal(t, "Hello", sig.FirstUserText)
	require.Equal(t, "You are helpful.", sig.SystemText)
	require.Equal(t, "You are helpful.\nHello", sig.PromptText)
	require.Empty(t, sig.SessionHint)
	require.Equal(t, (sig.TotalChars+3)/4, sig.EstimatedInputTokens)
}

func TestExtractSignalsMessages(t *testing.T) {
	body := []byte(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System prompt."}],
		"messages": [
			{"role": "user", "content": "Fix the bug"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "t1", "name": "bash", "input": {}}]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "boom"},
				{"type": "tool_result", "tool_use_id": "t2", "content": "Traceback (most recent call last): ..."},
				{"type": "text", "text": "Please continue"}
			]}
		],
		"tools": [{"name": "bash", "input_schema": {}}]
	}`)
	sig := ExtractSignals("/v1/messages", nil, body)
	require.Equal(t, EndpointMessages, sig.Endpoint)
	require.True(t, sig.HasTools)
	require.Equal(t, 1, sig.ToolCount)
	require.True(t, sig.IsToolTurn)
	require.True(t, sig.HasToolError)
	require.Equal(t, 3, sig.MessageCount)
	require.Equal(t, 26, sig.UserChars)
	require.Equal(t, "Fix the bug", sig.FirstUserText)
	require.Equal(t, "System prompt.", sig.SystemText)
	require.Equal(t, "System prompt.\nPlease continue", sig.PromptText)
	require.True(t, sig.HasStacktrace)
	require.Greater(t, sig.TotalChars, sig.UserChars)
}

func TestExtractSignalsResponses(t *testing.T) {
	body := []byte(`{
		"model": "gpt-5",
		"instructions": "Be precise.",
		"input": [
			{"role": "user", "content": [{"type": "input_text", "text": "Run the tests"}]},
			{"type": "function_call_output", "call_id": "c1", "output": "exit code: 3"},
			{"type": "function_call_output", "call_id": "c2", "output": "permission denied"}
		],
		"tools": [{"type": "function", "name": "shell"}, {"type": "web_search"}],
		"prompt_cache_key": "cache-1",
		"previous_response_id": "resp-0"
	}`)
	sig := ExtractSignals("/v1/responses", nil, body)
	require.Equal(t, EndpointResponses, sig.Endpoint)
	require.True(t, sig.HasTools)
	require.Equal(t, 2, sig.ToolCount)
	require.True(t, sig.IsToolTurn)
	require.True(t, sig.HasToolError)
	require.Equal(t, 3, sig.MessageCount)
	require.Equal(t, 13, sig.UserChars)
	require.Equal(t, "Run the tests", sig.FirstUserText)
	require.Equal(t, "Be precise.", sig.SystemText)
	require.Equal(t, "Be precise.\nRun the tests", sig.PromptText)
	require.Equal(t, "cache-1", sig.SessionHint)
}

func TestExtractSignalsResponsesStringInput(t *testing.T) {
	body := []byte(`{"input": "Hello there", "instructions": "Sys"}`)
	sig := ExtractSignals("/responses", nil, body)
	require.Equal(t, EndpointResponses, sig.Endpoint)
	require.Equal(t, 1, sig.MessageCount)
	require.Equal(t, "Hello there", sig.FirstUserText)
	require.Equal(t, 11, sig.UserChars)
	require.Equal(t, "Sys\nHello there", sig.PromptText)
}

func TestExtractSignalsParallelToolErrors(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role": "user", "content": "run"},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "a", "is_error": true, "content": "error a"},
				{"type": "tool_result", "tool_use_id": "b", "is_error": true, "content": "error b"},
				{"type": "tool_result", "tool_use_id": "c", "is_error": true, "content": "error c"}
			]}
		]
	}`)
	sig := ExtractSignals("/v1/messages", nil, body)
	require.True(t, sig.IsToolTurn)
	require.True(t, sig.HasToolError)
}

func TestExtractSignalsSystemReminderStripped(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role": "system", "content": "You are helpful. <system-reminder>secret system</system-reminder>"},
			{"role": "user", "content": "Hello <system-reminder>hidden</system-reminder> world"}
		]
	}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.NotContains(t, sig.PromptText, "system-reminder")
	require.NotContains(t, sig.PromptText, "secret system")
	require.NotContains(t, sig.PromptText, "hidden")
	require.Contains(t, sig.PromptText, "You are helpful.")
	require.Contains(t, sig.PromptText, "Hello")
	require.Contains(t, sig.PromptText, "world")
	require.NotContains(t, sig.SystemText, "secret system")
}

func TestExtractSignalsBase64ImageSkipped(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role": "user", "content": [
				{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "AAAA"}},
				{"type": "text", "text": "Describe this"},
				{"type": "text", "text": "data:image/png;base64,BBBB"}
			]}
		]
	}`)
	sig := ExtractSignals("/v1/messages", nil, body)
	require.Contains(t, sig.PromptText, "Describe this")
	require.NotContains(t, sig.PromptText, "base64")
	require.NotContains(t, sig.PromptText, "AAAA")
	require.NotContains(t, sig.PromptText, "BBBB")
	require.True(t, sig.HasVision)
	require.False(t, sig.HasAudio)
}

func TestExtractSignalsHeadTailWindow(t *testing.T) {
	user := strings.Repeat("A", 5000) + strings.Repeat("B", 20000) + strings.Repeat("C", 20000)
	body := []byte(`{"messages":[{"role":"user","content":"` + user + `"}]}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.Equal(t, promptHeadBytes+len(promptTruncationMarker)+promptTailBytes, len(sig.PromptText))
	require.True(t, strings.HasPrefix(sig.PromptText, strings.Repeat("A", promptHeadBytes)))
	require.True(t, strings.HasSuffix(sig.PromptText, strings.Repeat("C", promptTailBytes)))
	require.Contains(t, sig.PromptText, promptTruncationMarker)
	// One user message: the first text is the latest text.
	require.Equal(t, sig.PromptText, sig.FirstUserText)
}

// TestExtractSignalsFirstUserTextStable: the first user message is kept as the
// conversation opener even when later turns are much shorter, and it never
// mixes text from the following messages.
func TestExtractSignalsFirstUserTextStable(t *testing.T) {
	first := strings.Repeat("A", 5000) + strings.Repeat("B", 20000)
	body := []byte(`{"messages":[
		{"role":"user","content":"` + first + `"},
		{"role":"assistant","content":"ok"},
		{"role":"user","content":"and now"}
	]}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.Equal(t, promptHeadBytes+len(promptTruncationMarker)+promptTailBytes, len(sig.FirstUserText))
	require.True(t, strings.HasPrefix(sig.FirstUserText, strings.Repeat("A", promptHeadBytes)))
	require.True(t, strings.HasSuffix(sig.FirstUserText, strings.Repeat("B", promptTailBytes)))
	require.NotContains(t, sig.FirstUserText, "and now")
	require.Equal(t, "and now", sig.PromptText)
}

// TestExtractSignalsMultiPieceUserText: the window is assembled from the
// content blocks without materializing the whole text.
func TestExtractSignalsMultiPieceUserText(t *testing.T) {
	a := strings.Repeat("A", 20000)
	b := strings.Repeat("B", 20000)
	body := []byte(`{"messages":[{"role":"user","content":[
		{"type":"text","text":"` + a + `"},
		{"type":"text","text":"` + b + `"}
	]}]}`)
	sig := ExtractSignals("/v1/messages", nil, body)
	require.Equal(t, promptHeadBytes+len(promptTruncationMarker)+promptTailBytes, len(sig.FirstUserText))
	require.True(t, strings.HasPrefix(sig.FirstUserText, strings.Repeat("A", promptHeadBytes)))
	require.True(t, strings.HasSuffix(sig.FirstUserText, strings.Repeat("B", promptTailBytes)))
	require.Equal(t, len(a)+1+len(b), sig.UserChars)
}

// TestExtractSignalsDetachedFromBody: nothing in Signals may point into the
// request body.
func TestExtractSignalsDetachedFromBody(t *testing.T) {
	body := []byte(`{
		"instructions": "sys prompt",
		"input": "hello there",
		"prompt_cache_key": "c-1"
	}`)
	sig := ExtractSignals("/v1/responses", nil, body)
	require.Equal(t, "hello there", sig.FirstUserText)
	require.Equal(t, "sys prompt", sig.SystemText)
	require.Equal(t, "c-1", sig.SessionHint)
	for i := range body {
		body[i] = 'Z'
	}
	require.Equal(t, "hello there", sig.FirstUserText)
	require.Equal(t, "sys prompt", sig.SystemText)
	require.Equal(t, "c-1", sig.SessionHint)
	require.Equal(t, "sys prompt\nhello there", sig.PromptText)
}

func TestExtractSignalsSessionHintPrecedence(t *testing.T) {
	body := []byte(`{
		"messages": [{"role": "user", "content": "hi"}],
		"prompt_cache_key": "body-cache",
		"metadata": {"user_id": "user_session_abc"},
		"previous_response_id": "resp-1"
	}`)
	tests := []struct {
		name   string
		path   string
		header http.Header
		body   []byte
		want   string
	}{
		{
			name: "x-session-id wins",
			path: "/v1/chat/completions",
			header: http.Header{
				"X-Session-Id":             {"s1"},
				"X-Claude-Code-Session-Id": {"s2"},
				"Conversation_id":          {"s3"},
				"Prompt_cache_key":         {"s4"},
			},
			want: "s1",
		},
		{
			name: "claude code session second",
			path: "/v1/messages",
			header: http.Header{
				"X-Claude-Code-Session-Id": {"s2"},
				"Conversation_id":          {"s3"},
			},
			want: "s2",
		},
		{
			name:   "conversation id third",
			path:   "/v1/messages",
			header: http.Header{"Conversation_id": {"s3"}},
			want:   "s3",
		},
		{
			name:   "query prompt_cache_key before header and body",
			path:   "/v1/responses?prompt_cache_key=q1",
			header: http.Header{"Prompt_cache_key": {"h1"}},
			want:   "q1",
		},
		{
			name:   "header prompt_cache_key before body",
			path:   "/v1/responses",
			header: http.Header{"Prompt_cache_key": {"h1"}},
			want:   "h1",
		},
		{
			name: "body prompt_cache_key before metadata",
			path: "/v1/responses",
			want: "body-cache",
		},
		{
			name: "metadata user_id with _session_",
			path: "/v1/messages",
			body: []byte(`{"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"user_session_abc"}}`),
			want: "user_session_abc",
		},
		{
			name: "metadata user_id without _session_ ignored",
			path: "/v1/messages",
			body: []byte(`{"messages":[{"role":"user","content":"hi"}],"metadata":{"user_id":"user_abc"}}`),
			want: "",
		},
		{
			name: "previous_response_id ignored",
			path: "/v1/responses",
			body: []byte(`{"input":"hi","previous_response_id":"resp-1"}`),
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := tt.body
			if b == nil {
				b = body
			}
			sig := ExtractSignals(tt.path, tt.header, b)
			require.Equal(t, tt.want, sig.SessionHint)
		})
	}
}

func TestExtractSignalsOversizeBody(t *testing.T) {
	body := make([]byte, 17<<20)
	for i := range body {
		body[i] = 'a'
	}
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.Equal(t, Signals{}, sig)
}

func TestExtractSignalsMalformedJSON(t *testing.T) {
	tests := []struct {
		name string
		body []byte
	}{
		{"nil body", nil},
		{"empty body", []byte{}},
		{"malformed", []byte(`{"messages": [`)},
		{"not an object", []byte(`[1,2,3]`)},
		{"null", []byte(`null`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NotPanics(t, func() {
				sig := ExtractSignals("/v1/chat/completions", nil, tt.body)
				require.Equal(t, Signals{}, sig)
			})
		})
	}
}

// TestExtractSignalsToolErrorText: a plain text output is a failure only for a
// non-zero exit code or an unambiguous exception marker.
func TestExtractSignalsToolErrorText(t *testing.T) {
	tests := []struct {
		content string
		want    bool
	}{
		{"Traceback (most recent call last)", true},
		{"panic: runtime error", true},
		{"exit code: 3", true},
		{"exited with code 3", true},
		{"exit status 1", true},
		{"command not found", true},
		{"permission denied", true},
		{"fatal: not a git repository", true},
		{"no such file or directory", true},
		{"stack trace follows", true},
		{"error", false},
		{"Error: boom", false},
		{"exception occurred", false},
		{"exited with code 0", false},
		{"exit code: 0", false},
		{"all good", false},
		{"build succeeded", false},
		{"if err != nil {\n\treturn err\n}", false},
	}
	for _, tt := range tests {
		t.Run(tt.content, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":"run"},{"role":"tool","tool_call_id":"c1","content":` +
				strconv.Quote(tt.content) + `}]}`)
			sig := ExtractSignals("/v1/chat/completions", nil, body)
			require.True(t, sig.IsToolTurn)
			require.Equal(t, tt.want, sig.HasToolError)
		})
	}
}

// TestExtractSignalsToolErrorStructured: a JSON object output is judged by its
// flags, never by the words it carries.
func TestExtractSignalsToolErrorStructured(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{"error null", `{"error": null}`, false},
		{"errors empty", `{"errors": []}`, false},
		{"error false", `{"error": false}`, false},
		{"error empty string", `{"error": ""}`, false},
		{"error empty object", `{"error": {}}`, false},
		{"error empty array", `{"error": []}`, false},
		{"is_error false", `{"is_error": false}`, false},
		{"success", `{"ok": true}`, false},
		{"error string", `{"error": "boom"}`, true},
		{"is_error true", `{"is_error": true}`, true},
		{"error object", `{"error": {"message": "boom"}}`, true},
		{"error array", `{"error": [{"message": "boom"}]}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":"run"},{"role":"tool","tool_call_id":"c1","content":` +
				strconv.Quote(tt.content) + `}]}`)
			sig := ExtractSignals("/v1/chat/completions", nil, body)
			require.True(t, sig.IsToolTurn)
			require.Equal(t, tt.want, sig.HasToolError)
		})
	}
}

// TestExtractSignalsAnthropicToolError: only the is_error flag of the current
// tool_result blocks marks an error; their text is never read.
func TestExtractSignalsAnthropicToolError(t *testing.T) {
	flagged := []byte(`{
		"messages": [
			{"role": "user", "content": "run"},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "boom"},
				{"type": "text", "text": "continue"}
			]}
		]
	}`)
	sig := ExtractSignals("/v1/messages", nil, flagged)
	require.True(t, sig.IsToolTurn)
	require.True(t, sig.HasToolError)

	quiet := []byte(`{
		"messages": [
			{"role": "user", "content": "run"},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "t1", "is_error": false, "content": "Traceback (most recent call last): oops"},
				{"type": "text", "text": "continue"}
			]}
		]
	}`)
	sig = ExtractSignals("/v1/messages", nil, quiet)
	require.True(t, sig.IsToolTurn)
	require.False(t, sig.HasToolError)
	require.True(t, sig.HasStacktrace)
}

func TestExtractSignalsToolDetection(t *testing.T) {
	tests := []struct {
		name  string
		tools string
		want  int
	}{
		{"chat function", `[{"type":"function","function":{"name":"a"}}]`, 1},
		{"anthropic name", `[{"name":"a","input_schema":{}}]`, 1},
		{"responses function", `[{"type":"function","name":"a"}]`, 1},
		{"responses builtin", `[{"type":"web_search"}]`, 1},
		{"responses custom", `[{"type":"custom","name":"a"}]`, 1},
		{"function without name", `[{"type":"function"}]`, 0},
		{"empty", `[]`, 0},
		{"mixed", `[{"type":"function","function":{"name":"a"}},{"type":"web_search"},{"type":"function"}]`, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := []byte(`{"messages":[{"role":"user","content":"hi"}],"tools":` + tt.tools + `}`)
			sig := ExtractSignals("/v1/chat/completions", nil, body)
			require.Equal(t, tt.want, sig.ToolCount)
			require.Equal(t, tt.want > 0, sig.HasTools)
		})
	}
}

// TestExtractSignalsManyToolsTinyPrompt: a long tool list with a one-word
// prompt is a tools turn, not a long conversation.
func TestExtractSignalsManyToolsTinyPrompt(t *testing.T) {
	tools := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		tools = append(tools, fmt.Sprintf(`{"type":"function","function":{"name":"tool_%d"}}`, i))
	}
	body := []byte(`{"messages":[{"role":"user","content":"你好"}],"tools":[` + strings.Join(tools, ",") + `]}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.True(t, sig.HasTools)
	require.Equal(t, 20, sig.ToolCount)
	require.Equal(t, 2, sig.UserChars)
	require.Equal(t, 2, sig.TotalChars)
	require.False(t, sig.HasToolError)
	require.NotEmpty(t, sig.Task)
}

func TestExtractSignalsCodeDiffStacktrace(t *testing.T) {
	body := []byte(strings.ReplaceAll(`{
		"messages": [
			{"role": "user", "content": "~~~go\nfmt.Println()\n~~~\n~~~py\nprint()\n~~~"}
		]
	}`, "~~~", "```"))
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.Equal(t, 2, sig.CodeBlocks)

	// Fence counting stops at the second code block.
	many := []byte(strings.ReplaceAll(`{
		"messages": [
			{"role": "user", "content": "~~~a~~~b~~~c~~~d~~~e~~~"}
		]
	}`, "~~~", "```"))
	sig = ExtractSignals("/v1/chat/completions", nil, many)
	require.Equal(t, 2, sig.CodeBlocks)

	diffBody := []byte(`{
		"messages": [
			{"role": "user", "content": "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-old\n+new"}
		]
	}`)
	sig = ExtractSignals("/v1/chat/completions", nil, diffBody)
	require.True(t, sig.HasDiff)

	stackBody := []byte(`{
		"messages": [
			{"role": "user", "content": "Error\n    at foo (bar.js:1:1)"}
		]
	}`)
	sig = ExtractSignals("/v1/chat/completions", nil, stackBody)
	require.True(t, sig.HasStacktrace)

	// The stack-trace scan is ASCII case-insensitive.
	upper := []byte(`{"messages":[{"role":"user","content":"TraceBack (Most Recent Call Last): boom"}]}`)
	sig = ExtractSignals("/v1/chat/completions", nil, upper)
	require.True(t, sig.HasStacktrace)
}

func TestExtractSignalsModalities(t *testing.T) {
	body := []byte(`{
		"messages": [
			{"role": "user", "content": [
				{"type": "input_image", "image_url": "https://example.test/a.png"},
				{"type": "text", "text": "what is this"}
			]},
			{"role": "user", "content": [{"type": "input_audio", "input_audio": {"data": "AAAA", "format": "wav"}}]}
		],
		"reasoning_effort": "high",
		"response_format": {"type": "json_object"},
		"max_tokens": 1024
	}`)
	sig := ExtractSignals("/v1/chat/completions", nil, body)
	require.True(t, sig.HasVision)
	require.True(t, sig.HasAudio)
	require.True(t, sig.HasReasoning)
	require.True(t, sig.HasStructuredOutput)
	require.Equal(t, 12, sig.TotalChars)
	require.Equal(t, 3, sig.EstimatedInputTokens)
	require.Equal(t, "what is this", sig.FirstUserText)
}

func TestExtractSignalsOutputShape(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		reasoning  bool
		structured bool
	}{
		{"reasoning_effort", `{"input":"hi","reasoning_effort":"low"}`, true, false},
		{"reasoning null", `{"input":"hi","reasoning":null}`, false, false},
		{"reasoning object", `{"input":"hi","reasoning":{"effort":"low"}}`, true, false},
		{"thinking", `{"messages":[],"thinking":{"type":"enabled","budget_tokens":1024}}`, true, false},
		{"include reasoning", `{"input":"hi","include":["reasoning.encrypted_content"]}`, true, false},
		{"text format", `{"input":"hi","text":{"format":{"type":"json_schema","name":"x"}}}`, false, true},
		{"output_format", `{"input":"hi","output_format":{"type":"json_schema"}}`, false, true},
		{"output_config format", `{"input":"hi","output_config":{"format":{"type":"json_schema"}}}`, false, true},
		{"gemini json", `{"contents":[],"generationConfig":{"responseMimeType":"application/json"}}`, false, true},
		{"none", `{"input":"hi"}`, false, false},
		{"null structured", `{"input":"hi","response_format":null}`, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sig := ExtractSignals("/v1/responses", nil, []byte(tt.body))
			require.Equal(t, tt.reasoning, sig.HasReasoning)
			require.Equal(t, tt.structured, sig.HasStructuredOutput)
		})
	}
}

func TestExtractSignalsTaskAndClient(t *testing.T) {
	body := []byte(`{
		"messages": [{"role": "user", "content": "fix the failing test in main.go"}],
		"tools": [{"name": "bash"}, {"name": "read"}]
	}`)
	header := http.Header{"User-Agent": {"claude-cli/1.0"}}
	sig := ExtractSignals("/v1/messages", header, body)
	require.NotEmpty(t, sig.Task)
	require.Equal(t, "claude_code", sig.Client)

	// Without a User-Agent the task is still labelled.
	sig = ExtractSignals("/v1/messages", nil, body)
	require.NotEmpty(t, sig.Task)
	require.Empty(t, sig.Client)

	// A structured-output chat request is still labelled.
	sig = ExtractSignals("/v1/chat/completions", nil, []byte(`{
		"messages": [{"role": "user", "content": "extract the invoice total"}],
		"response_format": {"type": "json_object"}
	}`))
	require.NotEmpty(t, sig.Task)
}

func TestTruncateHeadTailRuneBoundary(t *testing.T) {
	// A multi-byte rune straddling the head boundary is dropped.
	s := strings.Repeat("a", 4095) + "é" + strings.Repeat("b", 20000)
	out := truncateHeadTail(s, 4096, 12288)
	head := strings.SplitN(out, promptTruncationMarker, 2)[0]
	require.Equal(t, 4095, len(head))
	require.True(t, utf8.ValidString(head))

	// A multi-byte rune straddling the tail boundary is dropped.
	s = strings.Repeat("a", 20000) + "é" + strings.Repeat("b", 12287)
	out = truncateHeadTail(s, 4096, 12288)
	tail := strings.SplitN(out, promptTruncationMarker, 2)[1]
	require.Equal(t, 12287, len(tail))
	require.True(t, utf8.ValidString(tail))

	// Invalid UTF-8 does not panic and still cuts at a non-continuation byte.
	s = strings.Repeat("a", 4096) + "\xff\xfe" + strings.Repeat("b", 20000)
	require.NotPanics(t, func() {
		out = truncateHeadTail(s, 4096, 12288)
	})
	require.Contains(t, out, promptTruncationMarker)
}

func TestBoundedText(t *testing.T) {
	require.Empty(t, boundedText(""))
	require.Equal(t, "short", boundedText("short"))

	long := strings.Repeat("a", 20000)
	out := boundedText(long)
	require.Equal(t, promptHeadBytes+len(promptTruncationMarker)+promptTailBytes, len(out))
	require.Equal(t, truncateHeadTail(long, promptHeadBytes, promptTailBytes), out)

	// A rune split by the head cut is dropped, as in truncateHeadTail.
	runeAtCut := strings.Repeat("a", 4095) + "é" + strings.Repeat("b", 20000)
	require.Equal(t, truncateHeadTail(runeAtCut, promptHeadBytes, promptTailBytes), boundedText(runeAtCut))
}

// TestTextScannerStreaming: a pattern that straddles two pieces is found once,
// and a fence already counted is not counted again.
func TestTextScannerStreaming(t *testing.T) {
	sc := textScanner{}
	sc.feed("```go\nfmt.Println()\n``")
	sc.feed("`\n```py\nprint()\n```")
	require.Equal(t, 4, sc.fenceHits)
	require.Equal(t, 2, sc.fenceHits/2)

	sc = textScanner{}
	sc.feed("Traceback (most recent call ")
	sc.feed("last): boom")
	require.True(t, sc.stacktrace)

	sc = textScanner{}
	sc.feed("diff --git ")
	sc.feed("a/x b/x")
	require.True(t, sc.detectedDiff())

	sc = textScanner{}
	sc.feed("--- a/x\n+++ b/x\n")
	sc.feed("@@ -1 +1 @@")
	require.True(t, sc.detectedDiff())
}

func TestWindowOf(t *testing.T) {
	require.Empty(t, windowOf(nil))
	require.Equal(t, "ab\ncd", windowOf([]string{"ab", "\n", "cd"}))

	a := strings.Repeat("A", 20000)
	b := strings.Repeat("B", 20000)
	joined := a + "\n" + b
	require.Equal(t, truncateHeadTail(joined, promptHeadBytes, promptTailBytes),
		windowOf([]string{a, "\n", b}))
	require.Equal(t, truncateHeadTail(a, promptHeadBytes, promptTailBytes), windowOf([]string{a}))
}

func TestSessionKey(t *testing.T) {
	sig := Signals{SessionHint: "session-1"}
	key := SessionKey(42, sig, false, "auto", "gen1")
	require.True(t, strings.HasPrefix(key, "gatex:ar:sess:42:"))
	require.Len(t, key, len("gatex:ar:sess:42:")+64)
	require.Equal(t, key, SessionKey(42, sig, false, "auto", "gen1"), "hash must be stable")

	// apiKeyID separation.
	require.NotEqual(t, key, SessionKey(43, sig, false, "auto", "gen1"))

	// Shadow namespace.
	shadowKey := SessionKey(42, sig, true, "auto", "gen1")
	require.True(t, strings.HasPrefix(shadowKey, "gatex:ar:sess:shadow:42:"))
	require.NotEqual(t, key, shadowKey)

	// Hint and content hashes differ.
	contentSig := Signals{FirstUserText: "session-1"}
	require.NotEqual(t, key, SessionKey(42, contentSig, false, "auto", "gen1"))

	// Profile separation: the same conversation under another policy.
	require.NotEqual(t, key, SessionKey(42, sig, false, "auto:coding", "gen1"))

	// Config generation separation: hot replacement drops old sticky state.
	require.NotEqual(t, key, SessionKey(42, sig, false, "auto", "gen2"))

	// Empty input still returns a key.
	empty := SessionKey(0, Signals{}, false, "", "")
	require.True(t, strings.HasPrefix(empty, "gatex:ar:sess:0:"))
	require.Len(t, empty, len("gatex:ar:sess:0:")+64)
}

// TestExtractSignalsToolErrorOnlyCurrentTurn: only the current turn's tool
// output may mark HasToolError, so an old error cannot keep the escalation
// streak alive on later turns.
func TestExtractSignalsToolErrorOnlyCurrentTurn(t *testing.T) {
	t.Run("anthropic", func(t *testing.T) {
		body := []byte(`{
			"messages": [
				{"role": "user", "content": "run"},
				{"role": "assistant", "content": [{"type": "tool_use", "id": "t1", "name": "bash", "input": {}}]},
				{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "boom"}]},
				{"role": "assistant", "content": [{"type": "tool_use", "id": "t2", "name": "bash", "input": {}}]},
				{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "t2", "content": "ok"}]}
			]
		}`)
		sig := ExtractSignals("/v1/messages", nil, body)
		require.True(t, sig.IsToolTurn)
		require.False(t, sig.HasToolError)
	})

	t.Run("chat", func(t *testing.T) {
		body := []byte(`{
			"messages": [
				{"role": "user", "content": "run"},
				{"role": "assistant", "content": "", "tool_calls": [{"id": "c1"}]},
				{"role": "tool", "tool_call_id": "c1", "content": "{\"is_error\": true}"},
				{"role": "assistant", "content": "", "tool_calls": [{"id": "c2"}]},
				{"role": "tool", "tool_call_id": "c2", "content": "ok"}
			]
		}`)
		sig := ExtractSignals("/v1/chat/completions", nil, body)
		require.True(t, sig.IsToolTurn)
		require.False(t, sig.HasToolError)
	})

	t.Run("responses", func(t *testing.T) {
		body := []byte(`{
			"input": [
				{"role": "user", "content": "run"},
				{"type": "function_call", "call_id": "c1", "name": "shell"},
				{"type": "function_call_output", "call_id": "c1", "output": "exit code: 3"},
				{"type": "function_call", "call_id": "c2", "name": "shell"},
				{"type": "function_call_output", "call_id": "c2", "output": "ok"}
			]
		}`)
		sig := ExtractSignals("/v1/responses", nil, body)
		require.True(t, sig.IsToolTurn)
		require.False(t, sig.HasToolError)
	})

	t.Run("old error before a plain user turn", func(t *testing.T) {
		body := []byte(`{
			"messages": [
				{"role": "user", "content": "run"},
				{"role": "assistant", "content": "", "tool_calls": [{"id": "c1"}]},
				{"role": "tool", "tool_call_id": "c1", "content": "exit code: 3"},
				{"role": "user", "content": "never mind, explain it"}
			]
		}`)
		sig := ExtractSignals("/v1/chat/completions", nil, body)
		require.False(t, sig.IsToolTurn)
		require.False(t, sig.HasToolError)
	})
}

func TestContainsFoldASCII(t *testing.T) {
	cases := []struct {
		s, sub string
		want   bool
	}{
		{"hello", "", true},
		{"", "a", false},
		{"abc", "abcd", false},
		{"Hello World", "hello", true},
		{"Hello World", "WORLD", true},
		{"prefix\n    AT foo.js:1", "\n    at ", true},
		{"prefix Traceback (Most Recent Call Last):", "traceback (most recent call last)", true},
		{"no match here", "panic:", false},
		{"PANIC:", "panic:", true},
		{"aBcDeF", "cde", true},
		{"aBcDeF", "cdf", false},
		{"trailing x", "x", true},
		{"xy", "xy", true},
		{"XY", "xy", true},
		{"xyz", "yz", true},
		{"中文 Exception In Thread main", "exception in thread", true},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, containsFoldASCII(tc.s, tc.sub), "s=%q sub=%q", tc.s, tc.sub)
	}
}
