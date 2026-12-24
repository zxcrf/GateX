//go:build integration

package gatex_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// The usage pivot over HTTP (docs/gatex/design/usage-pivot.md): the platform
// read behind the admin guard, the team read inside the caller's own scope, six
// conformed dimensions, the in-progress cut of the window, and the 30 s cache
// under the "pivot:" prefix that a key's application name drops.

// pivotItemFields is the contract of one pivot row, as the page reads it
// (gatex-web/src/api/usagePivot.ts): the measures, the ratios, the deltas, the
// contributions, the presence and the place the row had in the previous window.
// The key, team, owner, member and application extras are omitempty, so a model
// row carries none of them.
var pivotItemFields = []string{
	"avg_tokens_per_request", "cache_creation_tokens", "cache_read_tokens", "context_reuse_rate", "cost",
	"cost_contribution", "cost_per_million_tokens", "cost_share", "deleted", "delta_cost", "delta_requests",
	"delta_tokens", "detail", "dropped", "id", "input_tokens", "key", "name", "output_tokens", "prev",
	"rank", "request_share", "requests", "token_contribution", "token_share", "total_input_tokens", "total_tokens",
}

// pivotTotalsFields are the slice aggregates (usage.RankingTotals) every answer
// carries twice: now and in the window before.
var pivotTotalsFields = []string{
	"cache_creation_tokens", "cache_read_tokens", "cost", "input_tokens", "output_tokens", "requests", "total_tokens",
}

// pivotPrevFields is a row's usage in the previous window.
var pivotPrevFields = []string{"cost", "rank", "requests", "total_tokens"}

// pivotPage is one answer of the pivot routes.
type pivotPage struct {
	Dim          string            `json:"dim"`
	Window       map[string]any    `json:"window"`
	Items        []map[string]any  `json:"items"`
	Total        int64             `json:"total"`
	Page         int               `json:"page"`
	PageSize     int               `json:"page_size"`
	SortBy       string            `json:"sort_by"`
	SortOrder    string            `json:"sort_order"`
	Totals       map[string]any    `json:"totals"`
	PrevTotals   map[string]any    `json:"prev_totals"`
	DroppedCount int64             `json:"dropped_count"`
	FilterLabels map[string]string `json:"filter_labels"`
}

// keys are the row keys in the order the answer lists them.
func (p pivotPage) keys() []string {
	out := []string{}
	for _, it := range p.Items {
		out = append(out, it["key"].(string))
	}
	return out
}

// row is the listed row of a key.
func (p pivotPage) row(t *testing.T, key string) map[string]any {
	t.Helper()
	for _, it := range p.Items {
		if it["key"] == key {
			return it
		}
	}
	require.FailNow(t, "the pivot does not list the row", "key %q not in %v", key, p.keys())
	return nil
}

// pivotRead calls one pivot route and decodes the answer.
func pivotRead(t *testing.T, k *keysEnv, path string, s *session) (pivotPage, *reply) {
	t.Helper()
	r := k.call("GET", path, s, nil)
	require.Equal(t, 200, r.Status, path+": "+r.raw)
	var p pivotPage
	r.into(t, &p)
	return p, r
}

// pivotAccounting inserts the upstream account the pivot's usage rows are
// billed to.
func pivotAccounting(t *testing.T, k *keysEnv) int64 {
	t.Helper()
	var id int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type)
VALUES ('pivot-upstream','anthropic','oauth') RETURNING id`).Scan(&id))
	return id
}

// pivotRow seeds one usage_logs row: its input tokens, its cost, the group it
// was billed for (nil: no group) and the model.
func pivotRow(t *testing.T, k *keysEnv, acct, native, key int64, model string, tokens int, cost float64, group *int64, at time.Time) {
	t.Helper()
	_, err := k.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens,
  output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, group_id, created_at)
VALUES ($1,$2,$3,$4,$5,0,0,0,$6,$6,$7,$8)`, native, key, acct, model, tokens, cost, group, at)
	require.NoError(t, err)
}

// pivotApp names the application of a key, as a rename through
// PUT /team/keys/:id/app would (the seed of a test that is not about renaming).
func pivotApp(t *testing.T, k *keysEnv, key int64, name string) {
	t.Helper()
	_, err := k.db.Exec(`INSERT INTO gatex_api_key_apps (api_key_id, app_name) VALUES ($1,$2)
ON CONFLICT (api_key_id) DO UPDATE SET app_name = EXCLUDED.app_name`, key, name)
	require.NoError(t, err)
}

// pivotWeek is the completed week the reads use: 2026-12-15 is a Tuesday, so the
// week is 12-14 .. 12-21 in Shanghai. It lies in the past, so the window is known
// whatever hour the test runs, and the answer's cache key does not move.
const pivotWeek = "period=week&date=2026-12-15&timezone=Asia/Shanghai"

// TestUsagePivotOverHTTP: the platform pivot answers the platform admin only;
// the team pivot answers a team admin inside their teams only, never with
// another team's usage; bad input is a 400.
func TestUsagePivotOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := pivotAccounting(t, k)
	// 2026-12-15 is a Tuesday; the week is 12-14 .. 12-21 in Shanghai.
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, sh)
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, nil, day)
	pivotRow(t, k, acct, k.dave.NativeUserID, k.daveKey, "m-b", 40, 0.4, nil, day)
	pivotRow(t, k, acct, k.erin.NativeUserID, k.erinKey, "m-a", 900, 9, nil, day)
	pivotRow(t, k, acct, k.erin.NativeUserID, k.erinKey, "m-b", 5, 0.05, nil, day.AddDate(0, 0, -7)) // the week before

	plat := "/admin/dashboard/pivot?" + pivotWeek
	team := func(id int64) string { return fmt.Sprintf("/team/teams/%d/usage/pivot?%s", id, pivotWeek) }

	// Role: the platform pivot is the platform admin's.
	require.Equal(t, 200, k.call("GET", plat, k.adm, nil).Status)
	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
		require.Equal(t, 403, k.call("GET", plat, s, nil).Status, name)
	}
	require.Equal(t, 401, k.call("GET", plat, nil, nil).Status)

	p, _ := pivotRead(t, k, plat, k.adm)
	require.Equal(t, "model", p.Dim)
	require.Equal(t, "week", p.Window["period"])
	require.Equal(t, time.Date(2026, 12, 14, 0, 0, 0, 0, sh).Format(time.RFC3339), p.Window["start"])
	require.Equal(t, time.Date(2026, 12, 21, 0, 0, 0, 0, sh).Format(time.RFC3339), p.Window["end"])
	require.Equal(t, time.Date(2026, 12, 7, 0, 0, 0, 0, sh).Format(time.RFC3339), p.Window["prev_start"])
	require.Equal(t, []string{"m-a", "m-b"}, p.keys())
	require.EqualValues(t, 2, p.Total)
	// The field names the page reads (gatex-web/src/api/usagePivot.ts).
	require.Equal(t, pivotItemFields, jsonKeys(p.Items[0]))
	require.Equal(t, pivotPrevFields, jsonKeys(p.Items[1]["prev"].(map[string]any)))
	require.EqualValues(t, 1, p.Items[1]["prev"].(map[string]any)["rank"], "m-b had the week before's only usage")
	require.Equal(t, pivotTotalsFields, jsonKeys(p.Totals))
	require.Equal(t, pivotTotalsFields, jsonKeys(p.PrevTotals))
	require.EqualValues(t, 1040, p.Totals["total_tokens"])
	// The window is the same object the business board answers, cut included.
	require.Equal(t, boardWindowKeys, jsonKeys(p.Window))
	require.Equal(t, false, p.Window["is_partial"], "a week that ended is whole")
	require.EqualValues(t, 7, p.Window["elapsed_days"])
	// The slice-level presence figures are part of every answer.
	var whole map[string]any
	k.call("GET", plat, k.adm, nil).into(t, &whole)
	require.Equal(t, []string{"dim", "dropped_count", "dropped_prev_totals", "filter_labels", "items", "page", "page_size",
		"prev_totals", "sort_by", "sort_order", "total", "totals", "window"}, jsonKeys(whole))
	require.EqualValues(t, 0, whole["dropped_count"], "nothing dropped out of the window")

	// A drill-down: m-a's teams, then beta's users.
	p, _ = pivotRead(t, k, plat+"&dim=team&model=m-a", k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.beta, 10), strconv.FormatInt(k.alpha, 10)}, p.keys())
	p, _ = pivotRead(t, k, plat+"&dim=user&model=m-a&team_id="+strconv.FormatInt(k.beta, 10), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.erin.NativeUserID, 10)}, p.keys())
	require.Equal(t, "erin@example.com", p.Items[0]["detail"])
	// The user row carries the member row it belongs to, and the key row the
	// application of the key.
	require.EqualValues(t, k.erin.MemberID, p.Items[0]["member_id"])
	p, _ = pivotRead(t, k, plat+"&dim=api_key&user_id="+strconv.FormatInt(k.erin.NativeUserID, 10), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.erinKey, 10)}, p.keys())
	require.Equal(t, "erin", p.Items[0]["name"])
	require.EqualValues(t, k.erin.MemberID, p.Items[0]["member_id"], "the key owner's member row")
	// A custom window.
	p, _ = pivotRead(t, k, "/admin/dashboard/pivot?start_time=2026-12-15T00:00:00%2B08:00&end_time=2026-12-16T00:00:00%2B08:00", k.adm)
	require.Equal(t, "custom", p.Window["period"])
	require.EqualValues(t, 2, p.Total)

	// The team pivot: alice (alpha) sees alpha's subtree, nothing of beta.
	p, _ = pivotRead(t, k, team(k.alpha)+"&subtree=1&dim=user", k.as)
	require.Equal(t, []string{strconv.FormatInt(k.bob.NativeUserID, 10), strconv.FormatInt(k.dave.NativeUserID, 10)}, p.keys())
	p, _ = pivotRead(t, k, team(k.alpha)+"&dim=user", k.as)
	require.Equal(t, []string{strconv.FormatInt(k.bob.NativeUserID, 10)}, p.keys(), "without the subtree: alpha alone")
	p, _ = pivotRead(t, k, team(k.alpha)+"&subtree=1&user_id="+strconv.FormatInt(k.erin.NativeUserID, 10), k.as)
	require.Empty(t, p.Items, "a filter cannot reach outside the scope")
	for _, id := range []int64{k.beta, k.adm.teamID, 999999} {
		r := k.call("GET", team(id), k.as, nil)
		require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{r.Status, r.Reason}, "%d: %s", id, r.raw)
	}
	member := k.call("GET", team(k.alpha), k.bs, nil)
	require.Equal(t, 403, member.Status, member.raw)
	require.Equal(t, 200, k.call("GET", team(k.beta), k.adm, nil).Status)

	// Validation: every field outside its accepted values is a 400.
	for _, query := range []string{
		"", // no period and no range
		"period=year", "period=day&date=2026-13-01", "period=day&date=yesterday", "period=day&timezone=Mars/Phobos",
		// a dimension outside the six, and the two filter pairs that exclude
		// each other
		pivotWeek + "&dim=zone",
		pivotWeek + "&app=web&app_unnamed=1", pivotWeek + "&group_id=1&no_group=1",
		pivotWeek + "&app_unnamed=junk", pivotWeek + "&no_group=junk",
		// the presence, the order and the page
		pivotWeek + "&presence=gone", pivotWeek + "&sort_by=rank", pivotWeek + "&sort_order=up",
		pivotWeek + "&page=0", pivotWeek + "&page_size=-1",
		pivotWeek + "&team_id=x", pivotWeek + "&unassigned=maybe",
		pivotWeek + "&unassigned=1&team_id=" + strconv.FormatInt(k.alpha, 10),
		pivotWeek + "&model=" + strings.Repeat("m", 201),
		// a keyword above the bound, which is in characters
		pivotWeek + "&q=" + strings.Repeat("q", usage.MaxPivotKeyword+1),
		"start_time=2026-12-16T00:00:00Z&end_time=2026-12-15T00:00:00Z",
	} {
		r := k.call("GET", "/admin/dashboard/pivot?"+query, k.adm, nil)
		require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
	}
	// A keyword of exactly the bound is accepted.
	require.Equal(t, 200, k.call("GET", plat+"&q="+strings.Repeat("q", usage.MaxPivotKeyword), k.adm, nil).Status)
}

// The six dimensions over HTTP: model, team, application, user, key and group.
// The group dimension used to be refused; it is a dimension of its own now, with
// the ungrouped calls under the "0" bucket.
func TestUsagePivotHTTPDimensions(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := pivotAccounting(t, k)
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, sh)
	// bob's call is the "web" application and group g-main; dave's has neither;
	// erin's is the "cli" application and no group.
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, &k.group, day)
	pivotRow(t, k, acct, k.dave.NativeUserID, k.daveKey, "m-b", 40, 0.4, nil, day)
	pivotRow(t, k, acct, k.erin.NativeUserID, k.erinKey, "m-a", 900, 9, nil, day)
	pivotApp(t, k, k.bobKey, "web")
	pivotApp(t, k, k.erinKey, "cli")

	plat := "/admin/dashboard/pivot?" + pivotWeek
	dim := func(d string) string { return plat + "&dim=" + d }

	// model: the raw usage_logs model, the default dimension.
	p, _ := pivotRead(t, k, plat, k.adm)
	require.Equal(t, "model", p.Dim)
	require.Equal(t, []string{"m-a", "m-b"}, p.keys())
	// team: the user's current team; sub is a row of its own.
	p, _ = pivotRead(t, k, dim("team"), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.beta, 10), strconv.FormatInt(k.alpha, 10), strconv.FormatInt(k.sub, 10)}, p.keys())
	require.Equal(t, "beta", p.Items[0]["name"])
	require.Equal(t, "beta", p.Items[0]["detail"], "a team shows its code")
	// app: the application of the key, "" under the "0" bucket for a key with
	// no gatex_api_key_apps row.
	p, _ = pivotRead(t, k, dim("app"), k.adm)
	require.Equal(t, []string{"cli", "web", "0"}, p.keys())
	require.Equal(t, "cli", p.Items[0]["name"])
	require.Equal(t, "0", p.Items[2]["key"])
	require.Equal(t, "", p.Items[2]["name"])
	// user: the person, the display name as the label and the e-mail as the detail.
	p, _ = pivotRead(t, k, dim("user"), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.erin.NativeUserID, 10), strconv.FormatInt(k.bob.NativeUserID, 10),
		strconv.FormatInt(k.dave.NativeUserID, 10)}, p.keys())
	require.Equal(t, "erin@example.com", p.Items[0]["detail"])
	// api_key: the key, masked, with its owner and its application.
	p, _ = pivotRead(t, k, dim("api_key"), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.erinKey, 10), strconv.FormatInt(k.bobKey, 10), strconv.FormatInt(k.daveKey, 10)}, p.keys())
	require.Equal(t, "cli", p.row(t, strconv.FormatInt(k.erinKey, 10))["app_name"])
	require.Equal(t, "web", p.row(t, strconv.FormatInt(k.bobKey, 10))["app_name"])
	require.NotContains(t, p.row(t, strconv.FormatInt(k.erinKey, 10))["detail"], "abcdefghij", "the value, never")
	// group: usage_logs.group_id, with the ungrouped calls under "0".
	p, _ = pivotRead(t, k, dim("group"), k.adm)
	require.Equal(t, []string{"0", strconv.FormatInt(k.group, 10)}, p.keys())
	require.EqualValues(t, 940, p.Items[0]["total_tokens"], "dave and erin are ungrouped")
	require.Equal(t, "g-main", p.Items[1]["name"])

	// Each filter picks its bucket, and the numeric ones are labelled.
	p, _ = pivotRead(t, k, dim("app")+"&app_unnamed=1", k.adm)
	require.Equal(t, []string{"0"}, p.keys())
	p, _ = pivotRead(t, k, dim("group")+"&group_id="+strconv.FormatInt(k.group, 10), k.adm)
	require.Equal(t, []string{strconv.FormatInt(k.group, 10)}, p.keys())
	p, _ = pivotRead(t, k, dim("group")+"&no_group=1", k.adm)
	require.Equal(t, []string{"0"}, p.keys())

	// filter_labels name the filters in force; the text ones echo themselves.
	p, _ = pivotRead(t, k, dim("user")+"&team_id="+strconv.FormatInt(k.alpha, 10)+"&app=web&model=m-a", k.adm)
	require.Equal(t, map[string]string{"team_id": "alpha", "app": "web", "model": "m-a"}, p.FilterLabels)
	p, _ = pivotRead(t, k, dim("api_key")+"&user_id="+strconv.FormatInt(k.bob.NativeUserID, 10)+"&api_key_id="+strconv.FormatInt(k.bobKey, 10), k.adm)
	require.Equal(t, map[string]string{"user_id": "bob@example.com", "api_key_id": "bob laptop"}, p.FilterLabels)

	// app fills a slot of its own in the slice key: reading the whole application
	// dimension above must not answer this narrowed read with the unfiltered
	// rows. (pivotSliceKey, httpapi/handlers_pivot.go:158-165, leaves Filter.App
	// out of the key, so it does.)
	p, _ = pivotRead(t, k, dim("app")+"&app=web", k.adm)
	require.Equal(t, []string{"web"}, p.keys())
	require.EqualValues(t, 100, p.Totals["total_tokens"])
}

// A window still running is cut at the snapshot instant and compared with the
// same elapsed stretch of the period before it; a window that has not begun is
// refused rather than answered with zeros.
func TestUsagePivotHTTPWindowCuts(t *testing.T) {
	k := newKeysEnv(t)

	// period=day without a date is today, which is running.
	p, _ := pivotRead(t, k, "/admin/dashboard/pivot?period=day&timezone=Asia/Shanghai", k.adm)
	start := boardTime(t, p.Window["start"].(string))
	end := boardTime(t, p.Window["end"].(string))
	effective := boardTime(t, p.Window["effective_end"].(string))
	prevStart := boardTime(t, p.Window["prev_start"].(string))
	prevEnd := boardTime(t, p.Window["prev_end"].(string))
	prevEffective := boardTime(t, p.Window["prev_effective_end"].(string))
	require.Equal(t, true, p.Window["is_partial"], "today is still running")
	require.True(t, effective.After(start), "the cut moved past the start")
	require.True(t, effective.Before(end), "the cut is before the end of the day")
	// The cut is the snapshot instant to the minute, never after it.
	require.True(t, !effective.After(time.Now().Truncate(time.Minute).Add(time.Minute)))
	require.GreaterOrEqual(t, p.Window["elapsed_days"].(float64), float64(1))
	// The comparison is the same elapsed stretch of yesterday.
	require.Equal(t, prevStart.Add(effective.Sub(start)), prevEffective)
	require.True(t, !prevEffective.After(prevEnd))

	// A window that has not begun has nothing to compare: refused, not zeroed.
	tomorrow := time.Now().In(time.FixedZone("CST", 8*3600)).AddDate(0, 0, 1).Format("2006-01-02")
	r := k.call("GET", "/admin/dashboard/pivot?period=day&timezone=Asia/Shanghai&date="+tomorrow, k.adm, nil)
	require.Equal(t, []any{400, "GATEX_INVALID_RANGE"}, []any{r.Status, r.Reason}, r.raw)
	// The same rule for a custom range entirely in the future.
	future := time.Now().UTC().Add(48 * time.Hour)
	r = k.call("GET", fmt.Sprintf("/admin/dashboard/pivot?start_time=%s&end_time=%s",
		future.Format(time.RFC3339), future.Add(time.Hour).Format(time.RFC3339)), k.adm, nil)
	require.Equal(t, []any{400, "GATEX_INVALID_RANGE"}, []any{r.Status, r.Reason}, r.raw)

	// A window that ended is whole: the cut is its own end.
	p, _ = pivotRead(t, k, "/admin/dashboard/pivot?"+pivotWeek, k.adm)
	require.Equal(t, false, p.Window["is_partial"])
	require.Equal(t, p.Window["end"], p.Window["effective_end"])
	require.Equal(t, p.Window["prev_end"], p.Window["prev_effective_end"])
}

// The table page is answered from a cached snapshot of the whole slice: the
// shaping (order, page, keyword, presence) is not part of the cache key, the
// filters are.
func TestUsagePivotHTTPCache(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := pivotAccounting(t, k)
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, sh)
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, nil, day)
	pivotRow(t, k, acct, k.erin.NativeUserID, k.erinKey, "m-b", 900, 9, nil, day)
	pivotApp(t, k, k.bobKey, "web")
	pivotApp(t, k, k.erinKey, "cli")

	plat := "/admin/dashboard/pivot?" + pivotWeek
	cache := func(path string) string { return k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache") }

	require.Equal(t, "miss", cache(plat))
	require.Equal(t, "hit", cache(plat))
	// The slice is cached and the shaping is not: another order, page, keyword or
	// presence reads the same snapshot.
	require.Equal(t, "hit", cache(plat+"&sort_by=cost&sort_order=asc"))
	require.Equal(t, "hit", cache(plat+"&page=2&page_size=1"))
	require.Equal(t, "hit", cache(plat+"&q=m-"))
	require.Equal(t, "hit", cache(plat+"&presence=all"))

	// The scope is checked before the cache: the platform admin's warm entry for
	// a team is never handed to a team admin who could not have loaded it.
	teamPath := func(id int64) string { return fmt.Sprintf("/team/teams/%d/usage/pivot?%s", id, pivotWeek) }
	require.Equal(t, 200, k.call("GET", teamPath(k.alpha), k.adm, nil).Status)
	denied := k.call("GET", teamPath(k.alpha), k.cs, nil)
	require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{denied.Status, denied.Reason}, denied.raw)
	require.Equal(t, 200, k.call("GET", teamPath(k.alpha), k.as, nil).Status)

	// A filter narrows what the aggregation reads, so it is part of the slice
	// key: the unfiltered slice read above must not answer it (pivotSliceKey,
	// httpapi/handlers_pivot.go:158-165, does not carry Filter.App).
	require.Equal(t, "miss", cache(plat+"&app=web"))
	require.Equal(t, "hit", cache(plat+"&app=web"))
	require.Equal(t, "miss", cache(plat+"&dim=app&app=cli"))
	p, _ := pivotRead(t, k, plat+"&dim=app&app=cli", k.adm)
	require.Equal(t, []string{"cli"}, p.keys(), "another application is another slice, not the cached one")
}

// An export reads one page at the cap on its own context, so it is never a cache
// hit — not even when the same download is repeated.
func TestUsagePivotHTTPExportIsNeverCached(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := pivotAccounting(t, k)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, nil, day)

	export := "/admin/dashboard/pivot?" + pivotWeek + "&page_size=9999"
	for i := 0; i < 2; i++ {
		r := k.call("GET", export, k.adm, nil)
		require.NotEqual(t, "hit", r.Header.Get("X-Dashboard-Cache"), "read %d: an export is never a hit", i)
		// The export is read by the store (pivotPageSQL), which ranks with
		// `row_number() OVER (...) FILTER (...)`: not PostgreSQL (usage/pivot.go:639-640).
		require.Equal(t, 200, r.Status, "read %d: %s", i, r.raw)
		require.Contains(t, r.raw, `"page_size":5000`, "the export reads one page at the cap")
	}
	// The repeated export did not warm the table's slice either: a table page
	// after it still reads its own.
	require.Equal(t, "miss", k.call("GET", "/admin/dashboard/pivot?"+pivotWeek, k.adm, nil).Header.Get("X-Dashboard-Cache"))
}

// Naming a key's application drops the pivot's cached slices, so the very next
// read shows the new name instead of waiting for the 30 s to run out.
func TestUsagePivotHTTPKeyAppRename(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := pivotAccounting(t, k)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	pivotRow(t, k, acct, k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, nil, day)

	apps := "/admin/dashboard/pivot?" + pivotWeek + "&dim=app"
	p, r := pivotRead(t, k, apps, k.adm)
	require.Equal(t, "miss", r.Header.Get("X-Dashboard-Cache"))
	require.Equal(t, []string{"0"}, p.keys(), "the key has no application yet")
	require.Equal(t, "hit", k.call("GET", apps, k.adm, nil).Header.Get("X-Dashboard-Cache"))

	put := k.call("PUT", fmt.Sprintf("/team/keys/%d/app", k.bobKey), k.adm, map[string]string{"app_name": "renamed-app"})
	require.Equal(t, 200, put.Status, put.raw)

	p, r = pivotRead(t, k, apps, k.adm)
	require.Equal(t, "miss", r.Header.Get("X-Dashboard-Cache"), "the edit dropped the cached slice")
	require.Equal(t, []string{"renamed-app"}, p.keys())
	require.Equal(t, "renamed-app", p.Items[0]["name"])
	require.Equal(t, "hit", k.call("GET", apps, k.adm, nil).Header.Get("X-Dashboard-Cache"))
}
