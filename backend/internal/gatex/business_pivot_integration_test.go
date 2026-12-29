//go:build integration

package gatex_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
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
	require.Equal(t, []string{"dim", "dims", "items", "level", "timezone", "total_rows", "totals", "truncated", "window"}, jsonKeys(res))
	require.Equal(t, boardWindowKeys, jsonKeys(res["window"].(map[string]any)))
	require.Equal(t, []any{"dept", "user", "model"}, res["dims"])
	require.EqualValues(t, 0, res["level"])
	require.Equal(t, "dept", res["dim"])
	require.Equal(t, []string{"active_users", "avg_tokens_per_request", "context_reuse_rate", "context_reuse_tokens",
		"cost", "new_input_tokens", "output_tokens", "requests", "total_tokens"}, jsonKeys(res["totals"].(map[string]any)))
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

func TestBusinessPivotValidationOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	at := boardAt()
	win := "period=custom&" + boardRange(at)
	base := "/admin/dashboard/business/pivot?" + win
	tooManyKeys := make([]string, 0, usage.MaxBusinessPivotColKeys+1)
	for i := 0; i <= usage.MaxBusinessPivotColKeys; i++ {
		tooManyKeys = append(tooManyKeys, "m"+strconv.Itoa(i))
	}

	for name, query := range map[string]string{
		"no dims":        "",
		"unknown dim":    "&dims=team",
		"duplicate dims": "&dims=dept,dept",
		"col dup dim":    "&dims=dept,model&col_dim=dept",
		"col unknown":    "&dims=dept&col_dim=user",
		"col limit":      "&dims=dept&col_dim=model&col_limit=21",
		"col day limit":  "&dims=dept&col_dim=day&col_limit=94",
		"col day key":    "&dims=dept&col_dim=day&col_keys=2026-13-01",
		"col keys":       "&dims=dept&col_dim=model&col_keys=" + strings.Join(tooManyKeys, ","),
		"level":          "&dims=dept,user&level=9",
		"filter level":   "&dims=dept,user&user_id=1",
		"dept conflict":  "&dims=dept&dept_id=1&dept_self=1",
		"day":            "&dims=day&level=0&day=2026-13-01",
		"sort":           "&dims=model&sort_by=nope",
		"limit":          "&dims=model&limit=201",
		"keyword":        "&dims=model&q=" + strings.Repeat("a", 101),
	} {
		got := k.call("GET", base+query, k.adm, nil)
		require.Equal(t, 400, got.Status, name+": "+got.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, got.Reason, name+": "+got.raw)
	}
	// A well-formed level answers, and so does the deepest hierarchy: five
	// dimensions, the day included (#161).
	require.Equal(t, 200, k.call("GET", base+"&dims=day,model&level=1&day=2026-03-01", k.adm, nil).Status)
	require.Equal(t, 200, k.call("GET", base+"&dims=dept,user,api_key,model,day&level=4", k.adm, nil).Status)
}

// The matrix of a level (#161): the optional column dimension over HTTP, the
// cells of every row, and the parameters that shape the cached level without
// re-reading it.
func TestBusinessPivotMatrixOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	acct := boardAccount(t, k)
	at := boardAt()
	boardUsage(t, k, acct, k.bob.NativeUserID, k.bobKey, at, 800, 100, 100) // 1000 tokens
	boardUsage(t, k, acct, k.dave.NativeUserID, k.daveKey, at, 400, 0, 100) // 500 tokens

	win := "period=custom&" + boardRange(at)
	path := "/admin/dashboard/business/pivot?" + win + "&dims=dept,user&col_dim=model"

	first := k.call("GET", path, k.adm, nil)
	require.Equal(t, 200, first.Status, first.raw)
	require.Equal(t, "miss", first.Header.Get("X-Dashboard-Cache"))
	var res map[string]any
	first.into(t, &res)
	require.Contains(t, jsonKeys(res), "col_dim")
	require.Contains(t, jsonKeys(res), "columns")
	require.Contains(t, jsonKeys(res), "total_cols")
	require.NotContains(t, jsonKeys(res), "cols_truncated", "one model fits in any col_limit")
	require.Equal(t, "model", res["col_dim"])
	require.EqualValues(t, 1, res["total_cols"])

	col := res["columns"].([]any)[0].(map[string]any)
	require.Equal(t, []string{"active_users", "avg_tokens_per_request", "context_reuse_rate", "cost",
		"is_other", "key", "label", "requests", "sub_label", "total_tokens"}, jsonKeys(col))
	require.Equal(t, "m-board", col["key"])
	require.EqualValues(t, 1500, col["total_tokens"])
	require.EqualValues(t, 2, col["active_users"])

	alpha := pivotValue(t, res, strconv.FormatInt(k.alpha, 10))
	cells := alpha["cells"].(map[string]any)
	require.Len(t, cells, 1)
	cell := cells["m-board"].(map[string]any)
	require.Equal(t, []string{"active_users", "avg_tokens_per_request", "context_reuse_rate", "cost",
		"requests", "total_tokens"}, jsonKeys(cell))
	require.EqualValues(t, 1500, cell["total_tokens"])
	require.EqualValues(t, 2, cell["active_users"])

	// col_limit and col_keys fold the cached level in Go, and col_dim decides
	// what was read: the first two are cache hits, the third a miss.
	for name, query := range map[string]string{
		"col_limit": "&col_limit=3",
		"col_keys":  "&col_keys=m-board",
		"sort":      "&sort_by=cost&sort_order=asc",
	} {
		got := k.call("GET", path+query, k.adm, nil)
		require.Equal(t, 200, got.Status, name+": "+got.raw)
		require.Equal(t, "hit", got.Header.Get("X-Dashboard-Cache"), name)
	}
	day := k.call("GET", "/admin/dashboard/business/pivot?"+win+"&dims=dept,user&col_dim=day", k.adm, nil)
	require.Equal(t, 200, day.Status, day.raw)
	require.Equal(t, "miss", day.Header.Get("X-Dashboard-Cache"), "the column dimension is part of the key")

	// The team route answers the same matrix inside the caller's scope.
	teamPath := fmt.Sprintf("/team/teams/%d/usage/business/pivot?%s&dims=dept,user&col_dim=model", k.alpha, win)
	require.Equal(t, 200, k.call("GET", teamPath, k.as, nil).Status)
	denied := k.call("GET", teamPath, k.cs, nil)
	require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{denied.Status, denied.Reason})
}
