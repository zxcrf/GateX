package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// GateX: what the raw Chat Completions relay counts as progress, so the
// recorded first-token time and the request outcome say what the client got.
//
// Before this, the first `data:` frame of any kind set first_token_ms. Many
// OpenAI-compatible servers send `{"delta":{"role":"assistant","content":""}}`
// as soon as a request is accepted, before it is scheduled; a request that then
// waited 30 minutes without a token was recorded with a 0.5 s TTFT. And a stream
// that the client (or the drain budget) gave up on was closed as a success with
// usage 0/0, even when the upstream had produced nothing for half an hour, so it
// never reached the error log or the SLA.

// OpenAIUpstreamStreamStalledCode is the client and ops code of a stream that
// ended without a terminal chunk after the upstream produced no output for at
// least openAIRawStreamStallThreshold.
const OpenAIUpstreamStreamStalledCode = "upstream_stream_stalled"

// openAIRawStreamStallThreshold is how long a raw Chat Completions stream may go
// without an output frame (or, before the first one, since the request was sent)
// before an unfinished end counts as an upstream stall rather than a client
// abort. Generation emits a frame every few tens of milliseconds; a minute of
// silence is a stalled or queued upstream, not a reader that lost interest.
// A variable only so tests can shorten it.
var openAIRawStreamStallThreshold = 60 * time.Second

// ErrOpenAIUpstreamStreamStalled marks a stream that ended without a terminal
// chunk after the upstream had produced no output for the stall threshold. Its
// text never mentions cancellation, so the ops "ignore context canceled" filter
// does not drop it.
var ErrOpenAIUpstreamStreamStalled = errors.New("upstream stream stalled")

// newOpenAIRawStreamStalledError wraps ErrOpenAIUpstreamStreamStalled with how
// long the upstream had been silent and whether any output had been produced.
func newOpenAIRawStreamStalledError(silentFor time.Duration, sawOutput bool) error {
	what := "no output since the last token"
	if !sawOutput {
		what = "no output token at all"
	}
	return fmt.Errorf("%w: %s for %s", ErrOpenAIUpstreamStreamStalled, what, silentFor.Round(time.Second))
}

// openAIChatChunkCarriesOutput reports whether a Chat Completions stream chunk
// carries model output: non-empty content, reasoning, refusal, a tool call or a
// function call in any choice. Role-only, empty, finish-only and usage-only
// chunks are not output.
func openAIChatChunkCarriesOutput(payload string) bool {
	if !strings.Contains(payload, `"choices"`) {
		return false
	}
	carries := false
	gjson.Get(payload, "choices").ForEach(func(_, choice gjson.Result) bool {
		delta := choice.Get("delta")
		if !delta.Exists() {
			// Some servers stream `message` instead of `delta`.
			delta = choice.Get("message")
		}
		for _, field := range []string{"content", "reasoning_content", "reasoning", "refusal"} {
			if v := delta.Get(field); v.Type == gjson.String && v.Str != "" {
				carries = true
				return false
			}
		}
		if tc := delta.Get("tool_calls"); tc.IsArray() && len(tc.Array()) > 0 {
			carries = true
			return false
		}
		if delta.Get("function_call").IsObject() {
			carries = true
			return false
		}
		return true
	})
	return carries
}
