//go:build integration

package gatex_test

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/reqlog"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// callRow is the part of a list row these tests read.
type callRow struct {
	ID            int64   `json:"id"`
	ResponseID    *string `json:"response_id"`
	StatusCode    *int    `json:"status_code"`
	ClientAborted *bool   `json:"client_aborted"`
}

type callPage struct {
	Items []callRow `json:"items"`
	Total *int64    `json:"total"`
}

func (p callPage) ids() []int64 {
	out := []int64{}
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func (p callPage) byID(id int64) callRow {
	for _, it := range p.Items {
		if it.ID == id {
			return it
		}
	}
	return callRow{}
}

// respond records a response of a usage row directly (what the tap writes);
// client_aborted stays NULL, as on the rows written before it existed.
func respond(t *testing.T, e *env, usageID int64, responseID any, status int) {
	t.Helper()
	_, err := e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, response_id, status_code, created_at)
SELECT request_id, api_key_id, $2, $3, created_at FROM usage_logs WHERE id = $1`, usageID, responseID, status)
	require.NoError(t, err)
}

// markAborted sets client_aborted on the recorded response of a usage row.
func markAborted(t *testing.T, e *env, usageID int64, aborted bool) {
	t.Helper()
	res, err := e.db.Exec(`UPDATE gatex_response_ids x SET client_aborted = $2 FROM usage_logs ul
WHERE ul.id = $1 AND x.request_id = ul.request_id AND x.api_key_id = ul.api_key_id`, usageID, aborted)
	require.NoError(t, err)
	n, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// TestResponseIDsOnCallLists: the team list, the platform list and the team
// detail carry response_id and status_code, null when unknown, and filter on a
// case-insensitive part of the response id.
func TestResponseIDsOnCallLists(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	b2 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	d1 := u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	c1 := u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)
	respond(t, u.env, a1, "chatcmpl-AbcDEF_123", 200)
	respond(t, u.env, b1, "msg_01XyZ%done", 200)
	respond(t, u.env, b2, nil, 200) // the answer carried no id
	respond(t, u.env, c1, "resp_carol_abc", 200)
	markAborted(t, u.env, a1, true) // the client left half way
	markAborted(t, u.env, b1, false)
	// A record of the same request id but another key never joins.
	_, err := u.db.Exec(`UPDATE gatex_response_ids SET api_key_id = api_key_id + 1000 WHERE request_id = (SELECT request_id FROM usage_logs WHERE id = $1)`, c1)
	require.NoError(t, err)

	team := func(query string) callPage {
		t.Helper()
		r := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s&subtree=1&%s", base, u.alpha, u.rng, query), u.as.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p callPage
		r.into(t, &p)
		return p
	}
	platform := func(query string) callPage {
		t.Helper()
		r := u.do("GET", base+"/admin/usage-records?"+u.rng+"&"+query, u.adm.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p callPage
		r.into(t, &p)
		return p
	}

	// The fields: the recorded values; null where nothing was recorded.
	for name, p := range map[string]callPage{"team": team(""), "platform": platform("")} {
		require.Equal(t, "chatcmpl-AbcDEF_123", *p.byID(a1).ResponseID, name)
		require.Equal(t, 200, *p.byID(a1).StatusCode, name)
		require.Nil(t, p.byID(b2).ResponseID, name)
		require.Equal(t, 200, *p.byID(b2).StatusCode, name)
		require.Nil(t, p.byID(d1).ResponseID, name)
		require.Nil(t, p.byID(d1).StatusCode, name, "never observed: no status is made up")
		require.True(t, *p.byID(a1).ClientAborted, name)
		require.False(t, *p.byID(b1).ClientAborted, name)
		require.Nil(t, p.byID(b2).ClientAborted, name, "recorded before client_aborted existed")
		require.Nil(t, p.byID(d1).ClientAborted, name)
	}
	cr := platform("").byID(c1)
	require.Nil(t, cr.ResponseID, "a record of another key is not this row's")
	require.Nil(t, cr.StatusCode)

	// The filter: a part of the id, any case; LIKE characters match themselves.
	for query, want := range map[string][]int64{
		"response_id=abcdef":                      {a1},
		"response_id=ABCDEF_1":                    {a1},
		"response_id=chatcmpl-":                   {a1},
		"response_id=msg_01xyz":                   {b1},
		"response_id=" + url.QueryEscape("%done"): {b1},
		"response_id=" + url.QueryEscape("%"):     {b1},
		"response_id=_":                           {b1, a1},
		"response_id=a_c":                         {}, // unescaped `_` would find the "Abc" of chatcmpl-AbcDEF_123
		"response_id=f_1":                         {a1},
		"response_id=" + url.QueryEscape(`\`):     {},
		"response_id=resp_carol":                  {},
		"response_id=nothing":                     {},
		"response_id=abc&model=gpt-y":             {},
		"response_id=_&with_total=1":              {b1, a1},
	} {
		require.Equal(t, want, team(query).ids(), "team: "+query)
		require.Equal(t, want, platform(query).ids(), "platform: "+query)
	}
	// Empty is no filter.
	require.Equal(t, []int64{d1, b2, b1, a1}, team("response_id=").ids())
	require.Equal(t, []int64{c1, d1, b2, b1, a1}, platform("response_id=").ids())
	require.EqualValues(t, 2, *team("response_id=_&with_total=1").Total, "the count applies the filter")
	require.EqualValues(t, 2, *platform("response_id=_&with_total=1").Total)
	// The platform list without a team: every user.
	require.Equal(t, []int64{a1}, platform("response_id=AbC").ids())
	require.Equal(t, []int64{b1}, platform(fmt.Sprintf("response_id=msg&user_id=%d", u.bob.NativeUserID)).ids())

	// The team detail.
	r := u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, a1), u.as.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "chatcmpl-AbcDEF_123", r.field(t, "response_id"))
	require.EqualValues(t, 200, r.field(t, "status_code"))
	require.Equal(t, true, r.field(t, "client_aborted"))
	r = u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, d1), u.as.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Nil(t, r.field(t, "response_id"))
	require.Nil(t, r.field(t, "status_code"))
	require.Nil(t, r.field(t, "client_aborted"))

	// Too long a filter is refused, like the other text filters.
	long := strings.Repeat("x", 256)
	for _, path := range []string{fmt.Sprintf("%s/team/teams/%d/usage-records?%s", base, u.alpha, u.rng), base + "/admin/usage-records?" + u.rng} {
		bad := u.do("GET", path+"&response_id="+long, u.adm.jwt, nil)
		require.Equal(t, 400, bad.Status, bad.raw)
	}

	// The filter is served by the trigram index (pg_trgm is available on the
	// test server).
	require.Equal(t, 1, u.count(`SELECT COUNT(*) FROM pg_indexes WHERE tablename = 'gatex_response_ids' AND indexname = 'idx_gatex_response_ids_response_id_trgm'`))
}

// TestCallListRequestIDAndStreamFilters: on both lists the request id matches
// exactly, as given or with "client:" in front (the lists show the bare id),
// and stream narrows to the effective stream flag.
func TestCallListRequestIDAndStreamFilters(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	d1 := u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	_, err := u.db.Exec(`UPDATE usage_logs SET request_id = 'client:5f0c-UUID-a1' WHERE id = $1`, a1)
	require.NoError(t, err)
	_, err = u.db.Exec(`UPDATE usage_logs SET request_type = 1, stream = FALSE WHERE id = $1`, b1) // sync
	require.NoError(t, err)
	var b1Req string
	require.NoError(t, u.db.QueryRow(`SELECT request_id FROM usage_logs WHERE id = $1`, b1).Scan(&b1Req))

	list := func(platform bool, query string) *reply {
		t.Helper()
		if platform {
			return u.do("GET", base+"/admin/usage-records?"+u.rng+"&"+query, u.adm.jwt, nil)
		}
		return u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s&subtree=1&%s", base, u.alpha, u.rng, query), u.as.jwt, nil)
	}
	for _, platform := range []bool{false, true} {
		name := map[bool]string{false: "team", true: "platform"}[platform]
		for query, want := range map[string][]int64{
			"request_id=5f0c-UUID-a1":                                     {a1},
			"request_id=" + url.QueryEscape("client:5f0c-UUID-a1"):        {a1},
			"request_id=" + b1Req:                                         {b1},
			"request_id=" + url.QueryEscape("client:"+b1Req):              {},
			"request_id=5f0c-UUID":                                        {},
			"request_id=5f0c-uuid-a1":                                     {},
			"request_id=" + url.QueryEscape("client:client:5f0c-UUID-a1"): {},
			"request_id=5f0c-UUID-a1&model=gpt-y":                         {},
			"request_id=5f0c-UUID-a1&with_total=1":                        {a1},
			"stream=true":                                                 {d1, a1},
			"stream=1":                                                    {d1, a1},
			"stream=false":                                                {b1},
			"stream=false&model=claude-x":                                 {},
			"stream=":                                                     {d1, b1, a1},
		} {
			r := list(platform, query)
			require.Equal(t, 200, r.Status, r.raw)
			var p callPage
			r.into(t, &p)
			require.Equal(t, want, p.ids(), name+": "+query)
		}
		r := list(platform, "stream=maybe")
		require.Equal(t, 400, r.Status, name+": "+r.raw)
		r = list(platform, "stream=false&with_total=1")
		require.Equal(t, 200, r.Status, r.raw)
		var p callPage
		r.into(t, &p)
		require.EqualValues(t, 1, *p.Total, name+": the count applies stream")
	}
	// On the platform list stream and request_type go together (both apply).
	for query, want := range map[string][]int64{
		"request_type=sync&stream=false":   {b1},
		"request_type=sync&stream=true":    {},
		"request_type=stream&stream=true":  {d1, a1},
		"request_type=stream&stream=false": {},
	} {
		r := list(true, query)
		require.Equal(t, 200, r.Status, r.raw)
		var p callPage
		r.into(t, &p)
		require.Equal(t, want, p.ids(), query)
	}
}

// TestCallListClientAbortedFilter: on both lists client_aborted=true keeps the
// calls recorded as aborted and false the calls recorded as not; calls with
// nothing recorded (never observed, or before gatex_0033) match neither. The
// count and the cursor apply it, other filters combine with it, and a record of
// another key never counts.
func TestCallListClientAbortedFilter(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	b2 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	d1 := u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	c1 := u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)
	c2 := u.seed(u.carol.NativeUserID, "gpt-y", 10, 1, 5*time.Minute)
	respond(t, u.env, a1, "chatcmpl-aborted", 200)
	respond(t, u.env, b1, "msg_kept", 200)
	respond(t, u.env, b2, "msg_aborted", 200)
	respond(t, u.env, c1, "resp_other_key", 200)
	respond(t, u.env, c2, nil, 200) // recorded before client_aborted existed
	markAborted(t, u.env, a1, true)
	markAborted(t, u.env, b1, false)
	markAborted(t, u.env, b2, true)
	markAborted(t, u.env, c1, true)
	// d1 was never observed. c1's record is of another key: it never joins.
	_, err := u.db.Exec(`UPDATE gatex_response_ids SET api_key_id = api_key_id + 1000 WHERE request_id = (SELECT request_id FROM usage_logs WHERE id = $1)`, c1)
	require.NoError(t, err)

	list := func(platform bool, query string) callPage {
		t.Helper()
		var r *reply
		if platform {
			r = u.do("GET", base+"/admin/usage-records?"+u.rng+"&"+query, u.adm.jwt, nil)
		} else {
			r = u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s&subtree=1&%s", base, u.alpha, u.rng, query), u.as.jwt, nil)
		}
		require.Equal(t, 200, r.Status, r.raw)
		var p callPage
		r.into(t, &p)
		return p
	}
	for _, platform := range []bool{false, true} {
		name := map[bool]string{false: "team", true: "platform"}[platform]
		for query, want := range map[string][]int64{
			"client_aborted=true":                                                   {b2, a1},
			"client_aborted=1":                                                      {b2, a1},
			"client_aborted=false":                                                  {b1},
			"client_aborted=0":                                                      {b1},
			"client_aborted=true&model=claude-x":                                    {b2, a1},
			"client_aborted=true&model=gpt-y":                                       {},
			"client_aborted=true&response_id=msg":                                   {b2},
			"client_aborted=false&response_id=msg":                                  {b1},
			"client_aborted=true&response_id=kept":                                  {},
			"client_aborted=true&sort_order=asc":                                    {a1, b2},
			"client_aborted=true&with_total=1":                                      {b2, a1},
			"client_aborted=false&stream=true":                                      {b1},
			"client_aborted=false&stream=false":                                     {},
			fmt.Sprintf("client_aborted=true&request_id=%s", reqIDOf(t, u.env, a1)): {a1},
		} {
			require.Equal(t, want, list(platform, query).ids(), name+": "+query)
		}
		require.EqualValues(t, 2, *list(platform, "client_aborted=true&with_total=1").Total, name+": the count applies it")
		require.EqualValues(t, 1, *list(platform, "client_aborted=false&with_total=1").Total, name)

		// The cursor walks the filtered rows.
		first := u.do("GET", map[bool]string{
			false: fmt.Sprintf("%s/team/teams/%d/usage-records?%s&subtree=1&client_aborted=true&page_size=1", base, u.alpha, u.rng),
			true:  base + "/admin/usage-records?" + u.rng + "&client_aborted=true&page_size=1",
		}[platform], map[bool]string{false: u.as.jwt, true: u.adm.jwt}[platform], nil)
		require.Equal(t, 200, first.Status, first.raw)
		var p1 struct {
			callPage
			NextCursor string `json:"next_cursor"`
		}
		first.into(t, &p1)
		require.Equal(t, []int64{b2}, p1.ids(), name)
		require.NotEmpty(t, p1.NextCursor, name)
		require.Equal(t, []int64{a1}, list(platform, "client_aborted=true&page_size=1&cursor="+url.QueryEscape(p1.NextCursor)).ids(), name)
	}
	// On the platform list without a team, carol's rows are listed too: her
	// record of another key and her record without the flag match neither.
	require.Equal(t, []int64{c2, c1, d1, b2, b1, a1}, list(true, "").ids())
	require.Equal(t, []int64{b2, a1}, list(true, "client_aborted=true").ids())
	require.Equal(t, []int64{b1}, list(true, "client_aborted=false").ids())
	// One user (the per-id form for false, the single scan for true).
	require.Equal(t, []int64{b2}, list(true, fmt.Sprintf("client_aborted=true&user_id=%d", u.bob.NativeUserID)).ids())
	require.Equal(t, []int64{b1}, list(true, fmt.Sprintf("client_aborted=false&user_id=%d", u.bob.NativeUserID)).ids())
	require.Equal(t, []int64{}, list(true, fmt.Sprintf("client_aborted=true&user_id=%d", u.carol.NativeUserID)).ids())
	require.Equal(t, []int64{b2, a1}, list(true, fmt.Sprintf("client_aborted=true&team_id=%d&subtree=1", u.alpha)).ids())
	// The summary cards total the same rows: a1 (1.25) and b2 (0).
	teamSum, _ := u.summary(u.as, fmt.Sprintf("/team/teams/%d/usage-records/summary", u.alpha), "subtree=1&client_aborted=true")
	platSum, _ := u.summary(u.adm, "/admin/usage-records/summary", "client_aborted=true")
	for name, s := range map[string]recordSummary{"team": teamSum, "platform": platSum} {
		require.EqualValues(t, 2, s.Requests, name)
		require.InDelta(t, 1.25, s.ActualCost, 1e-9, name)
	}
	kept, _ := u.summary(u.adm, "/admin/usage-records/summary", "client_aborted=false")
	require.EqualValues(t, 1, kept.Requests)
	require.InDelta(t, 0.5, kept.ActualCost, 1e-9)

	// Empty is no filter; anything but a boolean is refused.
	require.Equal(t, []int64{d1, b2, b1, a1}, list(false, "client_aborted=").ids())
	for _, path := range []string{fmt.Sprintf("%s/team/teams/%d/usage-records?%s", base, u.alpha, u.rng), base + "/admin/usage-records?" + u.rng} {
		bad := u.do("GET", path+"&client_aborted=maybe", u.adm.jwt, nil)
		require.Equal(t, 400, bad.Status, bad.raw)
	}

	// The aborted calls are read through the partial index of gatex_0034.
	require.Equal(t, 1, u.count(`SELECT COUNT(*) FROM pg_indexes WHERE tablename = 'gatex_response_ids'
  AND indexname = 'idx_gatex_response_ids_aborted' AND indexdef LIKE '%WHERE client_aborted%'`))
	require.Equal(t, 1, u.count(`SELECT COUNT(*) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
  WHERE c.relname = 'idx_gatex_response_ids_aborted' AND i.indisvalid`))
}

// reqIDOf is the bare client request id of a usage row ("client:" dropped).
func reqIDOf(t *testing.T, e *env, usageID int64) string {
	t.Helper()
	var id string
	require.NoError(t, e.db.QueryRow(`SELECT request_id FROM usage_logs WHERE id = $1`, usageID).Scan(&id))
	return url.QueryEscape(strings.TrimPrefix(id, "client:"))
}

// TestOwnUsageExtras: GET /team/me/usage-extras answers the response id and
// status of the caller's own usage rows only (bare or "client:" request id),
// null when unknown, and leaves every other value out.
func TestOwnUsageExtras(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	b2 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	b3 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, 40*time.Minute)
	c1 := u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)
	_, err := u.db.Exec(`UPDATE usage_logs SET request_id = 'client:9b1e-bob-3' WHERE id = $1`, b3)
	require.NoError(t, err)
	respond(t, u.env, a1, "chatcmpl-alice", 200)
	respond(t, u.env, b1, "chatcmpl-Bob1", 200)
	respond(t, u.env, b3, "msg_bob3", 529)
	respond(t, u.env, c1, "resp_carol", 200)
	markAborted(t, u.env, b3, true)
	markAborted(t, u.env, b1, false)
	// b2: never observed.
	reqID := func(id int64) string {
		var v string
		require.NoError(t, u.db.QueryRow(`SELECT request_id FROM usage_logs WHERE id = $1`, id).Scan(&v))
		return v
	}
	type extra struct {
		RequestID     string  `json:"request_id"`
		ResponseID    *string `json:"response_id"`
		StatusCode    *int    `json:"status_code"`
		ClientAborted *bool   `json:"client_aborted"`
	}
	ask := func(s *session, query string) (map[string]extra, *reply) {
		t.Helper()
		r := u.do("GET", base+"/team/me/usage-extras?"+query, s.jwt, nil)
		if r.Status != 200 {
			return nil, r
		}
		var body struct {
			Items []extra `json:"items"`
		}
		r.into(t, &body)
		out := map[string]extra{}
		for _, it := range body.Items {
			_, dup := out[it.RequestID]
			require.False(t, dup, "one item per value: %s", it.RequestID)
			out[it.RequestID] = it
		}
		return out, r
	}
	ids := strings.Join([]string{reqID(a1), reqID(b1), reqID(b2), "9b1e-bob-3", "client:9b1e-bob-3", reqID(c1), "no-such-id", reqID(b1)}, ",")

	got, r := ask(u.bs, "request_ids="+url.QueryEscape(ids))
	require.NotNil(t, got, r.raw)
	require.Len(t, got, 4, "bob's own rows only: %v", got)
	require.Equal(t, "chatcmpl-Bob1", *got[reqID(b1)].ResponseID)
	require.Equal(t, 200, *got[reqID(b1)].StatusCode)
	require.False(t, *got[reqID(b1)].ClientAborted)
	require.Contains(t, got, reqID(b2))
	require.Nil(t, got[reqID(b2)].ResponseID, "never observed")
	require.Nil(t, got[reqID(b2)].StatusCode, "no status is made up")
	require.Nil(t, got[reqID(b2)].ClientAborted)
	for _, v := range []string{"9b1e-bob-3", "client:9b1e-bob-3"} {
		require.Equal(t, "msg_bob3", *got[v].ResponseID, v)
		require.Equal(t, 529, *got[v].StatusCode, v)
		require.True(t, *got[v].ClientAborted, v)
	}
	// Repeated parameters work like the comma form.
	got, r = ask(u.bs, "request_ids="+reqID(b1)+"&request_ids=9b1e-bob-3")
	require.Len(t, got, 2, r.raw)

	// Own rows only, whatever the role: a team admin or the platform admin
	// asking for bob's rows gets nothing.
	for _, s := range []*session{u.as, u.adm} {
		got, r = ask(s, "request_ids="+url.QueryEscape(reqID(b1)+",9b1e-bob-3"))
		require.NotNil(t, got, r.raw)
		require.Empty(t, got)
	}
	got, r = ask(u.as, "request_ids="+reqID(a1))
	require.Equal(t, "chatcmpl-alice", *got[reqID(a1)].ResponseID, r.raw)

	// The cap is one page (100 values, duplicates counted once).
	many := make([]string, 0, 101)
	for i := 0; i < 100; i++ {
		many = append(many, fmt.Sprintf("x-%d", i))
	}
	_, r = ask(u.bs, "request_ids="+url.QueryEscape(strings.Join(append(many, "x-0", " ", reqID(b1)), ",")))
	require.Equal(t, 400, r.Status, "101 distinct values: "+r.raw)
	got, r = ask(u.bs, "request_ids="+url.QueryEscape(strings.Join(append(many[:99], "x-0", reqID(b1)), ",")))
	require.Len(t, got, 1, r.raw)
	for _, query := range []string{"", "request_ids=", "request_ids=" + url.QueryEscape(" , "), "request_ids=" + strings.Repeat("y", 256)} {
		_, r = ask(u.bs, query)
		require.Equal(t, 400, r.Status, query+": "+r.raw)
	}
	r = u.do("GET", base+"/team/me/usage-extras?request_ids=x", "", nil)
	require.Equal(t, 401, r.Status, r.raw)
}

// TestResponseIDsEndToEnd: calls through the tapped gateway chain land in
// gatex_response_ids and show on the call lists with the id the client was
// sent and the status it was answered with.
func TestResponseIDsEndToEnd(t *testing.T) {
	b := newBodyEnv(t, newBodyES(t), nil)
	require.True(t, servermiddleware.GatexGatewayTapInstalled(), "the request log is on")
	var key int64
	require.NoError(t, b.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-e2e','e2e') RETURNING id`, b.mBob.NativeUserID).Scan(&key))

	var mu sync.Mutex
	ids := map[string]string{} // path -> client request id
	gw := gin.New()
	gw.Use(servermiddleware.GatexGatewayTap(servermiddleware.ClientRequestID()))
	gw.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: key, UserID: b.mBob.NativeUserID})
		c.Next()
	})
	gw.Use(func(c *gin.Context) {
		id, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		mu.Lock()
		ids[c.Request.URL.Path] = id
		mu.Unlock()
		c.Next()
	})
	gw.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Data(200, "application/json", []byte(`{"id":"chatcmpl-E2Ejson","object":"chat.completion","choices":[]}`))
	})
	gw.POST("/v1/responses", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_E2Esse\"}}\n\n")
		c.Writer.Flush()
		_, _ = c.Writer.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_E2Esse\"}}\n\n")
	})
	gw.POST("/v1/messages", func(c *gin.Context) {
		c.Data(529, "application/json", []byte(`{"type":"error","error":{"type":"overloaded_error"}}`))
	})
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)
	for _, path := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages"} {
		resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(`{"model":"m"}`))
		require.NoError(t, err)
		_ = resp.Body.Close()
	}
	// The usage rows upstream writes for these calls ("client:" + the id).
	rows := map[string]int64{}
	for path, id := range ids {
		var row int64
		require.NoError(t, b.db.QueryRow(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, total_cost, actual_cost, request_type, stream, created_at)
VALUES ($1,$2,$3,$4,'m',1,1,0.1,0.1,2,TRUE,NOW()) RETURNING id`, b.mBob.NativeUserID, key, b.acct, "client:"+id).Scan(&row))
		rows[path] = row
	}
	require.Len(t, rows, 3)
	require.Eventually(t, func() bool { return b.count(`SELECT COUNT(*) FROM gatex_response_ids`) == 3 }, 5*time.Second, 20*time.Millisecond,
		"the records were not written")

	rng := url.Values{"start": {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, "end": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}.Encode()
	r := b.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s", base, b.alpha, rng), b.alice.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var p callPage
	r.into(t, &p)
	chat, sse, failed := p.byID(rows["/v1/chat/completions"]), p.byID(rows["/v1/responses"]), p.byID(rows["/v1/messages"])
	require.Equal(t, "chatcmpl-E2Ejson", *chat.ResponseID)
	require.Equal(t, 200, *chat.StatusCode)
	require.Equal(t, "resp_E2Esse", *sse.ResponseID)
	require.Equal(t, 200, *sse.StatusCode)
	require.Nil(t, failed.ResponseID)
	require.Equal(t, 529, *failed.StatusCode, "the status written to the client")

	r = b.do("GET", base+"/admin/usage-records?"+rng+"&response_id=e2eSSE", b.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &p)
	require.Equal(t, []int64{rows["/v1/responses"]}, p.ids())

	st := b.do("GET", base+"/admin/request-log/stats", b.adm.jwt, nil)
	require.EqualValues(t, 3, st.field(t, "response_ids_written"))
	require.EqualValues(t, 0, st.field(t, "response_ids_dropped"))
}

// TestResponseIDsWithoutRequestLog: with the request log off (no
// Elasticsearch) the gateway still records the response id, the status and
// whether the client left. A stream the client abandoned half way shows on the
// lists, beside its billed usage row, as answered 200 and client_aborted.
func TestResponseIDsWithoutRequestLog(t *testing.T) {
	b := newBodyEnv(t, nil, nil)
	require.True(t, servermiddleware.GatexGatewayTapInstalled(), "the response tap runs without the request log")
	st := b.do("GET", base+"/admin/request-log/stats", b.adm.jwt, nil)
	require.Equal(t, 200, st.Status, st.raw)
	require.Equal(t, false, st.field(t, "enabled"), "the request log itself is off")
	var key int64
	require.NoError(t, b.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-noes','noes') RETURNING id`, b.mBob.NativeUserID).Scan(&key))

	var mu sync.Mutex
	ids := map[string]string{} // path -> client request id
	handlerDone := make(chan struct{})
	gw := gin.New()
	gw.Use(servermiddleware.GatexGatewayTap(servermiddleware.ClientRequestID()))
	gw.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: key, UserID: b.mBob.NativeUserID})
		c.Next()
	})
	gw.Use(func(c *gin.Context) {
		id, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		mu.Lock()
		ids[c.Request.URL.Path] = id
		mu.Unlock()
		c.Next()
	})
	gw.POST("/v1/chat/completions", func(c *gin.Context) {
		c.Data(200, "application/json", []byte(`{"id":"chatcmpl-NoES","object":"chat.completion","choices":[]}`))
	})
	gw.POST("/v1/messages", func(c *gin.Context) {
		defer close(handlerDone)
		c.Header("Content-Type", "text/event-stream")
		_, _ = c.Writer.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_left\"}}\n\n")
		c.Writer.Flush()
		for {
			select {
			case <-c.Request.Context().Done():
				// The gateway reads the upstream on for the usage.
				time.Sleep(20 * time.Millisecond)
				return
			case <-time.After(2 * time.Millisecond):
			}
			if _, err := c.Writer.WriteString("event: ping\ndata: {\"type\":\"ping\"}\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		}
	})
	srv := httptest.NewServer(gw)
	t.Cleanup(srv.Close)

	resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"model":"m"}`))
	require.NoError(t, err)
	_ = resp.Body.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/messages", strings.NewReader(`{"model":"m","stream":true}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err = srv.Client().Do(req)
	require.NoError(t, err)
	_, err = bufio.NewReader(resp.Body).ReadString('\n')
	require.NoError(t, err)
	cancel() // the client walks away mid-stream
	_ = resp.Body.Close()
	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not notice the abort")
	}

	rows := map[string]int64{}
	for path, id := range ids {
		var row int64
		require.NoError(t, b.db.QueryRow(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, total_cost, actual_cost, request_type, stream, created_at)
VALUES ($1,$2,$3,$4,'m',1,1,0.1,0.1,2,TRUE,NOW()) RETURNING id`, b.mBob.NativeUserID, key, b.acct, "client:"+id).Scan(&row))
		rows[path] = row
	}
	require.Len(t, rows, 2)
	require.Eventually(t, func() bool { return b.count(`SELECT COUNT(*) FROM gatex_response_ids`) == 2 }, 5*time.Second, 20*time.Millisecond,
		"the records were not written")

	rng := url.Values{"start": {time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, "end": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}.Encode()
	r := b.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s", base, b.alpha, rng), b.alice.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var p callPage
	r.into(t, &p)
	done, left := p.byID(rows["/v1/chat/completions"]), p.byID(rows["/v1/messages"])
	require.Equal(t, "chatcmpl-NoES", *done.ResponseID)
	require.Equal(t, 200, *done.StatusCode)
	require.False(t, *done.ClientAborted)
	require.Equal(t, "msg_left", *left.ResponseID)
	require.Equal(t, 200, *left.StatusCode, "the status was sent before the client left")
	require.True(t, *left.ClientAborted)

	// The caller's own list (upstream's GET /usage plus GateX's extras).
	r = b.do("GET", base+"/team/me/usage-extras?request_ids="+ids["/v1/messages"], b.bob.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var extras struct {
		Items []struct {
			ClientAborted *bool `json:"client_aborted"`
		} `json:"items"`
	}
	r.into(t, &extras)
	require.Len(t, extras.Items, 1, r.raw)
	require.True(t, *extras.Items[0].ClientAborted)
}

// TestResponseStoreWritesAndPrunes: batches are written once per request id,
// an empty response id is NULL, and the rows older than usage_logs are pruned.
func TestResponseStoreWritesAndPrunes(t *testing.T) {
	e := newEnv(t, envOpts{})
	st := reqlog.NewResponseStore(e.svcDB, nil)
	st.Start()
	at := time.Now().UTC().Truncate(time.Millisecond)
	st.Record(reqlog.ResponseRecord{RequestID: "client:a", APIKeyID: 1, ResponseID: "chatcmpl-a", StatusCode: 200, At: at})
	st.Record(reqlog.ResponseRecord{RequestID: "client:a", APIKeyID: 1, ResponseID: "chatcmpl-again", StatusCode: 500, At: at})
	st.Record(reqlog.ResponseRecord{RequestID: "client:b", APIKeyID: 2, StatusCode: 404, ClientAborted: true, At: at})
	st.Record(reqlog.ResponseRecord{}) // no request id: ignored
	require.Eventually(t, func() bool { return e.count(`SELECT COUNT(*) FROM gatex_response_ids`) == 2 }, 5*time.Second, 20*time.Millisecond)
	var (
		respID *string
		status int
		when   time.Time
	)
	var aborted *bool
	require.NoError(t, e.db.QueryRow(`SELECT response_id, status_code, client_aborted, created_at FROM gatex_response_ids WHERE request_id = 'client:a'`).Scan(&respID, &status, &aborted, &when))
	require.Equal(t, "chatcmpl-a", *respID, "the first record of a request id stays")
	require.Equal(t, 200, status)
	require.False(t, *aborted, "written as FALSE, not left NULL")
	require.True(t, when.Equal(at), "%v != %v", when, at)
	require.NoError(t, e.db.QueryRow(`SELECT response_id, status_code, client_aborted FROM gatex_response_ids WHERE request_id = 'client:b'`).Scan(&respID, &status, &aborted))
	require.Nil(t, respID)
	require.Equal(t, 404, status)
	require.True(t, *aborted)
	require.EqualValues(t, 3, st.Stats().Written)
	require.Zero(t, st.Stats().Dropped)

	// Pruning follows usage_logs: nothing while it is empty, then whatever is
	// older than its oldest row minus a day.
	_, err := e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at) VALUES
  ('client:old', 1, 200, NOW() - INTERVAL '40 days'), ('client:edge', 1, 200, NOW() - INTERVAL '30 days')`)
	require.NoError(t, err)
	n, err := st.Prune(context.Background())
	require.NoError(t, err)
	require.Zero(t, n, "no usage rows: nothing is known to be gone")
	var user, key, acct int64
	require.NoError(t, e.db.QueryRow(`SELECT id FROM gatex_gateway_users ORDER BY id LIMIT 1`).Scan(&user))
	require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,'sk-prune','p') RETURNING id`, user).Scan(&key))
	require.NoError(t, e.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('a','anthropic','oauth') RETURNING id`).Scan(&acct))
	_, err = e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens, total_cost, actual_cost, created_at)
VALUES ($1,$2,$3,'client:u','m',1,1,0,0,NOW() - INTERVAL '30 days' + INTERVAL '12 hours')`, user, key, acct)
	require.NoError(t, err)
	n, err = st.Prune(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_response_ids WHERE request_id = 'client:old'`))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_response_ids WHERE request_id = 'client:edge'`), "within a day of the oldest usage row")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st.Stop(ctx)
	st.Stop(ctx)
}

// TestRequestBodyReadsAreBudgeted: while a large read is in progress another
// one that does not fit the read budget is answered 503 GATEX_REQUEST_LOG_BUSY
// (with Retry-After); once the first answer is written the budget is back.
func TestRequestBodyReadsAreBudgeted(t *testing.T) {
	es := newBodyES(t)
	// fetchLimit = 6 x (2 x 32 KB + 16 KB) + 1 MB, about 1.5 MB; the read
	// budget is three times that, and a read of a 1.2 MB answer takes 3.6 MB.
	b := newBodyEnv(t, es, func(c *reqlog.Config) {
		c.MaxRequestBytes, c.MaxResponseBytes = 32<<10, 32<<10
		c.ReadTimeout = 2 * time.Second
	})
	id, requestID := b.recorded(b.mBob.NativeUserID)
	es.set(requestID, b.at, "request_body", strings.Repeat("q", 1200<<10))
	es.mode.Store("slow")
	first := make(chan *reply, 1)
	go func() { first <- b.body(b.bob, id) }()
	time.Sleep(150 * time.Millisecond) // the first read holds half its answer
	busy := b.body(b.bob, id)
	require.Equal(t, http.StatusServiceUnavailable, busy.Status, busy.raw)
	require.Equal(t, "GATEX_REQUEST_LOG_BUSY", busy.Reason)
	require.NotEmpty(t, busy.Header.Get("Retry-After"))
	r := <-first
	require.Equal(t, 200, r.Status, r.raw[:min(len(r.raw), 300)])
	r = b.body(b.bob, id)
	require.Equal(t, 200, r.Status, "the first read gave its budget back")
}

// TestRequestBodySlowReaderStarvesNoOne: a reader that does not read its answer
// holds no read budget. While two of bob's reads sit in their writes (his cap),
// a third of his is 503 GATEX_REQUEST_LOG_BUSY, and alice reads an answer the
// budget could not have held next to his two. Once bob's connections are gone,
// so are his reads.
func TestRequestBodySlowReaderStarvesNoOne(t *testing.T) {
	es := newBodyES(t)
	// fetchLimit = 6 x (2 x 4 MB + 16 KB) + 1 MB, about 49 MB; the read budget
	// is three times that, about 147 MB, and a read of a 20 MB answer takes 60 MB.
	b := newBodyEnv(t, es, func(c *reqlog.Config) {
		c.MaxRequestBytes, c.MaxResponseBytes = 4<<20, 4<<20
		c.ReadTimeout = 5 * time.Second
	})
	big := strings.Repeat("q", 20<<20) // far more than the socket buffers hold
	bobRow, bobReq := b.recorded(b.mBob.NativeUserID)
	es.set(bobReq, b.at, "request_body", big)
	aliceRow, aliceReq := b.recorded(b.mAlice.NativeUserID)
	es.set(aliceReq, b.at, "request_body", big)

	srv := b.server()
	slow := []net.Conn{b.stalledRead(srv, b.bob, bobRow), b.stalledRead(srv, b.bob, bobRow)}

	busy := b.body(b.bob, bobRow)
	require.Equal(t, http.StatusServiceUnavailable, busy.Status, busy.raw[:min(len(busy.raw), 300)])
	require.Equal(t, "GATEX_REQUEST_LOG_BUSY", busy.Reason)
	r := b.body(b.alice, aliceRow)
	require.Equal(t, 200, r.Status, r.raw[:min(len(r.raw), 300)])
	require.Len(t, r.field(t, "request_body"), len(big))

	for _, c := range slow {
		_ = c.Close()
	}
	require.Eventually(t, func() bool { return b.body(b.bob, bobRow).Status == 200 }, 10*time.Second, 50*time.Millisecond,
		"bob's cut-off reads were not given back")
}

// TestRequestBodyAnswersBeingWrittenAreBounded: the answers being written share
// a byte budget as large as the read budget. Three 20 MB answers stalled in
// their writes (bob twice, erin once) leave no room for alice's: 503
// GATEX_REQUEST_LOG_BUSY with Retry-After, unaudited. Once erin's connection is
// gone, alice reads.
func TestRequestBodyAnswersBeingWrittenAreBounded(t *testing.T) {
	es := newBodyES(t)
	// fetchLimit = 6 x (2 x 2 MB + 16 KB) + 1 MB, about 25 MB; the read and the
	// answer budgets are three times that, about 75 MB: three 20 MB answers fit,
	// a fourth does not.
	b := newBodyEnv(t, es, func(c *reqlog.Config) {
		c.MaxRequestBytes, c.MaxResponseBytes = 2<<20, 2<<20
		c.ReadTimeout = 5 * time.Second
	})
	big := strings.Repeat("q", 20<<20)
	row := func(native int64) int64 {
		id, requestID := b.recorded(native)
		es.set(requestID, b.at, "request_body", big)
		return id
	}
	bobRow, erinRow, aliceRow := row(b.mBob.NativeUserID), row(b.mErin.NativeUserID), row(b.mAlice.NativeUserID)

	srv := b.server()
	bob1, bob2 := b.stalledRead(srv, b.bob, bobRow), b.stalledRead(srv, b.bob, bobRow)
	erin := b.stalledRead(srv, b.erin, erinRow)
	audits := b.audits()

	busy := b.body(b.alice, aliceRow)
	require.Equal(t, http.StatusServiceUnavailable, busy.Status, busy.raw[:min(len(busy.raw), 300)])
	require.Equal(t, "GATEX_REQUEST_LOG_BUSY", busy.Reason)
	require.NotEmpty(t, busy.Header.Get("Retry-After"))
	require.Equal(t, audits, b.audits(), "a read that is not handed out is not audited")

	_ = erin.Close()
	var r *reply
	require.Eventually(t, func() bool { r = b.body(b.alice, aliceRow); return r.Status == 200 }, 10*time.Second, 50*time.Millisecond,
		"erin's cut-off answer was not given back")
	require.Len(t, r.field(t, "request_body"), len(big))
	_ = bob1.Close()
	_ = bob2.Close()
}

// server serves the router over a real connection, behind the server's
// per-write timeout as in production.
func (b *bodyEnv) server() *httptest.Server {
	srv := httptest.NewServer(pkghttputil.WithWriteTimeout(b.router, time.Minute))
	b.t.Cleanup(srv.Close)
	return srv
}

// stalledRead asks for the body of row and reads nothing past the status
// line: once that has arrived, the answer is encoded and being written.
func (b *bodyEnv) stalledRead(srv *httptest.Server, s *session, row int64) net.Conn {
	b.t.Helper()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	require.NoError(b.t, err)
	b.t.Cleanup(func() { _ = conn.Close() })
	_, err = fmt.Fprintf(conn, "GET %s/team/usage-records/%d/body HTTP/1.1\r\nHost: test\r\nAuthorization: Bearer %s\r\n\r\n",
		base, row, s.jwt)
	require.NoError(b.t, err)
	require.NoError(b.t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	head := make([]byte, 12)
	_, err = io.ReadFull(conn, head)
	require.NoError(b.t, err)
	require.Equal(b.t, "HTTP/1.1 200", string(head))
	return conn
}

// TestRequestBodyLargeBodiesOverHTTP: 1 MB bodies come back whole through the
// read endpoint, with the response id.
func TestRequestBodyLargeBodiesOverHTTP(t *testing.T) {
	es := newBodyES(t)
	b := newBodyEnv(t, es, func(c *reqlog.Config) { c.ReadTimeout = 5 * time.Second })
	id, requestID := b.recorded(b.mBob.NativeUserID)
	reqBody := `{"messages":[{"role":"user","content":"` + strings.Repeat(`ab\"c\n世`, (1<<20)/10) + `"}]}`
	respBody := `{"id":"chatcmpl-big","choices":[{"message":{"content":"` + strings.Repeat(`yz\"\n界`, (1<<20)/9) + `"}}]}`
	es.set(requestID, b.at, "request_body", reqBody)
	es.set(requestID, b.at, "request_body_bytes", len(reqBody))
	es.set(requestID, b.at, "request_body_truncated", false)
	es.set(requestID, b.at, "response_body", respBody)
	es.set(requestID, b.at, "response_body_bytes", len(respBody))
	es.set(requestID, b.at, "response_body_truncated", false)
	es.set(requestID, b.at, "response_id", "chatcmpl-big")
	es.strip(requestID, b.at, "response_body_tail")

	r := b.body(b.bob, id)
	require.Equal(t, 200, r.Status, r.raw[:min(len(r.raw), 300)])
	require.Equal(t, reqBody, r.field(t, "request_body"))
	require.Equal(t, respBody, r.field(t, "response_body"))
	require.Equal(t, false, r.field(t, "request_body_truncated"))
	require.Equal(t, false, r.field(t, "response_body_truncated"))
	require.EqualValues(t, len(reqBody), r.field(t, "request_body_bytes"))
	require.Equal(t, "chatcmpl-big", r.field(t, "response_id"))
	require.Greater(t, len(reqBody), 1<<20)
	require.Greater(t, len(respBody), 1<<20)
}
