//go:build unit

package reqlog

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// hit is one search hit holding src.
func hit(src any) map[string]any { return map[string]any{"_source": src} }

// TestFetchReadsWhatTheWriterWrote: a request captured by the tap and written
// through _bulk comes back from Fetch field for field.
func TestFetchReadsWhatTheWriterWrote(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{cfg: func(c *Config) {
		c.ES.Username, c.ES.Password = "elastic", "pw"
		c.MaxResponseBytes = 64
	}})
	var ctxID atomic.Value
	full := sseBody(64 + 3*tailBytes)
	gw := newGateway(t, s, func(c *gin.Context) {
		id, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		ctxID.Store(id)
		c.Set(ginKeyModel, "claude-x")
		c.Set(ginKeyAccountID, int64(42))
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.Write(full)
	})
	reqBody := `{"model":"m","messages":[{"role":"user","content":"hi <b>"}]}`
	call(t, gw, http.MethodPost, "/v1/messages?key=secret", map[string]string{"Content-Type": "application/json", "User-Agent": "ua/1"}, []byte(reqBody))
	written := es.waitDocs(1)[0]
	id := ctxID.Load().(string)

	completed, err := time.Parse(time.RFC3339Nano, written.str("@timestamp"))
	require.NoError(t, err)
	// The row is created around the completion; any instant of that day, or of
	// a neighbouring day, finds the document; the usage row's "client:" form too.
	for _, at := range []time.Time{completed, completed.AddDate(0, 0, -1), completed.AddDate(0, 0, 1), completed.In(time.FixedZone("x", 14*3600))} {
		for _, asked := range []string{id, "client:" + id} {
			doc, err := s.Fetch(context.Background(), asked, at)
			require.NoError(t, err, at)
			require.Equal(t, id, doc.ClientRequestID)
			require.Equal(t, testUserID, doc.UserID)
			require.Equal(t, testAPIKeyID, doc.APIKeyID)
			require.Equal(t, testGroupID, *doc.GroupID)
			require.EqualValues(t, 42, *doc.AccountID)
			require.Equal(t, "claude-x", doc.Model)
			require.Equal(t, "claude-x", doc.RequestedModel)
			require.Equal(t, written.str("@timestamp"), doc.Timestamp)
			require.Equal(t, written.str("@timestamp"), doc.CreatedAt)
			require.Equal(t, written.str("started_at"), doc.StartedAt)
			require.Equal(t, http.MethodPost, doc.Method)
			require.Equal(t, "/v1/messages", doc.Path)
			require.Equal(t, http.StatusOK, doc.StatusCode)
			require.True(t, doc.Stream)
			require.Equal(t, reqBody, doc.RequestBody)
			require.EqualValues(t, len(reqBody), doc.RequestBodyBytes)
			require.Equal(t, string(full[:64]), doc.ResponseBody)
			require.True(t, doc.ResponseBodyTruncated)
			require.Equal(t, string(full[len(full)-tailBytes:]), doc.ResponseBodyTail)
			require.EqualValues(t, len(full), doc.ResponseBodyBytes)
			require.Equal(t, "ua/1", doc.RequestHeader["user-agent"])
			require.Equal(t, "text/event-stream", doc.ResponseHeader["content-type"])
		}
	}
	_, err = s.Fetch(context.Background(), id, completed.AddDate(0, 2, 0))
	require.ErrorIs(t, err, ErrNotRecorded, "two months off: the document's index is not asked")
	_, err = s.Fetch(context.Background(), "someone-else", completed)
	require.ErrorIs(t, err, ErrNotRecorded)

	// The request: AIStack's lookup on the monthly index (and the neighbouring
	// month near a boundary), with the writer's credentials.
	calls := es.searchCalls()
	first := calls[0]
	require.Equal(t, http.MethodPost, first.method)
	require.Equal(t, "/"+strings.Join(s.fetchIndices(completed), ",")+"/_search", first.path)
	require.Equal(t, s.indexOf(completed), s.fetchIndices(completed)[0], "the document's own month first")
	require.Contains(t, first.query, "ignore_unavailable=true")
	require.Contains(t, first.query, "allow_no_indices=true")
	require.Equal(t, "application/json", first.ctype)
	require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("elastic:pw")), first.auth)
	var sent map[string]any
	require.NoError(t, json.Unmarshal(first.body, &sent))
	want, err := json.Marshal(bodyLogQuery(id))
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(first.body), "the query is AIStack's esBodyLogQuery")
	require.NotContains(t, string(first.body), "secret")
	require.NotContains(t, string(first.body), "client:", "the bare id is searched")
}

func TestFetchIndicesAcrossAMonthBoundary(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	// The current pattern's indices first, then the earlier default's (a call
	// recorded before the rename).
	p, old := "gatex-body-log-", "sub2api-gateway-body-log-"
	cases := map[string][]string{
		"2026-03-15T12:00:00Z": {p + "2026.03", old + "2026.03"},
		"2026-03-01T00:30:00Z": {p + "2026.03", p + "2026.02", old + "2026.03", old + "2026.02"},
		"2026-03-31T23:30:00Z": {p + "2026.03", p + "2026.04", old + "2026.03", old + "2026.04"},
		"2026-01-01T08:00:00Z": {p + "2026.01", p + "2025.12", old + "2026.01", old + "2025.12"},
		// The month is UTC's, whatever zone the row's time is in.
		"2026-04-01T07:00:00+08:00": {p + "2026.03", p + "2026.04", old + "2026.03", old + "2026.04"},
	}
	for at, want := range cases {
		tm, err := time.Parse(time.RFC3339, at)
		require.NoError(t, err)
		require.Equal(t, want, s.fetchIndices(tm), at)
	}
}

func TestFetchOutcomes(t *testing.T) {
	at := time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)
	const id = "abc"
	doc := func(clientRequestID string) map[string]any {
		return map[string]any{"client_request_id": clientRequestID, "user_id": 3, "api_key_id": 7, "request_body": "hello",
			"request_header": map[string]any{"user-agent": "ua", "x-n": 5}}
	}

	var redirected atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirected.Add(1)
		searchHits(w, hit(doc(id)))
	}))
	defer elsewhere.Close()

	jsonReply := func(body string) func(w http.ResponseWriter, _ *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}
	}
	cases := []struct {
		name  string
		reply func(w http.ResponseWriter, r *http.Request)
		want  error // nil = found
	}{
		{"found", func(w http.ResponseWriter, _ *http.Request) { searchHits(w, hit(doc(id))) }, nil},
		{"found, stored with the client: prefix", func(w http.ResponseWriter, _ *http.Request) { searchHits(w, hit(doc("client:"+id))) }, nil},
		{"found although a shard failed", func(w http.ResponseWriter, _ *http.Request) {
			src, _ := json.Marshal(doc(id))
			jsonReply(`{"_shards":{"failed":1},"hits":{"hits":[{"_source":`+string(src)+`}]}}`)(w, nil)
		}, nil},
		{"no index exists / no document", func(w http.ResponseWriter, _ *http.Request) { searchHits(w) }, ErrNotRecorded},
		{"no document and a shard failed", jsonReply(`{"_shards":{"failed":1}}`), ErrUnavailable},
		{"a foreign document matched on request_id", func(w http.ResponseWriter, _ *http.Request) { searchHits(w, hit(doc("other"))) }, ErrNotRecorded},
		{"an unreadable document", func(w http.ResponseWriter, _ *http.Request) { searchHits(w, hit("not an object")) }, ErrUnavailable},
		{"empty object", jsonReply(`{}`), ErrNotRecorded},
		{"not json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }, ErrUnavailable},
		{"500", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "CANARY-body", http.StatusInternalServerError)
		}, ErrUnavailable},
		{"401", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }, ErrUnavailable},
		{"429", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) }, ErrUnavailable},
		{"redirect is not followed", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/x/_search", http.StatusTemporaryRedirect)
		}, ErrUnavailable},
		{"answer too large", jsonReply(`{"hits":{"hits":[{"_source":{"client_request_id":"abc","request_body":"` + strings.Repeat("x", 3<<20) + `"}}]}}`), ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			es := newFakeES(t)
			es.setSearch(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
				tc.reply(w, r)
				return true
			})
			s := newService(t, es, svcOpt{noStart: true, cfg: func(c *Config) {
				c.MaxRequestBytes, c.MaxResponseBytes = 1000, 1000
				c.ES.Password = "CANARY-password"
			}})
			got, err := s.Fetch(context.Background(), id, at)
			if tc.want == nil {
				require.NoError(t, err)
				require.Equal(t, "hello", got.RequestBody)
				require.EqualValues(t, 3, got.UserID)
				// A header object of another producer may hold any JSON value.
				require.Equal(t, HeaderMap{"user-agent": "ua", "x-n": "5"}, got.RequestHeader)
				return
			}
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, got)
			require.NotContains(t, err.Error(), "CANARY", "errors carry neither bodies nor credentials")
			require.Len(t, es.searchCalls(), 1, "a read is never retried")
		})
	}
	require.Zero(t, redirected.Load(), "the redirect target was contacted")
}

// A stored document without the owner fields is returned as it is: the zero
// ids can never equal a row's, so the read endpoint refuses it.
func TestFetchDocumentWithoutOwner(t *testing.T) {
	es := newFakeES(t)
	es.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		searchHits(w, hit(map[string]any{"client_request_id": "abc", "request_body": "orphan"}))
		return true
	})
	s := newService(t, es, svcOpt{noStart: true})
	doc, err := s.Fetch(context.Background(), "abc", time.Now())
	require.NoError(t, err)
	require.Zero(t, doc.UserID)
	require.Zero(t, doc.APIKeyID)
	require.Nil(t, doc.GroupID)
}

func TestFilterStoredHeaders(t *testing.T) {
	stored := map[string]string{
		"content-type": "application/json", "user-agent": "ua", "x-stainless-os": "Linux", "x-request-id": "r1",
		"authorization": "Bearer CANARY", "Authorization": "Bearer CANARY", "cookie": "a=CANARY", "x-api-key": "CANARY",
		"x-my-token": "CANARY", "set-cookie": "s=CANARY", "accept": strings.Repeat("a", 5000),
	}
	req := FilterStoredHeaders(stored, false)
	require.Equal(t, map[string]string{"content-type": "application/json", "user-agent": "ua", "x-stainless-os": "Linux",
		"accept": strings.Repeat("a", maxHeaderValueBytes)}, req)
	resp := FilterStoredHeaders(stored, true)
	require.Equal(t, map[string]string{"content-type": "application/json", "x-request-id": "r1"}, resp)
	require.NotNil(t, FilterStoredHeaders(nil, false))
	require.Empty(t, FilterStoredHeaders(map[string]string{"authorization": "x"}, true))
}

func TestFetchTimeoutAndCancellation(t *testing.T) {
	es := newFakeES(t)
	es.setSearch(func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
		es.hang(r)
		return true
	})
	s := newService(t, es, svcOpt{noStart: true, cfg: func(c *Config) { c.ReadTimeout = 150 * time.Millisecond }})

	start := time.Now()
	_, err := s.Fetch(context.Background(), "abc", time.Now())
	require.ErrorIs(t, err, ErrUnavailable)
	require.GreaterOrEqual(t, time.Since(start), 100*time.Millisecond)
	require.Less(t, time.Since(start), 2*time.Second, "bounded by the read timeout")

	// The caller's own deadline is honoured as well.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, err = s.Fetch(ctx, "abc", time.Now())
	require.ErrorIs(t, err, ErrUnavailable)
	require.Less(t, time.Since(start), 140*time.Millisecond)
}

func TestFetchWhenElasticsearchIsDown(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	es.srv.Close()
	_, err := s.Fetch(context.Background(), "abc", time.Now())
	require.ErrorIs(t, err, ErrUnavailable)
	require.NotContains(t, err.Error(), "127.0.0.1", "no address in the error")
}

func TestFetchNeverAsksForForeignIDs(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{noStart: true})
	for _, id := range []string{"", "client:", "web_search:abc", "grok-video:1", "local:abc", "generated:abc", "CLIENT:abc", "a b", "client: ", strings.Repeat("a", 129)} {
		_, err := s.Fetch(context.Background(), id, time.Now())
		require.ErrorIs(t, err, ErrNotRecorded, id)
	}
	require.Empty(t, es.searchCalls(), "ids that cannot be documents never reach Elasticsearch")

	// Only the plain "client:" form of a usage row has a document.
	for _, id := range []string{"", "client:", "client:  ", "web_search:abc", "req_123", "CLIENT:abc", "abc"} {
		require.False(t, HasDocumentID(id), id)
	}
	got, ok := UsageDocumentID("client:abc")
	require.True(t, ok)
	require.Equal(t, "abc", got)
}

func TestReadConfigDefaults(t *testing.T) {
	c := DefaultConfig()
	require.True(t, c.TeamAdminRead, "team admins may read by default")
	c.Enabled, c.ES.URL = true, "http://127.0.0.1:9200"
	require.NoError(t, c.validate())
	require.Equal(t, 5*time.Second, c.ReadTimeout)

	t.Setenv("GATEX_REQUEST_LOG_TEAM_ADMIN_READ", "false")
	require.False(t, LoadConfig(newViper()).TeamAdminRead)
}

// FetchByRequestID finds the document by the server request id the answer
// carried, on the monthly index of at, with one exact term.
func TestFetchByRequestIDReadsWhatTheWriterWrote(t *testing.T) {
	es := newFakeES(t)
	s := newService(t, es, svcOpt{})
	gw := newGateway(t, s, func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.RequestID, "srv-req-1"))
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	call(t, gw, http.MethodPost, "/v1/messages", jsonHeader(), []byte(`{"q":1}`))
	written := es.waitDocs(1)[0]
	require.Equal(t, "srv-req-1", written.str("request_id"), "request_id is written to the document")
	completed, err := time.Parse(time.RFC3339Nano, written.str("@timestamp"))
	require.NoError(t, err)

	for _, at := range []time.Time{completed, completed.AddDate(0, 0, -1), completed.AddDate(0, 0, 1)} {
		doc, err := s.FetchByRequestID(context.Background(), "srv-req-1", at)
		require.NoError(t, err, at)
		require.Equal(t, "srv-req-1", doc.RequestID)
		require.Equal(t, written.str("client_request_id"), doc.ClientRequestID)
		require.Equal(t, `{"q":1}`, doc.RequestBody)
		doc.Release()
	}
	_, err = s.FetchByRequestID(context.Background(), "srv-req-1", completed.AddDate(0, 2, 0))
	require.ErrorIs(t, err, ErrNotRecorded, "two months off: the document's index is not asked")

	// The request: the monthly index of at (and the neighbouring month near a
	// boundary), one term on request_id.
	first := es.searchCalls()[0]
	require.Equal(t, http.MethodPost, first.method)
	require.Equal(t, "/"+strings.Join(s.fetchIndices(completed), ",")+"/_search", first.path)
	require.Equal(t, s.indexOf(completed), s.fetchIndices(completed)[0], "the document's own month first")
	require.Contains(t, first.query, "ignore_unavailable=true")
	want, err := json.Marshal(requestIDQuery("srv-req-1"))
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(first.body))
	require.NotContains(t, string(first.body), "client_request_id", "request_id alone is matched")
}

// The two lookups are not interchangeable: FetchByRequestID takes a document
// matched on request_id only, Fetch one matched on client_request_id only.
func TestFetchByRequestIDIgnoresClientRequestID(t *testing.T) {
	at := time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)
	es := newFakeES(t)
	es.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		// The client request id asked for, but another request_id: not the
		// document asked for.
		searchHits(w, hit(map[string]any{"client_request_id": "abc", "request_id": "other", "request_body": "x"}))
		return true
	})
	s := newService(t, es, svcOpt{noStart: true})
	_, err := s.FetchByRequestID(context.Background(), "abc", at)
	require.ErrorIs(t, err, ErrNotRecorded)
	doc, err := s.Fetch(context.Background(), "abc", at)
	require.NoError(t, err)
	require.Equal(t, "abc", doc.ClientRequestID)
	doc.Release()
}

func TestFetchByRequestIDOutcomes(t *testing.T) {
	at := time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)
	jsonReply := func(body string) func(w http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}
	}
	cases := []struct {
		name  string
		reply func(w http.ResponseWriter)
		want  error // nil = found
	}{
		{"found", func(w http.ResponseWriter) {
			searchHits(w, hit(map[string]any{"client_request_id": "c", "request_id": "r1", "request_body": "hello"}))
		}, nil},
		{"no index exists / no document", func(w http.ResponseWriter) { searchHits(w) }, ErrNotRecorded},
		{"no document and a shard failed", jsonReply(`{"_shards":{"failed":1}}`), ErrUnavailable},
		{"a document matched on client_request_id only", func(w http.ResponseWriter) {
			searchHits(w, hit(map[string]any{"client_request_id": "r1", "request_id": "other"}))
		}, ErrNotRecorded},
		{"not json", func(w http.ResponseWriter) { _, _ = w.Write([]byte("<html>")) }, ErrUnavailable},
		{"500", func(w http.ResponseWriter) { http.Error(w, "CANARY-body", http.StatusInternalServerError) }, ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			es := newFakeES(t)
			es.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
				tc.reply(w)
				return true
			})
			s := newService(t, es, svcOpt{noStart: true})
			got, err := s.FetchByRequestID(context.Background(), "r1", at)
			if tc.want == nil {
				require.NoError(t, err)
				require.Equal(t, "r1", got.RequestID)
				require.Equal(t, "hello", got.RequestBody)
				got.Release()
				return
			}
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, got)
			require.NotContains(t, err.Error(), "CANARY")
			require.Len(t, es.searchCalls(), 1, "a read is never retried")
		})
	}
}

// A request id is the correlation id of the answer: it may hold a ':' or a
// blank, unlike a client request id. Junk never reaches Elasticsearch.
func TestFetchByRequestIDAcceptsAnyCorrelationID(t *testing.T) {
	at := time.Date(2026, 3, 15, 0, 30, 0, 0, time.UTC)
	es := newFakeES(t)
	es.setSearch(func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
		searchHits(w, hit(map[string]any{"client_request_id": "c", "request_id": "a b:c"}))
		return true
	})
	s := newService(t, es, svcOpt{noStart: true})
	doc, err := s.FetchByRequestID(context.Background(), "a b:c", at)
	require.NoError(t, err)
	require.Equal(t, "a b:c", doc.RequestID)
	doc.Release()
	_, err = s.Fetch(context.Background(), "a b:c", at)
	require.ErrorIs(t, err, ErrNotRecorded, "Fetch never asks for such an id")

	asked := len(es.searchCalls())
	for _, id := range []string{"", "   ", "a\x00b", strings.Repeat("a", maxModelBytes+1)} {
		_, err := s.FetchByRequestID(context.Background(), id, at)
		require.ErrorIs(t, err, ErrNotRecorded, id)
	}
	require.Len(t, es.searchCalls(), asked, "ids that cannot be a request id never reach Elasticsearch")
}
