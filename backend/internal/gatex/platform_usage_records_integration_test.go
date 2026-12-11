//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

type platformPage struct {
	Items []struct {
		ID            int64   `json:"id"`
		UserID        int64   `json:"user_id"`
		UserEmail     string  `json:"user_email"`
		AccountID     *int64  `json:"account_id"`
		AccountName   string  `json:"account_name"`
		UpstreamModel *string `json:"upstream_model"`
		MemberEmail   string  `json:"member_email"`
		TeamCode      string  `json:"team_code"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
	PageSize   int    `json:"page_size"`
	Total      *int64 `json:"total"`
}

func (p platformPage) ids() []int64 {
	out := []int64{}
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

// TestPlatformUsageRecordsOverHTTP: GET /admin/usage-records answers the
// platform administrator only, with the platform view, its filters and keyset
// paging, and refuses bad input with 400.
func TestPlatformUsageRecordsOverHTTP(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	d1 := u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	c1 := u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)
	// b1 read 600 of its 800 input tokens from the cache: a 75% hit rate (the others read none: 0%).
	_, err := u.db.Exec(`UPDATE usage_logs SET ip_address = '198.51.100.7', duration_ms = 4000, first_token_ms = 900, cache_read_tokens = 600 WHERE id = $1`, b1)
	require.NoError(t, err)

	path := base + "/admin/usage-records?" + u.rng
	get := func(query string) (platformPage, *reply) {
		t.Helper()
		r := u.do("GET", path+"&"+query, u.adm.jwt, nil)
		require.Equal(t, 200, r.Status, "%s: %s", query, r.raw)
		var p platformPage
		r.into(t, &p)
		return p, r
	}

	// Who may ask.
	require.Equal(t, 200, u.do("GET", path, u.adm.jwt, nil).Status)
	for name, s := range map[string]*session{"team admin": u.as, "member": u.bs} {
		require.Equal(t, 403, u.do("GET", path, s.jwt, nil).Status, name)
	}
	require.Equal(t, 401, u.do("GET", path, "", nil).Status)

	// The platform view.
	all, raw := get("with_total=1")
	require.Equal(t, []int64{c1, d1, b1, a1}, all.ids())
	require.EqualValues(t, 4, *all.Total)
	it := all.Items[2]
	require.Equal(t, []any{u.bob.NativeUserID, u.acct, "acct-secret-name", "secret-upstream-model", "bob@example.com", "alpha"},
		[]any{it.UserID, *it.AccountID, it.AccountName, *it.UpstreamModel, it.MemberEmail, it.TeamCode})
	require.NotEmpty(t, it.UserEmail)
	var first map[string]json.RawMessage
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	raw.into(t, &page)
	require.NoError(t, json.Unmarshal(page.Items[0], &first))
	for _, k := range []string{"user_id", "user_email", "account_id", "account_name", "upstream_model", "first_token_ms", "ip_address", "member_id", "team_name"} {
		require.Contains(t, first, k)
	}

	// Filters.
	for query, want := range map[string][]int64{
		fmt.Sprintf("team_id=%d", u.alpha):                                  {b1, a1},
		fmt.Sprintf("team_id=%d&subtree=1", u.alpha):                        {d1, b1, a1},
		fmt.Sprintf("team_id=%d&user_id=%d", u.alpha, u.carol.NativeUserID): {},
		fmt.Sprintf("user_id=%d", u.carol.NativeUserID):                     {c1},
		fmt.Sprintf("account_id=%d", u.acct):                                {c1, d1, b1, a1},
		"client_ip=198.51.100.7":                                            {b1},
		"duration_min=2000":                                                 {b1},
		"duration_max=2000":                                                 {c1, d1, a1},
		"first_token_min=100&first_token_max=1000":                          {b1},
		"tokens_min=1000":                                                   {c1},
		"tokens_max=110":                                                    {d1, a1},
		"cache_hit_rate_min=50":                                             {b1},
		"cache_hit_rate_min=75&cache_hit_rate_max=75":                       {b1},
		"cache_hit_rate_max=0":                                              {c1, d1, a1},
		"request_type=stream":                                               {c1, d1, b1, a1},
		"request_type=sync":                                                 {},
		"billing_mode=token":                                                {c1, d1, b1, a1},
		"billing_mode=image":                                                {},
		"upstream_model_mismatch=true":                                      {},
		"model=gpt-y&billing_type=0":                                        {c1, d1, b1},
		"request_id=req-2":                                                  {b1},
	} {
		got, _ := get(query)
		require.Equal(t, want, got.ids(), query)
	}
	// The audit verdict: the requests of the sources the usage audit judged so.
	var run int64
	require.NoError(t, u.db.QueryRow(`INSERT INTO gatex_audit_runs (status, window_start, window_end) VALUES ('done', $1::timestamptz - INTERVAL '1 day', $1) RETURNING id`, u.at).Scan(&run))
	for _, j := range []struct {
		verdict string
		row     int64
	}{{"farming", b1}, {"suspicious", c1}, {"legit", a1}} {
		_, err := u.db.Exec(`WITH s AS (INSERT INTO gatex_audit_sources (run_id, fingerprint, requests, first_at, last_at, candidate, verdict)
  VALUES ($1, substr(md5($2), 1, 12), 1, NOW(), NOW(), TRUE, $2) RETURNING id)
INSERT INTO gatex_audit_requests (request_id, source_id) SELECT ul.request_id, s.id FROM usage_logs ul, s WHERE ul.id = $3`, run, j.verdict, j.row)
		require.NoError(t, err)
	}
	for query, want := range map[string][]int64{
		"audit_verdict=farming":    {b1},
		"audit_verdict=suspicious": {c1},
		"audit_verdict=flagged":    {c1, b1},
	} {
		got, _ := get(query)
		require.Equal(t, want, got.ids(), query)
	}

	// Seconds: a window that ends one second after a row holds it; one that ends at it does not.
	at := u.at.Add(-10 * time.Minute)
	win := func(end time.Time) string {
		return url.Values{"start": {at.Add(-time.Second).Format(time.RFC3339)}, "end": {end.Format(time.RFC3339)}}.Encode()
	}
	for end, want := range map[time.Time][]int64{at.Add(time.Second): {c1}, at: {}} {
		r := u.do("GET", base+"/admin/usage-records?"+win(end), u.adm.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p platformPage
		r.into(t, &p)
		require.Equal(t, want, p.ids(), end)
	}

	// Keyset pages.
	var walked []int64
	cur := ""
	for i := 0; i < 10; i++ {
		pg, _ := get("page_size=3&cursor=" + url.QueryEscape(cur))
		walked = append(walked, pg.ids()...)
		if cur = pg.NextCursor; !pg.HasMore {
			break
		}
	}
	require.Equal(t, []int64{c1, d1, b1, a1}, walked)
	asc, _ := get("sort_order=asc")
	require.Equal(t, []int64{a1, b1, d1, c1}, asc.ids())
	capped, _ := get("page_size=5000")
	require.Equal(t, 100, capped.PageSize)

	// Validation.
	bad := func(reason string, queries ...string) {
		t.Helper()
		for _, query := range queries {
			r := u.do("GET", base+"/admin/usage-records?"+query, u.adm.jwt, nil)
			require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
			require.Equal(t, reason, r.Reason, query)
		}
	}
	bad(httpapi.ReasonInvalidRequest, "", u.rng+"&client_ip=10.0.0", u.rng+"&client_ip=abc", u.rng+"&duration_min=-1",
		u.rng+"&duration_min=x", u.rng+"&duration_min=5&duration_max=4", u.rng+"&tokens_max=99999999999999999",
		u.rng+"&request_type=bogus", u.rng+"&billing_mode=free", u.rng+"&upstream_model_mismatch=maybe", u.rng+"&team_id=0", u.rng+"&audit_verdict=legit",
		u.rng+"&user_id=x", u.rng+"&page_size=0", u.rng+"&sort_order=up", u.rng+"&subtree=2",
		u.rng+"&cache_hit_rate_min=101", u.rng+"&cache_hit_rate_max=-1", u.rng+"&cache_hit_rate_min=1.5", u.rng+"&cache_hit_rate_min=60&cache_hit_rate_max=40")
	bad("GATEX_INVALID_CURSOR", u.rng+"&cursor=garbage")
	bad("GATEX_INVALID_RANGE", "start=2026-01-02T00:00:00Z&end=2026-01-01T00:00:00Z")
	bad("GATEX_RANGE_TOO_LARGE", "start=2026-01-01T00:00:00Z&end=2026-05-01T00:00:00Z")
	missing := u.do("GET", path+"&team_id=999999", u.adm.jwt, nil)
	require.Equal(t, 404, missing.Status, missing.raw)
}
