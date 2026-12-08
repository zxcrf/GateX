//go:build unit

package logmirror

import (
	"strings"
	"testing"
)

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString(e)
		b.WriteString("\n\n")
	}
	return b.String()
}

// promptOf is the document's promptTokens for u (input + cache read + cache creation).
func promptOf(u tokenUsage) int { return u.input + u.cacheRead + u.cacheCreation }

func TestParseUsageNonStream(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		prompt, output int
	}{
		// prompt_tokens already includes the cached tokens: nothing is added.
		{"openai chat", `{"id":"chatcmpl-1","usage":{"prompt_tokens":1341,"completion_tokens":1050,"total_tokens":2391,"prompt_tokens_details":{"cached_tokens":41}}}`, 1341, 1050},
		// input_tokens of Responses includes cached tokens too.
		{"responses", `{"id":"resp_1","object":"response","usage":{"input_tokens":500,"input_tokens_details":{"cached_tokens":400},"output_tokens":20,"total_tokens":520}}`, 500, 20},
		// Anthropic reports the cache apart: input + cache read + cache creation.
		{"anthropic", `{"id":"msg_1","type":"message","usage":{"input_tokens":10,"cache_read_input_tokens":300,"cache_creation_input_tokens":5,"output_tokens":7}}`, 315, 7},
		{"gemini", `{"responseId":"r1","usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":60,"candidatesTokenCount":30,"thoughtsTokenCount":12}}`, 100, 42},
		{"gemini array", `[{"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1}},{"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":4}}]`, 9, 4},
		{"no usage", `{"error":{"message":"bad"}}`, 0, 0},
	}
	for _, c := range cases {
		u := parseUsage([]byte(c.body), nil, false, false, false)
		if promptOf(u) != c.prompt || u.output != c.output {
			t.Fatalf("%s: prompt=%d output=%d, want %d/%d", c.name, promptOf(u), u.output, c.prompt, c.output)
		}
		if (c.prompt+c.output > 0) != u.found {
			t.Fatalf("%s: found=%v", c.name, u.found)
		}
	}
}

func TestParseUsageStreams(t *testing.T) {
	cases := []struct {
		name           string
		body           string
		prompt, output int
	}{
		{"anthropic", sse(
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":12,\"cache_read_input_tokens\":100,\"cache_creation_input_tokens\":3,\"output_tokens\":1}}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"usage\"}}",
			// A delta that reports input as 0 must not undo message_start.
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"input_tokens\":0,\"output_tokens\":57}}",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}",
		), 115, 57},
		{"openai chat", sse(
			`data: {"id":"c1","choices":[{"delta":{"content":"hi"}}],"usage":null}`,
			`data: {"id":"c1","choices":[],"usage":{"prompt_tokens":20,"completion_tokens":5,"total_tokens":25}}`,
			`data: [DONE]`,
		), 20, 5},
		{"responses", sse(
			"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"usage\":null}}",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"x\"}",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"usage\":{\"input_tokens\":33,\"output_tokens\":4}}}",
		), 33, 4},
		{"gemini", sse(
			`data: {"candidates":[{"content":{"parts":[{"text":"a"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":1}}`,
			`data: {"candidates":[{"content":{"parts":[{"text":"b"}]}}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":6,"thoughtsTokenCount":2}}`,
		), 8, 8},
		{"crlf", strings.ReplaceAll(sse(`data: {"usage":{"prompt_tokens":3,"completion_tokens":2}}`), "\n", "\r\n"), 3, 2},
		// The last event lacks its blank line.
		{"unterminated", "data: {\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2}}", 3, 2},
	}
	for _, c := range cases {
		u := parseUsage([]byte(c.body), nil, true, false, false)
		if promptOf(u) != c.prompt || u.output != c.output {
			t.Fatalf("%s: prompt=%d output=%d, want %d/%d", c.name, promptOf(u), u.output, c.prompt, c.output)
		}
	}
}

// A stream longer than the body cap: the head has message_start, the tail the
// final message_delta.
func TestParseUsageTruncatedStream(t *testing.T) {
	start := "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":40,\"output_tokens\":1}}}\n\n"
	filler := strings.Repeat("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"xxxxxxxx\"}}\n\n", 50)
	end := "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":900}}\n\n"
	full := start + filler + end

	head := []byte(full[:len(start)+37]) // cut mid-event
	// The tail window lost what was between head and tail: it starts mid-line.
	tail := []byte(full[len(full)-len(end)-20:])
	u := parseUsage(head, tail, true, true, false)
	if u.input != 40 || u.output != 900 {
		t.Fatalf("usage = %+v", u)
	}
	// Contiguous: the cut event is joined across head and tail.
	cut := len(full) - len(end) + 30
	u = parseUsage([]byte(full[:cut]), []byte(full[cut:]), true, true, true)
	if u.input != 40 || u.output != 900 {
		t.Fatalf("contiguous usage = %+v", u)
	}
	// No tail kept (budget): what the head has.
	u = parseUsage(head, nil, true, true, false)
	if u.input != 40 || u.output != 1 {
		t.Fatalf("head only = %+v", u)
	}
}

// A cut JSON answer: the usage at its end is read from the tail.
func TestParseUsageTruncatedJSON(t *testing.T) {
	full := `{"id":"chatcmpl-1","choices":[{"message":{"content":"` + strings.Repeat("y", 5000) + `"}}],"usage":{"prompt_tokens":77,"completion_tokens":11}}`
	u := parseUsage([]byte(full[:100]), []byte(full[len(full)-200:]), false, true, false)
	if u.input != 77 || u.output != 11 {
		t.Fatalf("usage = %+v", u)
	}
	gem := `{"candidates":[{"content":"` + strings.Repeat("z", 300) + `"}],"usageMetadata": {"promptTokenCount":5,"candidatesTokenCount":3}}`
	u = parseUsage([]byte(gem[:50]), []byte(gem[200:]), false, true, false)
	if u.input != 5 || u.output != 3 {
		t.Fatalf("gemini usage = %+v", u)
	}
}
