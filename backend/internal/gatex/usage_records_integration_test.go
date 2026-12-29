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

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// usageEnv: root > alpha > sub, root > beta.
//
//	alpha: alice (admin), bob    sub: dave    beta: carol
type usageEnv struct {
	*env
	adm, as, bs             *session
	alpha, sub, beta        int64
	alice, bob, dave, carol created
	acct, group             int64
	seq                     int
	at                      time.Time // the newest seeded instant
	rng                     string    // start=..&end=.. covering every seeded row
}

func newUsageEnv(t *testing.T) *usageEnv {
	e := newEnv(t, envOpts{})
	u := &usageEnv{env: e, adm: e.admin(), at: time.Now().UTC().Truncate(time.Second).Add(-time.Hour)}
	u.alpha = e.createTeam(u.adm, u.adm.teamID, "alpha")
	u.sub = e.createTeam(u.adm, u.alpha, "sub")
	u.beta = e.createTeam(u.adm, u.adm.teamID, "beta")
	u.alice = e.createMember(u.adm, u.alpha, "alice@example.com", "team_admin")
	u.bob = e.createMember(u.adm, u.alpha, "bob@example.com", "team_member")
	u.dave = e.createMember(u.adm, u.sub, "dave@example.com", "team_member")
	u.carol = e.createMember(u.adm, u.beta, "carol@example.com", "team_member")
	u.as, u.bs = e.firstLogin(u.alice), e.firstLogin(u.bob)
	require.NoError(t, e.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('acct-secret-name','anthropic','oauth') RETURNING id`).Scan(&u.acct))
	require.NoError(t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ('g-main') RETURNING id`).Scan(&u.group))
	q := url.Values{"start": {u.at.Add(-24 * time.Hour).Format(time.RFC3339)}, "end": {u.at.Add(time.Hour).Format(time.RFC3339)}}
	u.rng = q.Encode()
	return u
}

// seed inserts one usage_logs row `ago` before u.at, with every admin-only
// column filled with a recognisable value.
func (u *usageEnv) seed(native int64, model string, tokens int, cost float64, ago time.Duration) int64 {
	u.t.Helper()
	u.seq++
	var key, id int64
	require.NoError(u.t, u.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`,
		native, fmt.Sprintf("sk-secret-key-%d", u.seq), fmt.Sprintf("key-%d", u.seq)).Scan(&key))
	require.NoError(u.t, u.db.QueryRow(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, requested_model, upstream_model, group_id,
  input_tokens, output_tokens, total_cost, actual_cost, rate_multiplier, account_rate_multiplier, request_type, stream,
  duration_ms, first_token_ms, user_agent, ip_address, created_at)
VALUES ($1,$2,$3,$4,'billing-model-name',$5,'secret-upstream-model',$6,$7,$8,$9,$9,1.5,7.75,2,TRUE,1234,56,'curl/8','203.0.113.9',$10)
RETURNING id`, native, key, u.acct, fmt.Sprintf("req-%d", u.seq), model, u.group, tokens, tokens/10, cost, u.at.Add(-ago)).Scan(&id))
	return id
}

type recordPage struct {
	Items []struct {
		ID          int64   `json:"id"`
		Model       string  `json:"model"`
		MemberID    int64   `json:"member_id"`
		MemberEmail string  `json:"member_email"`
		TeamCode    string  `json:"team_code"`
		ActualCost  float64 `json:"actual_cost"`
	} `json:"items"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
	PageSize   int    `json:"page_size"`
	Total      *int64 `json:"total"`
}

func (p recordPage) ids() []int64 {
	out := []int64{}
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func (u *usageEnv) records(s *session, team int64, query string) (recordPage, *reply) {
	u.t.Helper()
	r := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s&%s", base, team, u.rng, query), s.jwt, nil)
	require.Equal(u.t, 200, r.Status, r.raw)
	var p recordPage
	r.into(u.t, &p)
	return p, r
}

// Nothing about the serving account, the mapped model or the account-side cost
// may appear in any usage response.
var forbiddenUsageText = []string{
	"account", "acct-secret-name", "upstream", "secret-upstream-model", "billing-model-name",
	"channel", "mapping", "billing_tier", "sk-secret-key", "password", `"user_id"`, "subscription",
}

// accountSideCost is the cost column of the serving account side of a usage row.
// It is checked as a number, never as a substring: a raw search cannot tell it
// apart from a timestamp fraction such as "...14:57:57.752719Z".
const accountSideCost = 7.75

func noForbidden(t *testing.T, raw, what string) {
	t.Helper()
	for _, bad := range forbiddenUsageText {
		require.NotContains(t, raw, bad, "%s leaks %q", what, bad)
	}
	require.False(t, leaksNumber(raw, accountSideCost), "%s leaks the account-side cost %v: %s", what, accountSideCost, raw)
}

// leaksNumber reports whether any JSON number of raw equals want. A response that
// is not JSON is reported as clean: the substring rules above already cover it.
func leaksNumber(raw string, want float64) bool {
	var body any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		return false
	}
	return hasNumber(body, want)
}

func hasNumber(value any, want float64) bool {
	switch v := value.(type) {
	case map[string]any:
		for _, item := range v {
			if hasNumber(item, want) {
				return true
			}
		}
	case []any:
		for _, item := range v {
			if hasNumber(item, want) {
				return true
			}
		}
	case float64:
		return v == want
	case string:
		// A cost rendered as a string must not slip through either.
		return v == "7.75" || v == "7.7500"
	}
	return false
}

func TestUsageRecordsOverHTTP(t *testing.T) {
	u := newUsageEnv(t)
	a1 := u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	b1 := u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	b2 := u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	d1 := u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	c1 := u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)

	// The team admin: its team, newest first; the subtree on request; never beta.
	p, raw := u.records(u.as, u.alpha, "")
	require.Equal(t, []int64{b2, b1, a1}, p.ids())
	require.False(t, p.HasMore)
	require.Empty(t, p.NextCursor)
	require.Equal(t, httpapi.DefaultPageSize, p.PageSize)
	require.Nil(t, p.Total)
	require.NotContains(t, raw.raw, `"total"`)
	noForbidden(t, raw.raw, "the list")
	require.Equal(t, []any{"claude-x", u.bob.MemberID, "bob@example.com", "alpha"},
		[]any{p.Items[0].Model, p.Items[0].MemberID, p.Items[0].MemberEmail, p.Items[0].TeamCode})
	sub, _ := u.records(u.as, u.alpha, "subtree=1")
	require.Equal(t, []int64{d1, b2, b1, a1}, sub.ids())
	all, rawAll := u.records(u.adm, u.adm.teamID, "subtree=1")
	require.Equal(t, []int64{c1, d1, b2, b1, a1}, all.ids())
	noForbidden(t, rawAll.raw, "the platform list")

	// Every documented field is there, under its documented name.
	var first map[string]any
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	raw.into(t, &page)
	require.NoError(t, json.Unmarshal(page.Items[2], &first))
	keys := []string{}
	for k := range first {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{
		"id", "request_id", "created_at", "model", "service_tier", "inbound_endpoint", "group_id", "group_name", "api_key_id", "api_key_name",
		"input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens",
		"input_cost", "output_cost", "cache_creation_cost", "cache_read_cost", "total_cost", "actual_cost", "rate_multiplier",
		"image_input_tokens", "image_input_cost", "image_output_tokens", "image_output_cost",
		"billing_type", "billing_mode", "request_type", "stream", "openai_ws_mode", "duration_ms", "first_token_ms", "ip_address", "user_agent",
		"response_id", "status_code", "client_aborted",
		"member_id", "member_email", "member_display_name", "member_status", "team_id", "team_code", "team_name",
	}, keys)
	require.Equal(t, []any{"claude-x", "g-main", "stream", true, 110.0, 1.25, 1.5, "203.0.113.9", "curl/8", 1234.0, 56.0, "active"},
		[]any{first["model"], first["group_name"], first["request_type"], first["stream"], first["total_tokens"], first["actual_cost"],
			first["rate_multiplier"], first["ip_address"], first["user_agent"], first["duration_ms"], first["first_token_ms"], first["member_status"]})

	// Keyset pages through HTTP, with the optional total.
	var walked []int64
	cur := ""
	for i := 0; i < 10; i++ {
		pg, _ := u.records(u.as, u.alpha, "subtree=1&page_size=3&with_total=1&cursor="+url.QueryEscape(cur))
		require.EqualValues(t, 4, *pg.Total)
		walked = append(walked, pg.ids()...)
		if cur = pg.NextCursor; !pg.HasMore {
			break
		}
	}
	require.Equal(t, []int64{d1, b2, b1, a1}, walked)
	asc, _ := u.records(u.as, u.alpha, "subtree=1&sort_order=asc")
	require.Equal(t, []int64{a1, b1, b2, d1}, asc.ids())
	capped, _ := u.records(u.as, u.alpha, "page_size=5000")
	require.Equal(t, 100, capped.PageSize)

	// Filters.
	for query, want := range map[string][]int64{
		"subtree=1&model=gpt-y":                                 {d1, b1},
		"subtree=1&model=billing-model-name":                    {},
		fmt.Sprintf("subtree=1&member_id=%d", u.bob.MemberID):   {b2, b1},
		fmt.Sprintf("subtree=1&member_id=%d", u.carol.MemberID): {},
		fmt.Sprintf("member_id=%d", u.dave.MemberID):            {},
		fmt.Sprintf("subtree=1&group_id=%d", u.group):           {d1, b2, b1, a1},
		"subtree=1&group_id=999999":                             {},
		"subtree=1&stream=1":                                    {d1, b2, b1, a1},
		"subtree=1&stream=false":                                {},
		"subtree=1&billing_type=0":                              {d1, b2, b1, a1},
		"subtree=1&billing_type=1":                              {},
		"subtree=1&request_id=req-2":                            {b1},
		"subtree=1&api_key_id=999999":                           {},
		"subtree=1&model=gpt-y&stream=true&request_id=req-4":    {d1},
	} {
		got, _ := u.records(u.as, u.alpha, query)
		require.Equal(t, want, got.ids(), query)
	}
	// A filter that names another team's member, API key or request is not an
	// error and not a way in: 200 with an empty page.
	var foreignKey int64
	require.NoError(t, u.db.QueryRow(`SELECT api_key_id FROM usage_logs WHERE id = $1`, c1).Scan(&foreignKey))
	for _, query := range []string{
		fmt.Sprintf("member_id=%d", u.carol.MemberID), fmt.Sprintf("subtree=1&member_id=%d", u.carol.MemberID),
		fmt.Sprintf("subtree=1&api_key_id=%d", foreignKey), "subtree=1&request_id=req-5",
		fmt.Sprintf("subtree=1&member_id=%d&api_key_id=%d&request_id=req-5", u.carol.MemberID, foreignKey),
	} {
		r := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s&with_total=1&%s", base, u.alpha, u.rng, query), u.as.jwt, nil)
		require.Equal(t, 200, r.Status, "%s: %s", query, r.raw)
		var got recordPage
		r.into(t, &got)
		require.Empty(t, got.Items, query)
		require.False(t, got.HasMore, query)
		require.EqualValues(t, 0, *got.Total, query)
		require.NotContains(t, r.raw, "carol", query)
	}
	found, _ := u.records(u.adm, u.adm.teamID, fmt.Sprintf("subtree=1&api_key_id=%d&request_id=req-5", foreignKey))
	require.Equal(t, []int64{c1}, found.ids(), "the same filter finds the row for a caller who may see it")

	// Date-only values are read in the caller's zone and include the end day.
	day := u.at.Format("2006-01-02")
	dated := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?start=%s&end=%s&timezone=UTC&subtree=1", base, u.alpha,
		u.at.Add(-24*time.Hour).Format("2006-01-02"), day), u.as.jwt, nil)
	require.Equal(t, 200, dated.Status, dated.raw)
	var dp recordPage
	dated.into(t, &dp)
	require.Equal(t, []int64{d1, b2, b1, a1}, dp.ids())

	// One record.
	one := u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, d1), u.as.jwt, nil)
	require.Equal(t, 200, one.Status, one.raw)
	require.EqualValues(t, d1, one.id(t, "id"))
	require.Equal(t, "sub", one.field(t, "team_code"))
	noForbidden(t, one.raw, "the record")
	missing := u.do("GET", base+"/team/usage-records/999999", u.as.jwt, nil)
	require.Equal(t, 404, missing.Status)
	require.Equal(t, httpapi.ReasonNotFound, missing.Reason)
	foreign := u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, c1), u.as.jwt, nil)
	require.Equal(t, missing.raw, foreign.raw, "another team's record answers exactly like a missing one")
	require.Equal(t, 404, foreign.Status)
	require.Equal(t, 200, u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, c1), u.adm.jwt, nil).Status)

	// Scope and role.
	for _, rt := range []string{"usage-records", "usage/trend", "usage/models", "usage/ranking"} {
		path := func(team int64) string { return fmt.Sprintf("%s/team/teams/%d/%s?", base, team, rt) + u.rng }
		for _, team := range []int64{u.beta, u.adm.teamID, 999999} {
			r := u.do("GET", path(team), u.as.jwt, nil)
			require.Equal(t, 404, r.Status, "%s %d: %s", rt, team, r.raw)
			require.Equal(t, httpapi.ReasonNotFound, r.Reason)
		}
		member := u.do("GET", path(u.alpha), u.bs.jwt, nil)
		require.Equal(t, 403, member.Status, member.raw)
		require.Equal(t, "GATEX_NOT_TEAM_ADMIN", member.Reason)
		require.Equal(t, 401, u.do("GET", path(u.alpha), "", nil).Status)
		require.Equal(t, 200, u.do("GET", path(u.alpha), u.as.jwt, nil).Status)
	}
	require.Equal(t, 403, u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, b1), u.bs.jwt, nil).Status, "a member may not even read its own record here")

	// Validation.
	recs := fmt.Sprintf("%s/team/teams/%d/usage-records", base, u.alpha)
	now := time.Now().UTC()
	span := func(d time.Duration) string {
		return url.Values{"start": {now.Add(-d).Format(time.RFC3339)}, "end": {now.Format(time.RFC3339)}}.Encode()
	}
	bad := func(reason string, queries ...string) {
		t.Helper()
		for _, query := range queries {
			r := u.do("GET", recs+"?"+query, u.as.jwt, nil)
			require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
			require.Equal(t, reason, r.Reason, query)
		}
	}
	bad(httpapi.ReasonInvalidRequest, "" /* a range is required */, "start=2026-01-01", "start=yesterday&end=2026-01-02",
		u.rng+"&sort_order=up", u.rng+"&member_id=abc", u.rng+"&api_key_id=-1", u.rng+"&group_id=0", u.rng+"&stream=maybe",
		u.rng+"&billing_type=x", u.rng+"&billing_type=-1", u.rng+"&page_size=0", u.rng+"&subtree=2", u.rng+"&with_total=yes",
		u.rng+"&model="+strings.Repeat("m", 201))
	bad("GATEX_INVALID_CURSOR", u.rng+"&cursor=garbage", u.rng+"&sort_order=asc&cursor="+url.QueryEscape(firstCursor(u)))
	bad("GATEX_RANGE_TOO_LARGE", span(94*24*time.Hour))
	bad("GATEX_INVALID_RANGE", "start=2026-01-02T00:00:00Z&end=2026-01-01T00:00:00Z")
	// The ranking's own parameters.
	rank := fmt.Sprintf("%s/team/teams/%d/usage/ranking?%s", base, u.alpha, u.rng)
	byKey := u.do("GET", rank+"&dim=key", u.as.jwt, nil)
	require.Equal(t, 200, byKey.Status, byKey.raw)
	require.Contains(t, byKey.raw, `"masked_key":"sk-s****"`)
	noForbidden(t, byKey.raw, "the key ranking")
	for _, query := range []string{"&dim=team", "&usage=some", "&sort_by=key", "&sort_by=bogus", "&sort_order=up", "&page=0", "&page=x", "&page_size=0", "&page_size=-1",
		"&q=%00", "&q=%ff", "&q=" + strings.Repeat("q", 101)} {
		r := u.do("GET", rank+query, u.as.jwt, nil)
		require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason, query)
	}
	for _, query := range []string{"", "&dim=key&sort_by=key&sort_order=asc", "&sort_by=tokens", "&usage=idle&page_size=1000", "&q=%25_"} {
		require.Equal(t, 200, u.do("GET", rank+query, u.as.jwt, nil).Status, query)
	}
	// The CSV export reads one page of up to 5,000 rows; a bigger size is read at the cap, and said.
	ex := u.do("GET", rank+"&page_size=9999", u.as.jwt, nil)
	require.Equal(t, 200, ex.Status, ex.raw)
	require.Contains(t, ex.raw, `"page_size":5000`)
	// The time zone must be a known IANA name; the server's own zone is not one.
	for _, rt := range []string{"usage-records", "usage/trend", "usage/models", "usage/ranking"} {
		path := fmt.Sprintf("%s/team/teams/%d/%s?%s&timezone=", base, u.alpha, rt, u.rng)
		for _, tz := range []string{"Local", "local", "Mars/Phobos", "UTC%2B8", strings.Repeat("a", 65), "../etc/passwd"} {
			r := u.do("GET", path+tz, u.as.jwt, nil)
			require.Equal(t, 400, r.Status, "%s %s: %s", rt, tz, r.raw)
			require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason)
		}
		for _, tz := range []string{"", "UTC", "Asia/Shanghai", "Australia/Lord_Howe"} {
			require.Equal(t, 200, u.do("GET", path+tz, u.as.jwt, nil).Status, "%s %s", rt, tz)
		}
	}
	// The older totals route keeps its lenient reading (unknown means UTC).
	for _, tz := range []string{"Local", "Mars/Phobos", "Asia/Shanghai"} {
		r := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage?%s&timezone=%s", base, u.alpha, u.rng, tz), u.as.jwt, nil)
		require.Equal(t, 200, r.Status, tz)
	}
	for _, id := range []string{"0", "abc", "-4"} {
		require.Equal(t, 400, u.do("GET", base+"/team/usage-records/"+id, u.as.jwt, nil).Status, id)
	}
}

// TestUsageRecordCostPartsAddUp: a row billed with image tokens answers its
// image parts on the team list, the record and the platform list, and the cost
// parts of every answer add up to total_cost (input + image_input + output +
// image_output + cache_creation + cache_read); total_tokens stays upstream's
// (image tokens are not in it).
func TestUsageRecordCostPartsAddUp(t *testing.T) {
	u := newUsageEnv(t)
	img := u.seed(u.bob.NativeUserID, "gpt-image-x", 100, 0, time.Hour)
	plain := u.seed(u.bob.NativeUserID, "claude-x", 200, 0.5, 2*time.Hour)
	_, err := u.db.Exec(`UPDATE usage_logs SET input_cost = 0.01, output_cost = 0.02, cache_creation_cost = 0.0025, cache_read_cost = 0.0005,
  cache_creation_tokens = 7, cache_read_tokens = 3,
  image_input_tokens = 1500, image_input_cost = 0.125, image_output_tokens = 4160, image_output_cost = 0.25,
  total_cost = 0.408, actual_cost = 0.408, billing_mode = 'image', image_count = 1, image_size = '1K' WHERE id = $1`, img)
	require.NoError(t, err)
	_, err = u.db.Exec(`UPDATE usage_logs SET input_cost = 0.2, output_cost = 0.3 WHERE id = $1`, plain)
	require.NoError(t, err)

	parts := []string{"input_cost", "image_input_cost", "output_cost", "image_output_cost", "cache_creation_cost", "cache_read_cost"}
	check := func(what string, row map[string]any, image bool) {
		t.Helper()
		sum := 0.0
		for _, k := range parts {
			v, ok := row[k].(float64)
			require.True(t, ok, "%s: %s in %v", what, k, row)
			sum += v
		}
		require.InDelta(t, row["total_cost"], sum, 1e-9, "%s: the parts add up", what)
		want := []any{0.0, 0.0, 0.0, 0.0}
		if image {
			want = []any{1500.0, 0.125, 4160.0, 0.25}
			require.Equal(t, 0.408, row["total_cost"], what)
			require.Equal(t, 120.0, row["total_tokens"], "%s: input + output + cache, as upstream", what)
		}
		require.Equal(t, want, []any{row["image_input_tokens"], row["image_input_cost"], row["image_output_tokens"], row["image_output_cost"]}, what)
	}
	rows := func(r *reply) map[int64]map[string]any {
		t.Helper()
		require.Equal(t, 200, r.Status, r.raw)
		var page struct {
			Items []map[string]any `json:"items"`
		}
		r.into(t, &page)
		out := map[int64]map[string]any{}
		for _, it := range page.Items {
			out[int64(it["id"].(float64))] = it
		}
		return out
	}
	team := rows(u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-records?%s", base, u.alpha, u.rng), u.as.jwt, nil))
	platform := rows(u.do("GET", base+"/admin/usage-records?"+u.rng, u.adm.jwt, nil))
	for id, image := range map[int64]bool{img: true, plain: false} {
		check("team list", team[id], image)
		check("platform list", platform[id], image)
		one := u.do("GET", fmt.Sprintf("%s/team/usage-records/%d", base, id), u.as.jwt, nil)
		require.Equal(t, 200, one.Status, one.raw)
		var rec map[string]any
		one.into(t, &rec)
		check("record", rec, image)
	}
}

func firstCursor(u *usageEnv) string {
	p, _ := u.records(u.as, u.alpha, "page_size=1")
	require.NotEmpty(u.t, p.NextCursor)
	return p.NextCursor
}

func TestUsageTrendAndModelsOverHTTP(t *testing.T) {
	u := newUsageEnv(t)
	u.seed(u.alice.NativeUserID, "claude-x", 100, 1.25, 3*time.Hour)
	u.seed(u.bob.NativeUserID, "gpt-y", 200, 0.5, 2*time.Hour)
	u.seed(u.bob.NativeUserID, "claude-x", 50, 0, time.Hour)
	u.seed(u.dave.NativeUserID, "gpt-y", 30, 0.25, 30*time.Minute)
	u.seed(u.carol.NativeUserID, "gpt-y", 1000, 9, 10*time.Minute)

	type totals struct {
		Requests            int64    `json:"requests"`
		InputTokens         int64    `json:"input_tokens"`
		OutputTokens        int64    `json:"output_tokens"`
		CacheCreationTokens int64    `json:"cache_creation_tokens"`
		CacheReadTokens     int64    `json:"cache_read_tokens"`
		TotalTokens         int64    `json:"total_tokens"`
		Cost                *float64 `json:"cost"`
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	counts := func(x totals) [6]int64 {
		return [6]int64{x.Requests, x.InputTokens, x.OutputTokens, x.CacheCreationTokens, x.CacheReadTokens, x.TotalTokens}
	}
	for _, c := range []struct {
		name     string
		s        *session
		team     int64
		subtree  string
		requests int64
		cost     float64
	}{
		{"alpha", u.as, u.alpha, "0", 3, 1.75}, {"alpha subtree", u.as, u.alpha, "1", 4, 2.0},
		{"sub", u.as, u.sub, "0", 1, 0.25}, {"platform", u.adm, u.adm.teamID, "1", 5, 11.0},
	} {
		q := u.rng + "&subtree=" + c.subtree
		// The existing totals endpoint is the reference for requests and tokens.
		ref := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage?%s", base, c.team, q), c.s.jwt, nil)
		require.Equal(t, 200, ref.Status, ref.raw)
		var want totals
		ref.into(t, &want)
		require.Equal(t, c.requests, want.Requests, c.name)

		for _, gran := range []string{"day", "hour", ""} {
			tr := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage/trend?%s&granularity=%s&timezone=Asia/Shanghai", base, c.team, q, gran), c.s.jwt, nil)
			require.Equal(t, 200, tr.Status, tr.raw)
			noForbidden(t, tr.raw, "the trend")
			var d struct {
				Granularity string `json:"granularity"`
				Timezone    string `json:"timezone"`
				Buckets     []struct {
					Start time.Time `json:"start"`
					totals
				} `json:"buckets"`
				Totals totals `json:"totals"`
			}
			tr.into(t, &d)
			require.Equal(t, "Asia/Shanghai", d.Timezone)
			// The range is 25 hours: every wall-clock hour / calendar day it touches.
			from, to := u.at.Add(-24*time.Hour).In(shanghai), u.at.Add(time.Hour).Add(-time.Nanosecond).In(shanghai)
			wantBuckets := int(to.Truncate(time.Hour).Sub(from.Truncate(time.Hour))/time.Hour) + 1
			if gran != "hour" {
				require.Equal(t, "day", d.Granularity)
				midnight := func(x time.Time) time.Time { return time.Date(x.Year(), x.Month(), x.Day(), 0, 0, 0, 0, shanghai) }
				wantBuckets = int(midnight(to).Sub(midnight(from))/(24*time.Hour)) + 1
			}
			require.Len(t, d.Buckets, wantBuckets, "%s %s: zero-filled and contiguous", c.name, gran)
			var sum [6]int64
			var cost float64
			for i, b := range d.Buckets {
				for k, v := range counts(b.totals) {
					sum[k] += v
				}
				require.NotNil(t, b.Cost)
				cost += *b.Cost
				if i > 0 {
					require.True(t, b.Start.After(d.Buckets[i-1].Start))
				}
			}
			require.Equal(t, counts(want), sum, "%s %s: buckets add up to the totals endpoint", c.name, gran)
			require.Equal(t, counts(want), counts(d.Totals), c.name)
			require.InDelta(t, c.cost, cost, 1e-9, c.name)
			require.InDelta(t, c.cost, *d.Totals.Cost, 1e-9, c.name)
		}

		md := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage/models?%s", base, c.team, q), c.s.jwt, nil)
		require.Equal(t, 200, md.Status, md.raw)
		noForbidden(t, md.raw, "the model split")
		var m struct {
			Models []struct {
				Model string `json:"model"`
				totals
			} `json:"models"`
			Totals totals `json:"totals"`
		}
		md.into(t, &m)
		var sum [6]int64
		var cost float64
		for i, x := range m.Models {
			for k, v := range counts(x.totals) {
				sum[k] += v
			}
			cost += *x.Cost
			require.Contains(t, []string{"claude-x", "gpt-y"}, x.Model)
			if i > 0 {
				require.GreaterOrEqual(t, *m.Models[i-1].Cost, *x.Cost, "sorted by cost")
			}
		}
		require.Equal(t, counts(want), sum, "%s: models add up to the totals endpoint", c.name)
		require.Equal(t, counts(want), counts(m.Totals), c.name)
		require.InDelta(t, c.cost, cost, 1e-9, c.name)
	}

	// Granularity and range rules.
	trend := fmt.Sprintf("%s/team/teams/%d/usage/trend", base, u.alpha)
	now := time.Now().UTC()
	span := func(d time.Duration) string {
		return url.Values{"start": {now.Add(-d).Format(time.RFC3339)}, "end": {now.Format(time.RFC3339)}}.Encode()
	}
	expect := func(status int, reason string, queries ...string) {
		t.Helper()
		for _, query := range queries {
			r := u.do("GET", trend+"?"+query, u.as.jwt, nil)
			require.Equal(t, status, r.Status, "%s: %s", query, r.raw)
			require.Equal(t, reason, r.Reason, query)
		}
	}
	expect(400, httpapi.ReasonInvalidRequest, u.rng+"&granularity=week", "start=2026-01-02")
	// Without a range the last 30 days apply, which is too long for hours.
	expect(400, "GATEX_HOURLY_RANGE_TOO_LARGE", span(8*24*time.Hour)+"&granularity=hour", "granularity=hour")
	expect(400, "GATEX_RANGE_TOO_LARGE", span(94*24*time.Hour)+"&granularity=day")
	expect(200, "", span(7*24*time.Hour)+"&granularity=hour", span(93*24*time.Hour)+"&granularity=day", "")
	models := fmt.Sprintf("%s/team/teams/%d/usage/models", base, u.alpha)
	require.Equal(t, 200, u.do("GET", models, u.as.jwt, nil).Status)
	big := u.do("GET", models+"?"+span(94*24*time.Hour), u.as.jwt, nil)
	require.Equal(t, []any{400, "GATEX_RANGE_TOO_LARGE"}, []any{big.Status, big.Reason})
}

// A reset whose session clean-up fails still hands out the password (202), and
// force-logout finishes what was left.
func TestResetPasswordKeepsPasswordWhenCleanupFails(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	bs := e.firstLogin(bob)
	code, _ := e.whoami(bs.jwt)
	require.Equal(t, 200, code)

	e.mr.SetError("LOADING injected redis outage")
	r := e.do("POST", fmt.Sprintf("%s/admin/users/%d/reset-password", base, bob.PersonID), adm.jwt, nil)
	e.mr.SetError("")
	require.Equal(t, 202, r.Status, r.raw)
	require.Equal(t, httpapi.ReasonPasswordResetIncomplete, r.Reason)
	require.Equal(t, 0, r.Code)
	require.NotContains(t, r.raw, "LOADING")
	require.NotContains(t, r.raw, "redis")
	var d struct {
		TempPassword    string `json:"temp_password"`
		SessionsRevoked *bool  `json:"sessions_revoked"`
		Failed          []struct {
			MemberID int64  `json:"member_id"`
			Reason   string `json:"reason"`
		} `json:"failed"`
	}
	r.into(t, &d)
	require.NotEmpty(t, d.TempPassword)
	require.NotNil(t, d.SessionsRevoked)
	require.False(t, *d.SessionsRevoked)
	require.Len(t, d.Failed, 1)
	require.Equal(t, bob.MemberID, d.Failed[0].MemberID)
	require.Equal(t, httpapi.FailureLogout, d.Failed[0].Reason)

	// The password WAS changed: the old one is dead, the returned one works.
	require.Equal(t, 401, e.login("bob@example.com", goodPW).Status)
	fresh := e.loginOK("bob@example.com", d.TempPassword)
	sel := e.selectTeam(fresh, bob.MemberID)
	require.Equal(t, 403, sel.Status, sel.raw)
	require.Equal(t, "PASSWORD_CHANGE_REQUIRED", sel.Reason)
	// The old GateX session died with the password; the upstream token is what was left.
	require.Equal(t, 401, e.do("GET", base+"/auth/me", bs.gxs, nil).Status)
	code, _ = e.whoami(bs.jwt)
	require.Equal(t, 200, code, "the clean-up that failed")

	fl := e.do("POST", fmt.Sprintf("%s/admin/users/%d/force-logout", base, bob.PersonID), adm.jwt, nil)
	require.Equal(t, 200, fl.Status, fl.raw)
	code, _ = e.whoami(bs.jwt)
	require.Equal(t, 401, code)
	// Force-logout does not touch the password.
	require.Equal(t, 200, e.login("bob@example.com", d.TempPassword).Status)

	// The ordinary answer now carries the same fields.
	ok := e.do("POST", fmt.Sprintf("%s/admin/users/%d/reset-password", base, bob.PersonID), adm.jwt, nil)
	require.Equal(t, 200, ok.Status, ok.raw)
	require.Equal(t, true, ok.field(t, "sessions_revoked"))
	require.NotEmpty(t, ok.field(t, "temp_password"))
	require.Equal(t, []any{}, ok.field(t, "failed"))
}
