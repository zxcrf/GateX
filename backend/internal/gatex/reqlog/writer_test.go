//go:build unit

package reqlog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const okBody = `{"ok":true}`

func okHandler(c *gin.Context) { c.Data(http.StatusOK, "application/json", []byte(okBody)) }

// timedCall is one gateway request that must be answered unchanged and well
// before Elasticsearch could have answered.
func timedCall(t *testing.T, gw func() reply) reply {
	t.Helper()
	start := time.Now()
	rep := gw()
	require.Less(t, time.Since(start), time.Second, "the gateway waited for Elasticsearch")
	require.Equal(t, http.StatusOK, rep.status)
	require.Equal(t, okBody, string(rep.body))
	return rep
}

func okGateway(t *testing.T, s *Service) func() reply {
	gw := newGateway(t, s, okHandler)
	return func() reply { return call(t, gw, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"q":1}`)) }
}

func TestWriterHangingESOpensAndClosesCircuit(t *testing.T) {
	es := newFakeES(t)
	var hanging atomic.Bool
	hanging.Store(true)
	es.setBulk(func(_ int, w http.ResponseWriter, r *http.Request, _ []byte) bool {
		if !hanging.Load() {
			return false
		}
		es.hang(r)
		w.WriteHeader(http.StatusGatewayTimeout)
		return true
	})
	s := newService(t, es, svcOpt{tun: func(tn *tuning) {
		tn.httpTimeout = 150 * time.Millisecond
		tn.maxRetries = 3
		tn.retryBackoff = 2 * time.Second // would be visible if a timeout were retried
		tn.circuitOpen = 400 * time.Millisecond
	}})
	gwSrv := newGateway(t, s, okHandler)
	gw := func() reply { return call(t, gwSrv, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"q":1}`)) }

	sent := time.Now()
	timedCall(t, gw)
	eventually(t, func() bool { return s.Stats().FailedBatches == 1 }, "the hanging batch was never given up")
	require.Less(t, time.Since(sent), time.Second, "the circuit must open after the first timeout")
	require.Len(t, es.bulkCalls(), 1, "a timeout is not retried")
	st := s.Stats()
	require.True(t, st.CircuitOpen)
	require.EqualValues(t, 1, st.Enqueued)
	require.Zero(t, st.Written)

	// Open circuit: requests are served, nothing is buffered or queued. Only a
	// request that would have produced a document counts as a drop.
	require.Equal(t, http.StatusUnauthorized, call(t, gwSrv, http.MethodPost, "/nokey/v1/messages", jsonHeader(), []byte(`{}`)).status)
	require.Zero(t, s.Stats().DroppedCircuit, "an unauthenticated request is not a dropped document")
	timedCall(t, gw)
	st = s.Stats()
	require.EqualValues(t, 1, st.DroppedCircuit)
	require.EqualValues(t, 1, st.Enqueued)
	require.Zero(t, st.InflightBytes)
	require.Len(t, es.bulkCalls(), 1)

	// Elasticsearch recovers; the circuit closes by itself.
	hanging.Store(false)
	eventually(t, func() bool { return !s.Stats().CircuitOpen }, "the circuit never closed")
	timedCall(t, gw)
	es.waitDocs(1)
	eventually(t, func() bool { return s.Stats().Written == 1 }, "written counter")
	require.EqualValues(t, 1, s.Stats().FailedBatches)
}

func TestWriter503RetriesThenDrops(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(_ int, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		http.Error(w, `{"error":"unavailable"}`, http.StatusServiceUnavailable)
		return true
	})
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{
		logger: logs.logger(),
		cfg: func(c *Config) {
			c.ES.APIKey = "CANARY-es-api-key"
			c.ES.Password = "CANARY-es-password"
		},
		tun: func(tn *tuning) {
			tn.maxRetries = 3
			tn.circuitOpen = time.Minute
		},
	})
	gw := newGateway(t, s, okHandler)
	start := time.Now()
	rep := call(t, gw, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"prompt":"CANARY-request-body"}`))
	require.Less(t, time.Since(start), time.Second)
	require.Equal(t, http.StatusOK, rep.status)
	require.Equal(t, okBody, string(rep.body))

	eventually(t, func() bool { return s.Stats().FailedBatches == 1 }, "the batch was never given up")
	calls := es.bulkCalls()
	require.Len(t, calls, 4, "one attempt and three retries")
	for _, c := range calls[1:] {
		require.Equal(t, string(calls[0].body), string(c.body), "a retry resends the same batch")
	}
	st := s.Stats()
	require.EqualValues(t, 1, st.Enqueued)
	require.Zero(t, st.Written)
	require.Zero(t, st.Rejected)
	require.True(t, st.CircuitOpen)
	require.Zero(t, st.InflightBytes)

	// The failure is logged without bodies or credentials.
	out := logs.String()
	require.Contains(t, out, "bulk request failed")
	require.Contains(t, out, "status=503")
	require.NotContains(t, out, "CANARY")
}

func TestWriter429HonoursRetryAfter(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(n int, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		if n > 0 {
			return false
		}
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	})
	s := newService(t, es, svcOpt{tun: func(tn *tuning) {
		tn.retryBackoff = time.Millisecond
		tn.maxRetryAfter = 150 * time.Millisecond // the cap wins over the 30s asked for
	}})
	timedCall(t, okGateway(t, s))

	es.waitDocs(1)
	eventually(t, func() bool { return s.Stats().Written == 1 }, "written counter")
	calls := es.bulkCalls()
	require.Len(t, calls, 2)
	gap := calls[1].at.Sub(calls[0].at)
	require.GreaterOrEqual(t, gap, 140*time.Millisecond, "Retry-After must be honoured (up to the cap), not the 1ms backoff")
	require.Less(t, gap, 5*time.Second)
	st := s.Stats()
	require.Zero(t, st.FailedBatches)
	require.Zero(t, st.Rejected)
	require.False(t, st.CircuitOpen)
}

func TestParseRetryAfter(t *testing.T) {
	require.Equal(t, 7*time.Second, parseRetryAfter(" 7 "))
	require.Zero(t, parseRetryAfter(""))
	require.Zero(t, parseRetryAfter("-3"))
	require.Zero(t, parseRetryAfter("soon"))
	d := parseRetryAfter(time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat))
	require.InDelta(t, 90, d.Seconds(), 3)
}

func TestWriterPartialItemFailures(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(n int, w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		switch n {
		case 0:
			writeBulkItems(w, []int{201, 429, 400, 503})
		case 1:
			writeBulkItems(w, []int{201, 503})
		default:
			return false
		}
		return true
	})
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{noStart: true, logger: logs.logger(),
		cfg: func(c *Config) { c.FlushInterval = 300 * time.Millisecond }})
	for _, id := range []string{"a", "b", "c", "d"} {
		s.enqueue(testDoc(t, s, id, `{"secret-ish body":"CANARY-`+id+`"}`))
	}
	s.Start()

	eventually(t, func() bool { st := s.Stats(); return st.Written+st.Rejected == 4 }, "items were not settled")
	st := s.Stats()
	require.EqualValues(t, 2, st.Written, "a at once, b on its retry")
	require.EqualValues(t, 2, st.Rejected, "c (400) and d (503 twice)")
	require.Zero(t, st.FailedBatches)
	require.False(t, st.CircuitOpen)
	require.Zero(t, st.InflightBytes)

	calls := es.bulkCalls()
	require.Len(t, calls, 2, "429/5xx items are retried exactly once")
	first, second := parseBulk(t, calls[0].body), parseBulk(t, calls[1].body)
	require.Len(t, first, 4)
	require.Len(t, second, 2)
	require.Equal(t, []string{"b", "d"}, []string{second[0].id, second[1].id})
	require.Equal(t, first[1].src, second[0].src)

	out := logs.String()
	require.Contains(t, out, "rejected documents")
	require.Contains(t, out, "test_exception")
	require.NotContains(t, out, "CANARY")
}

func TestQueueFullDropsWithoutBlocking(t *testing.T) {
	es := newFakeES(t)
	logs := &logBuffer{}
	s := newService(t, es, svcOpt{noStart: true, logger: logs.logger(), cfg: func(c *Config) { c.QueueSize = 2 }})
	var docs []*document
	for i := 0; i < 5; i++ {
		docs = append(docs, testDoc(t, s, "x", "body"))
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, d := range docs {
			s.enqueue(d)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("enqueue blocked on a full queue")
	}
	st := s.Stats()
	require.EqualValues(t, 2, st.Enqueued)
	require.EqualValues(t, 3, st.DroppedFull)
	require.Equal(t, 2, st.Queued)
	require.EqualValues(t, 2*len("body"), st.InflightBytes, "dropped documents give their budget back")

	// Through the tap: the request is served although nothing can be queued.
	timedCall(t, okGateway(t, s))
	eventually(t, func() bool { return s.Stats().DroppedFull == 4 }, "the drop was not counted")
	require.Equal(t, 1, strings.Count(logs.String(), "queue full"), "the warning is rate limited")
	require.Empty(t, es.bulkCalls())
}

func TestStopFlushesQueuedDocuments(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.FlushInterval = time.Hour }})
	gw := okGateway(t, s)
	for i := 0; i < 3; i++ {
		timedCall(t, gw)
	}
	eventually(t, func() bool { return s.Stats().Enqueued == 3 }, "documents were not queued")
	require.Empty(t, es.bulkCalls(), "nothing is sent before the flush interval")

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.Stop(ctx)
	require.Less(t, time.Since(start), 2*time.Second)
	require.Len(t, es.docs(), 3)
	st := s.Stats()
	require.EqualValues(t, 3, st.Written)
	require.Zero(t, st.InflightBytes)

	// Stopped: requests pass through untouched and nothing is queued.
	timedCall(t, gw)
	require.EqualValues(t, 3, s.Stats().Enqueued)
	s.Stop(ctx) // idempotent
}

func TestStopReturnsWhenESHangs(t *testing.T) {
	es := newFakeES(t)
	es.setBulk(func(_ int, w http.ResponseWriter, r *http.Request, _ []byte) bool {
		es.hang(r)
		w.WriteHeader(http.StatusGatewayTimeout)
		return true
	})
	s := newService(t, es, svcOpt{
		cfg: func(c *Config) { c.FlushInterval = time.Hour },
		tun: func(tn *tuning) {
			tn.httpTimeout = 30 * time.Second
			tn.finalFlush = 250 * time.Millisecond
		},
	})
	for _, id := range []string{"a", "b"} {
		s.enqueue(testDoc(t, s, id, "body"))
	}
	eventually(t, func() bool { return s.Stats().Queued == 0 }, "the writer did not take the documents")

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.Stop(ctx)
	elapsed := time.Since(start)
	require.GreaterOrEqual(t, elapsed, 200*time.Millisecond, "the final flush gets its bound")
	require.Less(t, elapsed, 3*time.Second, "Stop must not wait for a hanging Elasticsearch")
	st := s.Stats()
	require.EqualValues(t, 1, st.FailedBatches)
	require.Zero(t, st.Written)
	require.Zero(t, st.InflightBytes)
}

func TestStopReturnsWhileTemplateHangs(t *testing.T) {
	es := newFakeES(t)
	es.setTemplate(func(_ int, w http.ResponseWriter, r *http.Request) bool {
		es.hang(r)
		w.WriteHeader(http.StatusGatewayTimeout)
		return true
	})
	s := newService(t, es, svcOpt{tun: func(tn *tuning) {
		tn.httpTimeout = 30 * time.Second
		tn.finalFlush = 200 * time.Millisecond
	}})
	eventually(t, func() bool { return len(es.templateCalls()) == 1 }, "no template request")
	s.enqueue(testDoc(t, s, "a", "body"))

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.Stop(ctx)
	require.Less(t, time.Since(start), 3*time.Second)
	require.Empty(t, es.bulkCalls(), "nothing may be written before the template exists")
	require.Zero(t, s.Stats().InflightBytes)
}

func TestIndexTemplate(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) { c.IndexPattern = "acme-reqlog-{yyyy.mm}" }})
	timedCall(t, okGateway(t, s))
	d := es.waitDocs(1)[0]
	require.Regexp(t, `^acme-reqlog-\d{4}\.\d{2}$`, d.index)

	tmpl := es.templateCalls()
	require.Len(t, tmpl, 1)
	require.Equal(t, http.MethodPut, tmpl[0].method)
	// A name of GateX's own: a template another pipeline keeps is never overwritten.
	require.Equal(t, "/_index_template/gatex-acme-reqlog", tmpl[0].path)
	require.True(t, tmpl[0].at.Before(es.bulkCalls()[0].at), "the template comes before any document")

	var body struct {
		IndexPatterns []string `json:"index_patterns"`
		Template      struct {
			Mappings struct {
				Dynamic    any                       `json:"dynamic"`
				Properties map[string]map[string]any `json:"properties"`
			} `json:"mappings"`
		} `json:"template"`
	}
	require.NoError(t, json.Unmarshal(tmpl[0].body, &body))
	require.Equal(t, []string{"acme-reqlog-*"}, body.IndexPatterns)
	require.Equal(t, false, body.Template.Mappings.Dynamic)
	props := body.Template.Mappings.Properties
	for _, k := range []string{"client_request_id", "request_id", "model", "requested_model", "upstream_model", "platform"} {
		require.Equal(t, "keyword", props[k]["type"], k)
	}
	for _, k := range []string{"user_id", "api_key_id", "group_id", "account_id", "duration_ms", "request_body_bytes", "response_body_bytes"} {
		require.Equal(t, "long", props[k]["type"], k)
	}
	for _, k := range []string{"@timestamp", "created_at", "started_at"} {
		require.Equal(t, "date", props[k]["type"], k)
	}
	for _, k := range []string{"request_header", "response_header"} {
		require.Equal(t, false, props[k]["enabled"], k)
	}
	for _, k := range []string{"request_body", "response_body", "response_body_tail"} {
		require.Equal(t, "text", props[k]["type"], k)
		require.Equal(t, false, props[k]["index"], k)
	}
	// Every field of a document is mapped.
	for k := range d.src {
		require.Contains(t, props, k)
	}
	// Without es.number_of_replicas no setting is sent: Elasticsearch decides.
	var raw struct {
		Template map[string]json.RawMessage `json:"template"`
	}
	require.NoError(t, json.Unmarshal(tmpl[0].body, &raw))
	require.NotContains(t, raw.Template, "settings")
	require.NotContains(t, string(tmpl[0].body), "number_of_replicas")
}

// es.number_of_replicas goes into the template's settings, and only that.
func TestIndexTemplateReplicas(t *testing.T) {
	for _, n := range []int{0, 2} {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{cfg: func(c *Config) { c.ES.NumberOfReplicas = &n }})
		timedCall(t, okGateway(t, s))
		es.waitDocs(1)
		tmpl := es.templateCalls()
		require.Len(t, tmpl, 1)
		var body struct {
			Template struct {
				Settings map[string]any `json:"settings"`
				Mappings struct {
					Dynamic    any            `json:"dynamic"`
					Properties map[string]any `json:"properties"`
				} `json:"mappings"`
			} `json:"template"`
		}
		require.NoError(t, json.Unmarshal(tmpl[0].body, &body))
		require.Equal(t, map[string]any{"index": map[string]any{"number_of_replicas": float64(n)}}, body.Template.Settings)
		require.Equal(t, false, body.Template.Mappings.Dynamic, "the mapping is unchanged")
		require.Contains(t, body.Template.Mappings.Properties, "request_body")
	}
	// The pure builder: nil sends nothing, and the two bodies differ only by the settings.
	zero := 0
	without, with := templateBody("p", nil), templateBody("p", &zero)
	require.NotContains(t, without["template"], "settings")
	delete(with["template"].(map[string]any), "settings")
	require.Equal(t, without, with)
}

func TestTemplateFailureDropsUntilItSucceeds(t *testing.T) {
	es := newFakeES(t)
	var failing atomic.Bool
	failing.Store(true)
	es.setTemplate(func(_ int, w http.ResponseWriter, _ *http.Request) bool {
		if !failing.Load() {
			return false
		}
		http.Error(w, "nope", http.StatusInternalServerError)
		return true
	})
	s := newService(t, es, svcOpt{tun: func(tn *tuning) {
		tn.templateRetry = 300 * time.Millisecond
		tn.templateRetryMx = 300 * time.Millisecond
	}})
	gw := okGateway(t, s)
	eventually(t, func() bool { return len(es.templateCalls()) >= 1 && s.Stats().CircuitOpen }, "template failure did not pause capture")

	timedCall(t, gw)
	st := s.Stats()
	require.EqualValues(t, 1, st.DroppedCircuit)
	require.Zero(t, st.Enqueued)
	require.Empty(t, es.bulkCalls())

	// The PUT is retried in the background; once it succeeds capture resumes.
	failing.Store(false)
	eventually(t, func() bool { return len(es.templateCalls()) >= 2 && !s.Stats().CircuitOpen }, "the template was not retried")
	timedCall(t, gw)
	es.waitDocs(1)
	require.EqualValues(t, 1, s.Stats().DroppedCircuit)
}

func TestESAuthentication(t *testing.T) {
	t.Run("api key wins", func(t *testing.T) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{cfg: func(c *Config) {
			c.ES.APIKey = "the-api-key"
			c.ES.Username, c.ES.Password = "elastic", "pw"
		}})
		timedCall(t, okGateway(t, s))
		es.waitDocs(1)
		require.Equal(t, "ApiKey the-api-key", es.templateCalls()[0].auth)
		require.Equal(t, "ApiKey the-api-key", es.bulkCalls()[0].auth)
	})
	t.Run("basic", func(t *testing.T) {
		es := newFakeES(t)
		s := newService(t, es, svcOpt{cfg: func(c *Config) { c.ES.Username, c.ES.Password = "elastic", "pw" }})
		timedCall(t, okGateway(t, s))
		es.waitDocs(1)
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("elastic:pw"))
		require.Equal(t, want, es.templateCalls()[0].auth)
		require.Equal(t, want, es.bulkCalls()[0].auth)
	})
}

func TestBulkMaxBytesSplitsBatches(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true, cfg: func(c *Config) {
		c.FlushInterval = time.Hour
		c.BulkMaxBytes = minBulkBytes
	}})
	body := `{"text":"` + strings.Repeat("z", 25<<10) + `"}`
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		s.enqueue(testDoc(t, s, id, body))
	}
	s.Start()
	// Two documents fill a batch; the fifth waits for the interval (or Stop).
	eventually(t, func() bool { return s.Stats().Written == 4 }, "full batches were not flushed")
	calls := es.bulkCalls()
	require.Len(t, calls, 2)
	for _, c := range calls {
		require.Len(t, parseBulk(t, c.body), 2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.Stop(ctx)
	require.EqualValues(t, 5, s.Stats().Written)
}

func TestEncodeIndexUsesCompletionUTCMonth(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	east := time.FixedZone("east", 8*3600)
	d := &document{
		id:          "x\"quoted",
		startedAt:   time.Date(2026, 1, 1, 0, 29, 58, 0, east),
		completedAt: time.Date(2026, 1, 1, 0, 30, 0, 500e6, east),
		reqBody:     []byte("h\xc3"), reqTruncated: true, reqBytes: 9,
		respBody: []byte("ok"), respTail: []byte("\xa9tail"), respTruncated: true, respBytes: 99, stream: true,
	}
	lines, err := s.encode(d)
	require.NoError(t, err)
	docs := parseBulk(t, lines)
	require.Len(t, docs, 1)
	require.Equal(t, "gatex-body-log-2025.12", docs[0].index)
	require.Equal(t, `x"quoted`, docs[0].id)
	require.Equal(t, `x"quoted`, docs[0].str("client_request_id"))
	require.Equal(t, "2025-12-31T16:30:00.500Z", docs[0].str("@timestamp"))
	require.Equal(t, "2025-12-31T16:29:58.000Z", docs[0].str("started_at"))
	require.EqualValues(t, 2500, docs[0].num("duration_ms"))
	// A cut may split a rune: the fragment is trimmed, the counters keep the truth.
	require.Equal(t, "h", docs[0].str("request_body"))
	require.Equal(t, "tail", docs[0].str("response_body_tail"))
	require.EqualValues(t, 9, docs[0].num("request_body_bytes"))
	require.NotContains(t, docs[0].src, "group_id")
}

// guardTemplateFields are the guard summary fields the template must declare:
// with dynamic:false an undeclared subfield only reaches _source.
var guardTemplateFields = map[string]string{
	"schema_version":    "integer",
	"final_action":      "keyword",
	"data_level":        "integer",
	"sensitive_content": "boolean",
	"attachment_hit":    "boolean",
	"masked":            "boolean",
	"exempt_applied":    "keyword",
	"snapshot_version":  "long",
	"policy_version":    "long",
	"hit_count":         "integer",
	"excerpt_mode":      "keyword",
}

func TestIndexTemplateGuardObject(t *testing.T) {
	tmpl := indexTemplate("acme-reqlog-*")
	mappings := tmpl["template"].(map[string]any)["mappings"].(map[string]any)
	require.Equal(t, false, mappings["dynamic"])
	props := mappings["properties"].(map[string]any)
	guard, ok := props["guard"].(map[string]any)
	require.True(t, ok, "the guard summary is declared")
	require.Equal(t, "object", guard["type"])
	fields := guard["properties"].(map[string]any)
	require.Len(t, fields, len(guardTemplateFields), "every guard field is declared, and only those")
	for name, typ := range guardTemplateFields {
		require.Equal(t, typ, fields[name].(map[string]any)["type"], name)
	}

	// The JSON the template is sent as carries the same object.
	raw, err := json.Marshal(templateBody("acme-reqlog-*", nil))
	require.NoError(t, err)
	var sent struct {
		Template struct {
			Mappings struct {
				Properties map[string]struct {
					Type       string                    `json:"type"`
					Properties map[string]map[string]any `json:"properties"`
				} `json:"properties"`
			} `json:"mappings"`
		} `json:"template"`
	}
	require.NoError(t, json.Unmarshal(raw, &sent))
	sentGuard := sent.Template.Mappings.Properties["guard"]
	require.Equal(t, "object", sentGuard.Type)
	require.Len(t, sentGuard.Properties, len(guardTemplateFields))
	for name, typ := range guardTemplateFields {
		require.Equal(t, typ, sentGuard.Properties[name]["type"], name)
	}
}

// The guard object of a document is written as it is, and left out entirely
// when the guard did not evaluate the request.
func TestDocumentGuardSerialization(t *testing.T) {
	doc := Document{ClientRequestID: "c", Guard: &GuardSummary{
		SchemaVersion: 1, FinalAction: "mask", DataLevel: 3, SensitiveContent: true, AttachmentHit: true,
		Masked: true, ExemptApplied: "allowlist", SnapshotVersion: 12, PolicyVersion: 7, HitCount: 2,
		ExcerptMode: "raw_excerpt",
	}}
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var got struct {
		Guard map[string]any `json:"guard"`
	}
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Equal(t, map[string]any{
		"schema_version": float64(1), "final_action": "mask", "data_level": float64(3),
		"sensitive_content": true, "attachment_hit": true, "masked": true, "exempt_applied": "allowlist",
		"snapshot_version": float64(12), "policy_version": float64(7), "hit_count": float64(2),
		"excerpt_mode": "raw_excerpt",
	}, got.Guard)

	raw, err = json.Marshal(Document{ClientRequestID: "c"})
	require.NoError(t, err)
	require.NotContains(t, string(raw), "guard", "no verdict, no guard member")
}
