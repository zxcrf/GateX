//go:build unit

package logmirror

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func init() { gin.SetMode(gin.TestMode) }

const testRawKey = "sk-gatex-test-key-0123456789"

func testAPIKey() *service.APIKey {
	g := int64(9)
	return &service.APIKey{ID: 7, UserID: 3, GroupID: &g, Key: testRawKey, Name: "alice-key", Group: &service.Group{ID: 9, Name: "qwen3-a32b"}}
}

// fakeAuth stands in for apiKeyAuth: paths under /nokey stay unauthenticated.
func fakeAuth(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/nokey") {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "no key"})
		return
	}
	c.Set(string(servermiddleware.ContextKeyAPIKey), testAPIKey())
	c.Next()
}

// gatewayEngine is the part of a gateway chain that matters, in the real
// order: [tap(ClientRequestID)], auth, field-conflict check (buffers the
// body), handler.
func gatewayEngine(tap func(gin.HandlerFunc) gin.HandlerFunc, handler gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	clientRequestID := servermiddleware.ClientRequestID()
	if tap != nil {
		clientRequestID = tap(clientRequestID)
	}
	r.Use(gin.RecoveryWithWriter(io.Discard))
	r.Use(servermiddleware.RequestBodyLimit(8 << 20))
	r.Use(clientRequestID)
	r.Use(fakeAuth)
	r.Use(servermiddleware.RejectConflictingRequestFields())
	r.Any("/*path", handler)
	return r
}

// fakeES collects the documents written to it.
type fakeES struct {
	*capturedBulk
	srv *httptest.Server
}

func newFakeES(t *testing.T) *fakeES {
	c := &capturedBulk{}
	srv := httptest.NewServer(http.HandlerFunc(c.handler))
	t.Cleanup(srv.Close)
	return &fakeES{capturedBulk: c, srv: srv}
}

type esDoc struct {
	index, id string
	doc       map[string]any
}

func (f *fakeES) docs(t *testing.T) []esDoc {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []esDoc
	for _, body := range f.bodies {
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(make([]byte, 1<<20), 64<<20)
		for sc.Scan() {
			var action map[string]map[string]string
			require.NoError(t, json.Unmarshal(sc.Bytes(), &action))
			require.True(t, sc.Scan())
			var doc map[string]any
			require.NoError(t, json.Unmarshal(sc.Bytes(), &doc))
			out = append(out, esDoc{index: action["index"]["_index"], id: action["index"]["_id"], doc: doc})
		}
	}
	return out
}

func (f *fakeES) waitDocs(t *testing.T, n int) []esDoc {
	t.Helper()
	var docs []esDoc
	waitFor(t, func() bool { docs = f.docs(t); return len(docs) >= n })
	require.Len(t, docs, n)
	return docs
}

func onMirror(t *testing.T, es *fakeES, mutate func(*Config)) *Mirror {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Enabled, cfg.URLs = true, []string{es.srv.URL}
	cfg.BatchSize, cfg.FlushInterval = 1, 20*time.Millisecond
	if mutate != nil {
		mutate(&cfg)
	}
	m := newTestMirror(t, cfg, nil, 0)
	t.Cleanup(func() {
		m.Stop(context.Background())
		require.Zero(t, m.inflight.Load(), "in-flight budget leaked")
	})
	return m
}

func do(t *testing.T, srv *httptest.Server, method, path string, header map[string]string, body string) (int, http.Header, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, resp.Header, string(b)
}

func decodeB64(t *testing.T, v any) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(v.(string))
	require.NoError(t, err)
	return string(b)
}

// Off (the default): the tap passes the very same writer through and buffers
// nothing.
func TestTapOffPassesThrough(t *testing.T) {
	m := newTestMirror(t, DefaultConfig(), nil, 0)
	var seen gin.ResponseWriter
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) {
		seen = c.Writer
		c.JSON(200, gin.H{"ok": true})
	}))
	defer srv.Close()
	status, _, body := do(t, srv, "POST", "/v1/chat/completions", nil, `{"model":"m"}`)
	require.Equal(t, 200, status)
	require.JSONEq(t, `{"ok":true}`, body)
	_, isTee := seen.(*teeWriter)
	require.False(t, isTee, "off: the writer is not wrapped")
	require.Zero(t, m.inflight.Load())
}

func TestTapNonStreamDocument(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, func(c *Config) { c.RouteNameTemplate = "ai-route-{group}.internal" })
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) {
		c.Header("Set-Cookie", "session=SECRET")
		c.JSON(200, gin.H{"id": "chatcmpl-9", "choices": []gin.H{{"message": gin.H{"content": "hi\nthere"}}},
			"usage": gin.H{"prompt_tokens": 120, "completion_tokens": 30}})
	}))
	defer srv.Close()

	reqBody := `{"model":"Qwen3-32B","messages":[{"role":"user","content":"你好"}]}`
	status, _, _ := do(t, srv, "POST", "/v1beta/models/x:generateContent?alt=json&key=AIzaSECRET", map[string]string{
		"Authorization": "Bearer " + testRawKey, "X-Api-Key": testRawKey, "Cookie": "c=SECRET", "Content-Type": "application/json",
		"X-Request-Id": "0703a4f3-a859-44d4-a75e-3b50c9a4eccf", "X-Forwarded-Proto": "https",
	}, reqBody)
	require.Equal(t, 200, status)

	d := es.waitDocs(t, 1)[0]
	raw, _ := json.Marshal(d.doc)
	for _, leak := range []string{testRawKey, "SECRET", "AIza"} {
		require.NotContains(t, string(raw), leak, "credentials are stripped by default")
	}
	doc := d.doc
	require.Regexp(t, `^ai_model_log_\d{6}$`, d.index)
	require.Equal(t, d.id, doc["uuid"])
	require.Regexp(t, `^[0-9a-f]{32}-\d{6}$`, d.id)
	require.Equal(t, "POST", doc["method"])
	require.Equal(t, "/v1beta/models/x:generateContent", doc["path"])
	require.Equal(t, "200", doc["responseStatus"])
	require.Equal(t, "120", doc["promptTokens"])
	require.Equal(t, "30", doc["completionTokens"])
	require.Equal(t, "150", doc["totalTokens"])
	require.Equal(t, "chatcmpl-9", doc["modelMessageId"])
	require.Equal(t, `hi\nthere`, doc["responseContext"], "the raw JSON text, like the site")
	require.Equal(t, `[{"role":"user","content":"你好"}]`, doc["requestContext"])
	require.Equal(t, "ai-route-qwen3-a32b.internal", doc["routeName"])
	require.Equal(t, MaskAPIKey(testRawKey), doc["apiKey"])
	require.Equal(t, false, doc["stream"])
	require.Equal(t, reqBody, decodeB64(t, doc["requestBody"]))
	rb := doc["responseBody"].([]any)
	require.Len(t, rb, 1)
	require.Contains(t, decodeB64(t, rb[0]), `"chatcmpl-9"`)

	h := doc["requestHeader"].(map[string]any)
	require.Equal(t, "[redacted]", h["authorization"])
	require.Equal(t, "[redacted]", h["x-api-key"])
	require.Equal(t, "[redacted]", h["cookie"])
	require.Equal(t, "/v1beta/models/x:generateContent?alt=json&key=[redacted]", h[":path"])
	require.Equal(t, "https", h[":scheme"])
	require.Equal(t, "Qwen3-32B", h["x-higress-llm-model"], "the requested model from the body")
	require.Equal(t, "alice-key", h["x-mse-consumer"])
	require.Equal(t, "127.0.0.1", h["x-forwarded-for"])
	require.Equal(t, strings.TrimPrefix(srv.URL, "http://"), h[":authority"])
	require.NotEmpty(t, h["x-request-id"])

	rh := doc["responseHeader"].(map[string]any)
	require.Equal(t, "200", rh[":status"])
	require.Contains(t, rh["content-type"], "application/json")
	require.Equal(t, "[redacted]", rh["set-cookie"])
	require.NotEmpty(t, rh["req-arrive-time"])
	require.NotEmpty(t, rh["req-cost-time"])
	require.NotContains(t, rh, "x-envoy-upstream-service-time", "not known in GateX")
}

// A stream longer than the response cap: the usage of the final event comes
// from the tail; the stored body is the head.
func TestTapStreamTruncatedUsage(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, func(c *Config) { c.MaxResponseBytes = 512 })
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(200)
		w := c.Writer
		_, _ = io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":11,\"cache_read_input_tokens\":200,\"output_tokens\":1}}}\n\n")
		w.Flush()
		for i := 0; i < 200; i++ {
			_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"abc\"}}\n\n")
		}
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":600}}\n\n")
		w.Flush()
	}))
	defer srv.Close()
	status, _, _ := do(t, srv, "POST", "/v1/messages", map[string]string{"Content-Type": "application/json"}, `{"model":"claude","stream":true}`)
	require.Equal(t, 200, status)

	doc := es.waitDocs(t, 1)[0].doc
	require.Equal(t, true, doc["stream"])
	require.Equal(t, "211", doc["promptTokens"])
	require.Equal(t, "600", doc["completionTokens"])
	require.Equal(t, "", doc["modelMessageId"], "streams carry no response id, like the site")
	var head strings.Builder
	for _, chunk := range doc["responseBody"].([]any) {
		head.WriteString(decodeB64(t, chunk))
	}
	require.Len(t, head.String(), 512, "the stored body is the head")
	require.GreaterOrEqual(t, doc["tokenDelay"].(float64), float64(0))
	require.Equal(t, doc["duration"], doc["tokenDelay"], "first write: duration and tokenDelay")
}

// A request refused by auth: the site's unrouted shape.
func TestTapUnauthenticated(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, nil)
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) { c.String(200, "never") }))
	defer srv.Close()
	status, _, _ := do(t, srv, "GET", "/nokey/v1/models", map[string]string{"Authorization": "Bearer sk-unknown-12345678"}, "")
	require.Equal(t, 401, status)
	doc := es.waitDocs(t, 1)[0].doc
	require.Equal(t, "401", doc["responseStatus"])
	require.Equal(t, "-", doc["routeName"])
	require.Equal(t, "", doc["apiKey"])
	require.Equal(t, "", doc["promptTokens"])
	require.Nil(t, doc["requestBody"])
	require.Equal(t, map[string]any{":status": "401"}, doc["responseHeader"])
	require.NotContains(t, mustJSON(t, doc), "sk-unknown")
}

// raw_credentials (deployment only): the key and the auth headers in clear.
func TestTapRawCredentials(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, func(c *Config) { c.RawCredentials = true })
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) { c.JSON(200, gin.H{"id": "x"}) }))
	defer srv.Close()
	do(t, srv, "POST", "/v1/chat/completions?key=AIzaRAW", map[string]string{"Authorization": "Bearer " + testRawKey}, `{"model":"m"}`)
	do(t, srv, "GET", "/nokey/v1/models", map[string]string{"X-Api-Key": "sk-refused-key"}, "")
	docs := es.waitDocs(t, 2)
	byStatus := map[string]map[string]any{}
	for _, d := range docs {
		byStatus[d.doc["responseStatus"].(string)] = d.doc
	}
	ok := byStatus["200"]
	require.Equal(t, testRawKey, ok["apiKey"])
	require.Equal(t, "skgatextestkey0123456789", ok["apiKeySearch"])
	h := ok["requestHeader"].(map[string]any)
	require.Equal(t, "Bearer "+testRawKey, h["authorization"])
	require.Equal(t, "/v1/chat/completions?key=AIzaRAW", h[":path"])
	require.Equal(t, "sk-refused-key", byStatus["401"]["apiKey"], "the site records the key a refused request carried")
}

// The client left before anything was written: only the request side.
func TestTapClientGoneBeforeAnswer(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The client goes away while the handler waits for the upstream.
	engine := gatewayEngine(m.Tap, func(c *gin.Context) { cancel() })
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[]}`)).WithContext(ctx)
	engine.ServeHTTP(httptest.NewRecorder(), req)
	doc := es.waitDocs(t, 1)[0].doc
	require.Equal(t, "", doc["responseStatus"])
	require.Equal(t, "", doc["promptTokens"])
	require.Equal(t, map[string]any{}, doc["responseHeader"])
	require.Equal(t, "[]", doc["requestContext"])
}

// Over the in-flight budget: the document is dropped and counted, the answer
// is untouched and no budget leaks.
func TestTapBudgetDrop(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, func(c *Config) { c.InflightBudgetBytes = 2048 })
	big := strings.Repeat("x", 10000)
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) { c.String(200, big) }))
	defer srv.Close()
	status, _, body := do(t, srv, "POST", "/v1/chat/completions", nil, `{"model":"m"}`)
	require.Equal(t, 200, status)
	require.Equal(t, big, body)
	v, _ := m.View(context.Background())
	require.EqualValues(t, 1, v.Status.Dropped)
	time.Sleep(60 * time.Millisecond)
	require.Empty(t, es.docs(t))
}

// Both taps installed (the mirror around the request log): the answer, its
// streaming and the request log's document are what they are without them.
func TestBothTapsLeaveTheAnswerAlone(t *testing.T) {
	es := newFakeES(t)
	m := onMirror(t, es, nil)
	rlES := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = w.Write([]byte(`{"acknowledged":true,"errors":false,"items":[]}`))
	}))
	defer rlES.Close()
	rcfg := reqlog.DefaultConfig()
	rcfg.Enabled, rcfg.ES.URL = true, rlES.URL
	rl, err := reqlog.New(rcfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	rl.Start()
	defer rl.Stop(context.Background())

	release := make(chan struct{})
	handler := func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(200)
		_, _ = io.WriteString(c.Writer, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n")
		c.Writer.Flush()
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
		_, _ = io.WriteString(c.Writer, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
	}
	both := func(inner gin.HandlerFunc) gin.HandlerFunc { return m.Tap(rl.Tap(inner)) }
	for name, tap := range map[string]func(gin.HandlerFunc) gin.HandlerFunc{"none": nil, "both": both} {
		release = make(chan struct{})
		srv := httptest.NewServer(gatewayEngine(tap, handler))
		resp, err := srv.Client().Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m","stream":true}`))
		require.NoError(t, err, name)
		rd := bufio.NewReader(resp.Body)
		// The first event arrives while the handler still holds the stream.
		line, err := rd.ReadString('\n')
		require.NoError(t, err, name)
		require.Equal(t, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n", line, name)
		close(release)
		rest, err := io.ReadAll(rd)
		require.NoError(t, err, name)
		require.Equal(t, "\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n", string(rest), name)
		require.Equal(t, "text/event-stream", resp.Header.Get("Content-Type"), name)
		_ = resp.Body.Close()
		srv.Close()
	}
	doc := es.waitDocs(t, 1)[0].doc
	require.Equal(t, "2", doc["promptTokens"])
	require.Equal(t, "1", doc["completionTokens"])
	require.Equal(t, "a", doc["responseContext"])
	waitFor(t, func() bool { return rl.Stats().Written == 1 })
}

// The mirror is switched off while a request runs: nothing is written and no
// budget leaks.
func TestTapSwitchedOffMidRequest(t *testing.T) {
	es := newFakeES(t)
	store := &memoryStore{}
	cfg := DefaultConfig()
	cfg.BatchSize, cfg.FlushInterval = 1, 20*time.Millisecond
	m := newTestMirror(t, cfg, store, 0)
	_, err := m.Update(context.Background(), runtimeFor(es.srv.URL))
	require.NoError(t, err)
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) {
		_, _ = m.Update(context.Background(), Runtime{IndexPrefix: "ai_model_log_", Timezone: "Asia/Shanghai"})
		c.String(200, "ok")
	}))
	defer srv.Close()
	status, _, _ := do(t, srv, "POST", "/v1/chat/completions", nil, `{"model":"m"}`)
	require.Equal(t, 200, status)
	require.False(t, m.Active())
	require.Zero(t, m.inflight.Load())
}

func TestRedactQuery(t *testing.T) {
	require.Equal(t, "/p?alt=sse&key=[redacted]", redactQuery("/p?alt=sse&key=AIza"))
	require.Equal(t, "/p?API_KEY=[redacted]&x=1", redactQuery("/p?API_KEY=s&x=1"))
	require.Equal(t, "/p?keyword=a", redactQuery("/p?keyword=a"))
	require.Equal(t, "/p?%6Bey=[redacted]&%4B%45Y=[redacted]", redactQuery("/p?%6Bey=AIza&%4B%45Y=AIzb"), "names are compared decoded")
	require.Equal(t, "/p?%zz=1", redactQuery("/p?%zz=1"))
	require.Equal(t, "/p", redactQuery("/p"))
}

func TestMaskAPIKey(t *testing.T) {
	require.Equal(t, "", MaskAPIKey(" "))
	require.Regexp(t, `^sha256:[0-9a-f]{12}$`, MaskAPIKey("short"))
	require.Regexp(t, `^sk-g\.\.\.6789:sha256:[0-9a-f]{12}$`, MaskAPIKey(testRawKey))
}

func TestRequestedModelPrefersGatewayContext(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	require.Equal(t, "", contextModel(c))
	require.Equal(t, "body-model", bodyModel([]byte(`{"model":"body-model"}`), false))
	require.Equal(t, "", bodyModel([]byte(`{"model":"body-model"`), true), "a cut body is not parsed")
	c.Set(ginKeyModel, "ops-model")
	require.Equal(t, "ops-model", contextModel(c))
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestedPublicModel, "public"))
	require.Equal(t, "public", contextModel(c))

	// The body is only read in the writer, when the gateway resolved nothing.
	e := &Entry{RequestBody: []byte(`{"model":"body-model"}`), pending: &pendingScan{}}
	e.derive()
	require.Equal(t, "body-model", e.RequestedModel)
	e = &Entry{RequestedModel: "public", RequestBody: []byte(`{"model":"body-model"}`), pending: &pendingScan{}}
	e.derive()
	require.Equal(t, "public", e.RequestedModel)
}

// The capture hands the scans to the writer: the entry leaves the request
// path with its usage and response id still to be derived.
func TestFinishDefersScans(t *testing.T) {
	m := newTestMirror(t, DefaultConfig(), nil, 0)
	// A writer whose goroutine does not run: what the capture queued stays
	// as it left the request path.
	w := &esWriter{queue: make(chan queued, 4), stats: &m.stats, release: m.release, log: slog.Default()}
	m.current.Store(w)
	defer m.current.Store(nil)
	var queuedEntry *Entry
	srv := httptest.NewServer(gatewayEngine(m.Tap, func(c *gin.Context) {
		c.JSON(200, gin.H{"id": "chatcmpl-x", "usage": gin.H{"prompt_tokens": 5, "completion_tokens": 1}})
	}))
	defer srv.Close()
	do(t, srv, "POST", "/v1/chat/completions", nil, `{"model":"m"}`)
	select {
	case q := <-w.queue:
		queuedEntry = q.entry
		m.release(q.cost)
	case <-time.After(2 * time.Second):
		t.Fatal("nothing queued")
	}
	require.NotNil(t, queuedEntry.pending, "scans are left to the writer")
	require.Zero(t, queuedEntry.InputTokens)
	require.Empty(t, queuedEntry.ResponseID)
	queuedEntry.derive()
	require.Equal(t, 5, queuedEntry.InputTokens)
	require.Equal(t, "chatcmpl-x", queuedEntry.ResponseID)
	require.Equal(t, "m", queuedEntry.RequestedModel)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}
