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
)

// TestUsagePivotOverHTTP: the platform pivot answers the platform admin only;
// the team pivot answers a team admin inside their teams only, never with
// another team's usage; bad input is a 400.
func TestUsagePivotOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	var acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('pivot','anthropic','oauth') RETURNING id`).Scan(&acct))
	put := func(native, key int64, model string, tokens int, cost float64, at time.Time) {
		_, err := k.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, created_at)
VALUES ($1,$2,$3,$4,$5,0,0,0,$6,$6,$7)`, native, key, acct, model, tokens, cost, at)
		require.NoError(t, err)
	}
	// 2026-12-15 is a Tuesday; the week is 12-14 .. 12-21 in Shanghai.
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	day := time.Date(2026, 12, 15, 10, 0, 0, 0, sh)
	put(k.bob.NativeUserID, k.bobKey, "m-a", 100, 1, day)
	put(k.dave.NativeUserID, k.daveKey, "m-b", 40, 0.4, day)
	put(k.erin.NativeUserID, k.erinKey, "m-a", 900, 9, day)
	put(k.erin.NativeUserID, k.erinKey, "m-b", 5, 0.05, day.AddDate(0, 0, -7)) // the week before

	week := "period=week&date=2026-12-15&timezone=Asia/Shanghai"
	plat := "/admin/dashboard/pivot?" + week
	team := func(id int64) string { return fmt.Sprintf("/team/teams/%d/usage/pivot?%s", id, week) }

	type page struct {
		Dim    string `json:"dim"`
		Window struct {
			Period    string    `json:"period"`
			Start     time.Time `json:"start"`
			End       time.Time `json:"end"`
			PrevStart time.Time `json:"prev_start"`
		} `json:"window"`
		Total int64            `json:"total"`
		Items []map[string]any `json:"items"`
	}
	keys := func(p page) []string {
		out := []string{}
		for _, it := range p.Items {
			out = append(out, it["key"].(string))
		}
		return out
	}

	// Role: the platform pivot is the platform admin's.
	require.Equal(t, 200, k.call("GET", plat, k.adm, nil).Status)
	for name, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
		require.Equal(t, 403, k.call("GET", plat, s, nil).Status, name)
	}
	require.Equal(t, 401, k.call("GET", plat, nil, nil).Status)

	var p page
	k.call("GET", plat, k.adm, nil).into(t, &p)
	require.Equal(t, "model", p.Dim)
	require.Equal(t, "week", p.Window.Period)
	require.True(t, p.Window.Start.Equal(time.Date(2026, 12, 14, 0, 0, 0, 0, sh)))
	require.True(t, p.Window.End.Equal(time.Date(2026, 12, 21, 0, 0, 0, 0, sh)))
	require.True(t, p.Window.PrevStart.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, sh)))
	require.Equal(t, []string{"m-a", "m-b"}, keys(p))
	// The field names the page reads (gatex-web/src/api/usagePivot.ts).
	require.Equal(t, []string{"cache_creation_tokens", "cache_read_tokens", "cost", "cost_share", "deleted", "detail", "id", "input_tokens",
		"key", "name", "output_tokens", "prev", "rank", "requests", "token_share", "total_tokens"}, jsonKeys(p.Items[0]))
	require.Equal(t, []string{"cost", "rank", "requests", "total_tokens"}, jsonKeys(p.Items[1]["prev"].(map[string]any)))
	require.EqualValues(t, 1, p.Items[1]["prev"].(map[string]any)["rank"], "m-b had the week before's only usage")
	var whole map[string]any
	k.call("GET", plat, k.adm, nil).into(t, &whole)
	require.Equal(t, []string{"dim", "items", "page", "page_size", "prev_totals", "sort_by", "sort_order", "total", "totals", "window"}, jsonKeys(whole))

	// A drill-down: m-a's teams, then beta's users.
	k.call("GET", plat+"&dim=team&model=m-a", k.adm, nil).into(t, &p)
	require.Equal(t, []string{strconv.FormatInt(k.beta, 10), strconv.FormatInt(k.alpha, 10)}, keys(p))
	k.call("GET", plat+"&dim=user&model=m-a&team_id="+strconv.FormatInt(k.beta, 10), k.adm, nil).into(t, &p)
	require.Equal(t, []string{strconv.FormatInt(k.erin.NativeUserID, 10)}, keys(p))
	require.Equal(t, "erin@example.com", p.Items[0]["detail"])
	k.call("GET", plat+"&dim=api_key&user_id="+strconv.FormatInt(k.erin.NativeUserID, 10), k.adm, nil).into(t, &p)
	require.Equal(t, []string{strconv.FormatInt(k.erinKey, 10)}, keys(p))
	require.Equal(t, "erin", p.Items[0]["name"])
	// A custom window.
	k.call("GET", "/admin/dashboard/pivot?start_time=2026-12-15T00:00:00%2B08:00&end_time=2026-12-16T00:00:00%2B08:00", k.adm, nil).into(t, &p)
	require.Equal(t, "custom", p.Window.Period)
	require.EqualValues(t, 2, p.Total)

	// The team pivot: alice (alpha) sees alpha's subtree, nothing of beta.
	k.call("GET", team(k.alpha)+"&subtree=1&dim=user", k.as, nil).into(t, &p)
	require.Equal(t, []string{strconv.FormatInt(k.bob.NativeUserID, 10), strconv.FormatInt(k.dave.NativeUserID, 10)}, keys(p))
	k.call("GET", team(k.alpha)+"&dim=user", k.as, nil).into(t, &p)
	require.Equal(t, []string{strconv.FormatInt(k.bob.NativeUserID, 10)}, keys(p), "without the subtree: alpha alone")
	k.call("GET", team(k.alpha)+"&subtree=1&user_id="+strconv.FormatInt(k.erin.NativeUserID, 10), k.as, nil).into(t, &p)
	require.Empty(t, p.Items, "a filter cannot reach outside the scope")
	for _, id := range []int64{k.beta, k.adm.teamID, 999999} {
		r := k.call("GET", team(id), k.as, nil)
		require.Equal(t, 404, r.Status, "%d: %s", id, r.raw)
		require.Equal(t, httpapi.ReasonNotFound, r.Reason)
	}
	member := k.call("GET", team(k.alpha), k.bs, nil)
	require.Equal(t, 403, member.Status, member.raw)
	require.Equal(t, 200, k.call("GET", team(k.beta), k.adm, nil).Status)

	// Validation.
	for _, query := range []string{
		"", // no period and no range
		"period=year", "period=day&date=2026-13-01", "period=day&date=yesterday", "period=day&timezone=Mars/Phobos",
		week + "&dim=group", week + "&sort_by=rank", week + "&sort_order=up", week + "&page=0", week + "&page_size=-1",
		week + "&team_id=x", week + "&unassigned=maybe", week + "&unassigned=1&team_id=" + strconv.FormatInt(k.alpha, 10),
		week + "&model=" + strings.Repeat("m", 201),
		"start_time=2026-12-16T00:00:00Z&end_time=2026-12-15T00:00:00Z",
	} {
		r := k.call("GET", "/admin/dashboard/pivot?"+query, k.adm, nil)
		require.Equal(t, 400, r.Status, "%s: %s", query, r.raw)
	}
	// An export reads one page at the cap.
	ex := k.call("GET", plat+"&page_size=9999", k.adm, nil)
	require.Equal(t, 200, ex.Status, ex.raw)
	require.Contains(t, ex.raw, `"page_size":5000`)
	k.noRawKeys()
}
