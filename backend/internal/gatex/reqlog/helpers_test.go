//go:build unit

package reqlog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func init() { gin.SetMode(gin.TestMode) }

const (
	testUserID   int64 = 3
	testAPIKeyID int64 = 7
	testGroupID  int64 = 9
)

// esCall is one request received by the fake Elasticsearch.
type esCall struct {
	method string
	host   string
	path   string
	query  string
	auth   string
	ctype  string
	body   []byte
	at     time.Time
}

// bulkReply decides the answer to the n-th bulk request (0-based). Returning
// false selects the default answer: every item created.
type bulkReply func(n int, w http.ResponseWriter, r *http.Request, body []byte) bool

// fakeES fakes the template endpoint and _bulk.
type fakeES struct {
	t   testing.TB
	srv *httptest.Server

	mu        sync.Mutex
	bulk      []esCall // every bulk request, failed ones included
	accepted  [][]byte // bulk bodies answered by the default reply
	templates []esCall
	onBulk    bulkReply
	onTmpl    func(n int, w http.ResponseWriter, r *http.Request) bool
	search    []esCall
	onSearch  func(w http.ResponseWriter, r *http.Request, body []byte) bool
	other     []esCall // every request the fake has no route for
	onOther   func(w http.ResponseWriter, r *http.Request, body []byte) bool
	// onRaw sees every request before its body is read; true means it was
	// handled (nothing is recorded).
	onRaw func(w http.ResponseWriter, r *http.Request) bool

	release     chan struct{}
	releaseOnce sync.Once
}

func newFakeES(t testing.TB) *fakeES {
	f := &fakeES{t: t, release: make(chan struct{})}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		f.unblock()
		f.srv.Close()
	})
	return f
}

// unblock ends every hanging reply.
func (f *fakeES) unblock() { f.releaseOnce.Do(func() { close(f.release) }) }

func (f *fakeES) setBulk(fn bulkReply) {
	f.mu.Lock()
	f.onBulk = fn
	f.mu.Unlock()
}

func (f *fakeES) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	raw := f.onRaw
	f.mu.Unlock()
	if raw != nil && raw(w, r) {
		return
	}
	body, _ := io.ReadAll(r.Body)
	call := esCall{method: r.Method, host: r.Host, path: r.URL.Path, query: r.URL.RawQuery, auth: r.Header.Get("Authorization"),
		ctype: r.Header.Get("Content-Type"), body: body, at: time.Now()}
	switch {
	case strings.HasPrefix(r.URL.Path, "/_index_template/"):
		f.mu.Lock()
		n := len(f.templates)
		f.templates = append(f.templates, call)
		fn := f.onTmpl
		f.mu.Unlock()
		if fn != nil && fn(n, w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"acknowledged":true}`))
	case r.URL.Path == "/_bulk":
		f.mu.Lock()
		n := len(f.bulk)
		f.bulk = append(f.bulk, call)
		fn := f.onBulk
		f.mu.Unlock()
		if fn != nil && fn(n, w, r, body) {
			return
		}
		f.mu.Lock()
		f.accepted = append(f.accepted, body)
		f.mu.Unlock()
		writeBulkItems(w, make([]int, bytes.Count(body, []byte("\n"))/2))
	case strings.HasSuffix(r.URL.Path, "/_search"):
		f.mu.Lock()
		f.search = append(f.search, call)
		fn := f.onSearch
		f.mu.Unlock()
		if fn != nil && fn(w, r, body) {
			return
		}
		f.serveSearch(w, r, body)
	default:
		f.mu.Lock()
		f.other = append(f.other, call)
		fn := f.onOther
		f.mu.Unlock()
		if fn != nil && fn(w, r, body) {
			return
		}
		http.NotFound(w, r)
	}
}

// serveSearch answers AIStack's body-log lookup (a term on client_request_id
// or request_id, newest first, size 1) from the documents the fake accepted
// through _bulk. Missing indices are ignored, as ignore_unavailable asks.
func (f *fakeES) serveSearch(w http.ResponseWriter, r *http.Request, body []byte) {
	var req struct {
		Query struct {
			Bool struct {
				Should []map[string]map[string]string `json:"should"`
			} `json:"bool"`
		} `json:"query"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	want := map[string]map[string]bool{}
	for _, clause := range req.Query.Bool.Should {
		for field, v := range clause["term"] {
			if want[field] == nil {
				want[field] = map[string]bool{}
			}
			want[field][v] = true
		}
	}
	indices := map[string]bool{}
	for _, idx := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/_search"), ",") {
		indices[idx] = true
	}
	var best *esDoc
	for _, d := range f.docs() {
		d := d
		if !indices[d.index] {
			continue
		}
		if !want["client_request_id"][d.str("client_request_id")] && !want["request_id"][d.str("request_id")] {
			continue
		}
		if best == nil || d.str("@timestamp") > best.str("@timestamp") {
			best = &d
		}
	}
	hits := []map[string]any{}
	if best != nil {
		hits = append(hits, map[string]any{"_index": best.index, "_id": best.id, "_source": best.src})
	}
	searchHits(w, hits...)
}

// searchHits answers a _search with these hits (filter_path keeps only
// _shards.failed and hits.hits._source; an empty list drops hits entirely).
func searchHits(w http.ResponseWriter, hits ...map[string]any) {
	out := map[string]any{"_shards": map[string]any{"failed": 0}}
	if len(hits) > 0 {
		out["hits"] = map[string]any{"hits": hits}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeES) setSearch(fn func(w http.ResponseWriter, r *http.Request, body []byte) bool) {
	f.mu.Lock()
	f.onSearch = fn
	f.mu.Unlock()
}

func (f *fakeES) setRaw(fn func(w http.ResponseWriter, r *http.Request) bool) {
	f.mu.Lock()
	f.onRaw = fn
	f.mu.Unlock()
}

func (f *fakeES) setOther(fn func(w http.ResponseWriter, r *http.Request, body []byte) bool) {
	f.mu.Lock()
	f.onOther = fn
	f.mu.Unlock()
}

func (f *fakeES) searchCalls() []esCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]esCall(nil), f.search...)
}

func (f *fakeES) otherCalls() []esCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]esCall(nil), f.other...)
}

// hang blocks until the fake is unblocked or the caller gives up.
func (f *fakeES) hang(r *http.Request) {
	select {
	case <-f.release:
	case <-r.Context().Done():
	}
}

// writeBulkItems answers a bulk request; status 0 means 201.
func writeBulkItems(w http.ResponseWriter, statuses []int) {
	type item struct {
		Status int            `json:"status"`
		Error  map[string]any `json:"error,omitempty"`
	}
	resp := struct {
		Errors bool              `json:"errors"`
		Items  []map[string]item `json:"items"`
	}{}
	for _, st := range statuses {
		if st == 0 {
			st = http.StatusCreated
		}
		it := item{Status: st}
		if st >= 300 {
			resp.Errors = true
			it.Error = map[string]any{"type": "test_exception", "reason": fmt.Sprintf("status %d", st)}
		}
		resp.Items = append(resp.Items, map[string]item{"index": it})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *fakeES) bulkCalls() []esCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]esCall(nil), f.bulk...)
}

func (f *fakeES) templateCalls() []esCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]esCall(nil), f.templates...)
}

// everything returns every byte the fake received, for secret scans.
func (f *fakeES) everything() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var sb strings.Builder
	for _, c := range f.bulk {
		sb.WriteString(c.path + "?" + c.query + "\n")
		sb.Write(c.body)
	}
	for _, c := range f.templates {
		sb.WriteString(c.path + "?" + c.query + "\n")
		sb.Write(c.body)
	}
	return sb.String()
}

// esDoc is one accepted document.
type esDoc struct {
	index string
	id    string
	src   map[string]any
}

func (d esDoc) str(k string) string {
	v, _ := d.src[k].(string)
	return v
}

func (d esDoc) num(k string) int64 {
	v, _ := d.src[k].(float64)
	return int64(v)
}

func (d esDoc) flag(k string) bool {
	v, _ := d.src[k].(bool)
	return v
}

func parseBulk(t testing.TB, body []byte) []esDoc {
	t.Helper()
	lines := bytes.Split(bytes.TrimRight(body, "\n"), []byte("\n"))
	require.Zero(t, len(lines)%2, "bulk body must hold action/source pairs")
	require.True(t, bytes.HasSuffix(body, []byte("\n")), "bulk body must end with a newline")
	var out []esDoc
	for i := 0; i < len(lines); i += 2 {
		var action struct {
			Index struct {
				Index string `json:"_index"`
				ID    string `json:"_id"`
			} `json:"index"`
		}
		require.NoError(t, json.Unmarshal(lines[i], &action))
		d := esDoc{index: action.Index.Index, id: action.Index.ID}
		require.NoError(t, json.Unmarshal(lines[i+1], &d.src))
		out = append(out, d)
	}
	return out
}

func (f *fakeES) docs() []esDoc {
	f.mu.Lock()
	bodies := append([][]byte(nil), f.accepted...)
	f.mu.Unlock()
	var out []esDoc
	for _, b := range bodies {
		out = append(out, parseBulk(f.t, b)...)
	}
	return out
}

func (f *fakeES) waitDocs(n int) []esDoc {
	f.t.Helper()
	var out []esDoc
	eventually(f.t, func() bool {
		out = f.docs()
		return len(out) >= n
	}, "documents did not reach the fake Elasticsearch")
	require.Len(f.t, out, n)
	return out
}

func eventually(t testing.TB, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal(msg)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// logBuffer collects log output for assertions.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logBuffer) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// testDoc is a queued document holding body bytes of budget.
func testDoc(t testing.TB, s *Service, id, body string) *document {
	t.Helper()
	require.True(t, s.reserve(int64(len(body))))
	now := time.Now()
	return &document{id: id, userID: testUserID, apiKeyID: testAPIKeyID, startedAt: now, completedAt: now,
		method: http.MethodPost, path: "/v1/messages", status: http.StatusOK,
		reqBody: []byte(body), reqBytes: int64(len(body)), cost: int64(len(body))}
}

func (f *fakeES) setTemplate(fn func(n int, w http.ResponseWriter, r *http.Request) bool) {
	f.mu.Lock()
	f.onTmpl = fn
	f.mu.Unlock()
}

type svcOpt struct {
	cfg     func(*Config)
	tun     func(*tuning)
	noStart bool
	logger  *slog.Logger
}

// newService builds a service against the fake with short test timings.
func newService(t testing.TB, f *fakeES, o svcOpt) *Service {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ES.URL = f.srv.URL
	cfg.FlushInterval = 20 * time.Millisecond
	if o.cfg != nil {
		o.cfg(&cfg)
	}
	if o.logger == nil {
		o.logger = discardLogger()
	}
	s, err := New(cfg, o.logger)
	require.NoError(t, err)
	s.tun.httpTimeout = 2 * time.Second
	s.tun.retryBackoff = 5 * time.Millisecond
	s.tun.circuitOpen = 250 * time.Millisecond
	s.tun.templateRetry = 20 * time.Millisecond
	s.tun.templateRetryMx = 40 * time.Millisecond
	s.tun.finalFlush = 500 * time.Millisecond
	if o.tun != nil {
		o.tun(&s.tun)
	}
	if !o.noStart {
		s.Start()
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.Stop(ctx)
		if !o.noStart {
			// Whatever happened to the documents, no budget may leak.
			require.Zero(t, s.Stats().InflightBytes, "in-flight budget leaked")
			require.Zero(t, s.encoded.Load(), "encode budget leaked")
			require.Zero(t, s.answerHeld.Load(), "answer budget leaked")
		}
	})
	return s
}

// testAPIKey is the key the fake auth middleware puts in the context.
func testAPIKey() *service.APIKey {
	g := testGroupID
	return &service.APIKey{ID: testAPIKeyID, UserID: testUserID, GroupID: &g, Key: "sk-must-never-be-logged"}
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

// gatewayEngine builds the part of a gateway chain that matters here, in the
// real order: body limit, [tap(ClientRequestID)], auth, field-conflict check
// (which buffers the body), handler. A nil tap gives the untapped chain. With
// no route templates the handler serves every path.
func gatewayEngine(tap func(gin.HandlerFunc) gin.HandlerFunc, handler gin.HandlerFunc, routes ...string) *gin.Engine {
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
	if len(routes) == 0 {
		r.Any("/*path", handler)
	}
	for _, route := range routes {
		r.Any(route, handler)
	}
	return r
}

func newGateway(t testing.TB, s *Service, handler gin.HandlerFunc, routes ...string) *httptest.Server {
	t.Helper()
	var tap func(gin.HandlerFunc) gin.HandlerFunc
	if s != nil {
		tap = s.Tap
	}
	srv := httptest.NewServer(gatewayEngine(tap, handler, routes...))
	t.Cleanup(srv.Close)
	return srv
}

type reply struct {
	status int
	header http.Header
	body   []byte
}

func call(t testing.TB, srv *httptest.Server, method, path string, header map[string]string, body []byte) reply {
	t.Helper()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	require.NoError(t, err)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return reply{status: resp.StatusCode, header: resp.Header, body: got}
}

func jsonHeader() map[string]string { return map[string]string{"Content-Type": "application/json"} }

// encode writes the two NDJSON lines of d, made to fit maxDocumentBytes: the
// writer's own steps (plan, fit, appendTo) for one document, for the tests.
func (s *Service) encode(d *document) ([]byte, error) {
	p, err := s.plan(d)
	if err == nil {
		err = p.fit()
	}
	if err != nil {
		return nil, err
	}
	return p.appendTo(make([]byte, 0, p.size())), nil
}
