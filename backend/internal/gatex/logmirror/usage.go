package logmirror

import (
	"bytes"

	"github.com/tidwall/gjson"
)

// GateX's request context carries no token usage. The mirror derives it from
// the answer the client was sent, which is what the site's gateway does too:
//
//   - non-stream: the top-level usage of OpenAI Chat Completions
//     (prompt_tokens / completion_tokens), Responses and Anthropic
//     (input_tokens / output_tokens, Anthropic also cache_read_input_tokens /
//     cache_creation_input_tokens), Gemini usageMetadata (promptTokenCount,
//     candidatesTokenCount + thoughtsTokenCount);
//   - streams: Anthropic message_start (message.usage) and message_delta
//     (usage), the OpenAI chunk with a usage object, Responses
//     response.completed (response.usage), Gemini usageMetadata of every chunk.
//
// The counts of a stream are cumulative, so the largest value seen of every
// field is kept. promptTokens follows AIStack: input + cache read + cache
// creation, where only Anthropic reports the cache counts apart from its input;
// prompt_tokens and Responses' input_tokens already include cached tokens and
// nothing is added to them.

// tokenUsage is the usage found in an answer.
type tokenUsage struct {
	input, output, cacheRead, cacheCreation int
	found                                   bool
}

func (u *tokenUsage) take(dst *int, v gjson.Result) {
	if !v.Exists() || v.Type != gjson.Number {
		return
	}
	u.found = true
	if n := int(v.Int()); n > *dst {
		*dst = n
	}
}

// applyUsageObject reads an OpenAI, Responses or Anthropic usage object.
func (u *tokenUsage) applyUsageObject(obj gjson.Result) {
	if !obj.IsObject() {
		return
	}
	u.take(&u.input, obj.Get("prompt_tokens"))
	u.take(&u.output, obj.Get("completion_tokens"))
	u.take(&u.input, obj.Get("input_tokens"))
	u.take(&u.output, obj.Get("output_tokens"))
	u.take(&u.cacheRead, obj.Get("cache_read_input_tokens"))
	u.take(&u.cacheCreation, obj.Get("cache_creation_input_tokens"))
}

// applyGemini reads a Gemini usageMetadata object.
func (u *tokenUsage) applyGemini(obj gjson.Result) {
	if !obj.IsObject() {
		return
	}
	u.take(&u.input, obj.Get("promptTokenCount"))
	cand, thoughts := obj.Get("candidatesTokenCount"), obj.Get("thoughtsTokenCount")
	if cand.Exists() || thoughts.Exists() {
		u.found = true
		if n := int(cand.Int() + thoughts.Int()); n > u.output {
			u.output = n
		}
	}
}

// applyEvent reads one JSON value (a non-stream answer, or one SSE event).
func (u *tokenUsage) applyEvent(ev gjson.Result) {
	if ev.IsArray() {
		// Gemini streamGenerateContent without alt=sse answers a JSON array.
		ev.ForEach(func(_, item gjson.Result) bool {
			u.applyEvent(item)
			return true
		})
		return
	}
	if !ev.IsObject() {
		return
	}
	u.applyUsageObject(ev.Get("usage"))
	u.applyUsageObject(ev.Get("message.usage"))
	u.applyUsageObject(ev.Get("response.usage"))
	u.applyGemini(ev.Get("usageMetadata"))
}

// parseUsage reads the usage of an answer from the captured head of its body
// and, when the head was cut, the rolling tail of what followed it.
// tailContiguous: the tail starts right where the head ended (nothing was lost
// between them).
func parseUsage(head, tail []byte, stream, truncated, tailContiguous bool) tokenUsage {
	var u tokenUsage
	if stream {
		carry := scanSSE(&u, head)
		if len(tail) > 0 {
			if tailContiguous {
				buf := make([]byte, 0, len(carry)+len(tail))
				scanSSE(&u, append(append(buf, carry...), tail...))
			} else if i := bytes.IndexByte(tail, '\n'); i >= 0 {
				// The window starts mid-line: skip that line.
				scanSSE(&u, tail[i+1:])
			}
		} else if !truncated && len(carry) > 0 {
			scanSSE(&u, append(append([]byte{}, carry...), '\n'))
		}
		return u
	}
	if !truncated {
		if gjson.ValidBytes(head) {
			u.applyEvent(gjson.ParseBytes(head))
		}
		return u
	}
	// A cut JSON answer: OpenAI and Anthropic put usage at the end.
	for _, part := range [][]byte{head, tail} {
		u.applyTrailing(part, []byte(`"usage"`), false)
		u.applyTrailing(part, []byte(`"usageMetadata"`), true)
	}
	return u
}

// applyTrailing parses the object after the last occurrence of key in b.
func (u *tokenUsage) applyTrailing(b, key []byte, gemini bool) {
	i := bytes.LastIndex(b, key)
	if i < 0 {
		return
	}
	rest := bytes.TrimLeft(b[i+len(key):], " \t\r\n")
	if len(rest) == 0 || rest[0] != ':' {
		return
	}
	obj := gjson.ParseBytes(bytes.TrimLeft(rest[1:], " \t\r\n"))
	if gemini {
		u.applyGemini(obj)
	} else {
		u.applyUsageObject(obj)
	}
}

// scanSSE applies every complete data line of b and returns the last,
// unterminated line.
func scanSSE(u *tokenUsage, b []byte) []byte {
	for {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return b
		}
		line := bytes.TrimSpace(b[:i])
		b = b[i+1:]
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(line[len("data:"):])
		// Only events that can carry usage are parsed.
		if len(payload) == 0 || payload[0] != '{' || !bytes.Contains(payload, []byte("sage")) || !gjson.ValidBytes(payload) {
			continue
		}
		u.applyEvent(gjson.ParseBytes(payload))
	}
}
