//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// seedSession is seed with usage_logs.session_id set (the identifier the client
// sent with the call).
func (u *usageEnv) seedSession(native int64, sessionID string, tokens int, cost float64, ago time.Duration) int64 {
	u.t.Helper()
	id := u.seed(native, "claude-x", tokens, cost, ago)
	_, err := u.db.Exec(`UPDATE usage_logs SET session_id = $1 WHERE id = $2`, sessionID, id)
	require.NoError(u.t, err)
	return id
}

// sessionWindow is a start/end pair of `days` days ending just after u.at.
func (u *usageEnv) sessionWindow(days int) string {
	end := u.at.Add(time.Hour)
	return url.Values{"start": {end.Add(-time.Duration(days) * 24 * time.Hour).Format(time.RFC3339)}, "end": {end.Format(time.RFC3339)}}.Encode()
}

// TestUsageSessionsOverHTTP: 调用明细's session view. Every list filters on the
// session id exactly, carries it on each row, and may then read a range up to
// a year long (the session index bounds the cost); the totals follow. The
// caller's own list (GET /team/me/usage-records) is the caller's rows only.
func TestUsageSessionsOverHTTP(t *testing.T) {
	u := newUsageEnv(t)
	// One conversation (conv-1) across alpha, sub and beta, an old turn of it 200
	// days back, another conversation, and a call without any session.
	old := u.seedSession(u.bob.NativeUserID, "conv-1", 10, 0.1, 200*24*time.Hour)
	a1 := u.seedSession(u.alice.NativeUserID, "conv-1", 100, 1, 3*time.Hour)
	b1 := u.seedSession(u.bob.NativeUserID, "conv-1", 200, 2, 2*time.Hour)
	b2 := u.seedSession(u.bob.NativeUserID, "conv-1", 300, 3, time.Hour)
	d1 := u.seedSession(u.dave.NativeUserID, "conv-1", 30, 0.5, 40*time.Minute)
	c1 := u.seedSession(u.carol.NativeUserID, "conv-1", 1000, 9, 20*time.Minute)
	b3 := u.seedSession(u.bob.NativeUserID, "conv-2", 50, 0.25, 10*time.Minute)
	b4 := u.seed(u.bob.NativeUserID, "claude-x", 70, 0.75, 5*time.Minute)

	get := func(s *session, path, query string) *reply {
		t.Helper()
		return u.do("GET", base+path+"?"+query, s.jwt, nil)
	}
	page := func(s *session, path, query string) recordPage {
		t.Helper()
		r := get(s, path, query)
		require.Equal(t, 200, r.Status, "%s?%s: %s", path, query, r.raw)
		var p recordPage
		r.into(t, &p)
		return p
	}
	team := fmt.Sprintf("/team/teams/%d/usage-records", u.alpha)

	// Every row carries its session id (null without one).
	var rows struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	r := get(u.as, team, u.rng)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &rows)
	got := map[string]string{}
	for _, it := range rows.Items {
		got[string(it["id"])] = string(it["session_id"])
	}
	require.Equal(t, map[string]string{
		fmt.Sprint(a1): `"conv-1"`, fmt.Sprint(b1): `"conv-1"`, fmt.Sprint(b2): `"conv-1"`, fmt.Sprint(b3): `"conv-2"`, fmt.Sprint(b4): "null",
	}, got)
	one := get(u.as, fmt.Sprintf("/team/usage-records/%d", b2), "")
	require.Equal(t, 200, one.Status, one.raw)
	require.Equal(t, "conv-1", one.field(t, "session_id"))

	// The session filter: exact, inside the team's scope only, oldest first for the
	// conversation view; a year-long window reaches the old turn.
	year := u.sessionWindow(365)
	for query, want := range map[string][]int64{
		"session_id=conv-1&sort_order=asc&" + u.rng:                           {a1, b1, b2},
		"session_id=conv-1&sort_order=asc&subtree=1&" + u.rng:                 {a1, b1, b2, d1},
		"session_id=conv-1&sort_order=asc&subtree=1&" + year:                  {old, a1, b1, b2, d1},
		"session_id=conv-1&subtree=1&" + year:                                 {d1, b2, b1, a1, old},
		"session_id=conv&" + year:                                             {},
		"session_id=CONV-1&" + year:                                           {},
		"session_id=conv-2&" + year:                                           {b3},
		fmt.Sprintf("session_id=conv-1&member_id=%d&", u.bob.MemberID) + year: {b2, b1, old},
	} {
		require.Equal(t, want, page(u.as, team, query).ids(), query)
	}
	// Keyset pages through one session.
	var walked []int64
	cur := ""
	for i := 0; i < 10; i++ {
		p := page(u.as, team, "session_id=conv-1&subtree=1&sort_order=asc&page_size=2&with_total=1&cursor="+url.QueryEscape(cur)+"&"+year)
		require.EqualValues(t, 5, *p.Total)
		walked = append(walked, p.ids()...)
		if cur = p.NextCursor; !p.HasMore {
			break
		}
	}
	require.Equal(t, []int64{old, a1, b1, b2, d1}, walked)

	// The totals of a session.
	s, _ := u.summary(u.as, fmt.Sprintf("/team/teams/%d/usage-records/summary", u.alpha), "session_id=conv-1&subtree=1")
	require.EqualValues(t, 4, s.Requests)
	require.InDelta(t, 6.5, s.ActualCost, 1e-9)
	r = get(u.as, fmt.Sprintf("/team/teams/%d/usage-records/summary", u.alpha), "session_id=conv-1&subtree=1&"+year)
	require.Equal(t, 200, r.Status, r.raw)
	require.EqualValues(t, 5, r.field(t, "requests"))

	// A year-long range needs a session; a session query stops at 370 days.
	for _, query := range []string{year, "session_id=conv-1&" + u.sessionWindow(371)} {
		for _, path := range []string{team, team + "/summary"} {
			r := get(u.as, path, query)
			require.Equal(t, 400, r.Status, "%s?%s", path, query)
			require.Equal(t, "GATEX_RANGE_TOO_LARGE", r.Reason)
		}
	}
	long := get(u.as, team, "session_id="+strings.Repeat("s", 256)+"&"+year)
	require.Equal(t, 400, long.Status)

	// The caller's own rows: bob's, every filter of the team list, the member
	// filter ignored, never anyone else's.
	own := "/team/me/usage-records"
	for query, want := range map[string][]int64{
		u.rng: {b4, b3, b2, b1},
		"session_id=conv-1&sort_order=asc&" + year:             {old, b1, b2},
		"session_id=conv-1&" + u.rng:                           {b2, b1},
		fmt.Sprintf("member_id=%d&", u.alice.MemberID) + u.rng: {b4, b3, b2, b1},
		"model=gpt-y&" + u.rng:                                 {},
	} {
		require.Equal(t, want, page(u.bs, own, query).ids(), query)
	}
	require.Equal(t, []int64{a1}, page(u.as, own, "session_id=conv-1&"+year).ids())
	r = get(u.bs, own+"/summary", "session_id=conv-1&"+year)
	require.Equal(t, 200, r.Status, r.raw)
	require.EqualValues(t, 3, r.field(t, "requests"))
	require.InDelta(t, 5.1, r.field(t, "actual_cost").(float64), 1e-9)
	require.Equal(t, 400, get(u.bs, own, year).Status, "a year-long range needs a session")
	require.Equal(t, 400, get(u.bs, own, "").Status, "the range is required")
	require.Equal(t, 401, u.do("GET", base+own+"?"+u.rng, "", nil).Status)

	// The platform list: every team's turns of the session.
	adm := "/admin/usage-records"
	r = get(u.adm, adm, "session_id=conv-1&sort_order=asc&"+year)
	require.Equal(t, 200, r.Status, r.raw)
	var pp platformPage
	r.into(t, &pp)
	require.Equal(t, []int64{old, a1, b1, b2, d1, c1}, pp.ids())
	r = get(u.adm, adm, fmt.Sprintf("session_id=conv-1&team_id=%d&", u.beta)+u.rng)
	r.into(t, &pp)
	require.Equal(t, []int64{c1}, pp.ids())
	r = get(u.adm, adm+"/summary", "session_id=conv-1&"+year)
	require.Equal(t, 200, r.Status, r.raw)
	require.EqualValues(t, 6, r.field(t, "requests"))
	require.Equal(t, 400, get(u.adm, adm, year).Status)
}
