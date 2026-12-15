//go:build unit

package reqlog

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// newResponseGateway is newGateway with the bodiless ResponseTap in place of
// the request log's tap.
func newResponseGateway(t testing.TB, tap *ResponseTap, handler gin.HandlerFunc, routes ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(gatewayEngine(tap.Tap, handler, routes...))
	t.Cleanup(srv.Close)
	return srv
}

// TestResponseTapRecordsWithoutRequestLog: with no request log (no Service, no
// Elasticsearch) the call lists still get the response id, the status and the
// usage form of the request id, and the answer is passed through unchanged.
func TestResponseTapRecordsWithoutRequestLog(t *testing.T) {
	chatSSE := []string{"data: {\"id\":\"chatcmpl-sse\",\"object\":\"chat.completion.chunk\",\"choices\":[]}\n", "\ndata: [DONE]\n\n"}
	cases := []struct {
		name    string
		handler gin.HandlerFunc
		want    string
		body    string
	}{
		{"json", answer("application/json", 200, `{"id":"chatcmpl-json","object":"chat.completion"}`), "chatcmpl-json", `{"id":"chatcmpl-json","object":"chat.completion"}`},
		{"sse", answer("text/event-stream", 200, chatSSE...), "chatcmpl-sse", strings.Join(chatSSE, "")},
		{"error answer", answer("application/json", 429, `{"error":{"type":"rate_limit_error"}}`), "", `{"error":{"type":"rate_limit_error"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sink := &fakeSink{}
			var ctxID string
			gw := newResponseGateway(t, NewResponseTap(sink), func(c *gin.Context) {
				ctxID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
				tc.handler(c)
			})
			rep := call(t, gw, http.MethodPost, "/v1/chat/completions", jsonHeader(), []byte(`{"model":"m"}`))
			require.Equal(t, tc.body, string(rep.body))
			rec := sink.wait(t, 1)[0]
			require.Equal(t, "client:"+ctxID, rec.RequestID, "the usage_logs.request_id form")
			require.Equal(t, testAPIKeyID, rec.APIKeyID)
			require.Equal(t, rep.status, rec.StatusCode)
			require.Equal(t, tc.want, rec.ResponseID)
			require.False(t, rec.ClientAborted)
			require.WithinDuration(t, time.Now(), rec.At, 5*time.Second)
		})
	}
}

// TestResponseTapEdges: the same rules as the request log's records.
func TestResponseTapEdges(t *testing.T) {
	jsonOK := answer("application/json", 200, `{"id":"chatcmpl-x","object":"chat.completion"}`)
	t.Run("nothing written: no status", func(t *testing.T) {
		sink := &fakeSink{}
		call(t, newResponseGateway(t, NewResponseTap(sink), func(*gin.Context) {}), http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{}`))
		require.Zero(t, sink.wait(t, 1)[0].StatusCode)
	})
	t.Run("a status set without a body is kept", func(t *testing.T) {
		sink := &fakeSink{}
		call(t, newResponseGateway(t, NewResponseTap(sink), func(c *gin.Context) { c.Status(http.StatusNoContent) }), http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{}`))
		require.Equal(t, http.StatusNoContent, sink.wait(t, 1)[0].StatusCode)
	})
	t.Run("denied route: status only", func(t *testing.T) {
		sink := &fakeSink{}
		call(t, newResponseGateway(t, NewResponseTap(sink), jsonOK, "/v1/live"), http.MethodPost, "/v1/live", jsonHeader(), []byte(`{}`))
		rec := sink.wait(t, 1)[0]
		require.Equal(t, 200, rec.StatusCode)
		require.Empty(t, rec.ResponseID, "the body of a denied route is not read")
	})
	t.Run("no key", func(t *testing.T) {
		sink := &fakeSink{}
		call(t, newResponseGateway(t, NewResponseTap(sink), jsonOK), http.MethodPost, "/nokey/x", jsonHeader(), []byte(`{}`))
		time.Sleep(50 * time.Millisecond)
		require.Empty(t, sink.all(), "an unauthenticated request is no call of anyone")
	})
	t.Run("stopped: passes through", func(t *testing.T) {
		sink := &fakeSink{}
		tap := NewResponseTap(sink)
		tap.Stop()
		tap.Stop() // idempotent
		rep := call(t, newResponseGateway(t, tap, jsonOK), http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{}`))
		require.Equal(t, `{"id":"chatcmpl-x","object":"chat.completion"}`, string(rep.body))
		time.Sleep(50 * time.Millisecond)
		require.Empty(t, sink.all())
	})
	t.Run("nil tap and nil sink: pass through", func(t *testing.T) {
		var tap *ResponseTap
		tap.Stop()
		for _, tp := range []*ResponseTap{tap, NewResponseTap(nil)} {
			rep := call(t, newResponseGateway(t, tp, jsonOK), http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{}`))
			require.Equal(t, http.StatusOK, rep.status)
		}
	})
}

// abortMidStream opens a stream through gw, reads its first event and walks
// away. The handler keeps writing until it sees the client gone, then goes on
// for a moment (the gateway reading the upstream to its end for the usage);
// handlerDone is closed when it returns.
func abortMidStream(t *testing.T, newGW func(gin.HandlerFunc) *httptest.Server) {
	t.Helper()
	handlerDone := make(chan struct{})
	gw := newGW(func(c *gin.Context) {
		defer close(handlerDone)
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		_, _ = c.Writer.WriteString("data: {\"id\":\"chatcmpl-left\",\"object\":\"chat.completion.chunk\"}\n\n")
		c.Writer.Flush()
		for i := 0; i < 5000; i++ {
			select {
			case <-c.Request.Context().Done():
				time.Sleep(20 * time.Millisecond) // the drain
				return
			case <-time.After(2 * time.Millisecond):
			}
			if _, err := c.Writer.WriteString("data: tick\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+"/v1/chat/completions", strings.NewReader(`{"stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := gw.Client().Do(req)
	require.NoError(t, err)
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(line, "data: "))
	cancel() // the client walks away mid-stream
	_ = resp.Body.Close()
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not notice the abort")
	}
}

// TestResponseTapClientAbortedStream: a stream the client left half way is
// recorded as answered 200 (the status was already sent) and client_aborted.
func TestResponseTapClientAbortedStream(t *testing.T) {
	sink := &fakeSink{}
	abortMidStream(t, func(h gin.HandlerFunc) *httptest.Server { return newResponseGateway(t, NewResponseTap(sink), h) })
	rec := sink.wait(t, 1)[0]
	require.True(t, rec.ClientAborted)
	require.Equal(t, http.StatusOK, rec.StatusCode)
	require.Equal(t, "chatcmpl-left", rec.ResponseID)
}

// TestTapClientAbortedStreamRecordsAbort: the request log's tap gives the
// record the document's answer.
func TestTapClientAbortedStreamRecordsAbort(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	sink := &fakeSink{}
	s.SetResponseSink(sink)
	s.Start()
	abortMidStream(t, func(h gin.HandlerFunc) *httptest.Server { return newGateway(t, s, h) })
	rec := sink.wait(t, 1)[0]
	require.True(t, rec.ClientAborted)
	require.Equal(t, http.StatusOK, rec.StatusCode)
	d := es.waitDocs(1)[0]
	require.True(t, d.flag("client_aborted"))
}
