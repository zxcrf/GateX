package live

import (
	"bytes"
	"strings"

	"github.com/tidwall/gjson"
)

// What the client was sent, frame by frame. The observer reads the bytes the
// gateway wrote to the client (after every conversion), so "output" means the
// client received model output, whichever upstream protocol produced it.
//
// A data frame carries output when it holds non-empty generated text, reasoning,
// a refusal or a tool call:
//   - Chat Completions: choices[].delta (or .message) content, reasoning_content,
//     reasoning, refusal, tool_calls, function_call.
//   - Anthropic Messages: content_block_delta.
//   - Responses: any response.*.delta event.
//   - Gemini: candidates[].content.parts[] with text or a function call.
//
// A frame ends the answer when it is [DONE], carries a finish reason, or is a
// terminal event (message_stop, response.completed/failed/incomplete/cancelled,
// error). Role-only frames, keep-alive comments, pings and usage-only frames are
// neither.

// maxLineBytes bounds the partial line kept between writes. A longer data line
// is not parsed: its bytes are dropped and it counts as output (only generated
// content gets that long).
const maxLineBytes = 1 << 20

// frameObserver splits what was written into SSE lines and classifies their
// data frames. The zero value is ready; it is not safe for concurrent use.
type frameObserver struct {
	line      []byte
	oversized bool
	afterCR   bool
	event     string
}

// frameSink receives the classification of each data frame.
type frameSink interface {
	onFrame(output, terminal bool)
}

// feed consumes p (bytes the client was sent).
func feed[T []byte | string](o *frameObserver, p T, sink frameSink) {
	for len(p) > 0 {
		if o.afterCR {
			o.afterCR = false
			if p[0] == '\n' {
				p = p[1:]
				continue
			}
		}
		i := 0
		for i < len(p) && p[i] != '\r' && p[i] != '\n' {
			i++
		}
		o.appendPart([]byte(p[:i]))
		if i == len(p) {
			return
		}
		o.endLine(sink)
		o.afterCR = p[i] == '\r'
		p = p[i+1:]
	}
}

// appendPart adds part to the current line, or marks the line oversized.
func (o *frameObserver) appendPart(part []byte) {
	if o.oversized || len(part) == 0 {
		return
	}
	if len(o.line)+len(part) > maxLineBytes {
		o.oversized = true
		o.line = o.line[:0]
		return
	}
	o.line = append(o.line, part...)
}

func (o *frameObserver) endLine(sink frameSink) {
	line, oversized := o.line, o.oversized
	o.line, o.oversized = o.line[:0], false
	if oversized {
		// Only a data line of generated content grows past the limit.
		sink.onFrame(true, false)
		return
	}
	if len(line) == 0 {
		o.event = "" // end of the event
		return
	}
	switch {
	case bytes.HasPrefix(line, []byte("event:")):
		o.event = strings.TrimSpace(string(line[len("event:"):]))
	case bytes.HasPrefix(line, []byte("data:")):
		payload := bytes.TrimSpace(line[len("data:"):])
		if len(payload) == 0 {
			return
		}
		output, terminal := classifyFrame(o.event, payload)
		if output || terminal {
			sink.onFrame(output, terminal)
		}
	}
}

// classifyFrame classifies one SSE data payload; event is the event name of
// its "event:" line, if any.
func classifyFrame(event string, payload []byte) (output, terminal bool) {
	if bytes.Equal(payload, []byte("[DONE]")) {
		return false, true
	}
	if !gjson.ValidBytes(payload) {
		return false, false
	}
	root := gjson.ParseBytes(payload)
	typ := root.Get("type").String()
	if typ == "" {
		typ = event
	}
	switch {
	case typ == "error" || event == "error":
		return false, true
	case strings.HasPrefix(typ, "response."):
		switch typ {
		case "response.completed", "response.failed", "response.incomplete", "response.cancelled":
			return false, true
		}
		return strings.HasSuffix(typ, ".delta"), false
	case typ == "content_block_delta":
		return true, false
	case typ == "message_stop":
		return false, true
	case typ == "message_start", typ == "message_delta", typ == "content_block_start", typ == "content_block_stop", typ == "ping":
		return false, false
	}
	if choices := root.Get("choices"); choices.IsArray() {
		return chatChoicesOutput(choices)
	}
	if candidates := root.Get("candidates"); candidates.IsArray() {
		return geminiCandidatesOutput(candidates)
	}
	return false, false
}

func chatChoicesOutput(choices gjson.Result) (output, terminal bool) {
	choices.ForEach(func(_, choice gjson.Result) bool {
		if fr := choice.Get("finish_reason"); fr.Type == gjson.String && fr.Str != "" {
			terminal = true
		}
		delta := choice.Get("delta")
		if !delta.Exists() {
			delta = choice.Get("message")
		}
		for _, field := range []string{"content", "reasoning_content", "reasoning", "refusal"} {
			if v := delta.Get(field); v.Type == gjson.String && v.Str != "" {
				output = true
			}
		}
		if tc := delta.Get("tool_calls"); tc.IsArray() && len(tc.Array()) > 0 {
			output = true
		}
		if delta.Get("function_call").IsObject() {
			output = true
		}
		return true
	})
	return output, terminal
}

func geminiCandidatesOutput(candidates gjson.Result) (output, terminal bool) {
	candidates.ForEach(func(_, cand gjson.Result) bool {
		if fr := cand.Get("finishReason"); fr.Type == gjson.String && fr.Str != "" {
			terminal = true
		}
		cand.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			if t := part.Get("text"); t.Type == gjson.String && t.Str != "" {
				output = true
			}
			if part.Get("functionCall").IsObject() {
				output = true
			}
			return true
		})
		return true
	})
	return output, terminal
}
