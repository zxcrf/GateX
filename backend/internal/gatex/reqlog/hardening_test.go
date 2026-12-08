//go:build unit

package reqlog

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
)

// TestMetadataIsBoundedAndBudgeted: a client cannot grow a document through
// its path or headers, and what is kept is charged to the budget.
func TestMetadataIsBoundedAndBudgeted(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	gw := newGateway(t, s, func(c *gin.Context) {
		c.Header("X-Request-Id", strings.Repeat("r", 4000))
		c.String(http.StatusOK, "ok")
	})
	header := map[string]string{
		"Content-Type": "application/json; note=" + strings.Repeat("c", 4000),
		"User-Agent":   strings.Repeat("u", 4000),
		"X-Stainless-" + strings.Repeat("n", 100): "name too long",
	}
	for i := 0; i < 40; i++ {
		header[fmt.Sprintf("X-Stainless-H%02d", i)] = strings.Repeat("v", 4000)
	}
	path := "/v1/" + strings.Repeat("p", 60<<10)
	rep := call(t, gw, http.MethodPost, path, header, []byte(`{"q":1}`))
	require.Equal(t, http.StatusOK, rep.status)

	d := es.waitDocs(1)[0]
	require.Len(t, d.str("path"), maxPathBytes)
	require.True(t, strings.HasPrefix(path, d.str("path")))
	require.True(t, d.flag("path_truncated"))
	require.Len(t, d.str("request_content_type"), maxHeaderValueBytes)
	reqHeaders, _ := d.src["request_header"].(map[string]any)
	stainless := 0
	for name, v := range reqHeaders {
		require.LessOrEqual(t, len(name), maxHeaderNameBytes, name)
		require.LessOrEqual(t, len(v.(string)), maxHeaderValueBytes, name)
		if strings.HasPrefix(name, "x-stainless-") {
			stainless++
		}
	}
	require.Equal(t, maxPrefixHeaders, stainless)
	// Deterministic choice: the first in name order.
	require.Contains(t, reqHeaders, "x-stainless-h00")
	require.Contains(t, reqHeaders, "x-stainless-h15")
	require.NotContains(t, reqHeaders, "x-stainless-h16")
	require.Len(t, reqHeaders["user-agent"], maxHeaderValueBytes)
	respHeaders, _ := d.src["response_header"].(map[string]any)
	require.Len(t, respHeaders["x-request-id"], maxHeaderValueBytes)

	// ~220 KB of path and headers came in; the document stays small.
	bulk := es.bulkCalls()
	require.Len(t, bulk, 1)
	require.Less(t, len(bulk[0].body), 12<<10, "document size must be bounded")
	eventually(t, func() bool { return s.Stats().InflightBytes == 0 }, "metadata budget was not returned")
	require.Zero(t, s.Stats().DroppedBudget)
}

func TestMetadataThatDoesNotFitDropsTheDocument(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.InflightBudgetBytes = 100 }})
	gw := newGateway(t, s, func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	rep := call(t, gw, http.MethodPost, "/v1/"+strings.Repeat("p", 4000), jsonHeader(), []byte(`{"q":1}`))
	require.Equal(t, "ok", string(rep.body))

	eventually(t, func() bool { return s.Stats().DroppedBudget == 1 }, "the drop was not counted")
	time.Sleep(3 * s.cfg.FlushInterval)
	st := s.Stats()
	require.EqualValues(t, 1, st.DroppedBudget, "one request, one count")
	require.Zero(t, st.Enqueued)
	require.Zero(t, st.InflightBytes)
	require.Empty(t, es.bulkCalls())
}

func TestMetadataBudgetIsChargedWhileQueued(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	gw := newGateway(t, s, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	path := "/v1/" + strings.Repeat("p", 1500)
	call(t, gw, http.MethodGet, path, map[string]string{"User-Agent": strings.Repeat("u", 200)}, nil)
	eventually(t, func() bool { return s.Stats().Queued == 1 }, "not queued")
	held := s.Stats().InflightBytes
	require.GreaterOrEqual(t, held, int64(len(path)+200), "path and headers count against the budget")
	require.Less(t, held, int64(4<<10))
	s.dropQueued()
	require.Zero(t, s.Stats().InflightBytes)
}

func TestESClientIgnoresEnvironmentProxy(t *testing.T) {
	// A proxy in the environment must not be used: it would see prompts and
	// the Elasticsearch credentials.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	client, err := newHTTPClient(ESConfig{})
	require.NoError(t, err)
	tr, ok := client.Transport.(*http.Transport)
	require.True(t, ok)
	require.Nil(t, tr.Proxy, "no proxy function at all: nothing is read from the environment")

	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	require.Nil(t, s.client.Transport.(*http.Transport).Proxy)
	timedCall(t, okGateway(t, s))
	es.waitDocs(1)
	require.Equal(t, strings.TrimPrefix(es.srv.URL, "http://"), es.bulkCalls()[0].host, "dialled directly")
}

func TestESClientUsesConfiguredProxy(t *testing.T) {
	client, err := newHTTPClient(ESConfig{ProxyURL: "http://proxy.internal:3128"})
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, "https://es.internal:9200/_bulk", nil)
	require.NoError(t, err)
	u, err := client.Transport.(*http.Transport).Proxy(req)
	require.NoError(t, err)
	require.Equal(t, "http://proxy.internal:3128", u.String())

	// End to end: the fake stands in for the proxy; the Elasticsearch host does
	// not exist, so a document can only arrive through the proxy.
	proxy := newFakeES(t)
	s := newService(t, proxy, svcOpt{cfg: func(c *Config) {
		c.ES.URL = "http://es.reqlog.invalid:9200"
		c.ES.ProxyURL = proxy.srv.URL
	}})
	timedCall(t, okGateway(t, s))
	proxy.waitDocs(1)
	require.Equal(t, "es.reqlog.invalid:9200", proxy.bulkCalls()[0].host)
	require.Equal(t, "es.reqlog.invalid:9200", proxy.templateCalls()[0].host)
}

func allItems(status int) bulkReply {
	return func(_ int, w http.ResponseWriter, _ *http.Request, body []byte) bool {
		statuses := make([]int, bytes.Count(body, []byte("\n"))/2)
		for i := range statuses {
			statuses[i] = status
		}
		writeBulkItems(w, statuses)
		return true
	}
}

// TestItemOverloadBacksOffAndOpensCircuit: Elasticsearch accepts the bulk
// request but answers 429 for every item.
func TestItemOverloadBacksOffAndOpensCircuit(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(allItems(http.StatusTooManyRequests))
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{noStart: true, logger: logs.logger(),
		cfg: func(c *Config) { c.FlushInterval = 50 * time.Millisecond },
		tun: func(tn *tuning) {
			tn.retryBackoff = 120 * time.Millisecond
			tn.circuitOpen = 200 * time.Millisecond
		}})
	enqueue3 := func() {
		for _, id := range []string{"a", "b", "c"} {
			s.enqueue(testDoc(t, s, id, "body"))
		}
	}
	enqueue3()
	s.Start()

	eventually(t, func() bool { st := s.Stats(); return st.Rejected == 3 && st.CircuitOpen }, "items were not settled")
	calls := es.bulkCalls()
	require.Len(t, calls, 2, "exactly one item retry")
	require.GreaterOrEqual(t, calls[1].at.Sub(calls[0].at), 110*time.Millisecond, "the retry waits for the backoff")
	require.Len(t, parseBulk(t, calls[1].body), 3)
	st := s.Stats()
	require.True(t, st.CircuitOpen, "most items busy: the circuit opens")
	require.Zero(t, st.Written)
	require.Zero(t, st.FailedBatches)

	// While open nothing is accepted; a second overloaded round logs nothing new.
	s.enqueue(testDoc(t, s, "dropped", "body"))
	require.EqualValues(t, 1, s.Stats().DroppedCircuit)
	eventually(t, func() bool { return !s.Stats().CircuitOpen }, "the circuit never closed")
	enqueue3()
	eventually(t, func() bool { return s.Stats().Rejected == 6 }, "second round was not settled")
	require.Len(t, es.bulkCalls(), 4)
	out := logs.String()
	require.Equal(t, 1, strings.Count(out, "rejected documents"), "the rejection warning is rate limited")
	require.Equal(t, 1, strings.Count(out, "overloaded"), "the overload warning is rate limited")
	require.Zero(t, s.Stats().InflightBytes)
}

// A minority of busy items is retried without opening the circuit.
func TestItemRetryMinorityKeepsCircuitClosed(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(n int, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		switch n {
		case 0:
			writeBulkItems(w, []int{201, 201, 503})
		case 1:
			writeBulkItems(w, []int{503})
		default:
			return false
		}
		return true
	})
	s := newService(t, es, svcOpt{noStart: true, cfg: func(c *Config) { c.FlushInterval = 50 * time.Millisecond }})
	for _, id := range []string{"a", "b", "c"} {
		s.enqueue(testDoc(t, s, id, "body"))
	}
	s.Start()
	eventually(t, func() bool { st := s.Stats(); return st.Written == 2 && st.Rejected == 1 }, "items were not settled")
	require.False(t, s.Stats().CircuitOpen)
	require.Len(t, es.bulkCalls(), 2)
}

func TestManageTemplateOff(t *testing.T) {
	es := newFakeES(t)
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{logger: logs.logger(), cfg: func(c *Config) { c.ES.ManageTemplate = false }})
	timedCall(t, okGateway(t, s))
	es.waitDocs(1)
	require.Empty(t, es.templateCalls(), "GateX must never PUT the template when es.manage_template is off")
	require.Contains(t, logs.String(), "es.manage_template is off")
}

func TestStartupWarnings(t *testing.T) {
	quiet := &logBuffer{}
	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.ES.URL = "https://es.internal:9200"
	_, err := New(cfg, quiet.logger())
	require.NoError(t, err)
	require.Empty(t, quiet.String(), "the defaults warn about nothing")

	loud := &logBuffer{}
	cfg.ES.TLSSkipVerify = true
	cfg.ES.Password = "CANARY-password"
	cfg.InflightBudgetBytes = 1000
	_, err = New(cfg, loud.logger())
	require.NoError(t, err)
	out := loud.String()
	require.Equal(t, 2, strings.Count(out, "level=WARN"))
	require.Contains(t, out, "es.tls_skip_verify is on")
	require.Contains(t, out, "inflight_budget_bytes is smaller")
	require.NotContains(t, out, "CANARY")
}

func TestBatchReleasesOversizedBuffer(t *testing.T) {
	const limit = 1000
	b := &batch{buf: make([]byte, 10, 2*limit), ends: []int{10}}
	b.reset(limit)
	require.Equal(t, 2*limit, cap(b.buf), "a buffer within twice the limit is reused")
	require.Empty(t, b.buf)
	require.Empty(t, b.ends)

	b = &batch{buf: make([]byte, 10, 2*limit+1), ends: []int{10}}
	b.reset(limit)
	require.Nil(t, b.buf, "a buffer grown by one oversized document is released")
	require.Empty(t, b.ends)
}

// TestBodyDeniedRoutes: the Live call setup exchanges SDP, which carries ICE
// credentials; the private-protocol passthrough carries base64 images and audio
// that are only forwarded. Their bodies are never stored.
func TestBodyDeniedRoutes(t *testing.T) {
	servermiddleware.SetGatexFixedPassthroughPaths([]string{"/gc_tele/asr", "/qwen3/v1/embeddings"})
	t.Cleanup(func() { servermiddleware.SetGatexFixedPassthroughPaths(nil) })
	denied := []string{"/v1/live", "/backend-api/codex/realtime/calls", "/gc_tele/asr", "/qwen3/v1/embeddings"}
	for _, route := range denied {
		require.True(t, bodyDeniedRoute(route), route)
	}
	require.True(t, bodyDeniedRoute("/live"))
	for _, route := range []string{"/v1/messages", "/v1/live/:call_id", "/v1/responses", ""} {
		require.False(t, bodyDeniedRoute(route), route)
	}

	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	const answer = "v=0\r\na=ice-ufrag:CANARY-ufrag\r\na=ice-pwd:CANARY-answer-pwd\r\n"
	const offer = "v=0\r\na=ice-pwd:CANARY-offer-pwd\r\n"
	gw := newGateway(t, s, func(c *gin.Context) {
		c.Data(http.StatusCreated, "application/sdp", []byte(answer))
	}, append(denied, "/v1/messages")...)

	for _, route := range denied {
		rep := call(t, gw, http.MethodPost, route, map[string]string{"Content-Type": "application/sdp"}, []byte(offer))
		require.Equal(t, http.StatusCreated, rep.status)
		require.Equal(t, answer, string(rep.body), "the client still gets the answer")
	}
	// JSON on a denied route is not stored either.
	call(t, gw, http.MethodPost, "/v1/live", jsonHeader(), []byte(`{"sdp":"CANARY-json-offer"}`))
	// The same bodies on another route are stored: the rule is the route.
	call(t, gw, http.MethodPost, "/v1/messages", map[string]string{"Content-Type": "text/plain"}, []byte("visible"))

	// One document per denied route, the JSON one on /v1/live, then /v1/messages.
	docs := es.waitDocs(len(denied) + 2)
	messages := docs[len(denied)+1]
	for _, d := range docs[:len(denied)+1] {
		require.Equal(t, "route", d.str("body_omitted_reason"), d.str("path"))
		require.NotContains(t, d.src, "request_body")
		require.NotContains(t, d.src, "response_body")
		require.EqualValues(t, len(answer), d.num("response_body_bytes"))
		require.Positive(t, d.num("request_body_bytes"))
		require.EqualValues(t, http.StatusCreated, d.num("status_code"))
	}
	require.Equal(t, "visible", messages.str("request_body"))
	require.Contains(t, messages.str("response_body"), "CANARY-answer-pwd")
	for _, c := range es.bulkCalls() {
		for _, d := range parseBulk(t, c.body) {
			if d.str("path") != "/v1/messages" {
				require.NotContains(t, fmt.Sprint(d.src), "CANARY")
			}
		}
	}
}

// gatewayChains registers the REAL gateway routes and returns, per route, the
// names of the handlers of its chain. A recorder placed in front of every
// chain reads them and aborts, so no handler or service runs.
func gatewayChains(t *testing.T, tap func(gin.HandlerFunc) gin.HandlerFunc) map[string][]string {
	t.Helper()
	servermiddleware.SetGatexGatewayTap(tap)
	t.Cleanup(func() { servermiddleware.SetGatexGatewayTap(nil) })

	chains := map[string][]string{}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		chains[c.Request.Method+" "+c.FullPath()] = c.HandlerNames()
		c.AbortWithStatus(http.StatusNoContent)
	})
	routes.RegisterGatewayRoutes(r,
		&handler.Handlers{
			Gateway:       &handler.GatewayHandler{},
			OpenAIGateway: &handler.OpenAIGatewayHandler{},
			AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
		},
		servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) { c.Next() }),
		nil, nil, nil, nil, nil,
		&config.Config{Gateway: config.GatewayConfig{MaxBodySize: 1 << 20, TextMaxBodySize: 1 << 20}},
	)
	servermiddleware.SetGatexGatewayTap(nil)

	registered := r.Routes()
	for _, ri := range registered {
		segments := strings.Split(ri.Path, "/")
		for i, seg := range segments {
			if strings.HasPrefix(seg, ":") || strings.HasPrefix(seg, "*") {
				segments[i] = "x"
			}
		}
		w := &discardWriter{h: make(http.Header)}
		req, err := http.NewRequest(ri.Method, strings.Join(segments, "/"), nil)
		require.NoError(t, err)
		r.ServeHTTP(w, req)
	}
	require.Len(t, chains, len(registered), "every registered route must have been reached")
	return chains
}

func countContaining(names []string, sub string) (n, at int) {
	at = -1
	for i, name := range names {
		if strings.Contains(name, sub) {
			n++
			at = i
		}
	}
	return n, at
}

// TestRealGatewayChainsAreTappedExactlyOnce builds the real routes twice.
// Without a tap every chain is upstream's (it holds ClientRequestID itself);
// with a tap the same position holds the tap and nothing else differs.
func TestRealGatewayChainsAreTappedExactlyOnce(t *testing.T) {
	const (
		upstreamName = "middleware.ClientRequestID.func"
		tapName      = "reqlog.(*Service).Tap.func"
	)
	// The only gateway route outside the six chains: it has no ClientRequestID
	// upstream, so there is nothing to tap.
	untapped := map[string]bool{"GET /antigravity/models": true}

	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	off := gatewayChains(t, nil)
	on := gatewayChains(t, s.Tap)
	require.Len(t, on, len(off))
	require.Greater(t, len(off), 100, "the real route table")

	tapped := 0
	for route, upstream := range off {
		withTap, ok := on[route]
		require.True(t, ok, route)
		require.Len(t, withTap, len(upstream), "%s: the tap must not add or remove handlers", route)

		n, _ := countContaining(upstream, tapName)
		require.Zero(t, n, "%s: no tap installed, no tap in the chain", route)
		n, at := countContaining(upstream, upstreamName)
		if untapped[route] {
			require.Zero(t, n, route)
			require.Equal(t, upstream, withTap, route)
			continue
		}
		require.Equal(t, 1, n, "%s: upstream chain holds ClientRequestID once", route)

		n, tapAt := countContaining(withTap, tapName)
		require.Equal(t, 1, n, "%s: tapped exactly once", route)
		require.Equal(t, at, tapAt, "%s: the tap takes the place of ClientRequestID", route)
		n, _ = countContaining(withTap, upstreamName)
		require.Zero(t, n, "%s: ClientRequestID runs inside the tap only", route)
		for i := range upstream {
			if i != at {
				require.Equal(t, upstream[i], withTap[i], "%s: handler %d", route, i)
			}
		}
		tapped++
	}
	require.Equal(t, len(off)-len(untapped), tapped)

	// One representative of each of the six chains.
	for _, route := range []string{
		"POST /v1/messages",
		"POST /v1beta/models/*modelAction",
		"POST /responses",
		"POST /backend-api/codex/responses",
		"POST /antigravity/v1/messages",
		"POST /antigravity/v1beta/models/*modelAction",
	} {
		n, _ := countContaining(on[route], tapName)
		require.Equal(t, 1, n, route)
	}
}
