//go:build unit

package reqlog

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestTapOffIsIdentity(t *testing.T) {
	servermiddleware.SetGatexGatewayTap(nil)
	require.False(t, servermiddleware.GatexGatewayTapInstalled())
	inner := servermiddleware.ClientRequestID()
	got := servermiddleware.GatexGatewayTap(inner)
	require.Equal(t, reflect.ValueOf(inner).Pointer(), reflect.ValueOf(got).Pointer(),
		"with no tap installed the hook must return the inner middleware itself")

	// Installed, the hook hands the inner middleware to the tap; nil uninstalls.
	var seen uintptr
	marker := func(*gin.Context) {}
	servermiddleware.SetGatexGatewayTap(func(in gin.HandlerFunc) gin.HandlerFunc {
		seen = reflect.ValueOf(in).Pointer()
		return marker
	})
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })
	require.True(t, servermiddleware.GatexGatewayTapInstalled())
	wrapped := servermiddleware.GatexGatewayTap(inner)
	require.Equal(t, reflect.ValueOf(inner).Pointer(), seen)
	require.Equal(t, reflect.ValueOf(marker).Pointer(), reflect.ValueOf(wrapped).Pointer())
	servermiddleware.SetGatexGatewayTap(nil)
	require.Equal(t, reflect.ValueOf(inner).Pointer(), reflect.ValueOf(servermiddleware.GatexGatewayTap(inner)).Pointer())
}

func TestCaptureJSONRoundTrip(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	const respBody = `{"id":"msg_1","content":[{"type":"text","text":"<hi> & bye"}]}`
	var ctxID, handlerSaw atomic.Value
	gw := newGateway(t, s, func(c *gin.Context) {
		id, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		ctxID.Store(id)
		// The handler still reads the full body after the tap is in place.
		got, err := io.ReadAll(c.Request.Body)
		if err != nil {
			t.Errorf("handler body read: %v", err)
		}
		handlerSaw.Store(string(got))
		c.Header("X-Request-Id", "upstream-req-1")
		c.Header("Set-Cookie", "session=abc")
		c.Data(http.StatusOK, "application/json", []byte(respBody))
	})

	reqBody := []byte(`{"model":"claude-x","messages":[{"role":"user","content":"héllo <b>"}]}`)
	started := time.Now().UTC()
	rep := call(t, gw, http.MethodPost, "/v1/messages?beta=true", map[string]string{
		"Content-Type":      "application/json",
		"Anthropic-Version": "2023-06-01",
		"X-Stainless-Lang":  "python",
		"User-Agent":        "test-agent/1.0",
	}, reqBody)
	require.Equal(t, http.StatusOK, rep.status)
	require.Equal(t, respBody, string(rep.body))
	require.Equal(t, string(reqBody), handlerSaw.Load(), "the handler must see the request body unchanged")

	d := es.waitDocs(1)[0]
	id, _ := ctxID.Load().(string)
	require.NotEmpty(t, id)
	// The id is the bare ClientRequestID (ops_error_logs.client_request_id);
	// the usage row gets "client:" + it.
	require.Equal(t, id, d.id)
	require.Equal(t, id, rep.header.Get("X-Client-Request-ID"))
	require.Equal(t, d.id, d.str("client_request_id"))
	require.Equal(t, d.str("@timestamp"), d.str("created_at"), "AIStack readers sort on either")

	require.Equal(t, testUserID, d.num("user_id"))
	require.Equal(t, testAPIKeyID, d.num("api_key_id"))
	require.Equal(t, testGroupID, d.num("group_id"))
	require.Equal(t, http.MethodPost, d.str("method"))
	require.Equal(t, "/v1/messages", d.str("path"))
	require.EqualValues(t, http.StatusOK, d.num("status_code"))
	require.False(t, d.flag("stream"))
	require.False(t, d.flag("client_aborted"))
	require.Equal(t, "application/json", d.str("request_content_type"))
	require.Equal(t, string(reqBody), d.str("request_body"), "bodies are stored verbatim")
	require.EqualValues(t, len(reqBody), d.num("request_body_bytes"))
	require.False(t, d.flag("request_body_truncated"))
	require.Equal(t, respBody, d.str("response_body"))
	require.EqualValues(t, len(respBody), d.num("response_body_bytes"))
	require.False(t, d.flag("response_body_truncated"))
	require.NotContains(t, d.src, "response_body_tail")
	require.NotContains(t, d.src, "body_omitted_reason")
	require.GreaterOrEqual(t, d.num("duration_ms"), int64(0))

	completed, err := time.Parse(time.RFC3339Nano, d.str("@timestamp"))
	require.NoError(t, err)
	startedAt, err := time.Parse(time.RFC3339Nano, d.str("started_at"))
	require.NoError(t, err)
	require.Equal(t, time.UTC, completed.Location())
	require.False(t, startedAt.After(completed))
	require.WithinDuration(t, started, completed, 5*time.Second)
	require.Equal(t, "gatex-body-log-"+completed.Format("2006.01"), d.index, "the monthly index of the default pattern")

	reqHeaders, _ := d.src["request_header"].(map[string]any)
	require.Equal(t, "application/json", reqHeaders["content-type"])
	require.Equal(t, "2023-06-01", reqHeaders["anthropic-version"])
	require.Equal(t, "python", reqHeaders["x-stainless-lang"])
	require.Equal(t, "test-agent/1.0", reqHeaders["user-agent"])
	respHeaders, _ := d.src["response_header"].(map[string]any)
	require.Equal(t, "application/json", respHeaders["content-type"])
	require.Equal(t, "upstream-req-1", respHeaders["x-request-id"])
	require.Equal(t, id, respHeaders["x-client-request-id"])
	require.NotContains(t, respHeaders, "set-cookie")

	bulk := es.bulkCalls()
	require.NotEmpty(t, bulk)
	require.Equal(t, "application/x-ndjson", bulk[0].ctype)
	require.Equal(t, http.MethodPost, bulk[0].method)
	require.Empty(t, bulk[0].auth, "no credentials configured, none sent")

	eventually(t, func() bool { return s.Stats().Written == 1 }, "written counter")
	st := s.Stats()
	require.EqualValues(t, 1, st.Enqueued)
	require.Zero(t, st.DroppedFull+st.DroppedCircuit+st.DroppedBudget+st.Rejected+st.FailedBatches)
}

// sseBody builds a stream of n bytes made of numbered events.
func sseBody(n int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "event: delta\ndata: {\"i\":%d,\"text\":\"chunk-%06d\"}\n\n", i, i)
	}
	return b.Bytes()[:n]
}

func TestCaptureSSEHeadAndTail(t *testing.T) {
	const limit = 1000
	for _, total := range []int{limit - 1, limit, limit + 4000, limit + tailBytes, 64 << 10} {
		t.Run(fmt.Sprint(total), func(t *testing.T) {
			es := newFakeES(t)
			s := newService(t, es, svcOpt{cfg: func(c *Config) { c.MaxResponseBytes = limit }})
			full := sseBody(total)
			gw := newGateway(t, s, func(c *gin.Context) {
				c.Header("Content-Type", "text/event-stream")
				c.Status(http.StatusOK)
				// Uneven chunks, flushed like a real stream.
				for rest := full; len(rest) > 0; {
					n := min(len(rest), 777)
					if _, err := c.Writer.Write(rest[:n]); err != nil {
						t.Errorf("stream write: %v", err)
						return
					}
					c.Writer.Flush()
					rest = rest[n:]
				}
			})
			rep := call(t, gw, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"stream":true}`))
			require.Equal(t, http.StatusOK, rep.status)
			require.Equal(t, full, rep.body, "the client must receive the stream unchanged")

			d := es.waitDocs(1)[0]
			require.True(t, d.flag("stream"))
			require.EqualValues(t, total, d.num("response_body_bytes"))
			require.Equal(t, string(full[:min(total, limit)]), d.str("response_body"))
			require.Equal(t, total > limit, d.flag("response_body_truncated"))
			if total <= limit {
				require.NotContains(t, d.src, "response_body_tail")
				return
			}
			wantTail := full[limit:]
			if len(wantTail) > tailBytes {
				wantTail = wantTail[len(wantTail)-tailBytes:]
			}
			require.Equal(t, string(wantTail), d.str("response_body_tail"))
		})
	}
}

// TestTeeMatchesReference drives the tee with random chunkings and compares
// head and tail with a straightforward reference.
func TestTeeMatchesReference(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	rng := rand.New(rand.NewPCG(1, 2))
	for round := 0; round < 200; round++ {
		limit := 1 + rng.IntN(3000)
		total := rng.IntN(limit + 3*tailBytes)
		payload := make([]byte, total)
		for i := range payload {
			payload[i] = byte('a' + rng.IntN(26))
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		tee := &teeWriter{ResponseWriter: c.Writer, svc: s, limit: limit}
		for rest := payload; len(rest) > 0; {
			n := 1 + rng.IntN(len(rest))
			if rng.IntN(3) == 0 {
				n = min(n, 1+rng.IntN(64))
			}
			var err error
			if rng.IntN(2) == 0 {
				_, err = tee.Write(rest[:n])
			} else {
				_, err = tee.WriteString(string(rest[:n]))
			}
			require.NoError(t, err)
			rest = rest[n:]
		}
		got := tee.close()
		require.Equal(t, payload, rec.Body.Bytes(), "pass-through changed the bytes")
		require.EqualValues(t, total, got.total)
		require.Equal(t, string(payload[:min(total, limit)]), string(got.head))
		require.Equal(t, total > limit, got.truncated)
		var wantTail []byte
		if total > limit {
			wantTail = payload[limit:]
			if len(wantTail) > tailBytes {
				wantTail = wantTail[len(wantTail)-tailBytes:]
			}
		}
		require.Equal(t, string(wantTail), string(got.tail), "round %d limit %d total %d", round, limit, total)
		got.free(s)
		require.Zero(t, s.Stats().InflightBytes)
	}
}

func TestCaptureTruncation(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) {
		c.MaxRequestBytes = 100
		c.MaxResponseBytes = 50
	}})
	respBody := `{"data":"` + strings.Repeat("r", 500) + `"}`
	var seen atomic.Int64
	gw := newGateway(t, s, func(c *gin.Context) {
		got, _ := io.ReadAll(c.Request.Body)
		seen.Store(int64(len(got)))
		c.Data(http.StatusOK, "application/json", []byte(respBody))
	})
	reqBody := []byte(`{"model":"m","input":"` + strings.Repeat("q", 1000) + `"}`)
	rep := call(t, gw, http.MethodPost, "/v1/responses", jsonHeader(), reqBody)
	require.Equal(t, respBody, string(rep.body))
	require.EqualValues(t, len(reqBody), seen.Load(), "the handler must still see the whole request body")

	d := es.waitDocs(1)[0]
	require.Equal(t, string(reqBody[:100]), d.str("request_body"))
	require.EqualValues(t, len(reqBody), d.num("request_body_bytes"))
	require.True(t, d.flag("request_body_truncated"))
	require.Equal(t, respBody[:50], d.str("response_body"))
	require.EqualValues(t, len(respBody), d.num("response_body_bytes"))
	require.True(t, d.flag("response_body_truncated"))
	require.NotContains(t, d.src, "response_body_tail", "the tail is kept for streams only")
	require.False(t, d.flag("stream"))
}

func TestCaptureMultipartOmitsBody(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	gw := newGateway(t, s, func(c *gin.Context) {
		c.Data(http.StatusOK, "image/png", []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 3})
	})
	var form bytes.Buffer
	mp := multipart.NewWriter(&form)
	require.NoError(t, mp.WriteField("model", "gpt-image-1"))
	part, err := mp.CreateFormFile("image", "a.png")
	require.NoError(t, err)
	_, _ = part.Write(bytes.Repeat([]byte{0xff, 0x00, 0x13}, 300))
	require.NoError(t, mp.Close())
	size := form.Len()

	rep := call(t, gw, http.MethodPost, "/v1/images/edits", map[string]string{"Content-Type": mp.FormDataContentType()}, form.Bytes())
	require.Equal(t, http.StatusOK, rep.status)

	d := es.waitDocs(1)[0]
	require.NotContains(t, d.src, "request_body")
	require.NotContains(t, d.src, "response_body")
	require.Equal(t, "multipart", d.str("body_omitted_reason"))
	require.EqualValues(t, size, d.num("request_body_bytes"))
	require.EqualValues(t, 8, d.num("response_body_bytes"))
	require.Equal(t, mp.FormDataContentType(), d.str("request_content_type"))
	require.False(t, d.flag("request_body_truncated"))
	respHeaders, _ := d.src["response_header"].(map[string]any)
	require.Equal(t, "image/png", respHeaders["content-type"])
}

func TestCaptureBinaryBodies(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	binary := bytes.Repeat([]byte{0xff, 0xfe, 0x00, 0x80}, 64)
	gw := newGateway(t, s, func(c *gin.Context) {
		switch c.Request.URL.Path {
		case "/declared":
			c.Data(http.StatusOK, "audio/mpeg", binary)
		case "/encoded":
			c.Header("Content-Encoding", "gzip")
			c.Data(http.StatusOK, "application/json", binary)
		default: // no content type at all: sniffed
			c.Status(http.StatusOK)
			_, _ = c.Writer.Write(binary)
		}
	})
	for _, path := range []string{"/declared", "/encoded", "/sniffed"} {
		// An explicit Accept-Encoding keeps the test client from decoding the reply.
		rep := call(t, gw, http.MethodPost, path, map[string]string{"Content-Type": "application/octet-stream", "Accept-Encoding": "gzip"}, binary)
		require.Equal(t, binary, rep.body, path)
	}
	// An undeclared request body that is not text is dropped as well.
	rep := call(t, gw, http.MethodPost, "/declared", map[string]string{"Content-Type": ""}, binary)
	require.Equal(t, binary, rep.body)

	for _, d := range es.waitDocs(4) {
		require.NotContains(t, d.src, "request_body", d.str("path"))
		require.NotContains(t, d.src, "response_body", d.str("path"))
		require.Equal(t, "binary", d.str("body_omitted_reason"), d.str("path"))
		require.EqualValues(t, len(binary), d.num("request_body_bytes"))
		require.EqualValues(t, len(binary), d.num("response_body_bytes"))
		require.False(t, d.flag("response_body_truncated"))
	}
}

func TestCaptureClientAbortedStream(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	handlerDone := make(chan struct{})
	gw := newGateway(t, s, func(c *gin.Context) {
		defer close(handlerDone)
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		for i := 0; i < 5000; i++ {
			if _, err := c.Writer.WriteString("data: tick\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
			select {
			case <-c.Request.Context().Done():
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(`{"stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := gw.Client().Do(req)
	require.NoError(t, err)
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "data: tick\n", line)
	cancel() // the client walks away mid-stream
	_ = resp.Body.Close()

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not notice the abort")
	}
	d := es.waitDocs(1)[0]
	require.True(t, d.flag("client_aborted"))
	require.True(t, d.flag("stream"))
	require.True(t, strings.HasPrefix(d.str("response_body"), "data: tick\n\n"))
	require.Positive(t, d.num("response_body_bytes"))
}

func TestCaptureSkipsRequestsWithoutAPIKey(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	gw := newGateway(t, s, func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	rep := call(t, gw, http.MethodPost, "/nokey/v1/messages", jsonHeader(), []byte(`{"a":1}`))
	require.Equal(t, http.StatusUnauthorized, rep.status)
	rep = call(t, gw, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"a":2}`))
	require.Equal(t, http.StatusOK, rep.status)

	// Only the authenticated request produces a document.
	docs := es.waitDocs(1)
	require.Equal(t, "/v1/messages", docs[0].str("path"))
	time.Sleep(3 * s.cfg.FlushInterval)
	require.Len(t, es.docs(), 1)
	require.EqualValues(t, 1, s.Stats().Enqueued)
	require.NotContains(t, es.everything(), "nokey")
}

func TestCaptureLeavesWebSocketUpgradesUnwrapped(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	var wrapped atomic.Int32
	gw := newGateway(t, s, func(c *gin.Context) {
		if _, ok := c.Writer.(*teeWriter); ok {
			wrapped.Add(1)
		}
		c.String(http.StatusOK, c.Request.URL.Path)
	})
	rep := call(t, gw, http.MethodGet, "/v1/responses", map[string]string{"Connection": "Upgrade", "Upgrade": "websocket"}, nil)
	require.Equal(t, http.StatusOK, rep.status)
	require.Zero(t, wrapped.Load(), "a WebSocket upgrade must keep the bare writer")

	// A plain request on the same route is wrapped and logged.
	rep = call(t, gw, http.MethodGet, "/v1/models", nil, nil)
	require.Equal(t, http.StatusOK, rep.status)
	require.EqualValues(t, 1, wrapped.Load())
	docs := es.waitDocs(1)
	require.Equal(t, "/v1/models", docs[0].str("path"))
	time.Sleep(3 * s.cfg.FlushInterval)
	require.Len(t, es.docs(), 1)
}

func TestCaptureNeverWritesSecrets(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) {
		c.ES.Username = "elastic"
		c.ES.Password = "CANARY-es-password"
	}})
	gw := newGateway(t, s, func(c *gin.Context) {
		c.Header("Set-Cookie", "sid=CANARY-set-cookie")
		c.Header("X-Upstream-Token", "CANARY-resp-token")
		c.Header("X-Request-Id", "req-visible")
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	rep := call(t, gw, http.MethodPost, "/v1beta/models/gemini:generateContent?key=CANARY-query-key&alt=sse", map[string]string{
		"Content-Type":        "application/json",
		"Authorization":       "Bearer CANARY-authorization",
		"Proxy-Authorization": "Basic CANARY-proxy-auth",
		"X-Api-Key":           "CANARY-x-api-key",
		"X-Goog-Api-Key":      "CANARY-x-goog-api-key",
		"Cookie":              "session=CANARY-cookie",
		"X-My-Token":          "CANARY-custom-token",
		"X-Stainless-Auth":    "CANARY-allowlisted-prefix",
		"X-Custom":            "CANARY-unlisted-header",
		"User-Agent":          "visible-agent",
	}, []byte(`{"contents":[]}`))
	require.Equal(t, http.StatusOK, rep.status)

	d := es.waitDocs(1)[0]
	require.Equal(t, "/v1beta/models/gemini:generateContent", d.str("path"))
	reqHeaders, _ := d.src["request_header"].(map[string]any)
	require.Equal(t, "visible-agent", reqHeaders["user-agent"])
	respHeaders, _ := d.src["response_header"].(map[string]any)
	require.Equal(t, "req-visible", respHeaders["x-request-id"])

	all := es.everything()
	require.NotContains(t, all, "CANARY")
	require.NotContains(t, all, "sk-must-never-be-logged", "the API key value itself")
	require.NotContains(t, strings.ToLower(all), "authorization")
	require.NotContains(t, strings.ToLower(all), "cookie")
	// The Elasticsearch credentials travel in the request header only.
	require.NotEmpty(t, es.bulkCalls()[0].auth)
}

func TestCaptureErrorsSwitch(t *testing.T) {
	handler := func(c *gin.Context) {
		if c.Request.URL.Path == "/fail" {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "slow down"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
	t.Run("on", func(t *testing.T) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{})
		gw := newGateway(t, s, handler)
		require.Equal(t, http.StatusTooManyRequests, call(t, gw, http.MethodPost, "/fail", jsonHeader(), []byte(`{}`)).status)
		d := es.waitDocs(1)[0]
		require.EqualValues(t, http.StatusTooManyRequests, d.num("status_code"))
		require.Equal(t, `{"error":"slow down"}`, d.str("response_body"))
	})
	t.Run("off", func(t *testing.T) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{cfg: func(c *Config) { c.CaptureErrors = false }})
		gw := newGateway(t, s, handler)
		require.Equal(t, http.StatusTooManyRequests, call(t, gw, http.MethodPost, "/fail", jsonHeader(), []byte(`{}`)).status)
		require.Equal(t, http.StatusOK, call(t, gw, http.MethodPost, "/ok", jsonHeader(), []byte(`{}`)).status)
		docs := es.waitDocs(1)
		require.Equal(t, "/ok", docs[0].str("path"))
		time.Sleep(3 * s.cfg.FlushInterval)
		require.Len(t, es.docs(), 1)
	})
}

func TestCaptureBudgetExhausted(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.InflightBudgetBytes = 3000 }})
	big := strings.Repeat("x", 8<<10)
	gw := newGateway(t, s, func(c *gin.Context) {
		if c.Request.URL.Path == "/small" {
			c.String(http.StatusOK, "tiny")
			return
		}
		c.String(http.StatusOK, big)
	})
	rep := call(t, gw, http.MethodPost, "/big", jsonHeader(), []byte(`{"q":1}`))
	require.Equal(t, big, string(rep.body), "the client is served in full")
	d := es.waitDocs(1)[0]
	require.Equal(t, "budget", d.str("body_omitted_reason"))
	require.NotContains(t, d.src, "response_body")
	require.NotContains(t, d.src, "request_body")
	require.EqualValues(t, len(big), d.num("response_body_bytes"))
	require.EqualValues(t, 1, s.Stats().DroppedBudget)

	// The budget was given back: a small request is captured again.
	eventually(t, func() bool { return s.Stats().InflightBytes == 0 }, "budget not released")
	rep = call(t, gw, http.MethodPost, "/small", jsonHeader(), []byte(`{"q":2}`))
	require.Equal(t, "tiny", string(rep.body))
	docs := es.waitDocs(2)
	require.Equal(t, "tiny", docs[1].str("response_body"))
	require.Equal(t, `{"q":2}`, docs[1].str("request_body"))
	require.EqualValues(t, 1, s.Stats().DroppedBudget)
}

func TestCapturePanicReleasesBudget(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	gw := newGateway(t, s, func(c *gin.Context) {
		if c.Request.URL.Path == "/panic" {
			_, _ = c.Writer.WriteString(strings.Repeat("p", 5000))
			panic("boom")
		}
		c.String(http.StatusOK, "fine")
	})
	req, err := http.NewRequest(http.MethodPost, gw.URL+"/panic", strings.NewReader(`{}`))
	require.NoError(t, err)
	resp, err := gw.Client().Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	eventually(t, func() bool { return s.Stats().InflightBytes == 0 }, "a panicking handler leaked budget")
	require.Equal(t, "fine", string(call(t, gw, http.MethodPost, "/ok", jsonHeader(), []byte(`{}`)).body))
	docs := es.waitDocs(1)
	require.Equal(t, "/ok", docs[0].str("path"))
}

func TestTeeUnwrapAndResponseController(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	firstRead := make(chan struct{})
	var flushErr atomic.Value
	var unwrapOK atomic.Bool
	gw := newGateway(t, s, func(c *gin.Context) {
		if u, ok := c.Writer.(interface{ Unwrap() http.ResponseWriter }); ok {
			tee, isTee := c.Writer.(*teeWriter)
			unwrapOK.Store(isTee && u.Unwrap() == http.ResponseWriter(tee.ResponseWriter))
		}
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("data: first\n\n")
		if err := http.NewResponseController(c.Writer).Flush(); err != nil {
			flushErr.Store(err)
		}
		// The first event must reach the client while the handler is running.
		select {
		case <-firstRead:
		case <-time.After(5 * time.Second):
			flushErr.Store(fmt.Errorf("the flushed event never reached the client"))
		}
		_, _ = c.Writer.WriteString("data: second\n\n")
	})
	req, err := http.NewRequest(http.MethodPost, gw.URL+"/v1/messages", strings.NewReader(`{}`))
	require.NoError(t, err)
	resp, err := gw.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	rd := bufio.NewReader(resp.Body)
	line, err := rd.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "data: first\n", line)
	close(firstRead)
	rest, err := io.ReadAll(rd)
	require.NoError(t, err)
	require.Equal(t, "\ndata: second\n\n", string(rest))
	require.Nil(t, flushErr.Load())
	require.True(t, unwrapOK.Load(), "Unwrap must return the wrapped writer")

	d := es.waitDocs(1)[0]
	require.Equal(t, "data: first\n\ndata: second\n\n", d.str("response_body"))
}

// TestCaptureWithCompactKeepaliveSwap runs upstream's compact SSE keepalive on
// top of the tee: it swaps c.Writer for its own wrapper and beats from another
// goroutine straight into the writer it found (the tee).
func TestCaptureWithCompactKeepaliveSwap(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	var restored, committed atomic.Bool
	var adjusted atomic.Int64
	gw := newGateway(t, s, func(c *gin.Context) {
		tee := c.Writer
		service.MarkOpenAICompactClientStream(c)
		stop := service.StartOpenAICompactSSEKeepalive(c, 3*time.Millisecond)
		time.Sleep(40 * time.Millisecond) // the upstream is "thinking": only keepalives flow
		adjusted.Store(int64(service.OpenAICompactKeepaliveAdjustedWrittenSize(c)))
		committed.Store(service.StopOpenAICompactSSEKeepaliveCommitted(c))
		_, _ = c.Writer.WriteString("event: response.completed\ndata: {}\n\n")
		c.Writer.Flush()
		stop()
		restored.Store(c.Writer == tee)
	})
	rep := call(t, gw, http.MethodPost, "/v1/responses/compact", jsonHeader(), []byte(`{"model":"m"}`))
	require.Equal(t, http.StatusOK, rep.status)
	require.True(t, committed.Load(), "the keepalive committed the SSE headers through the tee")
	require.True(t, restored.Load(), "the keepalive hands the tee back")
	require.EqualValues(t, -1, adjusted.Load(), "keepalive bytes still do not count as a semantic response")
	body := string(rep.body)
	require.True(t, strings.HasPrefix(body, ": keepalive\n\n"))
	require.True(t, strings.HasSuffix(body, "event: response.completed\ndata: {}\n\n"))

	d := es.waitDocs(1)[0]
	require.Equal(t, body, d.str("response_body"), "the log holds exactly what the client received")
	require.EqualValues(t, len(body), d.num("response_body_bytes"))
	require.True(t, d.flag("stream"))
}

// TestTeeAfterClose: a goroutine that still holds the writer after the chain
// returned writes straight through and touches no capture state.
func TestTeeAfterClose(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Writer.Header().Set("Content-Type", "text/plain")
	tee := &teeWriter{ResponseWriter: c.Writer, svc: s, limit: 64}
	_, _ = tee.WriteString("before")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = tee.Write([]byte("late"))
		}
	}()
	got := tee.close()
	<-done
	require.True(t, strings.HasPrefix(string(got.head), "before"))
	require.Len(t, rec.Body.String(), len("before")+200*len("late"), "late writes still reach the client")
	require.LessOrEqual(t, got.total, int64(rec.Body.Len()))
	require.Empty(t, tee.close().head, "a second close hands nothing over")
	got.free(s)
	require.Zero(t, s.Stats().InflightBytes)
}

func TestTapRestoresWriter(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	orig := c.Writer
	var inside gin.ResponseWriter
	s.Tap(func(c *gin.Context) { inside = c.Writer })(c)
	require.IsType(t, &teeWriter{}, inside)
	require.True(t, c.Writer == orig, "the tap must put the original writer back")
}

// withGuardVerdict publishes a guard verdict on the request, as the guard
// gateway does once it has decided.
func withGuardVerdict(c *gin.Context, v ctxkey.GuardVerdict) {
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.GuardVerdictKey, v))
}

// A request the guard recorded is logged whatever capture_errors says: a block
// is a 403, and the audit trail must not lose it.
func TestCaptureGuardVerdictForcesDocument(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.CaptureErrors = false }})
	gw := newGateway(t, s, func(c *gin.Context) {
		switch c.Request.URL.Path {
		case "/blocked":
			withGuardVerdict(c, ctxkey.GuardVerdict{SchemaVersion: 3, FinalAction: "block", DataLevel: 4,
				SensitiveContent: true, HitCount: 2, SnapshotVersion: 11, PolicyVersion: 5, ExcerptMode: "strict_redacted"})
			c.JSON(http.StatusForbidden, gin.H{"error": "blocked by guard"})
		case "/allowed":
			// A clean pass is no reason to log a 403.
			withGuardVerdict(c, ctxkey.GuardVerdict{FinalAction: "allow"})
			c.JSON(http.StatusForbidden, gin.H{"error": "plain 403"})
		default:
			c.JSON(http.StatusForbidden, gin.H{"error": "plain 403"})
		}
	})
	for _, path := range []string{"/blocked", "/allowed", "/plain"} {
		require.Equal(t, http.StatusForbidden, call(t, gw, http.MethodPost, path, jsonHeader(), []byte(`{"q":1}`)).status)
	}
	es.waitDocs(1)
	time.Sleep(3 * s.cfg.FlushInterval)
	docs := es.docs()
	require.Len(t, docs, 1, "only the request the guard recorded is logged")
	d := docs[0]
	require.Equal(t, "/blocked", d.str("path"))
	require.EqualValues(t, http.StatusForbidden, d.num("status_code"))
	require.Equal(t, `{"error":"blocked by guard"}`, d.str("response_body"))
	guard, ok := d.src["guard"].(map[string]any)
	require.True(t, ok, "the document carries the guard object")
	require.Equal(t, "block", guard["final_action"])
	require.EqualValues(t, 2, guard["hit_count"])
	require.Equal(t, false, guard["masked"])
	require.EqualValues(t, 3, guard["schema_version"], "the verdict's schema version is kept")
	require.EqualValues(t, 4, guard["data_level"])
	require.Equal(t, true, guard["sensitive_content"])
	require.EqualValues(t, 11, guard["snapshot_version"])
	require.EqualValues(t, 5, guard["policy_version"])
	require.Equal(t, "strict_redacted", guard["excerpt_mode"],
		"the mode is stored: it is what makes masked unambiguous")
}

// Every field of the verdict reaches the guard object; a writer that predates
// schema_version gets 1.
func TestCaptureGuardSummaryMapping(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxkey.GuardVerdictKey, ctxkey.GuardVerdict{
		SchemaVersion: 4, FinalAction: "mask", DataLevel: 3, SensitiveContent: true, AttachmentHit: true,
		Masked: true, ExemptApplied: "allowlist", SnapshotVersion: 12, PolicyVersion: 7, HitCount: 2,
		ExcerptMode: "raw_excerpt",
	})
	require.Equal(t, &GuardSummary{
		SchemaVersion: 4, FinalAction: "mask", DataLevel: 3, SensitiveContent: true, AttachmentHit: true,
		Masked: true, ExemptApplied: "allowlist", SnapshotVersion: 12, PolicyVersion: 7, HitCount: 2,
		ExcerptMode: "raw_excerpt",
	}, captureGuard(ctx))

	old := context.WithValue(context.Background(), ctxkey.GuardVerdictKey, ctxkey.GuardVerdict{FinalAction: "block"})
	require.Equal(t, 1, captureGuard(old).SchemaVersion, "a writer that predates the field")

	require.Nil(t, captureGuard(context.Background()), "no verdict, no guard object")
	require.Nil(t, captureGuard(context.WithValue(context.Background(), ctxkey.GuardVerdictKey, ctxkey.GuardVerdict{})),
		"a verdict without an action is no verdict")
}

// The audit trail keeps the inbound body: the guard gateway publishes it before
// masking the body in place, and the tap stores that, not what the upstream got.
func TestCaptureGuardRawBody(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	const raw = `{"messages":[{"content":"my secret prompt"}]}`
	const masked = `{"messages":[{"content":"[REDACTED]"}]}`
	var handlerSaw atomic.Value
	gw := newGateway(t, s, func(c *gin.Context) {
		if c.Request.URL.Path == "/masked" {
			// What the guard gateway does: publish the inbound body, then mask
			// the body the rest of the chain reads.
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.GuardRawBodyKey, []byte(raw)))
			withGuardVerdict(c, ctxkey.GuardVerdict{FinalAction: "mask", HitCount: 1, Masked: true, ExcerptMode: "masked_context"})
		}
		c.Request.Body = httputil.NewPrereadBody([]byte(masked))
		got, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		handlerSaw.Store(string(got))
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	call(t, gw, http.MethodPost, "/masked", jsonHeader(), []byte(raw))
	require.Equal(t, masked, handlerSaw.Load(), "the chain reads the masked body")
	d := es.waitDocs(1)[0]
	require.Equal(t, raw, d.str("request_body"), "the document keeps the inbound body")
	require.EqualValues(t, len(raw), d.num("request_body_bytes"))
	guard, ok := d.src["guard"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, guard["masked"], "the document says the body was masked")
	require.Equal(t, "mask", guard["final_action"])

	// Without the published body the masked one is what is stored: that is what
	// the raw body is for.
	call(t, gw, http.MethodPost, "/unpublished", jsonHeader(), []byte(raw))
	docs := es.waitDocs(2)
	require.Equal(t, masked, docs[1].str("request_body"))
	require.NotContains(t, docs[1].src, "guard")
}

// strict_redacted promises the audit trail holds no input text at all. A block
// answers 403 without rewriting the body, so the buffered body is still the
// client's original text: the tap must not take it, and the reason says why.
func TestCaptureGuardStrictRedactedStoresNoBody(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.CaptureErrors = false }})
	const raw = `{"messages":[{"content":"my secret prompt"}]}`
	gw := newGateway(t, s, func(c *gin.Context) {
		// What the guard gateway does on a block: publish the verdict, leave the
		// body alone, answer 403.
		withGuardVerdict(c, ctxkey.GuardVerdict{FinalAction: "block", DataLevel: 4, HitCount: 1,
			ExcerptMode: "strict_redacted"})
		c.Request.Body = httputil.NewPrereadBody([]byte(raw))
		c.JSON(http.StatusForbidden, gin.H{"error": "blocked by guard"})
	})

	require.Equal(t, http.StatusForbidden,
		call(t, gw, http.MethodPost, "/blocked", jsonHeader(), []byte(raw)).status)
	d := es.waitDocs(1)[0]
	require.NotContains(t, d.src, "request_body", "strict_redacted stores no input text")
	require.Equal(t, "guard_strict_redacted", d.str("body_omitted_reason"))
	require.EqualValues(t, len(raw), d.num("request_body_bytes"), "the size is metadata, not text")
	guard, ok := d.src["guard"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "strict_redacted", guard["excerpt_mode"])
}

// With Elasticsearch unavailable the document is still lost, but a request the
// guard recorded is counted apart (Stats.DroppedGuard) and named, not silently
// skipped. The circuit is open before the request comes in, so no document is
// built: the tap itself has to count it.
func TestCaptureGuardRowDroppedByCircuitIsObservable(t *testing.T) {
	es := newFakeES(t)
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{logger: logs.logger(), cfg: func(c *Config) { c.CaptureErrors = false }})
	s.openCircuit(time.Minute)
	gw := newGateway(t, s, func(c *gin.Context) {
		withGuardVerdict(c, ctxkey.GuardVerdict{FinalAction: "block", HitCount: 1})
		c.JSON(http.StatusForbidden, gin.H{"error": "blocked"})
	})
	require.Equal(t, http.StatusForbidden, call(t, gw, http.MethodPost, "/blocked", jsonHeader(), []byte(`{"q":1}`)).status)
	st := s.Stats()
	require.EqualValues(t, 1, st.DroppedCircuit)
	require.EqualValues(t, 1, st.DroppedGuard, "the compliance row is counted apart")
	require.Contains(t, logs.String(), "a request the guard recorded was not logged")
	require.Empty(t, es.bulkCalls(), "nothing is sent while the circuit is open")
}
