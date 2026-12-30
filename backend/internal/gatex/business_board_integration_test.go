//go:build integration

package gatex_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// The business usage board over HTTP (docs/gatex/design/business-token-board.md):
// the platform's reads behind the admin guard and the 30 s cache under the
// "biz:" prefix, the team's reads inside the caller's own scope, the window's
// edges (month by default, never day, no future window, 93 days) and the
// running period cut at the snapshot instant.

// boardWindowKeys are the window fields every answer carries.
var boardWindowKeys = []string{
	"effective_end", "elapsed_days", "end", "is_partial", "period",
	"prev_effective_end", "prev_end", "prev_start", "rollup_only", "start",
}

// boardAccount is the upstream account the board's usage rows are billed to.
func boardAccount(t *testing.T, k *keysEnv) int64 {
	t.Helper()
	var id int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type)
VALUES ('board-upstream','openai','apikey') RETURNING id`).Scan(&id))
	return id
}

// boardUsage inserts one usage row, its tokens split into new input, reuse and
// output.
func boardUsage(t *testing.T, k *keysEnv, acct, native, keyID int64, at time.Time, in, reuse, out int) {
	t.Helper()
	_, err := k.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at)
VALUES ($1,$2,$3,$4,'m-board',$5,$6,0,$7,0,0,0.5,0.5,1,0,0,TRUE,1200,300,$8)`,
		native, keyID, acct, fmt.Sprintf("board-%d-%d", native, at.UnixNano()), in, out, reuse, at)
	require.NoError(t, err)
}

// boardAt is noon UTC of yesterday: a window around it lies in the past and in
// one natural day whatever hour the test runs, so its daily series has one
// bucket.
func boardAt() time.Time {
	return time.Now().UTC().Add(-24 * time.Hour).Truncate(24 * time.Hour).Add(12 * time.Hour)
}

// boardRange is the custom window of an hour either side of at.
func boardRange(at time.Time) string {
	return fmt.Sprintf("start_time=%s&end_time=%s",
		at.Add(-time.Hour).Format(time.RFC3339), at.Add(time.Hour).Format(time.RFC3339))
}

// boardTime reads an instant of an answer (RFC 3339, with or without fractions).
func boardTime(t *testing.T, raw string) time.Time {
	t.Helper()
	got, err := time.Parse(time.RFC3339Nano, raw)
	require.NoError(t, err, raw)
	return got
}

// boardTotals is the totals of a summary answer.
func boardTotals(t *testing.T, r *reply) map[string]any {
	t.Helper()
	require.Equal(t, 200, r.Status, r.raw)
	var out map[string]any
	r.into(t, &out)
	totals, ok := out["totals"].(map[string]any)
	require.True(t, ok, r.raw)
	return totals
}

// The platform's reads: the admin guard, the documented shape, and the figures
// of one window.
func TestBusinessBoardOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)

	win := "period=custom&" + boardRange(at)
	summary := "/admin/dashboard/business/summary?" + win
	activity := "/admin/dashboard/business/activity?" + win

	// The platform administrator reads; nobody else does.
	for name, path := range map[string]string{"summary": summary, "activity": activity} {
		require.Equal(t, 200, k.call("GET", path, k.adm, nil).Status, name)
		for who, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
			require.Equal(t, 403, k.call("GET", path, s, nil).Status, who+" "+name)
		}
		require.Equal(t, 401, k.call("GET", path, nil, nil).Status, name)
	}

	// The shape the page reads.
	var s map[string]any
	k.call("GET", summary, k.adm, nil).into(t, &s)
	require.Equal(t, []string{"adoption", "prev_totals", "snapshot_at", "timezone", "totals", "window"}, jsonKeys(s))
	require.Equal(t, boardWindowKeys, jsonKeys(s["window"].(map[string]any)))
	require.Equal(t, "custom", s["window"].(map[string]any)["period"])
	require.Equal(t, false, s["window"].(map[string]any)["is_partial"], "a window that ended is whole")
	require.EqualValues(t, 1, s["window"].(map[string]any)["elapsed_days"])
	require.Equal(t, []string{"active_keys", "active_members", "active_users_total", "covered_teams", "distinct_apps", "named_keys", "penetration", "total_members"},
		jsonKeys(s["adoption"].(map[string]any)))
	require.Equal(t, []string{"avg_duration_ms", "context_reuse_rate", "context_reuse_share", "context_reuse_tokens",
		"cost", "cost_per_million_tokens", "duration_sample_count", "isl", "new_input_share", "new_input_tokens",
		"osl", "output_share", "output_tokens", "output_tps", "prompt_tokens", "requests", "total_tokens",
		"ttft_censored", "ttft_fast_rate", "ttft_ms", "ttft_samples", "ttft_slow_rate"},
		jsonKeys(s["totals"].(map[string]any)))
	totals := s["totals"].(map[string]any)
	require.EqualValues(t, 1, totals["requests"])
	require.EqualValues(t, 1000, totals["total_tokens"])
	require.EqualValues(t, 900, totals["prompt_tokens"], "the whole input: 800 uncached + 100 cache reads")
	require.InDelta(t, 1.0/9, totals["context_reuse_rate"], 1e-9, "cache reads over the whole input")
	require.EqualValues(t, 1, totals["duration_sample_count"])
	require.InDelta(t, 900, totals["isl"], 1e-9, "the whole prompt of the only request")
	require.InDelta(t, 100, totals["osl"], 1e-9)
	require.EqualValues(t, 1, totals["ttft_samples"])
	require.InDelta(t, 300, totals["ttft_ms"], 1e-9)
	// The single 300 ms sample is fast; no sample is slower than 3000 ms (#199).
	require.InDelta(t, 1, totals["ttft_fast_rate"], 1e-9)
	require.InDelta(t, 0, totals["ttft_slow_rate"], 1e-9)
	require.InDelta(t, 100.0*1000/900, totals["output_tps"], 1e-9, "output tokens over the decode milliseconds")
	adoption := s["adoption"].(map[string]any)
	require.EqualValues(t, 6, adoption["total_members"], "the five members plus the root team's own administrator")
	require.EqualValues(t, 1, adoption["active_members"])
	require.InDelta(t, 1.0/6, adoption["penetration"], 1e-9)
	require.EqualValues(t, 1, adoption["active_users_total"])
	require.EqualValues(t, 1, adoption["active_keys"])
	require.EqualValues(t, 0, adoption["named_keys"], "the key carries no application name yet")
	require.EqualValues(t, 0, adoption["distinct_apps"])

	var a map[string]any
	k.call("GET", activity, k.adm, nil).into(t, &a)
	require.Equal(t, []string{"activity_tiers", "daily", "hours", "peak_date", "peak_dau", "peak_hour", "timezone", "weekdays", "window"}, jsonKeys(a))
	require.Len(t, a["weekdays"].([]any), 7)
	require.Len(t, a["hours"].([]any), 24)
	daily := a["daily"].([]any)
	require.Len(t, daily, 1, "one natural day, filled")
	require.Equal(t, at.Format("2006-01-02"), daily[0].(map[string]any)["date"])
	require.EqualValues(t, 1000, daily[0].(map[string]any)["total_tokens"])
	require.EqualValues(t, 1, a["peak_dau"])
	require.Equal(t, at.Format("2006-01-02"), a["peak_date"])
	require.Equal(t, "short", a["activity_tiers"].(map[string]any)["mode"], "a one-day window")
	require.Len(t, a["activity_tiers"].(map[string]any)["tiers"].([]any), 3)
}

// The team's reads belong to the caller's scope: a team outside it is not
// found, like a missing one; the subtree is covered by default.
func TestBusinessBoardTeamScope(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100) // 1000 tokens, alpha
	boardUsage(t, k, acct, k.dave.NativeUserID, k.daveKey, at, 400, 0, 100) // 500 tokens, sub

	win := "period=custom&" + boardRange(at)
	path := func(team int64, section string) string {
		return fmt.Sprintf("/team/teams/%d/usage/business/%s?%s", team, section, win)
	}
	for _, section := range []string{"summary", "activity"} {
		// alice administers alpha and, inside it, sub: beta is outside her scope.
		got := k.call("GET", path(k.beta, section), k.as, nil)
		require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{got.Status, got.Reason}, section)
		// a team that does not exist at all is the same 404
		got = k.call("GET", path(999999, section), k.cs, nil)
		require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{got.Status, got.Reason}, section)
		// a malformed id is a 400
		got = k.call("GET", "/team/teams/abc/usage/business/"+section+"?"+win, k.cs, nil)
		require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, section)
		// her own team, subtree on
		require.Equal(t, 200, k.call("GET", path(k.alpha, section), k.as, nil).Status, section)
	}

	// subtree=1 (the default) covers sub; only an explicit 0 narrows it.
	totals := boardTotals(t, k.call("GET", path(k.alpha, "summary"), k.as, nil))
	require.EqualValues(t, 2, totals["requests"])
	require.EqualValues(t, 1500, totals["total_tokens"])
	totals = boardTotals(t, k.call("GET", path(k.alpha, "summary")+"&subtree=0", k.as, nil))
	require.EqualValues(t, 1, totals["requests"], "bob alone: dave is in sub")
	require.EqualValues(t, 1000, totals["total_tokens"])
	totals = boardTotals(t, k.call("GET", path(k.sub, "summary"), k.as, nil))
	require.EqualValues(t, 1, totals["requests"], "sub's own subtree")
	require.EqualValues(t, 500, totals["total_tokens"])
	// the platform administrator reads the same team through the same route
	totals = boardTotals(t, k.call("GET", path(k.alpha, "summary"), k.adm, nil))
	require.EqualValues(t, 2, totals["requests"])
	// a flag that is not a boolean is refused
	got := k.call("GET", path(k.alpha, "summary")+"&subtree=yes", k.as, nil)
	require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, got.raw)
}

// The window's edges: month by default, day refused, no future window, at most
// 93 days.
func TestBusinessBoardWindowBoundaries(t *testing.T) {
	k := newKeysEnv(t)
	at := boardAt()
	base := "/admin/dashboard/business/summary"

	// period: month is the default; day is refused on purpose.
	var d map[string]any
	k.call("GET", base+"?timezone=Asia/Shanghai", k.adm, nil).into(t, &d)
	require.Equal(t, "month", d["window"].(map[string]any)["period"])
	require.Equal(t, "Asia/Shanghai", d["timezone"])
	// A window with no call has no latency sample: both fast/slow rates are null
	// (JSON null), never 0% (#199).
	empty := d["totals"].(map[string]any)
	require.EqualValues(t, 0, empty["ttft_samples"])
	require.Nil(t, empty["ttft_fast_rate"])
	require.Nil(t, empty["ttft_slow_rate"])
	require.Nil(t, d["prev_totals"].(map[string]any)["ttft_fast_rate"])
	require.Nil(t, d["prev_totals"].(map[string]any)["ttft_slow_rate"])
	for _, period := range []string{"day", "year", "MONTH"} {
		got := k.call("GET", base+"?period="+period, k.adm, nil)
		require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, period+": "+got.raw)
	}
	// week, and the date that period holds
	k.call("GET", base+"?period=week&date=2024-05-15&timezone=Asia/Shanghai", k.adm, nil).into(t, &d)
	w := d["window"].(map[string]any)
	require.Equal(t, "2024-05-13T00:00:00+08:00", w["start"], "the week starts on Monday")
	require.Equal(t, "2024-05-20T00:00:00+08:00", w["end"])
	require.Equal(t, "2024-05-06T00:00:00+08:00", w["prev_start"])
	got := k.call("GET", base+"?period=week&date=15-05-2024", k.adm, nil)
	require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, got.raw)

	// a custom window: both bounds are required
	got = k.call("GET", base+"?period=custom&start_time="+at.Format(time.RFC3339), k.adm, nil)
	require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, got.raw)
	got = k.call("GET", base+"?period=custom&start_time=2024-01-01&end_time=2023-12-01", k.adm, nil)
	require.Equal(t, []any{400, "GATEX_INVALID_RANGE"}, []any{got.Status, got.Reason}, got.raw)

	// a window that has not begun: refused, not answered with zeros
	future := time.Now().UTC().Add(48 * time.Hour)
	got = k.call("GET", base+"?period=custom&"+boardRange(future), k.adm, nil)
	require.Equal(t, []any{400, "GATEX_INVALID_RANGE"}, []any{got.Status, got.Reason}, got.raw)
	// 93 days are allowed, one more is not
	require.Equal(t, 200, k.call("GET", base+"?period=custom&start_time=2024-01-01&end_time=2024-04-03", k.adm, nil).Status)
	got = k.call("GET", base+"?period=custom&start_time=2024-01-01&end_time=2024-04-04", k.adm, nil)
	require.Equal(t, []any{400, "GATEX_RANGE_TOO_LARGE"}, []any{got.Status, got.Reason}, got.raw)
}

// The platform answers are cached for 30 s under the "biz:" prefix, and renaming
// an application drops them at once.
func TestBusinessBoardCacheAndKeyAppInvalidation(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)

	win := "period=custom&" + boardRange(at)
	summary := "/admin/dashboard/business/summary?" + win
	activity := "/admin/dashboard/business/activity?" + win

	for name, path := range map[string]string{"summary": summary, "activity": activity} {
		require.Equal(t, "miss", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"), name)
		require.Equal(t, "hit", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"), name)
	}

	// naming the key is visible in the next answer, not after the TTL
	put := k.call("PUT", fmt.Sprintf("/team/keys/%d/app", k.bobKey), k.adm, map[string]string{"app_name": "board-app-1"})
	require.Equal(t, 200, put.Status, put.raw)
	require.Equal(t, "miss", k.call("GET", summary, k.adm, nil).Header.Get("X-Dashboard-Cache"), "the cache was dropped by the edit")
	require.Equal(t, "hit", k.call("GET", summary, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Contains(t, k.call("GET", summary, k.adm, nil).raw, `"named_keys":1`)
}

// Team answers are cached under the "biz:" prefix too, scope is checked before
// reading the cache (an out-of-scope caller still gets 404 on a warm entry),
// platform and team-admin views keep distinct keys, and putKeyApp invalidates
// team entries as well.
func TestBusinessBoardTeamCacheAndScopeIsolation(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)
	// Upstream admin in alpha: platform admin sees their rows, team admin does not.
	ops := k.createMember(k.adm, k.alpha, "ops-cache@example.com", "team_member")
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, ops.NativeUserID)
	require.NoError(t, err)
	opsKey := k.key(ops.NativeUserID, "ops cache", "active", &k.group)
	boardUsage(t, k, acct, ops.NativeUserID, opsKey, at, 8000, 0, 2000)

	win := "period=custom&" + boardRange(at)
	teamPath := func(section string) string {
		return fmt.Sprintf("/team/teams/%d/usage/business/%s?%s", k.alpha, section, win)
	}
	for _, section := range []string{"summary", "activity"} {
		p := teamPath(section)
		first := k.call("GET", p, k.as, nil)
		require.Equal(t, 200, first.Status, first.raw)
		require.Equal(t, "miss", first.Header.Get("X-Dashboard-Cache"), section)
		second := k.call("GET", p, k.as, nil)
		require.Equal(t, 200, second.Status, second.raw)
		require.Equal(t, "hit", second.Header.Get("X-Dashboard-Cache"), section)

		// Out-of-scope team admin must still get 404 even when alpha's entry is warm.
		denied := k.call("GET", p, k.cs, nil)
		require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{denied.Status, denied.Reason}, section)
	}

	// Platform admin viewing the same team must not reuse the team admin's cache entry.
	admTeam := k.call("GET", teamPath("summary"), k.adm, nil)
	require.Equal(t, "miss", admTeam.Header.Get("X-Dashboard-Cache"))
	require.EqualValues(t, 2, boardTotals(t, admTeam)["requests"])
	require.EqualValues(t, 1, boardTotals(t, k.call("GET", teamPath("summary"), k.as, nil))["requests"])

	// putKeyApp drops team cache entries under "biz:" too.
	put := k.call("PUT", fmt.Sprintf("/team/keys/%d/app", k.bobKey), k.adm, map[string]string{"app_name": "team-app-1"})
	require.Equal(t, 200, put.Status, put.raw)
	after := k.call("GET", teamPath("summary"), k.as, nil)
	require.Equal(t, "miss", after.Header.Get("X-Dashboard-Cache"))
	require.Contains(t, after.raw, `"named_keys":1`)
}

// A team view hides the upstream administrators' usage; the platform view does
// not. Both read the same rows.
func TestBusinessBoardTeamViewHidesUpstreamAdmins(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100) // 1000 tokens
	// A member whose gateway account is an administrator: its usage belongs to
	// the platform's figures only.
	ops := k.createMember(k.adm, k.alpha, "ops-admin@example.com", "team_member")
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, ops.NativeUserID)
	require.NoError(t, err)
	opsKey := k.key(ops.NativeUserID, "ops console", "active", &k.group)
	boardUsage(t, k, acct, ops.NativeUserID, opsKey, at, 8000, 0, 2000) // 10000 tokens

	win := "period=custom&" + boardRange(at)
	totals := boardTotals(t, k.call("GET", "/admin/dashboard/business/summary?"+win, k.adm, nil))
	require.EqualValues(t, 2, totals["requests"], "the platform sees every account")
	require.EqualValues(t, 11000, totals["total_tokens"])
	// alice administers alpha: the administrator's row is not hers to see
	team := fmt.Sprintf("/team/teams/%d/usage/business/summary?%s", k.alpha, win)
	totals = boardTotals(t, k.call("GET", team, k.as, nil))
	require.EqualValues(t, 1, totals["requests"])
	require.EqualValues(t, 1000, totals["total_tokens"])
	// the platform administrator reading the same team sees both rows
	totals = boardTotals(t, k.call("GET", team, k.adm, nil))
	require.EqualValues(t, 2, totals["requests"])
	require.EqualValues(t, 11000, totals["total_tokens"])
}

// A month that is still running: cut at the snapshot instant, no future daily
// bucket, and a comparison window of the same elapsed length.
func TestBusinessBoardCurrentMonthPartial(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	const month = "?period=month&timezone=Asia/Shanghai"
	var s map[string]any
	k.call("GET", "/admin/dashboard/business/summary"+month, k.adm, nil).into(t, &s)
	window := s["window"].(map[string]any)
	require.Equal(t, "month", window["period"])
	require.Equal(t, true, window["is_partial"], "the month is running")
	start := boardTime(t, window["start"].(string))
	end := boardTime(t, window["end"].(string))
	effective := boardTime(t, window["effective_end"].(string))
	prevStart := boardTime(t, window["prev_start"].(string))
	prevEnd := boardTime(t, window["prev_end"].(string))
	prevEffective := boardTime(t, window["prev_effective_end"].(string))
	require.Equal(t, 1, start.In(loc).Day(), "the month starts on the 1st")
	require.Equal(t, start.AddDate(0, 1, 0), end)
	require.Equal(t, start.AddDate(0, -1, 0), prevStart)
	require.Equal(t, start, prevEnd)
	require.True(t, !effective.After(time.Now()), "never after the snapshot")
	require.True(t, effective.After(start))
	// elapsed days: the day of the month the snapshot falls on, today included
	require.EqualValues(t, effective.In(loc).Day(), window["elapsed_days"])
	// the comparison is the same elapsed stretch, cut by the previous month's end
	stretch := prevStart.Add(effective.Sub(start))
	if stretch.After(prevEnd) {
		stretch = prevEnd
	}
	require.Equal(t, stretch, prevEffective)
	require.True(t, !prevEffective.After(prevEnd))

	// The activity series holds the elapsed days only: no future bucket.
	var a map[string]any
	k.call("GET", "/admin/dashboard/business/activity"+month, k.adm, nil).into(t, &a)
	daily := a["daily"].([]any)
	require.Len(t, daily, int(window["elapsed_days"].(float64)))
	require.Equal(t, start.In(loc).Format("2006-01-02"), daily[0].(map[string]any)["date"])
	require.Equal(t, effective.In(loc).Format("2006-01-02"), daily[len(daily)-1].(map[string]any)["date"])
	today := time.Now().In(loc).Format("2006-01-02")
	for i, d := range daily {
		date := d.(map[string]any)["date"].(string)
		require.LessOrEqual(t, date, today, "no future day")
		if i > 0 {
			require.Less(t, daily[i-1].(map[string]any)["date"].(string), date, "ascending")
		}
	}
	require.Len(t, a["weekdays"].([]any), 7)
	require.Len(t, a["hours"].([]any), 24)
	// a finished month is whole: the same answer for last month
	var last map[string]any
	prev := prevStart.In(loc).Format("2006-01-02")
	k.call("GET", "/admin/dashboard/business/summary?period=month&timezone=Asia/Shanghai&date="+prev, k.adm, nil).into(t, &last)
	require.Equal(t, false, last["window"].(map[string]any)["is_partial"])
	require.Equal(t, last["window"].(map[string]any)["end"], last["window"].(map[string]any)["effective_end"])
}
