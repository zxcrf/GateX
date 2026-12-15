//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
)

const bodyReadAction = "gatex.usage_records.body.read"

// searchCall is one _search request received by the fake Elasticsearch.
type searchCall struct {
	method, path, query string
	indices             []string
	body                string
}

// bodyES fakes the Elasticsearch behind the request log: template, _bulk and
// AIStack's body-log _search, served from the documents put into it.
type bodyES struct {
	t   *testing.T
	srv *httptest.Server

	mu    sync.Mutex
	docs  map[string]map[string]any // "<index>|<client_request_id>" -> _source
	calls []searchCall

	mode    atomic.Value // "", "500", "hang", "slow"
	release chan struct{}
	once    sync.Once
}

func newBodyES(t *testing.T) *bodyES {
	f := &bodyES{t: t, docs: map[string]map[string]any{}, release: make(chan struct{})}
	f.mode.Store("")
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.close)
	return f
}

func (f *bodyES) close() {
	f.once.Do(func() { close(f.release) })
	f.srv.Close()
}

func (f *bodyES) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	if !strings.HasSuffix(r.URL.Path, "/_search") {
		// Template and bulk writes of the capture side: accept everything.
		_, _ = w.Write([]byte(`{"acknowledged":true,"errors":false,"items":[]}`))
		return
	}
	var req struct {
		Query struct {
			Bool struct {
				Should []map[string]map[string]string `json:"should"`
			} `json:"bool"`
		} `json:"query"`
	}
	_ = json.Unmarshal(body, &req)
	call := searchCall{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(body),
		indices: strings.Split(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/"), "/_search"), ",")}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()

	switch f.mode.Load().(string) {
	case "500":
		http.Error(w, `{"error":"boom"}`, http.StatusInternalServerError)
		return
	case "hang":
		select {
		case <-f.release:
		case <-r.Context().Done():
		}
		return
	}
	var ids []string
	for _, clause := range req.Query.Bool.Should {
		if v, ok := clause["term"]["client_request_id"]; ok {
			ids = append(ids, v)
		}
	}
	out := map[string]any{"_shards": map[string]any{"failed": 0}}
	f.mu.Lock()
	for _, idx := range call.indices {
		for _, id := range ids {
			if src, ok := f.docs[idx+"|"+id]; ok {
				out["hits"] = map[string]any{"hits": []any{map[string]any{"_index": idx, "_source": src}}}
			}
		}
	}
	f.mu.Unlock()
	if f.mode.CompareAndSwap("slow", "") {
		// Once: half the answer, a pause, the rest (a read in progress).
		raw, _ := json.Marshal(out)
		_, _ = w.Write(raw[:len(raw)/2])
		w.(http.Flusher).Flush()
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write(raw[len(raw)/2:])
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *bodyES) searches() []searchCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]searchCall(nil), f.calls...)
}

// indexOf is the default monthly index of a document completed at `at`.
func indexOf(at time.Time) string { return "gatex-body-log-" + at.UTC().Format("2006.01") }

// legacyIndexOf is the index of the earlier default name (still read).
func legacyIndexOf(at time.Time) string {
	return "sub2api-gateway-body-log-" + at.UTC().Format("2006.01")
}

// bare is the document id of a usage row's request id.
func bare(requestID string) string { return strings.TrimPrefix(requestID, "client:") }

// put stores the document of a request completed at `at`, in AIStack's
// body-log format. requestID may be a usage row's "client:" form.
func (f *bodyES) put(requestID string, user, key int64, at time.Time) {
	f.putIn(indexOf(at), requestID, user, key, at)
}

// putIn stores the document in the index named.
func (f *bodyES) putIn(index, requestID string, user, key int64, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ts := at.UTC().Format("2006-01-02T15:04:05.000Z")
	f.docs[index+"|"+bare(requestID)] = map[string]any{
		"client_request_id": bare(requestID), "request_id": "srv-" + bare(requestID),
		"user_id": user, "api_key_id": key, "group_id": 1, "account_id": 77, "platform": "anthropic",
		"@timestamp": ts, "created_at": ts, "started_at": at.Add(-1500 * time.Millisecond).UTC().Format("2006-01-02T15:04:05.000Z"),
		"duration_ms": 1500, "method": "POST", "path": "/v1/messages", "status_code": 200, "stream": true, "client_aborted": false,
		"model": "m", "requested_model": "m", "upstream_model": "CANARY-upstream-model",
		"request_header":       map[string]string{"content-type": "application/json", "user-agent": "sdk/1"},
		"response_header":      map[string]string{"content-type": "text/event-stream"},
		"request_content_type": "application/json", "request_body_bytes": 21, "request_body": `{"prompt":"` + requestID + `"}`, "request_body_truncated": false,
		"response_body_bytes": 99999, "response_body": "data: head of " + requestID + "\n\n", "response_body_truncated": true,
		"response_body_tail": "data: [DONE]\n\n",
	}
}

// set replaces one field of a stored document; strip removes fields.
func (f *bodyES) set(requestID string, at time.Time, field string, value any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[indexOf(at)+"|"+bare(requestID)][field] = value
}

func (f *bodyES) strip(requestID string, at time.Time, fields ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, field := range fields {
		delete(f.docs[indexOf(at)+"|"+bare(requestID)], field)
	}
}

// bodyEnv: root > alpha > sub, root > beta.
//
//	alpha: alice (admin), bob, erin    sub: dave    beta: frank (admin), carol, bob again
type bodyEnv struct {
	*env
	es                                        *bodyES
	adm, alice, bob, erin, frank, carol, bobB *session
	mAlice, mBob, mErin, mDave, mCarol, mBobB created
	alpha, sub, beta                          int64
	acct                                      int64
	seq                                       int
	at                                        time.Time
}

// newBodyEnv builds the teams. With es == nil the request log is left off.
func newBodyEnv(t *testing.T, es *bodyES, mutate func(*reqlog.Config)) *bodyEnv {
	var opt gatex.Options
	if es != nil {
		cfg := reqlog.DefaultConfig()
		cfg.Enabled = true
		cfg.ES.URL = es.srv.URL
		cfg.ReadTimeout = 400 * time.Millisecond
		if mutate != nil {
			mutate(&cfg)
		}
		opt.RequestLog = cfg
	}
	e := newEnv(t, envOpts{opt: opt})
	b := &bodyEnv{env: e, es: es, adm: e.admin(), at: time.Now().UTC().Truncate(time.Second).Add(-time.Hour)}
	b.alpha = e.createTeam(b.adm, b.adm.teamID, "alpha")
	b.sub = e.createTeam(b.adm, b.alpha, "sub")
	b.beta = e.createTeam(b.adm, b.adm.teamID, "beta")
	b.mAlice = e.createMember(b.adm, b.alpha, "alice@example.com", "team_admin")
	b.mBob = e.createMember(b.adm, b.alpha, "bob@example.com", "team_member")
	b.mErin = e.createMember(b.adm, b.alpha, "erin@example.com", "team_member")
	b.mDave = e.createMember(b.adm, b.sub, "dave@example.com", "team_member")
	mFrank := e.createMember(b.adm, b.beta, "frank@example.com", "team_admin")
	b.mCarol = e.createMember(b.adm, b.beta, "carol@example.com", "team_member")
	b.alice, b.bob, b.erin = e.firstLogin(b.mAlice), e.firstLogin(b.mBob), e.firstLogin(b.mErin)
	b.frank, b.carol = e.firstLogin(mFrank), e.firstLogin(b.mCarol)
	// The same human in a second team: another upstream row, another session.
	b.mBobB = e.createMember(b.adm, b.beta, "bob@example.com", "team_member")
	require.NotEqual(t, b.mBob.NativeUserID, b.mBobB.NativeUserID)
	b.bobB = e.loginOK("bob@example.com", goodPW)
	e.selectOK(b.bobB, b.mBobB.MemberID)
	require.NoError(t, e.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acct','anthropic','oauth') RETURNING id`).Scan(&b.acct))
	return b
}

// row inserts a usage row of `native` and returns its id and API key id.
func (b *bodyEnv) row(native int64, requestID string, at time.Time) (id, key int64) {
	b.t.Helper()
	b.seq++
	require.NoError(b.t, b.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`,
		native, fmt.Sprintf("sk-body-key-%d", b.seq), fmt.Sprintf("key-%d", b.seq)).Scan(&key))
	require.NoError(b.t, b.db.QueryRow(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, total_cost, actual_cost, request_type, stream, created_at)
VALUES ($1,$2,$3,$4,'m',1,1,0.1,0.1,2,TRUE,$5) RETURNING id`, native, key, b.acct, requestID, at).Scan(&id))
	return id, key
}

// recorded inserts a usage row with a stored document.
func (b *bodyEnv) recorded(native int64) (id int64, requestID string) {
	b.t.Helper()
	requestID = fmt.Sprintf("client:req-%d", b.seq+1)
	id, key := b.row(native, requestID, b.at)
	b.es.put(requestID, native, key, b.at)
	return id, requestID
}

func (b *bodyEnv) body(s *session, id int64) *reply {
	return b.do("GET", fmt.Sprintf("%s/team/usage-records/%d/body", base, id), s.jwt, nil)
}

func (b *bodyEnv) audits() int {
	return b.count(`SELECT COUNT(*) FROM audit_logs WHERE action = $1`, bodyReadAction)
}

type requestLogCaps struct {
	RequestLog *struct {
		Enabled     *bool `json:"enabled"`
		CanReadTeam *bool `json:"can_read_team"`
	} `json:"request_log"`
}

func (b *bodyEnv) caps(s *session) (enabled, canReadTeam bool) {
	b.t.Helper()
	r := b.do("GET", base+"/team/context", s.jwt, nil)
	require.Equal(b.t, 200, r.Status, r.raw)
	var c requestLogCaps
	r.into(b.t, &c)
	require.NotNil(b.t, c.RequestLog, r.raw)
	require.NotNil(b.t, c.RequestLog.Enabled, r.raw)
	require.NotNil(b.t, c.RequestLog.CanReadTeam, r.raw)
	return *c.RequestLog.Enabled, *c.RequestLog.CanReadTeam
}

func TestRequestBodyWhoMayRead(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	aliceRow, _ := b.recorded(b.mAlice.NativeUserID)
	bobRow, bobReq := b.recorded(b.mBob.NativeUserID)
	daveRow, _ := b.recorded(b.mDave.NativeUserID)
	carolRow, _ := b.recorded(b.mCarol.NativeUserID)
	bobBRow, _ := b.recorded(b.mBobB.NativeUserID)
	// An upstream user that is no member row at all.
	var outsider int64
	require.NoError(t, b.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('plain@upstream.test','x','user') RETURNING id`).Scan(&outsider))
	outsiderRow, _ := b.recorded(outsider)

	missing := b.body(b.alice, 999999)
	require.Equal(t, 404, missing.Status, missing.raw)
	require.Equal(t, httpapi.ReasonNotFound, missing.Reason)

	type attempt struct {
		who  string
		s    *session
		row  int64
		read bool
	}
	attempts := []attempt{
		// The owner, a plain member, reads its own record.
		{"bob own", b.bob, bobRow, true},
		// A teammate without the admin role cannot.
		{"erin reads bob", b.erin, bobRow, false},
		{"bob reads alice", b.bob, aliceRow, false},
		// The team admin: its team and the subtree, itself included.
		{"alice own", b.alice, aliceRow, true},
		{"alice reads bob", b.alice, bobRow, true},
		{"alice reads dave (subtree)", b.alice, daveRow, true},
		// Not a sibling team, in either direction; not rows outside the team system.
		{"alice reads carol", b.alice, carolRow, false},
		{"frank reads bob", b.frank, bobRow, false},
		{"frank reads dave", b.frank, daveRow, false},
		{"frank reads carol", b.frank, carolRow, true},
		{"alice reads outsider", b.alice, outsiderRow, false},
		// One human, two teams: each session reads only its own upstream row.
		{"bob@alpha reads bob@beta", b.bob, bobBRow, false},
		{"bob@beta reads bob@alpha", b.bobB, bobRow, false},
		{"bob@beta own", b.bobB, bobBRow, true},
		{"alice reads bob@beta", b.alice, bobBRow, false},
		{"frank reads bob@beta", b.frank, bobBRow, true},
		// The platform admin reads everything.
		{"platform reads bob", b.adm, bobRow, true},
		{"platform reads carol", b.adm, carolRow, true},
		{"platform reads outsider", b.adm, outsiderRow, true},
	}
	reads := 0
	for _, a := range attempts {
		before := b.audits()
		r := b.body(a.s, a.row)
		if a.read {
			reads++
			require.Equal(t, 200, r.Status, "%s: %s", a.who, r.raw)
			require.Equal(t, before+1, b.audits(), "%s: every successful read is audited", a.who)
			continue
		}
		require.Equal(t, 404, r.Status, "%s: %s", a.who, r.raw)
		require.Equal(t, missing.raw, r.raw, "%s: a refusal is byte-identical to a missing record", a.who)
		require.Equal(t, before, b.audits(), "%s: a refusal is not a read", a.who)
	}
	require.Equal(t, reads, b.audits())

	// An upstream-admin row is hidden from team admins (as in the record list),
	// still readable by the platform admin and by nobody else.
	_, err := b.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, b.mDave.NativeUserID)
	require.NoError(t, err)
	hidden := b.body(b.alice, daveRow)
	require.Equal(t, missing.raw, hidden.raw)
	require.Equal(t, 200, b.body(b.adm, daveRow).Status)
	_, err = b.db.Exec(`UPDATE gatex_gateway_users SET role = 'user' WHERE id = $1`, b.mDave.NativeUserID)
	require.NoError(t, err)
	require.Equal(t, 200, b.body(b.alice, daveRow).Status)

	// The document, field by field.
	r := b.body(b.bob, bobRow)
	require.Equal(t, 200, r.Status, r.raw)
	var doc map[string]any
	r.into(t, &doc)
	keys := []string{}
	for k := range doc {
		keys = append(keys, k)
	}
	// AIStack's field names (AdminUsageBodyData).
	require.ElementsMatch(t, []string{
		"client_request_id", "request_id", "created_at", "started_at", "duration_ms", "method", "path", "path_truncated", "status_code",
		"response_id", "stream", "client_aborted", "model", "request_header", "response_header", "request_content_type",
		"request_body_bytes", "request_body", "request_body_truncated",
		"response_body_bytes", "response_body", "response_body_truncated", "response_body_tail", "body_omitted_reason",
	}, keys)
	require.Equal(t, bare(bobReq), doc["client_request_id"], "the bare client request id")
	require.Equal(t, "srv-"+bare(bobReq), doc["request_id"])
	require.Equal(t, `{"prompt":"`+bobReq+`"}`, doc["request_body"], "bodies come back exactly as stored")
	require.Equal(t, "data: head of "+bobReq+"\n\n", doc["response_body"])
	require.Equal(t, "data: [DONE]\n\n", doc["response_body_tail"])
	require.Equal(t, []any{"POST", "/v1/messages", 200.0, true, false, 1500.0, 99999.0, true, false, "", false, "m"},
		[]any{doc["method"], doc["path"], doc["status_code"], doc["stream"], doc["client_aborted"], doc["duration_ms"], doc["response_body_bytes"],
			doc["response_body_truncated"], doc["request_body_truncated"], doc["body_omitted_reason"], doc["path_truncated"], doc["model"]})
	require.Equal(t, map[string]any{"content-type": "application/json", "user-agent": "sdk/1"}, doc["request_header"])
	require.Equal(t, b.at.Format("2006-01-02T15:04:05.000Z"), doc["created_at"])
	require.NotContains(t, r.raw, "api_key_id")
	require.NotContains(t, r.raw, "user_id")
	require.NotContains(t, r.raw, "account_id")
	require.NotContains(t, r.raw, "CANARY-upstream-model", "the upstream route is the row's business, not the body's")
	require.Equal(t, "no-store", r.Header.Get("Cache-Control"))

	// Capability flags.
	for who, want := range map[*session][2]bool{b.adm: {true, true}, b.alice: {true, true}, b.bob: {true, false}, b.bobB: {true, false}} {
		enabled, team := b.caps(who)
		require.Equal(t, want, [2]bool{enabled, team}, "member %d", who.memberID)
	}

	// Authentication and input.
	require.Equal(t, 401, b.do("GET", fmt.Sprintf("%s/team/usage-records/%d/body", base, bobRow), "", nil).Status)
	require.Equal(t, 401, b.do("GET", fmt.Sprintf("%s/team/usage-records/%d/body", base, bobRow), b.bob.gxs, nil).Status, "a GateX session token is not a team credential")
	for _, bad := range []string{"0", "abc", "-1", "client:req-1"} {
		require.Equal(t, 400, b.do("GET", base+"/team/usage-records/"+bad+"/body", b.adm.jwt, nil).Status, bad)
	}
}

// TestRequestBodyBoundaries: the edges of the read rule, and what happens to a
// token whose holder lost its standing.
func TestRequestBodyBoundaries(t *testing.T) {
	es := newBodyES(t)
	b := newBodyEnv(t, es, nil)
	gina := b.firstLogin(b.createMember(b.adm, b.sub, "gina@example.com", "team_admin"))
	mHank := b.createMember(b.adm, b.alpha, "hank@example.com", "team_admin")
	aliceRow, _ := b.recorded(b.mAlice.NativeUserID)
	bobRow, bobReq := b.recorded(b.mBob.NativeUserID)
	erinRow, _ := b.recorded(b.mErin.NativeUserID)
	daveRow, _ := b.recorded(b.mDave.NativeUserID)
	hankRow, _ := b.recorded(mHank.NativeUserID)
	admRow, _ := b.recorded(b.adm.native)
	missing := b.body(b.alice, 999999)
	require.Equal(t, 404, missing.Status)
	refused := func(who string, r *reply) {
		t.Helper()
		require.Equal(t, 404, r.Status, "%s: %s", who, r.raw)
		require.Equal(t, missing.raw, r.raw, who)
	}

	// A sub-team admin sees down, never up: not a member of the parent team,
	// not the parent team's admin.
	require.Equal(t, 200, b.body(gina, daveRow).Status)
	refused("sub admin reads a parent-team member", b.body(gina, bobRow))
	refused("sub admin reads the parent-team admin", b.body(gina, aliceRow))
	// Intended: a team admin reads a fellow admin of the same team. The scope is
	// the whole subtree, admins included (only upstream-admin rows are hidden).
	require.Equal(t, 200, b.body(b.alice, hankRow).Status)
	// Nobody but the platform admin reads the platform admin's own requests.
	for who, s := range map[string]*session{"team admin": b.alice, "other team admin": b.frank, "sub admin": gina, "member": b.bob} {
		refused(who+" reads the platform admin", b.body(s, admRow))
	}
	require.Equal(t, 200, b.body(b.adm, admRow).Status)

	// Ids. Only plain decimal digits that fit a positive int64 are ids; leading
	// zeros are the same number.
	for _, bad := range []string{"9223372036854775808", "12345678901234567890", "+1", "1e3", "0x10", "%2B1", "1%20"} {
		r := b.do("GET", base+"/team/usage-records/"+bad+"/body", b.adm.jwt, nil)
		require.Equal(t, 400, r.Status, "%s: %s", bad, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason, bad)
	}
	padded := b.do("GET", fmt.Sprintf("%s/team/usage-records/00%d/body", base, bobRow), b.adm.jwt, nil)
	require.Equal(t, 200, padded.Status, padded.raw)
	require.Equal(t, bare(bobReq), padded.field(t, "client_request_id"))
	require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM audit_logs WHERE action = $1 AND metadata->'params'->>'id' = $2`, bodyReadAction, fmt.Sprint(bobRow)),
		"the audit entry holds the parsed id, not the path text")
	require.Zero(t, b.count(`SELECT COUNT(*) FROM audit_logs WHERE action = $1 AND metadata::text LIKE '%"00%'`, bodyReadAction))
	refused("the largest int64", b.do("GET", base+"/team/usage-records/9223372036854775807/body", b.adm.jwt, nil))

	// A stored document without owner fields is nobody's body.
	orphan, _ := b.row(b.mBob.NativeUserID, "client:orphan", b.at)
	es.put("client:orphan", 0, 0, b.at)
	es.strip("client:orphan", b.at, "user_id", "api_key_id")
	refused("document without an owner", b.body(b.adm, orphan))
	// Headers planted straight into the index never come out.
	planted, key := b.row(b.mBob.NativeUserID, "client:planted", b.at)
	es.put("client:planted", b.mBob.NativeUserID, key, b.at)
	es.set("client:planted", b.at, "request_header", map[string]string{"content-type": "application/json", "authorization": "Bearer CANARY-planted", "x-api-key": "CANARY-planted"})
	es.set("client:planted", b.at, "response_header", map[string]string{"content-type": "text/event-stream", "set-cookie": "sid=CANARY-planted"})
	pr := b.body(b.bob, planted)
	require.Equal(t, 200, pr.Status, pr.raw)
	require.NotContains(t, pr.raw, "CANARY")
	require.NotContains(t, strings.ToLower(pr.raw), "authorization")
	require.Equal(t, map[string]any{"content-type": "application/json"}, pr.field(t, "request_header"))
	require.Equal(t, map[string]any{"content-type": "text/event-stream"}, pr.field(t, "response_header"))

	// A disabled subject team: its members cannot log in, but their history
	// stays readable to the admins above it, exactly like the usage record list.
	dis := b.do("PATCH", fmt.Sprintf("%s/team/teams/%d", base, b.sub), b.adm.jwt, map[string]any{"status": "disabled"})
	require.Equal(t, 200, dis.Status, dis.raw)
	require.Equal(t, 200, b.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, daveRow), b.alice.jwt, nil).Status)
	require.Equal(t, 200, b.body(b.alice, daveRow).Status)
	require.Equal(t, 200, b.body(b.adm, daveRow).Status)
	// The disabled team's own admin is locked out with its token.
	require.Equal(t, 401, b.body(gina, daveRow).Status)

	audited := b.audits()
	// A disabled member's token, and a removed member's token, read nothing,
	// not even their own records.
	off := b.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, b.mErin.MemberID), b.adm.jwt, map[string]any{"status": "disabled"})
	require.Equal(t, 200, off.Status, off.raw)
	erinOwn := b.body(b.erin, erinRow)
	require.Equal(t, 401, erinOwn.Status, erinOwn.raw)
	require.NotContains(t, erinOwn.raw, "prompt")
	rm := b.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, b.mBob.MemberID), b.adm.jwt, nil)
	require.Contains(t, []int{200, 204}, rm.Status, rm.raw)
	bobOwn := b.body(b.bob, bobRow)
	require.Equal(t, 401, bobOwn.Status, bobOwn.raw)
	require.NotContains(t, bobOwn.raw, "prompt")
	// The history of both stays readable to their team admin.
	require.Equal(t, 200, b.body(b.alice, erinRow).Status)
	require.Equal(t, 200, b.body(b.alice, bobRow).Status)
	audited += 2

	// A team admin that is demoted keeps no admin reach, with the very same token.
	demote := b.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, b.mAlice.MemberID), b.adm.jwt, map[string]any{"role": "team_member"})
	require.Equal(t, 200, demote.Status, demote.raw)
	refused("demoted admin reads a member", b.body(b.alice, erinRow))
	refused("demoted admin reads a fellow admin", b.body(b.alice, hankRow))
	require.Equal(t, audited, b.audits(), "none of the refusals is a read")
	// It is an ordinary member now: its own record, nothing else.
	require.Equal(t, 200, b.body(b.alice, aliceRow).Status)
	_, canReadTeam := b.caps(b.alice)
	require.False(t, canReadTeam)
}

func TestRequestBodyAuditEntry(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	bobRow, bobReq := b.recorded(b.mBob.NativeUserID)
	r := b.do("GET", fmt.Sprintf("%s/team/usage-records/%d/body", base, bobRow), b.alice.jwt, nil, hdr("User-Agent", "audit-test/1"))
	require.Equal(t, 200, r.Status, r.raw)

	var (
		actor                                            int64
		email, role, method, path, cred, ua, extra, body string
		status                                           int
		created                                          time.Time
	)
	require.NoError(t, b.db.QueryRow(`SELECT gateway_user_id, actor_email, actor_role, method, path, credential_masked, user_agent, metadata::text, request_body, http_status, occurred_at
FROM audit_logs WHERE action = $1`, bodyReadAction).Scan(&actor, &email, &role, &method, &path, &cred, &ua, &extra, &body, &status, &created))
	require.Equal(t, b.mAlice.NativeUserID, actor, "who")
	require.Contains(t, email, "alice@example.com")
	require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM audit_logs a JOIN users u ON u.id = a.actor_user_id JOIN teams t ON t.id = a.team_id
WHERE a.action = $1 AND u.email = 'alice@example.com' AND t.code = 'alpha' AND a.target_type = 'usage_records' AND a.target_id = $2`, bodyReadAction, fmt.Sprint(bobRow)),
		"AIStack's columns: the person, the team, the record")
	require.Equal(t, []any{"user", "GET", "/api/v1/gatex/team/usage-records/:id/body", 200, "audit-test/1", ""},
		[]any{role, method, path, status, ua, body})
	require.WithinDuration(t, time.Now(), created, time.Minute, "when")
	require.NotContains(t, cred, b.alice.jwt, "the credential is masked")
	var x map[string]any
	require.NoError(t, json.Unmarshal([]byte(extra), &x))
	require.EqualValues(t, bobRow, x["usage_record_id"], "which record")
	require.EqualValues(t, b.mBob.NativeUserID, x["subject_user_id"], "whose data")
	require.Equal(t, bobReq, x["usage_request_id"])
	require.Equal(t, "team_admin", x["access"])
	require.EqualValues(t, b.mAlice.MemberID, x["actor_member_id"])
	require.Equal(t, "alpha", x["actor_team_code"])
	require.Equal(t, map[string]any{"id": fmt.Sprint(bobRow)}, x["params"])
	// The entry holds nothing of the body.
	require.NotContains(t, extra, "prompt")
	require.NotContains(t, extra, "head of")

	// own read / platform read are labelled as such
	require.Equal(t, 200, b.body(b.bob, bobRow).Status)
	require.Equal(t, 200, b.body(b.adm, bobRow).Status)
	require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM audit_logs WHERE action = $1 AND metadata->>'access' = 'self' AND gateway_user_id = $2`, bodyReadAction, b.mBob.NativeUserID))
	require.Equal(t, 1, b.count(`SELECT COUNT(*) FROM audit_logs WHERE action = $1 AND metadata->>'access' = 'platform' AND actor_role = 'admin'`, bodyReadAction))

	// No audit entry, no body: when the entry cannot be written the read fails.
	_, err := b.db.Exec(`ALTER TABLE audit_logs RENAME TO audit_logs_gone`)
	require.NoError(t, err)
	failed := b.body(b.bob, bobRow)
	_, err = b.db.Exec(`ALTER TABLE audit_logs_gone RENAME TO audit_logs`)
	require.NoError(t, err)
	require.Equal(t, 503, failed.Status, failed.raw)
	require.Equal(t, "GATEX_REQUEST_LOG_AUDIT_FAILED", failed.Reason)
	require.NotContains(t, failed.raw, "prompt")
	require.NotContains(t, failed.raw, "audit_logs")
	require.Equal(t, 3, b.audits())
}

func TestRequestBodyTeamAdminReadOff(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), func(c *reqlog.Config) { c.TeamAdminRead = false })
	aliceRow, _ := b.recorded(b.mAlice.NativeUserID)
	bobRow, _ := b.recorded(b.mBob.NativeUserID)
	missing := b.body(b.alice, 999999)

	refused := b.body(b.alice, bobRow)
	require.Equal(t, 404, refused.Status)
	require.Equal(t, missing.raw, refused.raw, "indistinguishable from a missing record")
	require.Equal(t, 200, b.body(b.alice, aliceRow).Status, "a team admin still reads its own requests")
	require.Equal(t, 200, b.body(b.bob, bobRow).Status)
	require.Equal(t, 200, b.body(b.adm, bobRow).Status)
	require.Equal(t, 3, b.audits())

	for who, want := range map[*session][2]bool{b.adm: {true, true}, b.alice: {true, false}, b.bob: {true, false}} {
		enabled, team := b.caps(who)
		require.Equal(t, want, [2]bool{enabled, team}, "member %d", who.memberID)
	}
	// The record itself stays visible to the team admin; only the body is closed.
	require.Equal(t, 200, b.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, bobRow), b.alice.jwt, nil).Status)
}

func TestRequestBodyOutcomes(t *testing.T) {
	es := newBodyES(t)
	b := newBodyEnv(t, es, nil)
	missing := b.body(b.bob, 999999)
	expect := func(r *reply, status int, reason string) {
		t.Helper()
		require.Equal(t, status, r.Status, r.raw)
		require.Equal(t, reason, r.Reason, r.raw)
		require.NotContains(t, r.raw, "prompt")
		require.NotContains(t, r.raw, "127.0.0.1")
	}

	// The document belongs to another user or another key: not this row's body.
	otherUser, req := b.row(b.mBob.NativeUserID, "client:mismatch-user", b.at)
	var key int64
	require.NoError(t, b.db.QueryRow(`SELECT api_key_id FROM usage_logs WHERE id = $1`, otherUser).Scan(&key))
	es.put("client:mismatch-user", b.mErin.NativeUserID, key, b.at)
	_ = req
	r := b.body(b.bob, otherUser)
	expect(r, 404, httpapi.ReasonNotFound)
	require.Equal(t, missing.raw, r.raw)
	otherKey, key2 := b.row(b.mBob.NativeUserID, "client:mismatch-key", b.at)
	es.put("client:mismatch-key", b.mBob.NativeUserID, key2+1000, b.at)
	expect(b.body(b.adm, otherKey), 404, httpapi.ReasonNotFound)

	// Kinds of requests that never have a document.
	for i, requestID := range []string{"web_search:abc", "grok-video:1", "grok_audio:x", "local:abc", "generated:abc", "req_upstream_1", ""} {
		id, _ := b.row(b.mBob.NativeUserID, fmt.Sprintf("%s#%d", requestID, i), b.at)
		_, err := b.db.Exec(`UPDATE usage_logs SET request_id = NULLIF($2, '') WHERE id = $1`, id, requestID)
		require.NoError(t, err)
		expect(b.body(b.bob, id), 404, "GATEX_REQUEST_LOG_NO_DETAIL")
		// ...which a caller that may not see the row never learns.
		require.Equal(t, missing.raw, b.body(b.erin, id).raw, requestID)
	}
	asked := len(es.searches())

	// Not recorded: no document in the monthly index (or its neighbour).
	gone, _ := b.row(b.mBob.NativeUserID, "client:never-written", b.at)
	expect(b.body(b.bob, gone), 404, "GATEX_REQUEST_LOG_NOT_RECORDED")
	require.Equal(t, missing.raw, b.body(b.erin, gone).raw)
	// Two months away from the row's date is outside the window.
	far, farKey := b.row(b.mBob.NativeUserID, "client:far", b.at)
	es.put("client:far", b.mBob.NativeUserID, farKey, b.at.AddDate(0, 2, 0))
	expect(b.body(b.bob, far), 404, "GATEX_REQUEST_LOG_NOT_RECORDED")
	// The neighbouring days are inside it, across a month boundary too.
	for i, shift := range []int{-1, 1} {
		id, k := b.row(b.mBob.NativeUserID, fmt.Sprintf("client:near-%d", i), b.at)
		es.put(fmt.Sprintf("client:near-%d", i), b.mBob.NativeUserID, k, b.at.AddDate(0, 0, shift))
		require.Equal(t, 200, b.body(b.bob, id).Status)
	}
	// A call recorded before the index was renamed is found in the earlier default's index.
	legacyID, legacyKey := b.row(b.mBob.NativeUserID, "client:legacy", b.at)
	es.putIn(legacyIndexOf(b.at), "client:legacy", b.mBob.NativeUserID, legacyKey, b.at)
	require.Equal(t, 200, b.body(b.bob, legacyID).Status)

	// The _search request: AIStack's lookup on the row's monthly index (and the
	// neighbouring month near a boundary) for the row's own request id; nothing
	// the client sent reaches Elasticsearch.
	okRow, okReq := b.recorded(b.mBob.NativeUserID)
	before := len(es.searches())
	require.Greater(t, before, asked)
	q := b.do("GET", fmt.Sprintf("%s/team/usage-records/%d/body?index=evil-*&request_id=client:far&q=*&_source=false&id=client:far", base, okRow), b.bob.jwt,
		map[string]any{"docs": []map[string]string{{"_index": "evil", "_id": "client:far"}}}, hdr("X-Request-Id", "client:far"))
	require.Equal(t, 200, q.Status, q.raw)
	require.Equal(t, bare(okReq), q.field(t, "client_request_id"))
	calls := es.searches()
	require.Len(t, calls, before+1, "one _search per read")
	last := calls[len(calls)-1]
	require.Equal(t, "POST", last.method)
	require.Contains(t, last.query, "ignore_unavailable=true")
	require.Equal(t, indexOf(b.at), last.indices[0], "the row's month first")
	require.Contains(t, last.indices, legacyIndexOf(b.at), "and the earlier default's index of that month")
	require.LessOrEqual(t, len(last.indices), 4, "two months at most, of the two names")
	for _, idx := range last.indices {
		require.True(t, strings.HasPrefix(idx, "gatex-body-log-") || strings.HasPrefix(idx, "sub2api-gateway-body-log-"), idx)
	}
	require.Contains(t, last.body, `"`+bare(okReq)+`"`)
	require.NotContains(t, last.body, "client:")
	require.NotContains(t, last.body, "far")
	require.NotContains(t, last.body, "evil")
	audited := b.audits()

	// Elasticsearch answers 500, hangs, or is gone: 503 within the read timeout.
	es.mode.Store("500")
	down := b.body(b.bob, okRow)
	expect(down, 503, "GATEX_REQUEST_LOG_UNAVAILABLE")
	require.Equal(t, "1", down.Header.Get("Retry-After"))
	es.mode.Store("hang")
	start := time.Now()
	expect(b.body(b.bob, okRow), 503, "GATEX_REQUEST_LOG_UNAVAILABLE")
	require.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
	require.Less(t, time.Since(start), 3*time.Second, "bounded by the read timeout")
	// A caller without access gets the plain 404 whatever Elasticsearch does.
	require.Equal(t, missing.raw, b.body(b.erin, okRow).raw)
	es.mode.Store("")
	require.Equal(t, 200, b.body(b.bob, okRow).Status)
	es.close()
	expect(b.body(b.bob, okRow), 503, "GATEX_REQUEST_LOG_UNAVAILABLE")
	require.Equal(t, missing.raw, b.body(b.erin, okRow).raw)

	require.Equal(t, audited+1, b.audits(), "no failure writes an audit entry")
}

func TestRequestBodyFeatureOff(t *testing.T) {
	b := newBodyEnv(t, nil, nil)
	id, _ := b.row(b.mBob.NativeUserID, "client:whatever", b.at)
	for _, s := range []*session{b.bob, b.alice, b.erin, b.adm} {
		for _, row := range []int64{id, 999999} {
			r := b.body(s, row)
			require.Equal(t, 404, r.Status, r.raw)
			require.Equal(t, "GATEX_REQUEST_LOG_DISABLED", r.Reason)
		}
		enabled, _ := b.caps(s)
		require.False(t, enabled)
	}
	require.Zero(t, b.audits())

	st := b.do("GET", base+"/admin/request-log/stats", b.adm.jwt, nil)
	require.Equal(t, 200, st.Status, st.raw)
	require.Equal(t, false, st.field(t, "enabled"))
}

func TestRequestLogStatsEndpoint(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	path := base + "/admin/request-log/stats"
	r := b.do("GET", path, b.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var stats map[string]any
	r.into(t, &stats)
	keys := []string{}
	for k := range stats {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{"enabled", "enqueued", "dropped_full", "dropped_circuit", "dropped_budget", "written", "rejected",
		"failed_batches", "inflight_bytes", "queued", "circuit_open", "response_ids_written", "response_ids_dropped"}, keys)
	require.Equal(t, true, stats["enabled"])
	require.Equal(t, false, stats["circuit_open"])
	require.EqualValues(t, 0, stats["enqueued"])

	// Platform admin only.
	for _, s := range []*session{b.alice, b.bob} {
		require.Equal(t, 403, b.do("GET", path, s.jwt, nil).Status)
	}
	require.Equal(t, 401, b.do("GET", path, "", nil).Status)
	require.False(t, strings.Contains(r.raw, "127.0.0.1"), "no Elasticsearch address in the stats")
}

// errorRow inserts a failed request (ops_error_logs) of native with key and
// client request id; 0 / "" leave the columns NULL.
func (b *bodyEnv) errorRow(native, key int64, clientRequestID string, at time.Time) int64 {
	b.t.Helper()
	var user, k any
	if native > 0 {
		user = native
	}
	if key > 0 {
		k = key
	}
	var id int64
	require.NoError(b.t, b.db.QueryRow(`INSERT INTO ops_error_logs (user_id, api_key_id, client_request_id, error_phase, error_type, status_code, created_at)
VALUES ($1, $2, NULLIF($3, ''), 'upstream', 'upstream_error', 502, $4) RETURNING id`, user, k, clientRequestID, at).Scan(&id))
	return id
}

func (b *bodyEnv) errorBody(s *session, id int64) *reply {
	return b.do("GET", fmt.Sprintf("%s/team/error-records/%d/body", base, id), s.jwt, nil)
}

// TestErrorRecordBody: the body of a failed request is reached from its
// ops_error_logs row by client request id, under the same rule as a usage row.
func TestErrorRecordBody(t *testing.T) {
	es := newBodyES(t)
	b := newBodyEnv(t, es, nil)
	_, bobKey := b.row(b.mBob.NativeUserID, "client:bob-key", b.at)
	_, carolKey := b.row(b.mCarol.NativeUserID, "client:carol-key", b.at)
	es.put("err-bob", b.mBob.NativeUserID, bobKey, b.at)
	es.put("err-carol", b.mCarol.NativeUserID, carolKey, b.at)
	bobErr := b.errorRow(b.mBob.NativeUserID, bobKey, "err-bob", b.at)
	carolErr := b.errorRow(b.mCarol.NativeUserID, carolKey, "err-carol", b.at)

	missing := b.errorBody(b.bob, 999999)
	require.Equal(t, 404, missing.Status, missing.raw)
	require.Equal(t, httpapi.ReasonNotFound, missing.Reason)
	for _, a := range []struct {
		who  string
		s    *session
		row  int64
		read bool
	}{
		{"bob own", b.bob, bobErr, true},
		{"erin reads bob", b.erin, bobErr, false},
		{"alice (team admin) reads bob", b.alice, bobErr, true},
		{"frank reads bob", b.frank, bobErr, false},
		{"alice reads carol", b.alice, carolErr, false},
		{"frank reads carol", b.frank, carolErr, true},
		{"bob@beta reads bob@alpha", b.bobB, bobErr, false},
		{"platform reads bob", b.adm, bobErr, true},
		{"platform reads carol", b.adm, carolErr, true},
	} {
		before := b.audits()
		r := b.errorBody(a.s, a.row)
		if a.read {
			require.Equal(t, 200, r.Status, "%s: %s", a.who, r.raw)
			require.Equal(t, before+1, b.audits(), a.who)
			continue
		}
		require.Equal(t, 404, r.Status, "%s: %s", a.who, r.raw)
		require.Equal(t, missing.raw, r.raw, a.who)
		require.Equal(t, before, b.audits(), a.who)
	}
	r := b.errorBody(b.bob, bobErr)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "err-bob", r.field(t, "client_request_id"))
	require.Equal(t, `{"prompt":"err-bob"}`, r.field(t, "request_body"))
	require.Equal(t, map[string]any{"content-type": "application/json", "user-agent": "sdk/1"}, r.field(t, "request_header"))

	// The audit entry names the error row.
	var extra string
	require.NoError(t, b.db.QueryRow(`SELECT metadata::text FROM audit_logs WHERE action = $1 AND path = '/api/v1/gatex/team/error-records/:id/body' ORDER BY gatex_id DESC LIMIT 1`, bodyReadAction).Scan(&extra))
	var x map[string]any
	require.NoError(t, json.Unmarshal([]byte(extra), &x))
	require.Equal(t, "error_record", x["source"])
	require.EqualValues(t, bobErr, x["error_record_id"])
	require.Equal(t, "err-bob", x["error_request_id"])
	require.EqualValues(t, b.mBob.NativeUserID, x["subject_user_id"])
	require.NotContains(t, extra, "prompt")

	expect := func(r *reply, status int, reason string) {
		t.Helper()
		require.Equal(t, status, r.Status, r.raw)
		require.Equal(t, reason, r.Reason, r.raw)
	}
	// No client request id, or a request that never authenticated: no body.
	noID := b.errorRow(b.mBob.NativeUserID, bobKey, "", b.at)
	expect(b.errorBody(b.bob, noID), 404, "GATEX_REQUEST_LOG_NO_DETAIL")
	require.Equal(t, missing.raw, b.errorBody(b.erin, noID).raw)
	anon := b.errorRow(0, 0, "err-anon", b.at)
	expect(b.errorBody(b.adm, anon), 404, "GATEX_REQUEST_LOG_NO_DETAIL")
	require.Equal(t, missing.raw, b.errorBody(b.bob, anon).raw, "a row without an owner is nobody's but the platform's")
	// A row without a key: the user alone decides.
	es.put("err-nokey", b.mBob.NativeUserID, 0, b.at)
	noKey := b.errorRow(b.mBob.NativeUserID, 0, "err-nokey", b.at)
	require.Equal(t, 200, b.errorBody(b.bob, noKey).Status)
	// A document of another user under the row's id is not the row's body.
	es.put("err-mismatch", b.mErin.NativeUserID, bobKey, b.at)
	mismatch := b.errorRow(b.mBob.NativeUserID, bobKey, "err-mismatch", b.at)
	require.Equal(t, missing.raw, b.errorBody(b.bob, mismatch).raw)
	// Not recorded.
	expect(b.errorBody(b.bob, b.errorRow(b.mBob.NativeUserID, bobKey, "err-never", b.at)), 404, "GATEX_REQUEST_LOG_NOT_RECORDED")

	// A usage row and an error row of one request reach the same document.
	usageRow, usageReq := b.recorded(b.mBob.NativeUserID)
	var usageKey int64
	require.NoError(t, b.db.QueryRow(`SELECT api_key_id FROM usage_logs WHERE id = $1`, usageRow).Scan(&usageKey))
	twin := b.errorRow(b.mBob.NativeUserID, usageKey, bare(usageReq), b.at)
	u, e := b.body(b.bob, usageRow), b.errorBody(b.bob, twin)
	require.Equal(t, 200, u.Status, u.raw)
	require.Equal(t, 200, e.Status, e.raw)
	require.Equal(t, u.raw, e.raw)

	for _, bad := range []string{"0", "abc", "-1", "err-bob"} {
		require.Equal(t, 400, b.do("GET", base+"/team/error-records/"+bad+"/body", b.adm.jwt, nil).Status, bad)
	}
	require.Equal(t, 401, b.do("GET", fmt.Sprintf("%s/team/error-records/%d/body", base, bobErr), "", nil).Status)
}

func TestErrorRecordBodyFeatureOff(t *testing.T) {
	b := newBodyEnv(t, nil, nil)
	id := b.errorRow(b.mBob.NativeUserID, 0, "err-x", b.at)
	r := b.errorBody(b.bob, id)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_REQUEST_LOG_DISABLED", r.Reason)
}

// TestRequestLogRetentionEndpoint: the 日志清理 policy of the 系统设置 page.
func TestRequestLogRetentionEndpoint(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	path := base + "/admin/request-log/retention"
	r := b.do("GET", path, b.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var got map[string]any
	r.into(t, &got)
	keys := []string{}
	for k := range got {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{"available", "enabled", "retention_days", "running", "needs_attention", "started_at", "finished_at",
		"last_success_at", "cutoff", "deleted", "missing_timestamp", "error", "updated_at", "next_run_at"}, keys)
	// AIStack's defaults: on, 7 days.
	require.Equal(t, true, got["available"])
	require.Equal(t, true, got["enabled"])
	require.EqualValues(t, 7, got["retention_days"])
	require.Equal(t, false, got["running"])
	require.Nil(t, got["updated_at"])
	next, err := time.Parse(time.RFC3339, got["next_run_at"].(string))
	require.NoError(t, err)
	require.Equal(t, 2, next.In(time.FixedZone("UTC+8", 8*3600)).Hour(), "02:00 Beijing time")
	require.True(t, next.After(time.Now()))

	u := b.do("PUT", path, b.adm.jwt, map[string]any{"enabled": false, "retention_days": 30})
	require.Equal(t, 200, u.Status, u.raw)
	require.Equal(t, false, u.field(t, "enabled"))
	require.EqualValues(t, 30, u.field(t, "retention_days"))
	require.Nil(t, u.field(t, "next_run_at"), "off: no next round")
	require.NotNil(t, u.field(t, "updated_at"))
	var (
		enabled bool
		days    int
		by      int64
	)
	require.NoError(t, b.db.QueryRow(`SELECT enabled, retention_days, updated_by FROM gatex_request_log_retention WHERE id = 1`).Scan(&enabled, &days, &by))
	require.Equal(t, []any{false, 30, b.adm.native}, []any{enabled, days, by})
	require.EqualValues(t, 30, b.do("GET", path, b.adm.jwt, nil).field(t, "retention_days"))

	for _, bad := range []map[string]any{
		{"enabled": true},
		{"retention_days": 7},
		{"enabled": true, "retention_days": 0},
		{"enabled": true, "retention_days": 3651},
		{"enabled": true, "retention_days": 1.5},
		{"enabled": true, "retention_days": "7"},
		{"enabled": "yes", "retention_days": 7},
	} {
		r := b.do("PUT", path, b.adm.jwt, bad)
		require.Equal(t, 400, r.Status, "%v: %s", bad, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason, "%v", bad)
	}
	require.EqualValues(t, 30, b.do("GET", path, b.adm.jwt, nil).field(t, "retention_days"), "a refused write changes nothing")
	require.Equal(t, 200, b.do("PUT", path, b.adm.jwt, map[string]any{"enabled": true, "retention_days": 3650}).Status)

	// Platform admin only.
	for _, s := range []*session{b.alice, b.bob} {
		require.Equal(t, 403, b.do("GET", path, s.jwt, nil).Status)
		require.Equal(t, 403, b.do("PUT", path, s.jwt, map[string]any{"enabled": true, "retention_days": 7}).Status)
	}
	require.Equal(t, 401, b.do("GET", path, "", nil).Status)
}

func TestRequestLogRetentionWhenOff(t *testing.T) {
	b := newBodyEnv(t, nil, nil)
	r := b.do("GET", base+"/admin/request-log/retention", b.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, false, r.field(t, "available"))
	require.Nil(t, r.field(t, "next_run_at"))
	// The policy can still be set; it applies once the request log is on.
	require.Equal(t, 200, b.do("PUT", base+"/admin/request-log/retention", b.adm.jwt, map[string]any{"enabled": true, "retention_days": 14}).Status)
}
