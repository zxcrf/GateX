//go:build unit

package reqlog

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// observeAll runs the observer over body split at split (bytes or string
// writes alternately, as the tee sees both).
func observeAll(body string, stream bool, split int) string {
	var o responseIDObserver
	observeResponseID(&o, []byte(body[:split]), stream)
	observeResponseID(&o, body[split:], stream)
	return o.finish()
}

// Real answers of the three protocols, plus AIStack's own cases
// (responseid/observer_test.go), at every split point and byte by byte.
func TestResponseIDObserverProtocolsAndFragmentation(t *testing.T) {
	cases := []struct {
		name, body, want string
		stream           bool
	}{
		// OpenAI Chat Completions.
		{"chat json", `{"id":"chatcmpl-AbC123","object":"chat.completion","created":1,"model":"gpt-4o","choices":[{"index":0,"message":{"role":"assistant","content":"hi","tool_calls":[{"id":"call_x"}]}}]}`, "chatcmpl-AbC123", false},
		{"chat sse", "data: {\"id\":\"chatcmpl-S1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
			"data: {\"id\":\"chatcmpl-S1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n", "chatcmpl-S1", true},
		// OpenAI Responses.
		{"responses json", `{"id":"resp_67ccd2","object":"response","status":"completed","output":[{"type":"message","id":"msg_out","content":[{"type":"output_text","text":"hi"}]}]}`, "resp_67ccd2", false},
		{"responses sse", "event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_S2\",\"object\":\"response\",\"status\":\"in_progress\"}}\n\n" +
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"msg_item\"}}\n\n", "resp_S2", true},
		// Anthropic Messages.
		{"anthropic json", `{"id":"msg_01XFDUDYJgAACzvnptvVoYEL","type":"message","role":"assistant","content":[{"type":"tool_use","id":"toolu_x","name":"f","input":{}}],"model":"claude-x"}`, "msg_01XFDUDYJgAACzvnptvVoYEL", false},
		{"anthropic sse", "event: message_start\r\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_S3\",\"type\":\"message\",\"content\":[]}}\r\n\r\n" +
			"event: content_block_start\r\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_y\"}}\r\n\r\n", "msg_S3", true},
		{"anthropic error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"},"request_id":"req_x"}`, "", false},
		{"openai error", `{"error":{"message":"bad","type":"invalid_request_error","code":null}}`, "", false},

		// AIStack's cases.
		{"json", `{"id":"resp_1","output":[{"id":"msg_other"}]}`, "resp_1", false},
		{"escaped", `{"id":"resp_中\"x"}`, "resp_中\"x", false},
		{"gemini", `{"candidates":[{"id":"wrong"}],"responseId":"gemini_1"}`, "gemini_1", false},
		{"nested_only", `{"error":{"id":"wrong"},"previous_response_id":"old"}`, "", false},
		{"number", `{"id":42}`, "", false},
		{"null", `{"id":null}`, "", false},
		{"blank", `{"id":"  "}`, "", false},
		{"bad_json", `<html>error</html>`, "", false},
		{"chat", "data: {\"id\":\"chatcmpl_1\",\"object\":\"chat.completion.chunk\"}\n\ndata: [DONE]\n\n", "chatcmpl_1", true},
		{"response", "id: event_header\r\nevent: response.created\r\ndata: {\"id\":\"evt_wrong\",\"response\":{\"id\":\"resp_2\"}}\r\n\r\n", "resp_2", true},
		{"multiline", "data: {\"type\":\"response.completed\",\n:data comment\ndata: \"response\":{\"id\":\"resp_3\"}}\n\n", "resp_3", true},
		{"delta", "data:{\"type\":\"response.output_text.delta\",\"response_id\":\"resp_delta\",\"delta\":\"x\"}\n\n", "resp_delta", true},
		{"tool_then_response", "data: {\"type\":\"response.output_item.added\",\"id\":\"evt_wrong\",\"item\":{\"id\":\"call_wrong\"}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\"}}\n\n", "resp_ok", true},
		{"event_only", "data: {\"id\":\"evt_wrong\",\"type\":\"response.output_item.added\"}\n\n", "", true},
		{"claude", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\"}}\n\n", "msg_1", true},
		{"gemini_sse", "data: {\"responseId\":\"gemini_2\"}\n\n", "gemini_2", true},
		{"no_trailing_line", "data: {\"id\":\"chatcmpl_eof\"}", "chatcmpl_eof", true},
		{"interrupted", "data: {\"id\":\"chatcmpl_first\"}\n\ndata: {\"id\":\"unfinished", "chatcmpl_first", true},
		{"header_id_only", "id: event_wrong\ndata: {\"error\":{\"message\":\"failed\"}}\n\n", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for split := 0; split <= len(tc.body); split++ {
				require.Equal(t, tc.want, observeAll(tc.body, tc.stream, split), "split %d", split)
			}
			var o responseIDObserver
			for i := range len(tc.body) {
				observeResponseID(&o, tc.body[i:i+1], tc.stream)
			}
			require.Equal(t, tc.want, o.finish(), "byte by byte")
		})
	}
}

func TestResponseIDObserverLargeBodiesAndBudgets(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			var o responseIDObserver
			prefix, suffix := `{"content":"`, `","id":"late_id"}`
			if stream {
				prefix = "data: " + prefix
				suffix += "\n\n"
			}
			observeResponseID(&o, []byte(prefix), stream)
			chunk := []byte(strings.Repeat(`x\"`, 512))
			for i := 0; i < 2048; i++ {
				observeResponseID(&o, chunk, stream)
			}
			require.LessOrEqual(t, len(o.fields.token), maxIDTokenBytes, "unbounded parser state")
			require.LessOrEqual(t, len(o.fields.stack), maxIDJSONDepth)
			observeResponseID(&o, []byte(suffix), stream)
			require.Equal(t, "late_id", o.finish())
		})
	}
	for _, input := range []string{
		`{"id":"` + strings.Repeat("x", maxResponseIDBytes+1) + `"}`,
		strings.Repeat(`{"nested":`, maxIDJSONDepth+1) + `{"id":"nested"}` + strings.Repeat("}", maxIDJSONDepth+1),
	} {
		var o responseIDObserver
		observeResponseID(&o, []byte(input), false)
		require.Empty(t, o.finish(), "a budget is exceeded: no id")
	}
	// Once the top-level id is known the rest of a JSON body is not parsed.
	var o responseIDObserver
	observeResponseID(&o, `{"id":"chatcmpl-first","choices":`, false)
	require.True(t, o.fields.topID)
	observeResponseID(&o, strings.Repeat("}", 10), false)
	require.Equal(t, "chatcmpl-first", o.finish())
}

// Any input, cut any way, gives the same answer and never panics.
func FuzzResponseIDObserverFragmentation(f *testing.F) {
	f.Add([]byte(`{"id":"resp_1"}`), true)
	f.Add([]byte("data: {\"id\":\"chatcmpl_1\"}\n\n"), true)
	f.Add([]byte(`{"responseId":"gemini_1"}`), false)
	f.Add([]byte(`{"a":"x\\\"y","id":"z"}`), false)
	f.Fuzz(func(t *testing.T, data []byte, stream bool) {
		if len(data) > 64<<10 {
			t.Skip()
		}
		var whole, fragmented responseIDObserver
		observeResponseID(&whole, data, stream)
		for _, c := range data {
			observeResponseID(&fragmented, []byte{c}, stream)
		}
		if a, b := whole.finish(), fragmented.finish(); a != b {
			t.Fatalf("%q != %q", a, b)
		}
	})
}

// fakeSink collects the records the tap hands over.
type fakeSink struct {
	mu   sync.Mutex
	recs []ResponseRecord
}

func (f *fakeSink) Record(r ResponseRecord) {
	f.mu.Lock()
	f.recs = append(f.recs, r)
	f.mu.Unlock()
}

func (f *fakeSink) all() []ResponseRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ResponseRecord(nil), f.recs...)
}

func (f *fakeSink) wait(t *testing.T, n int) []ResponseRecord {
	t.Helper()
	eventually(t, func() bool { return len(f.all()) >= n }, "the sink did not get the records")
	got := f.all()
	require.Len(t, got, n)
	return got
}

// answer writes body in chunks (and flushes them, a stream).
func answer(contentType string, status int, chunks ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Type", contentType)
		c.Status(status)
		for _, ch := range chunks {
			_, _ = c.Writer.WriteString(ch)
			c.Writer.Flush()
		}
	}
}

// TestTapRecordsResponseIDs: the id the client was sent, for every protocol,
// in the document and in the sink, with the status and the usage form of the
// request id.
func TestTapRecordsResponseIDs(t *testing.T) {
	chatSSE := []string{"data: {\"id\":\"chatcmpl-sse\",\"object\":\"chat.completion.chunk\",\"choices\":[]}\n", "\ndata: [DONE]\n\n"}
	respSSE := []string{"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":", "\"resp_sse\"}}\n\n"}
	claudeSSE := []string{"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_sse\"}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"}
	cases := []struct {
		name    string
		handler gin.HandlerFunc
		want    string
	}{
		{"chat json", answer("application/json", 200, `{"id":"chatcmpl-json","object":"chat.completion","choices":[]}`), "chatcmpl-json"},
		{"chat sse", answer("text/event-stream", 200, chatSSE...), "chatcmpl-sse"},
		{"responses json", answer("application/json", 200, `{"id":"resp_json","object":"response","output":[]}`), "resp_json"},
		{"responses sse", answer("text/event-stream", 200, respSSE...), "resp_sse"},
		{"anthropic json", answer("application/json", 200, `{"id":"msg_json","type":"message","content":[]}`), "msg_json"},
		{"anthropic sse", answer("text/event-stream; charset=utf-8", 200, claudeSSE...), "msg_sse"},
		{"error answer", answer("application/json", 429, `{"error":{"type":"rate_limit_error"}}`), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			es := newFakeES(t)
			s := newService(t, es, svcOpt{noStart: true})
			sink := &fakeSink{}
			s.SetResponseSink(sink)
			s.Start()
			var ctxID string
			gw := newGateway(t, s, func(c *gin.Context) {
				ctxID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
				tc.handler(c)
			})
			rep := call(t, gw, http.MethodPost, "/v1/chat/completions", jsonHeader(), []byte(`{"model":"m"}`))
			d := es.waitDocs(1)[0]
			rec := sink.wait(t, 1)[0]
			require.Equal(t, "client:"+ctxID, rec.RequestID, "the usage_logs.request_id form")
			require.Equal(t, testAPIKeyID, rec.APIKeyID)
			require.Equal(t, rep.status, rec.StatusCode)
			require.False(t, rec.ClientAborted)
			require.WithinDuration(t, time.Now(), rec.At, 5*time.Second)
			require.Equal(t, tc.want, rec.ResponseID)
			require.Equal(t, tc.want, d.str("response_id"))
			if tc.want == "" {
				require.NotContains(t, d.src, "response_id", "no id: the field is absent")
			}
		})
	}
}

// TestTapRecordsResponsesWithoutDocument: the response is recorded whatever
// happens to the document, and never guessed.
func TestTapRecordsResponsesWithoutDocument(t *testing.T) {
	jsonOK := answer("application/json", 200, `{"id":"chatcmpl-x","object":"chat.completion"}`)
	setup := func(t *testing.T, cfg func(*Config), handler gin.HandlerFunc, routes ...string) (*Service, *fakeES, *fakeSink, func(path string) reply) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{noStart: true, cfg: cfg})
		sink := &fakeSink{}
		s.SetResponseSink(sink)
		s.Start()
		gw := newGateway(t, s, handler, routes...)
		return s, es, sink, func(path string) reply { return call(t, gw, http.MethodPost, path, jsonHeader(), []byte(`{"q":1}`)) }
	}

	t.Run("elasticsearch unavailable", func(t *testing.T) {
		s, es, sink, do := setup(t, nil, jsonOK)
		s.openCircuit(time.Minute)
		require.Equal(t, `{"id":"chatcmpl-x","object":"chat.completion"}`, string(do("/v1/chat/completions").body))
		rec := sink.wait(t, 1)[0]
		require.Equal(t, "chatcmpl-x", rec.ResponseID)
		require.Equal(t, 200, rec.StatusCode)
		require.EqualValues(t, 1, s.Stats().DroppedCircuit)
		require.Zero(t, s.Stats().InflightBytes, "nothing was buffered")
		require.Empty(t, es.bulkCalls())
	})
	t.Run("capture_errors off", func(t *testing.T) {
		_, es, sink, do := setup(t, func(c *Config) { c.CaptureErrors = false }, answer("application/json", 503, `{"error":{"message":"down"}}`))
		require.Equal(t, 503, do("/v1/messages").status)
		rec := sink.wait(t, 1)[0]
		require.Equal(t, 503, rec.StatusCode)
		require.Empty(t, rec.ResponseID)
		time.Sleep(50 * time.Millisecond)
		require.Empty(t, es.docs(), "no document for a failed request")
	})
	t.Run("denied route: status only", func(t *testing.T) {
		_, es, sink, do := setup(t, nil, jsonOK, "/v1/live")
		do("/v1/live")
		rec := sink.wait(t, 1)[0]
		require.Equal(t, 200, rec.StatusCode)
		require.Empty(t, rec.ResponseID, "the body of a denied route is not read")
		d := es.waitDocs(1)[0]
		require.Equal(t, "route", d.str("body_omitted_reason"))
		require.NotContains(t, d.src, "response_id")
	})
	t.Run("compressed answer", func(t *testing.T) {
		_, _, sink, do := setup(t, nil, func(c *gin.Context) {
			c.Header("Content-Encoding", "br")
			c.Data(http.StatusOK, "application/json", []byte(`{"id":"looks-like-json"}`))
		})
		do("/v1/messages")
		require.Empty(t, sink.wait(t, 1)[0].ResponseID, "compressed bytes are not read")
	})
	t.Run("budget exhausted", func(t *testing.T) {
		_, es, sink, do := setup(t, func(c *Config) { c.InflightBudgetBytes = 3000 },
			answer("application/json", 200, `{"id":"chatcmpl-big","content":"`+strings.Repeat("x", 8<<10)+`"}`))
		do("/v1/chat/completions")
		require.Equal(t, "chatcmpl-big", sink.wait(t, 1)[0].ResponseID)
		d := es.waitDocs(1)[0]
		require.Equal(t, "budget", d.str("body_omitted_reason"))
		require.Equal(t, "chatcmpl-big", d.str("response_id"), "the id survives the dropped bodies")
	})
	t.Run("nothing written: no status", func(t *testing.T) {
		_, _, sink, do := setup(t, nil, func(*gin.Context) {})
		do("/v1/messages")
		rec := sink.wait(t, 1)[0]
		require.Zero(t, rec.StatusCode, "gin's default 200 was never answered by the chain")
	})
	t.Run("a status set without a body is kept", func(t *testing.T) {
		_, _, sink, do := setup(t, nil, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		require.Equal(t, http.StatusNoContent, do("/v1/messages").status)
		require.Equal(t, http.StatusNoContent, sink.wait(t, 1)[0].StatusCode)
	})
	t.Run("no key", func(t *testing.T) {
		_, _, sink, do := setup(t, nil, jsonOK)
		do("/nokey/x")
		time.Sleep(50 * time.Millisecond)
		require.Empty(t, sink.all(), "an unauthenticated request is no call of anyone")
	})
}

// TestLargeBodiesRoundTrip: a 1 MB request body and a 1 MB response body are
// stored whole with the default caps and come back whole from Fetch.
func TestLargeBodiesRoundTrip(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	require.Equal(t, DefaultBodyCapBytes, s.cfg.MaxRequestBytes)
	reqBody := `{"model":"m","messages":[{"role":"user","content":"` + strings.Repeat(`ab\"c\n世`, (1<<20)/10) + `"}]}`
	respBody := `{"id":"chatcmpl-big","object":"chat.completion","choices":[{"message":{"content":"` + strings.Repeat(`yz\"\n界`, (1<<20)/9) + `"}}]}`
	require.Greater(t, len(reqBody), 1<<20)
	require.Greater(t, len(respBody), 1<<20)
	var ctxID string
	gw := newGateway(t, s, func(c *gin.Context) {
		ctxID, _ = c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		c.Data(http.StatusOK, "application/json", []byte(respBody))
	})
	rep := call(t, gw, http.MethodPost, "/v1/chat/completions", jsonHeader(), []byte(reqBody))
	require.Equal(t, respBody, string(rep.body))
	written := es.waitDocs(1)[0]
	at, err := time.Parse(time.RFC3339Nano, written.str("@timestamp"))
	require.NoError(t, err)

	doc, err := s.Fetch(context.Background(), "client:"+ctxID, at)
	require.NoError(t, err)
	require.Equal(t, reqBody, doc.RequestBody)
	require.False(t, doc.RequestBodyTruncated)
	require.EqualValues(t, len(reqBody), doc.RequestBodyBytes)
	require.Equal(t, respBody, doc.ResponseBody)
	require.False(t, doc.ResponseBodyTruncated)
	require.EqualValues(t, len(respBody), doc.ResponseBodyBytes)
	require.Empty(t, doc.ResponseBodyTail)
	require.Equal(t, "chatcmpl-big", doc.ResponseID)
}

// TestFitDocument: under maxDocumentBytes nothing changes; a document whose
// metadata alone is too large loses its bodies. How bodies are cut to fit:
// TestFitCutsTheMinimum.
func TestFitDocument(t *testing.T) {
	old := maxDocumentBytes
	maxDocumentBytes = 64 << 10
	t.Cleanup(func() { maxDocumentBytes = old })
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	now := time.Now()
	doc := func(req, resp string) *document {
		return &document{id: "fit", startedAt: now, completedAt: now, method: http.MethodPost, path: "/v1/messages", status: 200,
			reqBody: []byte(req), reqBytes: int64(len(req)), respBody: []byte(resp), respBytes: int64(len(resp)), responseID: "msg_fit"}
	}
	// Under the bound nothing changes.
	small := doc(`{"q":1}`, `{"id":"x"}`)
	lines, err := s.encode(small)
	require.NoError(t, err)
	got := parseBulk(t, lines)[0]
	require.Equal(t, `{"q":1}`, got.str("request_body"))
	require.False(t, got.flag("request_body_truncated"))

	// Metadata that alone exceeds the bound: the bodies are left out.
	huge := doc("body", "body")
	huge.path = strings.Repeat("p", maxDocumentBytes)
	lines, err = s.encode(huge)
	require.NoError(t, err)
	got = parseBulk(t, lines)[0]
	require.Equal(t, omitTooLarge, got.str("body_omitted_reason"))
	require.NotContains(t, got.src, "request_body")
	require.NotContains(t, got.src, "response_body")
}

// TestOversizedDocumentIsSentAlone: a document larger than bulk_max_bytes is
// one bulk request of its own, between the batches around it.
func TestOversizedDocumentIsSentAlone(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true, cfg: func(c *Config) {
		c.FlushInterval = time.Hour
		c.BulkMaxBytes = minBulkBytes
	}})
	small := `{"q":"small"}`
	big := `{"q":"` + strings.Repeat("b", 4*minBulkBytes) + `"}`
	s.enqueue(testDoc(t, s, "a", small))
	s.enqueue(testDoc(t, s, "big", big))
	s.enqueue(testDoc(t, s, "c", small))
	s.Start()
	eventually(t, func() bool { return s.Stats().Written == 2 }, "the oversized document was not sent")
	calls := es.bulkCalls()
	require.Len(t, calls, 2)
	require.Equal(t, []string{"a"}, docIDs(parseBulk(t, calls[0].body)))
	require.Equal(t, []string{"big"}, docIDs(parseBulk(t, calls[1].body)), "alone")
	require.Equal(t, big, parseBulk(t, calls[1].body)[0].str("request_body"), "whole")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.Stop(ctx)
	require.EqualValues(t, 3, s.Stats().Written)
}

func docIDs(docs []esDoc) []string {
	out := make([]string, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.id)
	}
	return out
}

// The time a bulk request gets grows with its size: a large document that
// takes longer than the fixed timeout to be answered is not cut off.
func TestBulkTimeoutGrowsWithSize(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(_ int, w http.ResponseWriter, r *http.Request, body []byte) bool {
		if len(body) > 1<<20 {
			time.Sleep(700 * time.Millisecond)
		}
		return false
	})
	s := newService(t, es, svcOpt{noStart: true})
	s.tun.httpTimeout = 500 * time.Millisecond
	require.Equal(t, s.tun.httpTimeout, s.requestTimeout(0))
	require.Equal(t, s.tun.httpTimeout+2*time.Second, s.requestTimeout(8<<20), "8 MB at 4 MB/s")
	require.Equal(t, 10*time.Second+22500*time.Millisecond, (&Service{tun: defaultTuning()}).requestTimeout(maxDocumentBytes),
		"the largest document gets 22.5 s more than the default 10 s")

	status, _, _, err := s.post(http.MethodPost, bulkPath, make([]byte, 8<<20), "application/x-ndjson")
	require.NoError(t, err, "the slow answer to a large body arrived in time")
	require.Equal(t, http.StatusOK, status)
	_, _, _, err = s.post(http.MethodPost, bulkPath, make([]byte, 2<<20), "application/x-ndjson")
	require.NoError(t, err)
}
