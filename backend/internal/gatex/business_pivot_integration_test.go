//go:build integration

package gatex_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// The multi-level tree pivot over HTTP (#152): the two routes, the admin/team
// guards, the level expansion and its filter object, the cached level under the
// "biz:" prefix (dropped by an application rename), and the validation errors.

// pivotValue is one item of an answer, by key.
func pivotValue(t *testing.T, res map[string]any, key string) map[string]any {
	t.Helper()
	for _, raw := range res["items"].([]any) {
		item := raw.(map[string]any)
		if item["key"] == key {
			return item
		}
	}
	t.Fatalf("pivot item %q not in %v", key, res["items"])
	return nil
}

func TestBusinessPivotOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100) // 1000 tokens, alpha
	boardUsage(t, k, acct, k.dave.NativeUserID, k.daveKey, at, 400, 0, 100) // 500 tokens, sub

	win := "period=custom&" + boardRange(at)
	base := "/admin/dashboard/business/pivot?" + win
	deptPath := base + "&dims=dept,user,model"

	// The platform administrator reads; nobody else does.
	first := k.call("GET", deptPath, k.adm, nil)
	require.Equal(t, 200, first.Status, first.raw)
	require.Equal(t, "miss", first.Header.Get("X-Dashboard-Cache"))
	guardPath := base + "&dims=model"
	for who, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
		require.Equal(t, 403, k.call("GET", guardPath, s, nil).Status, who)
	}
	require.Equal(t, 401, k.call("GET", guardPath, nil, nil).Status)

	var res map[string]any
	first.into(t, &res)
	require.Equal(t, []string{"dim", "dims", "has_more", "items", "level", "offset", "timezone", "total_rows",
		"totals", "truncated", "window"}, jsonKeys(res))
	require.Equal(t, boardWindowKeys, jsonKeys(res["window"].(map[string]any)))
	require.Equal(t, []any{"dept", "user", "model"}, res["dims"])
	require.EqualValues(t, 0, res["level"])
	require.Equal(t, "dept", res["dim"])
	require.Equal(t, []string{"active_users", "context_reuse_rate", "context_reuse_tokens", "cost",
		"cost_per_million_tokens", "isl", "new_input_tokens", "osl", "output_tokens", "output_tps",
		"prompt_tokens", "requests", "total_tokens", "ttft_ms", "ttft_samples"}, jsonKeys(res["totals"].(map[string]any)))
	totals := res["totals"].(map[string]any)
	require.EqualValues(t, 2, totals["requests"])
	require.EqualValues(t, 1500, totals["total_tokens"])
	require.EqualValues(t, 2, totals["active_users"])

	// alpha rolls its subtree (dave in sub) up; beta is staffed but unused; the
	// root's own administrator is the self row.
	alpha := pivotValue(t, res, strconv.FormatInt(k.alpha, 10))
	require.Equal(t, "alpha", alpha["label"])
	require.EqualValues(t, 1500, alpha["total_tokens"])
	require.EqualValues(t, 2, alpha["active_users"])
	require.EqualValues(t, 3, alpha["total_members"], "alice and bob, and dave in sub")
	require.Equal(t, true, alpha["has_children"])
	require.Equal(t, map[string]any{"dept_id": strconv.FormatInt(k.alpha, 10)}, alpha["filter"])
	beta := pivotValue(t, res, strconv.FormatInt(k.beta, 10))
	require.EqualValues(t, 0, beta["total_tokens"])
	require.EqualValues(t, 2, beta["total_members"])
	self := pivotValue(t, res, "self")
	require.Equal(t, true, self["is_self"])

	// Expanding alpha reads its users, carrying the parent filter forward.
	usersPath := base + "&dims=dept,user,model&level=1&dept_id=" + strconv.FormatInt(k.alpha, 10)
	var users map[string]any
	k.call("GET", usersPath, k.adm, nil).into(t, &users)
	require.Equal(t, "user", users["dim"])
	require.EqualValues(t, 1500, users["totals"].(map[string]any)["total_tokens"])
	require.Len(t, users["items"].([]any), 2)
	bob := pivotValue(t, users, strconv.FormatInt(k.bob.NativeUserID, 10))
	require.Equal(t, "bob@example.com", bob["email"])
	require.Equal(t, "alpha", bob["team_name"])
	require.Equal(t, false, bob["is_fallback"])
	require.Equal(t, map[string]any{
		"dept_id": strconv.FormatInt(k.alpha, 10), "user_id": strconv.FormatInt(k.bob.NativeUserID, 10),
	}, bob["filter"])

	// And one user's models: the last level has no children.
	modelsPath := base + "&dims=dept,user,model&level=2&dept_id=" + strconv.FormatInt(k.alpha, 10) +
		"&user_id=" + strconv.FormatInt(k.bob.NativeUserID, 10)
	var models map[string]any
	k.call("GET", modelsPath, k.adm, nil).into(t, &models)
	require.Equal(t, "model", models["dim"])
	require.EqualValues(t, 1000, models["totals"].(map[string]any)["total_tokens"])
	m := pivotValue(t, models, "m-board")
	require.Equal(t, false, m["has_children"])
	require.EqualValues(t, 1000, m["total_tokens"])
	require.InDelta(t, 1, m["token_share"], 1e-9, "the child's share of its parent's scope")

	// The key dimension masks the value: the raw key never leaves the database.
	keysPath := base + "&dims=api_key,model"
	var keys map[string]any
	k.call("GET", keysPath, k.adm, nil).into(t, &keys)
	keyItem := pivotValue(t, keys, strconv.FormatInt(k.bobKey, 10))
	require.Equal(t, "bob laptop", keyItem["key_name"])
	require.NotEmpty(t, keyItem["masked_key"])
	require.NotEqual(t, k.raw[k.bobKey], keyItem["masked_key"])

	// The team route reads the same level inside the caller's scope.
	teamPath := fmt.Sprintf("/team/teams/%d/usage/business/pivot?%s&dims=dept,user", k.alpha, win)
	require.Equal(t, 200, k.call("GET", teamPath, k.as, nil).Status)
	require.Equal(t, 200, k.call("GET", teamPath, k.adm, nil).Status)
	denied := k.call("GET", teamPath, k.cs, nil)
	require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{denied.Status, denied.Reason})
	missing := k.call("GET", "/team/teams/999999/usage/business/pivot?"+win+"&dims=dept,user", k.cs, nil)
	require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{missing.Status, missing.Reason})
	var team map[string]any
	k.call("GET", teamPath, k.as, nil).into(t, &team)
	require.EqualValues(t, 1500, team["totals"].(map[string]any)["total_tokens"], "subtree covers sub")
	require.EqualValues(t, 2, team["totals"].(map[string]any)["active_users"])
}

func TestBusinessPivotCacheAndInvalidation(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)

	path := "/admin/dashboard/business/pivot?period=custom&" + boardRange(at) + "&dims=api_key,model"
	require.Equal(t, "miss", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Equal(t, "hit", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	// The sort, keyword and limit shape the cached level: they are not in the key.
	for name, shaping := range map[string]string{"sort": "&sort_by=cost&sort_order=asc", "q": "&q=bob", "limit": "&limit=1"} {
		got := k.call("GET", path+shaping, k.adm, nil)
		require.Equal(t, 200, got.Status, name+": "+got.raw)
		require.Equal(t, "hit", got.Header.Get("X-Dashboard-Cache"), name)
	}
	// Naming the key's application drops every "biz:" level at once.
	put := k.call("PUT", fmt.Sprintf("/team/keys/%d/app", k.bobKey), k.adm, map[string]string{"app_name": "pivot-app"})
	require.Equal(t, 200, put.Status, put.raw)
	require.Equal(t, "miss", k.call("GET", path, k.adm, nil).Header.Get("X-Dashboard-Cache"))
	require.Contains(t, k.call("GET", path, k.adm, nil).raw, `"app_name":"pivot-app"`)
}

// The level's pages: offset slices the cached level in memory (it is not part of
// the 30s cache key), has_more reports the rows after the page, and an offset
// that is negative or not a number is refused.
func TestBusinessPivotPaginationOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100) // 1000 tokens
	boardUsage(t, k, acct, k.dave.NativeUserID, k.daveKey, at, 400, 0, 100) // 500
	boardUsage(t, k, acct, k.erin.NativeUserID, k.erinKey, at, 150, 0, 50)  // 200

	win := "period=custom&" + boardRange(at)
	base := "/admin/dashboard/business/pivot?" + win + "&dims=api_key"
	page := func(query string) (map[string]any, string) {
		t.Helper()
		got := k.call("GET", base+query, k.adm, nil)
		require.Equal(t, 200, got.Status, query+": "+got.raw)
		var res map[string]any
		got.into(t, &res)
		return res, got.Header.Get("X-Dashboard-Cache")
	}
	keys := func(res map[string]any) []any {
		t.Helper()
		out := make([]any, 0, len(res["items"].([]any)))
		for _, raw := range res["items"].([]any) {
			out = append(out, raw.(map[string]any)["key"])
		}
		return out
	}

	first, cache := page("&limit=2")
	require.Equal(t, "miss", cache)
	require.Equal(t, []any{fmt.Sprint(k.bobKey), fmt.Sprint(k.daveKey)}, keys(first))
	require.EqualValues(t, 3, first["total_rows"])
	require.EqualValues(t, 0, first["offset"])
	require.Equal(t, true, first["has_more"])
	require.Equal(t, true, first["truncated"])

	// The second page reads the same cached level: only its slicing differs.
	second, cache := page("&limit=2&offset=2")
	require.Equal(t, "hit", cache, "offset is not part of the snapshot's cache key")
	require.Equal(t, []any{fmt.Sprint(k.erinKey)}, keys(second))
	require.EqualValues(t, 2, second["offset"])
	require.Equal(t, false, second["has_more"])
	require.Equal(t, true, second["truncated"])
	require.EqualValues(t, 1700, second["totals"].(map[string]any)["total_tokens"], "paging never narrows the totals")

	// A page that starts at or past the end is empty, not an error.
	for _, offset := range []string{"3", "9", "999999"} {
		empty, cache := page("&limit=2&offset=" + offset)
		require.Empty(t, keys(empty), offset)
		require.Equal(t, false, empty["has_more"], offset)
		require.EqualValues(t, 3, empty["total_rows"], offset)
		require.Equal(t, "hit", cache, offset)
	}

	// A negative or non-numeric offset is a 400 before any read.
	for _, bad := range []string{"-1", "abc", "1.5", ""} {
		query := "&offset=" + bad
		if bad == "" {
			continue // absent takes the default
		}
		got := k.call("GET", base+query, k.adm, nil)
		require.Equal(t, 400, got.Status, bad)
		require.Equal(t, httpapi.ReasonInvalidRequest, got.Reason, bad)
	}
	// The team route reads the same pages under its own cache key.
	teamPath := fmt.Sprintf("/team/teams/%d/usage/business/pivot?%s&dims=api_key&limit=1&offset=1", k.alpha, win)
	team := k.call("GET", teamPath, k.as, nil)
	require.Equal(t, 200, team.Status, team.raw)
	var teamRes map[string]any
	team.into(t, &teamRes)
	require.EqualValues(t, 1, teamRes["offset"])
}

func TestBusinessPivotValidationOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	at := boardAt()
	win := "period=custom&" + boardRange(at)
	base := "/admin/dashboard/business/pivot?" + win

	for name, query := range map[string]string{
		"no dims":        "",
		"unknown dim":    "&dims=team",
		"duplicate dims": "&dims=dept,dept",
		"level":          "&dims=dept,user&level=9",
		"filter level":   "&dims=dept,user&user_id=1",
		"dept conflict":  "&dims=dept&dept_id=1&dept_self=1",
		"day":            "&dims=day&level=0&day=2026-13-01",
		"task filter":    "&dims=dept&task_category=software",
		"task unknown":   "&dims=task_category,model&level=1&task_category=nope",
		"sort":           "&dims=model&sort_by=avg_tokens_per_request",
		"limit":          "&dims=model&limit=201",
		"keyword":        "&dims=model&q=" + strings.Repeat("a", 101),
	} {
		got := k.call("GET", base+query, k.adm, nil)
		require.Equal(t, 400, got.Status, name+": "+got.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, got.Reason, name+": "+got.raw)
	}
	// A well-formed level answers, and so does the deepest hierarchy: six
	// dimensions, the day and the business category included (#167).
	require.Equal(t, 200, k.call("GET", base+"&dims=day,model&level=1&day=2026-03-01", k.adm, nil).Status)
	require.Equal(t, 200, k.call("GET", base+"&dims=task_category,model&level=1&task_category=software", k.adm, nil).Status)
	require.Equal(t, 200, k.call("GET", base+"&dims=day,dept,user,api_key,model,task_category&level=5", k.adm, nil).Status)
}

// The flat export over HTTP: the zip download, its two entries, the guards and
// the team scope.
func TestBusinessPivotExportOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100)

	win := "period=custom&" + boardRange(at)
	path := "/admin/dashboard/business/pivot/export?" + win + "&dims=model"

	// Platform export: the platform administrator only.
	for who, s := range map[string]*session{"team admin": k.as, "member": k.bs, "other team admin": k.cs} {
		require.Equal(t, 403, k.call("GET", path, s, nil).Status, who)
	}
	require.Equal(t, 401, k.call("GET", path, nil, nil).Status)

	got := k.call("GET", path, k.adm, nil)
	require.Equal(t, 200, got.Status, got.raw)
	require.Equal(t, "application/zip", got.Header.Get("Content-Type"))
	require.Regexp(t, `^attachment; filename="ops-report-platform-\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}\.zip"$`,
		got.Header.Get("Content-Disposition"))

	zr, err := zip.NewReader(bytes.NewReader([]byte(got.raw)), int64(len(got.raw)))
	require.NoError(t, err)
	names := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	require.Len(t, names, 2)
	require.Contains(t, names[0], "ops-report-platform-")
	require.True(t, strings.HasSuffix(names[0], ".csv"))
	require.Contains(t, names, "METRICS.md")

	read := func(name string) string {
		t.Helper()
		for _, f := range zr.File {
			if f.Name != name {
				continue
			}
			rc, err := f.Open()
			require.NoError(t, err)
			defer func() { _ = rc.Close() }()
			var b strings.Builder
			_, err = io.Copy(&b, rc)
			require.NoError(t, err)
			if strings.HasSuffix(name, ".csv") {
				require.True(t, strings.HasPrefix(b.String(), "\xEF\xBB\xBF"), "the CSV carries the UTF-8 BOM")
			}
			return b.String()
		}
		t.Fatalf("no entry %s in %v", name, names)
		return ""
	}
	csvBody := read(names[0])
	require.Contains(t, csvBody, "model,")
	require.Contains(t, csvBody, "m-board")
	manifest := read("METRICS.md")
	require.Contains(t, manifest, "exported_rows: 1")
	require.Contains(t, manifest, "truncated: false")
	require.Contains(t, manifest, "dims: `model`")

	// The team route downloads its own scope under its own file name.
	teamPath := fmt.Sprintf("/team/teams/%d/usage/business/pivot/export?%s&dims=model", k.alpha, win)
	team := k.call("GET", teamPath, k.as, nil)
	require.Equal(t, 200, team.Status, team.raw)
	require.Contains(t, team.Header.Get("Content-Disposition"), fmt.Sprintf("ops-report-team-%d-", k.alpha))
	// An out-of-scope team is the usual JSON 404, never a zip.
	out := k.call("GET", fmt.Sprintf("/team/teams/%d/usage/business/pivot/export?%s&dims=model", k.beta, win), k.as, nil)
	require.Equal(t, 404, out.Status, out.raw)
	require.Equal(t, httpapi.ReasonNotFound, out.Reason)

	// A bad dimension is a JSON 400 before the stream starts.
	bad := k.call("GET", "/admin/dashboard/business/pivot/export?"+win+"&dims=team", k.adm, nil)
	require.Equal(t, 400, bad.Status, bad.raw)
	require.Equal(t, httpapi.ReasonInvalidRequest, bad.Reason)
}
