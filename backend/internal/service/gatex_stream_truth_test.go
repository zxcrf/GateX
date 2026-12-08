//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const (
	truthRoleFrame    = `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n"
	truthContentFrame = `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}` + "\n\n"
	truthFinishFrame  = `data: {"id":"c1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	truthUsageFrame   = `data: {"id":"c1","object":"chat.completion.chunk","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":1,"total_tokens":6}}` + "\n\n"
	truthDoneFrame    = "data: [DONE]\n\n"
)

// truthStep is one piece of an upstream body: wait, then hand out data (or end
// with err once data is empty and err is set).
type truthStep struct {
	wait time.Duration
	data string
	err  error
}

type truthBody struct {
	steps []truthStep
	cur   *strings.Reader
}

func (b *truthBody) Read(p []byte) (int, error) {
	for {
		if b.cur != nil && b.cur.Len() > 0 {
			return b.cur.Read(p)
		}
		if len(b.steps) == 0 {
			return 0, io.EOF
		}
		st := b.steps[0]
		b.steps = b.steps[1:]
		time.Sleep(st.wait)
		if st.data == "" && st.err != nil {
			return 0, st.err
		}
		b.cur = strings.NewReader(st.data)
	}
}

func runTruthStream(t *testing.T, startedAgo time.Duration, steps ...truthStep) (*OpenAIForwardResult, error, *gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	body := []byte(`{"model":"deepseek-v4","messages":[{"role":"user","content":"hi"}],"stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	up := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_truth"}},
		Body:       io.NopCloser(&truthBody{steps: steps}),
	}}
	svc := &OpenAIGatewayService{cfg: rawChatCompletionsTestConfig(), httpUpstream: up}
	res, err := svc.forwardAsRawChatCompletionsWithStartTime(context.Background(), c, rawChatCompletionsTestAccount(), body, "", time.Now().Add(-startedAgo))
	return res, err, c, rec
}

func TestOpenAIChatChunkCarriesOutput(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    bool
	}{
		{"role only", `{"choices":[{"delta":{"role":"assistant","content":""}}]}`, false},
		{"empty delta", `{"choices":[{"delta":{}}]}`, false},
		{"finish only", `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, false},
		{"usage only", `{"choices":[],"usage":{"completion_tokens":3}}`, false},
		{"null content", `{"choices":[{"delta":{"content":null}}]}`, false},
		{"content", `{"choices":[{"delta":{"content":"a"}}]}`, true},
		{"reasoning_content", `{"choices":[{"delta":{"reasoning_content":"think"}}]}`, true},
		{"reasoning", `{"choices":[{"delta":{"reasoning":"think"}}]}`, true},
		{"refusal", `{"choices":[{"delta":{"refusal":"no"}}]}`, true},
		{"tool call", `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{"}}]}}]}`, true},
		{"empty tool calls", `{"choices":[{"delta":{"tool_calls":[]}}]}`, false},
		{"function call", `{"choices":[{"delta":{"function_call":{"name":"f"}}}]}`, true},
		{"second choice", `{"choices":[{"delta":{"content":""}},{"delta":{"content":"b"}}]}`, true},
		{"message form", `{"choices":[{"message":{"content":"full"}}]}`, true},
		{"not a chunk", `{"type":"ping"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, openAIChatChunkCarriesOutput(tc.payload))
		})
	}
}

// The role-only frame a server sends on accept is not the first token.
func TestRawStreamFirstTokenIsFirstOutputFrame(t *testing.T) {
	res, err, _, _ := runTruthStream(t, 0,
		truthStep{data: truthRoleFrame},
		truthStep{wait: 200 * time.Millisecond, data: truthContentFrame + truthFinishFrame + truthUsageFrame + truthDoneFrame},
	)
	require.NoError(t, err)
	require.NotNil(t, res.FirstTokenMs)
	require.GreaterOrEqual(t, *res.FirstTokenMs, 150, "first token must date the content frame, not the role frame")
	require.Equal(t, 1, res.Usage.OutputTokens)
}

// A stream that produced no output token has no first-token time.
func TestRawStreamWithoutOutputHasNoFirstToken(t *testing.T) {
	res, err, _, _ := runTruthStream(t, 0,
		truthStep{data: truthRoleFrame + truthFinishFrame + truthDoneFrame},
	)
	require.NoError(t, err)
	require.Nil(t, res.FirstTokenMs)
}

// The incident: the upstream accepts, sends a role frame, then nothing; the
// read ends by cancellation long after the stall threshold. Before, this was a
// success with usage 0/0 and a 0.5 s TTFT.
func TestRawStreamStallAfterRoleFrameIsUpstreamFailure(t *testing.T) {
	for _, cut := range []error{context.Canceled, fmt.Errorf("read: %w", context.DeadlineExceeded)} {
		t.Run(cut.Error(), func(t *testing.T) {
			res, err, c, _ := runTruthStream(t, 2*openAIRawStreamStallThreshold,
				truthStep{data: truthRoleFrame},
				truthStep{wait: 10 * time.Millisecond, err: cut},
			)
			require.Error(t, err)
			require.True(t, errors.Is(err, ErrOpenAIUpstreamStreamStalled))
			require.NotNil(t, res, "the partial result is still handed back for usage recording")
			require.Nil(t, res.FirstTokenMs)
			require.Zero(t, res.Usage.OutputTokens)
			require.NotContains(t, strings.ToLower(err.Error()), "context canceled", "the ops filter for client cancels must not drop it")

			code, _, ok := OpenAIUpstreamStreamReadErrorDetails(err)
			require.True(t, ok)
			require.Equal(t, OpenAIUpstreamStreamStalledCode, code)

			raw, ok := c.Get(OpsUpstreamErrorsKey)
			require.True(t, ok)
			events := raw.([]*OpsUpstreamErrorEvent)
			require.NotEmpty(t, events)
			require.Equal(t, int64(101), events[len(events)-1].AccountID)
			require.Contains(t, events[len(events)-1].Message, "no output token at all")
		})
	}
}

// Output that stopped for longer than the threshold before the cut is a stall;
// output that arrived just before the cut is not.
func TestRawStreamStallAfterOutput(t *testing.T) {
	saved := openAIRawStreamStallThreshold
	openAIRawStreamStallThreshold = 150 * time.Millisecond
	defer func() { openAIRawStreamStallThreshold = saved }()

	res, err, _, _ := runTruthStream(t, time.Minute,
		truthStep{data: truthRoleFrame + truthContentFrame},
		truthStep{wait: 300 * time.Millisecond, err: context.Canceled},
	)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrOpenAIUpstreamStreamStalled))
	require.Contains(t, err.Error(), "no output since the last token")
	require.NotNil(t, res.FirstTokenMs)

	res, err, _, _ = runTruthStream(t, time.Minute,
		truthStep{data: truthRoleFrame + truthContentFrame},
		truthStep{wait: 10 * time.Millisecond, err: context.Canceled},
	)
	require.NoError(t, err, "output arrived just before the cut: a client abort, not a stall")
	require.NotNil(t, res.FirstTokenMs)
}

// A client that leaves while output is flowing, or soon after sending, is a
// client abort as before.
func TestRawStreamEarlyClientAbortIsNotAStall(t *testing.T) {
	res, err, _, _ := runTruthStream(t, 0,
		truthStep{data: truthRoleFrame},
		truthStep{wait: 10 * time.Millisecond, err: context.Canceled},
	)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Nil(t, res.FirstTokenMs)
}

// A finished stream is never a stall, however old the request is.
func TestRawStreamFinishedLongRequestIsNotAStall(t *testing.T) {
	res, err, _, _ := runTruthStream(t, 2*openAIRawStreamStallThreshold,
		truthStep{data: truthRoleFrame + truthContentFrame + truthFinishFrame + truthUsageFrame},
		truthStep{wait: 10 * time.Millisecond, err: context.Canceled},
	)
	require.NoError(t, err)
	require.Equal(t, 1, res.Usage.OutputTokens)
}

func TestOpenAIRawStreamStalledErrorText(t *testing.T) {
	err := newOpenAIRawStreamStalledError(1800*time.Second+300*time.Millisecond, false)
	require.True(t, errors.Is(err, ErrOpenAIUpstreamStreamStalled))
	require.Equal(t, "upstream stream stalled: no output token at all for 30m0s", err.Error())
	err = newOpenAIRawStreamStalledError(61*time.Second, true)
	require.Equal(t, "upstream stream stalled: no output since the last token for 1m1s", err.Error())
}
