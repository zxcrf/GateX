//go:build integration

package gatex_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// teamErr is one ops_error_logs row of seedError; zero values keep the defaults.
type teamErr struct {
	native     int64 // 0: no owner (never authenticated)
	status     int   // the status the client got; default 502
	phase, typ string
	model      string
	requestID  string
	countTok   bool
	ago        time.Duration
}

// seedError inserts a failed request with every column a team admin must not
// see filled with a recognisable value: the serving account, the upstream's
// own status and error text, and the platform's attribution.
func (u *usageEnv) seedError(e teamErr) (id, key int64) {
	u.t.Helper()
	u.seq++
	if e.status == 0 {
		e.status = 502
	}
	if e.phase == "" {
		e.phase, e.typ = "upstream", "upstream_error"
	}
	if e.model == "" {
		e.model = "claude-x"
	}
	var user, k any
	if e.native > 0 {
		require.NoError(u.t, u.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,$3) RETURNING id`,
			e.native, fmt.Sprintf("sk-secret-key-%d", u.seq), fmt.Sprintf("key-%d", u.seq)).Scan(&key))
		user, k = e.native, key
	}
	require.NoError(u.t, u.db.QueryRow(`
INSERT INTO ops_error_logs (user_id, api_key_id, account_id, group_id, client_request_id, request_id, client_ip, platform,
  model, requested_model, upstream_model, stream, user_agent, error_phase, error_type, status_code, error_message, error_body,
  error_source, error_owner, upstream_status_code, upstream_error_message, upstream_error_detail, is_count_tokens, created_at)
VALUES ($1, $2, $3, $4, NULLIF($5, ''), 'secret-gateway-request-id', '198.51.100.7', 'anthropic',
  'secret-mapped-model', $6, 'secret-upstream-model', TRUE, 'curl/8', $7, $8, $9, 'The request failed', 'secret-error-body',
  'secret-source', 'secret-owner', 529, 'secret-upstream-message', 'secret-upstream-detail', $10, $11)
RETURNING id`, user, k, u.acct, u.group, e.requestID, e.model, e.phase, e.typ, e.status, e.countTok, u.at.Add(-e.ago)).Scan(&id))
	return id, key
}

type teamErrPage struct {
	Items []struct {
		ID          int64   `json:"id"`
		RequestID   string  `json:"request_id"`
		Model       string  `json:"model"`
		APIKeyName  string  `json:"api_key_name"`
		StatusCode  int     `json:"status_code"`
		Category    string  `json:"category"`
		Message     string  `json:"message"`
		Stream      bool    `json:"stream"`
		ClientIP    *string `json:"client_ip"`
		MemberID    int64   `json:"member_id"`
		MemberEmail string  `json:"member_email"`
		TeamCode    string  `json:"team_code"`
	} `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	ErrorLog struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
	} `json:"error_log"`
}

func (p teamErrPage) ids() []int64 {
	out := []int64{}
	for _, it := range p.Items {
		out = append(out, it.ID)
	}
	return out
}

func (u *usageEnv) teamErrors(s *session, team int64, query string) (teamErrPage, *reply) {
	u.t.Helper()
	r := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-errors?%s&%s", base, team, u.rng, query), s.jwt, nil)
	require.Equal(u.t, 200, r.Status, r.raw)
	var p teamErrPage
	r.into(u.t, &p)
	return p, r
}

// Nothing about the serving account, the upstream's own answer, the mapped
// model or the platform's attribution may appear in a team error response.
var forbiddenTeamErrorText = []string{
	"account", "acct-secret-name", "secret-upstream-message", "secret-upstream-detail", "upstream_status", "529",
	"secret-source", "secret-owner", "error_source", "error_owner", "secret-error-body", "error_body",
	"secret-mapped-model", "secret-upstream-model", "secret-gateway-request-id", "sk-secret-key", `"user_id"`,
	"user_agent", "curl/8", "platform", "anthropic", "group", "g-main",
}

func noForbiddenTeamError(t *testing.T, raw, what string) {
	t.Helper()
	for _, bad := range forbiddenTeamErrorText {
		require.NotContains(t, raw, bad, "%s leaks %q", what, bad)
	}
}

// TestTeamUsageErrors: 团队 → 错误请求 lists the failed requests of the team's
// members (含下级 on request) with a whitelist of fields, and the detail
// answers 404 outside the caller's scope.
func TestTeamUsageErrors(t *testing.T) {
	u := newUsageEnv(t)
	a1, _ := u.seedError(teamErr{native: u.alice.NativeUserID, status: 429, phase: "request", typ: "rate_limit_error", model: "gpt-y", ago: 3 * time.Hour})
	b1, bobKey := u.seedError(teamErr{native: u.bob.NativeUserID, requestID: "req-bob-1", ago: 2 * time.Hour})
	d1, _ := u.seedError(teamErr{native: u.dave.NativeUserID, status: 400, phase: "request", typ: "invalid_request_error", ago: time.Hour})
	c1, _ := u.seedError(teamErr{native: u.carol.NativeUserID, ago: 30 * time.Minute})
	// Never listed: a recovered upstream error (the client got 200), a
	// count_tokens request, a request without an owner, one outside the range.
	recovered, _ := u.seedError(teamErr{native: u.bob.NativeUserID, status: 200, ago: 90 * time.Minute})
	counting, _ := u.seedError(teamErr{native: u.bob.NativeUserID, countTok: true, ago: 80 * time.Minute})
	u.seedError(teamErr{status: 401, phase: "auth", typ: "authentication_error", ago: 70 * time.Minute})
	u.seedError(teamErr{native: u.bob.NativeUserID, ago: 48 * time.Hour})
	// A blocked stream (cyber_policy) answers 200 and is still a failure the member saw.
	cyber, _ := u.seedError(teamErr{native: u.bob.NativeUserID, status: 200, phase: "request", typ: "cyber_policy", ago: 10 * time.Minute})

	// The team admin: its team, newest first; the subtree on request; never beta.
	p, raw := u.teamErrors(u.as, u.alpha, "")
	require.Equal(t, []int64{cyber, b1, a1}, p.ids())
	require.EqualValues(t, 3, p.Total)
	require.Equal(t, 1, p.Page)
	require.Equal(t, httpapi.DefaultPageSize, p.PageSize)
	require.True(t, p.ErrorLog.Available)
	noForbiddenTeamError(t, raw.raw, "the list")
	sub, _ := u.teamErrors(u.as, u.alpha, "subtree=1")
	require.Equal(t, []int64{cyber, d1, b1, a1}, sub.ids())

	// The platform administrator sees the same rows of the same team, and every team from the root.
	plat, rawPlat := u.teamErrors(u.adm, u.alpha, "subtree=1")
	require.Equal(t, sub.ids(), plat.ids())
	noForbiddenTeamError(t, rawPlat.raw, "the platform's team list")
	root, _ := u.teamErrors(u.adm, u.adm.teamID, "subtree=1")
	require.Equal(t, []int64{cyber, c1, d1, b1, a1}, root.ids())
	require.NotContains(t, root.ids(), recovered)
	require.NotContains(t, root.ids(), counting)

	// Every field, under its documented name, and nothing else.
	var page struct {
		Items []map[string]any `json:"items"`
	}
	raw.into(t, &page)
	keys := []string{}
	for k := range page.Items[1] {
		keys = append(keys, k)
	}
	require.ElementsMatch(t, []string{
		"id", "created_at", "request_id", "model", "api_key_id", "api_key_name", "status_code", "category", "message", "stream", "client_ip",
		"member_id", "member_email", "member_display_name", "member_status", "team_id", "team_code", "team_name",
	}, keys)
	b := p.Items[1]
	require.Equal(t, []any{"req-bob-1", "claude-x", 502, "upstream", "The request failed", true, "198.51.100.7", u.bob.MemberID, "bob@example.com", "alpha"},
		[]any{b.RequestID, b.Model, b.StatusCode, b.Category, b.Message, b.Stream, *b.ClientIP, b.MemberID, b.MemberEmail, b.TeamCode})
	require.Equal(t, []string{"cyber", "rate_limit"}, []string{p.Items[0].Category, p.Items[2].Category})
	require.EqualValues(t, bobKey, page.Items[1]["api_key_id"])

	// Filters, and paging with the total of the whole listing.
	for query, want := range map[string][]int64{
		fmt.Sprintf("subtree=1&member_id=%d", u.bob.MemberID):   {cyber, b1},
		fmt.Sprintf("subtree=1&member_id=%d", u.carol.MemberID): {},
		fmt.Sprintf("member_id=%d", u.dave.MemberID):            {},
		fmt.Sprintf("subtree=1&api_key_id=%d", bobKey):          {b1},
		"subtree=1&api_key_id=999999":                           {},
		"subtree=1&model=gpt-y":                                 {a1},
		"subtree=1&model=secret-mapped-model":                   {},
		"subtree=1&status_code=400":                             {d1},
		"subtree=1&status_code=529":                             {},
		"subtree=1&request_id=req-bob-1":                        {b1},
		"subtree=1&request_id=secret-gateway-request-id":        {},
	} {
		got, _ := u.teamErrors(u.as, u.alpha, query)
		require.Equal(t, want, got.ids(), query)
		require.EqualValues(t, len(want), got.Total, query)
	}
	p2, _ := u.teamErrors(u.as, u.alpha, "subtree=1&page=2&page_size=3")
	require.Equal(t, []int64{a1}, p2.ids())
	require.EqualValues(t, 4, p2.Total)
	require.Equal(t, 2, p2.Page)
	past, _ := u.teamErrors(u.as, u.alpha, "subtree=1&page=3&page_size=3")
	require.Equal(t, []int64{}, past.ids())

	// Who may ask: the team admin of the team, the platform; not a member, not another team.
	path := func(team int64) string { return fmt.Sprintf("%s/team/teams/%d/usage-errors?%s", base, team, u.rng) }
	require.Equal(t, 403, u.do("GET", path(u.alpha), u.bs.jwt, nil).Status)
	outside := u.do("GET", path(u.beta), u.as.jwt, nil)
	require.Equal(t, 404, outside.Status, outside.raw)
	for query, reason := range map[string]string{
		"status_code=abc":          httpapi.ReasonInvalidRequest,
		"status_code=600":          httpapi.ReasonInvalidRequest,
		"page=0":                   httpapi.ReasonInvalidRequest,
		"page=10000&page_size=100": "GATEX_PAGE_TOO_DEEP",
		"member_id=x":              httpapi.ReasonInvalidRequest,
	} {
		r := u.do("GET", path(u.alpha)+"&"+query, u.as.jwt, nil)
		require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
		require.Equal(t, reason, r.Reason, query)
	}
	noRange := u.do("GET", fmt.Sprintf("%s/team/teams/%d/usage-errors", base, u.alpha), u.as.jwt, nil)
	require.Equal(t, 400, noRange.Status, noRange.raw)

	// The detail: the fields of the list; 404 outside the scope, exactly like a missing row.
	detail := func(s *session, id int64) *reply {
		return u.do("GET", fmt.Sprintf("%s/team/usage-errors/%d", base, id), s.jwt, nil)
	}
	missing := detail(u.as, 999999)
	require.Equal(t, 404, missing.Status, missing.raw)
	for _, a := range []struct {
		who  string
		s    *session
		id   int64
		seen bool
	}{
		{"alice reads bob", u.as, b1, true},
		{"alice reads dave (sub)", u.as, d1, true},
		{"alice reads carol", u.as, c1, false},
		{"alice reads a recovered error", u.as, recovered, false},
		{"alice reads a count_tokens error", u.as, counting, false},
		{"platform reads carol", u.adm, c1, true},
	} {
		r := detail(a.s, a.id)
		if !a.seen {
			require.Equal(t, 404, r.Status, "%s: %s", a.who, r.raw)
			require.Equal(t, missing.raw, r.raw, a.who)
			continue
		}
		require.Equal(t, 200, r.Status, "%s: %s", a.who, r.raw)
		noForbiddenTeamError(t, r.raw, a.who)
	}
	require.Equal(t, 403, detail(u.bs, b1).Status)
	var one map[string]any
	detail(u.as, b1).into(t, &one)
	dkeys := []string{}
	for k := range one {
		dkeys = append(dkeys, k)
	}
	require.ElementsMatch(t, keys, dkeys)
	require.Equal(t, "req-bob-1", one["request_id"])
	require.Equal(t, "bob@example.com", one["member_email"])
	buf, _ := json.Marshal(one)
	noForbiddenTeamError(t, string(buf), "the detail")

	// Ops monitoring switched off: the rows already logged stay, and the answer says the log is not being written.
	_, err := u.db.Exec(`INSERT INTO settings (key, value) VALUES ('ops_monitoring_enabled', 'false') ON CONFLICT (key) DO UPDATE SET value = 'false'`)
	require.NoError(t, err)
	off, _ := u.teamErrors(u.as, u.alpha, "")
	require.False(t, off.ErrorLog.Available)
	require.Equal(t, "ops_disabled", off.ErrorLog.Reason)
	require.Equal(t, []int64{cyber, b1, a1}, off.ids())
}
