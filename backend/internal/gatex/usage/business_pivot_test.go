//go:build integration

// The multi-level tree pivot of the business board (#152): the 5 dimensions,
// the parent-child conservation, the exact non-additive figures, the department
// self/fallback buckets and the day boundary in the caller's zone.
package usage_test

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// pivotRead runs one level: snapshot then the request's own shaping.
func pivotRead(t *testing.T, e *env, sc usage.BusinessScope, w usage.BusinessWindow, q usage.BusinessPivotQuery) *usage.BusinessPivotResult {
	t.Helper()
	require.NoError(t, q.Normalize())
	snap, err := e.svc.BusinessPivotSnapshot(context.Background(), sc, w, q)
	require.NoError(t, err)
	return usage.ShapeBusinessPivot(snap, q)
}

// pivotItem finds a node by its key.
func pivotItem(t *testing.T, res *usage.BusinessPivotResult, key string) *usage.BusinessPivotItem {
	t.Helper()
	for i := range res.Items {
		if res.Items[i].Key == key {
			return &res.Items[i]
		}
	}
	t.Fatalf("pivot item %q not found in %+v", key, res.Items)
	return nil
}

// pivotSum sums every returned node's additive primitives.
func pivotSum(res *usage.BusinessPivotResult) (requests, tokens int64, active int64) {
	for _, it := range res.Items {
		requests += it.Requests
		tokens += it.TotalTokens
		active += it.ActiveUsers
	}
	return requests, tokens, active
}

func TestBusinessPivotDepartmentTree(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	sub := e.team(alpha.ID, "sub")
	beta := e.team(root.ID, "beta")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	dave := e.person(sub.ID, "dave@x.co", "Dave")
	erin := e.person(beta.ID, "erin@x.co", "Erin")
	boss := e.person(root.ID, "boss@x.co", "Boss")

	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	daveKey := e.apiKey(dave.NativeUserID, "dave key", "sk-dave-abcdefghijklmnopqrstuvwxyz")
	erinKey := e.apiKey(erin.NativeUserID, "erin key", "sk-erin-abcdefghijklmnopqrstuvwxyz")
	bossKey := e.apiKey(boss.NativeUserID, "boss key", "sk-boss-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, end)
	at := start.Add(36 * time.Hour)
	// [input, output, cache creation, cache read]
	e.bizUse(ann.NativeUserID, annKey, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)  // 1000, reuse 0
	e.bizUse(bob.NativeUserID, bobKey, "m-b", [4]int{10, 0, 0, 90}, 2, 0, at)   // 100, reuse 0.9
	e.bizUse(dave.NativeUserID, daveKey, "m-a", [4]int{0, 100, 0, 0}, 1, 0, at) // 100
	e.bizUse(erin.NativeUserID, erinKey, "m-a", [4]int{500, 0, 0, 0}, 5, 0, at) // 500
	e.bizUse(boss.NativeUserID, bossKey, "m-a", [4]int{200, 0, 0, 0}, 1, 0, at) // 200, root's own
	ghost := e.native(context.Background(), "ghost@native.test")
	ghostKey := e.apiKey(ghost, "ghost key", "sk-ghost-abcdefghijklmnopqrstuvwxyz")
	e.bizUse(ghost, ghostKey, "m-z", [4]int{50, 0, 0, 0}, 1, 0, at) // 50, no member row

	// Level 0: the departments of the platform view.
	dept := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user", "model"}})
	require.Equal(t, []string{"dept", "user", "model"}, dept.Dims)
	require.Equal(t, 0, dept.Level)
	require.Equal(t, "dept", dept.Dim)
	require.EqualValues(t, 6, dept.Totals.Requests)
	require.EqualValues(t, 1950, dept.Totals.TotalTokens, "1000+100+100+500+200+50")
	require.EqualValues(t, 6, dept.Totals.ActiveUsers, "every account with usage, self and fallback included")

	alphaNode := pivotItem(t, dept, itoa(int64(alpha.ID)))
	require.True(t, alphaNode.HasChildren)
	require.EqualValues(t, 1200, alphaNode.TotalTokens, "ann + bob + dave, sub rolled up")
	require.EqualValues(t, 3, alphaNode.ActiveUsers)
	require.EqualValues(t, 3, alphaNode.TotalMembers)
	require.NotNil(t, alphaNode.Penetration)
	require.InDelta(t, 1, *alphaNode.Penetration, 1e-9)
	require.Equal(t, "alpha", alphaNode.Label)
	require.Equal(t, map[string]string{"dept_id": itoa(int64(alpha.ID))}, alphaNode.Filter)

	// Non-additive: the department rate is recomputed from its summed primitives,
	// never averaged over the users (0 and 0.9 would give 0.45).
	require.NotNil(t, alphaNode.ContextReuseRate)
	require.InDelta(t, 90.0/1100, *alphaNode.ContextReuseRate, 1e-9)

	betaNode := pivotItem(t, dept, itoa(int64(beta.ID)))
	require.EqualValues(t, 500, betaNode.TotalTokens)
	require.EqualValues(t, 1, betaNode.TotalMembers)

	self := pivotItem(t, dept, "self")
	require.True(t, self.IsSelf)
	require.EqualValues(t, 200, self.TotalTokens)
	require.EqualValues(t, 1, self.TotalMembers)
	require.Equal(t, map[string]string{"dept_self": "1"}, self.Filter)

	fallback := pivotItem(t, dept, "fallback")
	require.True(t, fallback.IsFallback)
	require.EqualValues(t, 50, fallback.TotalTokens)
	require.Zero(t, fallback.TotalMembers)
	require.Nil(t, fallback.Penetration, "no member: no penetration")
	require.Equal(t, map[string]string{"dept_fallback": "1"}, fallback.Filter)

	// Conservation: the children of a level sum to its totals.
	requests, tokens, _ := pivotSum(dept)
	require.EqualValues(t, dept.Totals.Requests, requests)
	require.EqualValues(t, dept.Totals.TotalTokens, tokens)

	// Level 1 under alpha: its users, with the parent filter carried forward.
	users := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user", "model"}, Level: 1,
		Filter: usage.BusinessPivotFilter{DeptID: alpha.ID},
	})
	require.Equal(t, "user", users.Dim)
	require.EqualValues(t, alphaNode.Requests, users.Totals.Requests)
	require.EqualValues(t, alphaNode.TotalTokens, users.Totals.TotalTokens)
	require.EqualValues(t, alphaNode.ActiveUsers, users.Totals.ActiveUsers)
	require.Len(t, users.Items, 3)
	annNode := pivotItem(t, users, itoa(ann.NativeUserID))
	require.Equal(t, "Ann", annNode.Label)
	require.Equal(t, "ann@x.co", annNode.Email)
	require.Equal(t, "alpha", annNode.TeamName)
	require.False(t, annNode.IsFallback)
	require.Equal(t, map[string]string{"dept_id": itoa(int64(alpha.ID)), "user_id": itoa(ann.NativeUserID)}, annNode.Filter)
	requests, tokens, _ = pivotSum(users)
	require.EqualValues(t, users.Totals.Requests, requests)
	require.EqualValues(t, users.Totals.TotalTokens, tokens)

	// Level 2 under ann: her models.
	models := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user", "model"}, Level: 2,
		Filter: usage.BusinessPivotFilter{DeptID: alpha.ID, UserID: ann.NativeUserID},
	})
	require.Equal(t, "model", models.Dim)
	require.EqualValues(t, 1000, models.Totals.TotalTokens)
	require.Len(t, models.Items, 1)
	require.Equal(t, "m-a", models.Items[0].Label)
	require.False(t, models.Items[0].HasChildren, "the last level has no children")

	// The exact filters expand the fallback and the root's own members.
	fallbackUsers := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user"}, Level: 1,
		Filter: usage.BusinessPivotFilter{DeptFallback: true},
	})
	require.Len(t, fallbackUsers.Items, 1)
	require.EqualValues(t, ghost, fallbackUsers.Items[0].NativeUserID)
	require.True(t, fallbackUsers.Items[0].IsFallback)

	selfUsers := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user"}, Level: 1,
		Filter: usage.BusinessPivotFilter{DeptSelf: true},
	})
	require.Len(t, selfUsers.Items, 1)
	require.EqualValues(t, boss.NativeUserID, selfUsers.Items[0].NativeUserID)

	// The team scope reads the same tree under the team's subtree.
	team := pivotRead(t, e, bizTeamScope(alpha, true), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})
	require.EqualValues(t, 1200, team.Totals.TotalTokens)
	require.EqualValues(t, 3, team.Totals.ActiveUsers)

	// Expanding the department under one user shows that user's department only,
	// not every staffed team.
	underUser := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"user", "dept"}, Level: 1,
		Filter: usage.BusinessPivotFilter{UserID: bob.NativeUserID},
	})
	require.EqualValues(t, 100, underUser.Totals.TotalTokens)
	require.Len(t, underUser.Items, 1)
	require.EqualValues(t, alpha.ID, underUser.Items[0].TeamID)
	require.Equal(t, map[string]string{"user_id": itoa(bob.NativeUserID), "dept_id": itoa(int64(alpha.ID))}, underUser.Items[0].Filter)
}

func TestBusinessPivotModelKeyAndUserLevels(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	annKey := e.apiKey(ann.NativeUserID, "ann prod", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob prod", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	e.bizApp(annKey, "console")
	e.bizApp(bobKey, "console")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, end)
	at := start.Add(12 * time.Hour)
	e.bizUse(ann.NativeUserID, annKey, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, annKey, "m-b", [4]int{500, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, bobKey, "m-a", [4]int{300, 0, 0, 0}, 1, 0, at)

	// Model level: active users are distinct accounts, not rows.
	models := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"model", "api_key"}})
	mA := pivotItem(t, models, "m-a")
	require.EqualValues(t, 1300, mA.TotalTokens)
	require.EqualValues(t, 2, mA.ActiveUsers)
	require.EqualValues(t, 2, mA.Requests)
	mB := pivotItem(t, models, "m-b")
	require.EqualValues(t, 1, mB.ActiveUsers)

	// Key level: the name, the application, the owner and the masked value,
	// never the raw key.
	keys := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"api_key", "model"}})
	annItem := pivotItem(t, keys, itoa(annKey))
	require.Equal(t, "ann prod", annItem.KeyName)
	require.Equal(t, "console", annItem.AppName)
	require.Equal(t, "Ann", annItem.OwnerName)
	require.Equal(t, "alpha", annItem.TeamName)
	require.NotEmpty(t, annItem.MaskedKey)
	require.NotEqual(t, "sk-ann-abcdefghijklmnopqrstuvwxyz", annItem.MaskedKey)
	require.Equal(t, map[string]string{"api_key_id": itoa(annKey)}, annItem.Filter)
	require.EqualValues(t, 1500, annItem.TotalTokens)
	requests, tokens, _ := pivotSum(keys)
	require.EqualValues(t, keys.Totals.Requests, requests)
	require.EqualValues(t, keys.Totals.TotalTokens, tokens)

	// The keyword matches the key's name and application.
	searched := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"api_key"}, Q: "console"})
	require.Len(t, searched.Items, 2)
	none := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"api_key"}, Q: "no such key"})
	require.Empty(t, none.Items)
	require.Zero(t, none.TotalRows)
	require.EqualValues(t, 1800, none.Totals.TotalTokens, "the keyword never narrows the totals")

	// The limit truncates the rows, not the totals.
	limited := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"api_key"}, Limit: 1})
	require.Len(t, limited.Items, 1)
	require.True(t, limited.Truncated)
	require.Equal(t, 2, limited.TotalRows)
	require.EqualValues(t, 1800, limited.Totals.TotalTokens)
}

func TestBusinessPivotDayBoundary(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 3, 4, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, end)
	// 2026-03-01 23:30 UTC is 2026-03-02 07:30 in Asia/Shanghai.
	e.bizUse(ann.NativeUserID, key, "m-a", [4]int{100, 0, 0, 0}, 1, 0, time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC))

	days := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"day", "model"}})
	require.Len(t, days.Items, 1)
	require.Equal(t, "2026-03-02", days.Items[0].Date, "the row belongs to the local day")
	require.Equal(t, "2026-03-02", days.Items[0].Label)
	require.Equal(t, map[string]string{"day": "2026-03-02"}, days.Items[0].Filter)

	// Expanding that day intersects it with the window.
	byDay := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"day", "model"}, Level: 1,
		Filter: usage.BusinessPivotFilter{Day: "2026-03-02"},
	})
	require.EqualValues(t, 100, byDay.Totals.TotalTokens)
	require.Len(t, byDay.Items, 1)
	require.Equal(t, "m-a", byDay.Items[0].Model)

	// A day outside the window intersects to nothing, not to an error.
	outside := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"day", "model"}, Level: 1,
		Filter: usage.BusinessPivotFilter{Day: "2026-02-28"},
	})
	require.Zero(t, outside.Totals.Requests)
	require.Empty(t, outside.Items)
}

func TestBusinessPivotQueryValidation(t *testing.T) {
	tooManyKeys := make([]string, 0, usage.MaxBusinessPivotColKeys+1)
	for i := 0; i <= usage.MaxBusinessPivotColKeys; i++ {
		tooManyKeys = append(tooManyKeys, strconv.Itoa(i))
	}
	bad := []usage.BusinessPivotQuery{
		{},                                 // no dims
		{Dims: []string{"dept", "dept"}},   // duplicate
		{Dims: []string{"team"}},           // unknown
		{Dims: []string{"user"}, Level: 1}, // level out of range
		// A filter for a dimension not yet expanded is refused.
		{Dims: []string{"dept", "user"}, Level: 0, Filter: usage.BusinessPivotFilter{UserID: 1}},
		{Dims: []string{"dept"}, Filter: usage.BusinessPivotFilter{DeptID: 1, DeptSelf: true}},
		{Dims: []string{"api_key"}, Filter: usage.BusinessPivotFilter{APIKeyID: 1, APIKeyNone: true}},
		{Dims: []string{"day"}, Filter: usage.BusinessPivotFilter{Day: "2026-13-01"}},
		{Dims: []string{"model"}, SortBy: "nope"},
		{Dims: []string{"model"}, SortOrder: "sideways"},
		{Dims: []string{"model"}, Limit: usage.MaxBusinessPivotLimit + 1},
		// The matrix's column dimension: one of three, never a row dimension.
		{Dims: []string{"dept"}, ColDim: "user"},
		{Dims: []string{"dept", "model"}, ColDim: "model"},
		{Dims: []string{"dept"}, ColDim: "model", ColLimit: 21},
		{Dims: []string{"dept"}, ColDim: "day", ColLimit: 94},
		{Dims: []string{"dept"}, ColDim: "day", ColKeys: []string{"2026-13-01"}},
		{Dims: []string{"dept"}, ColDim: "model", ColKeys: tooManyKeys},
	}
	for i := range bad {
		q := bad[i]
		require.ErrorIs(t, q.Normalize(), usage.ErrInvalidBusinessQuery, "case %d: %+v", i, q)
	}
	good := usage.BusinessPivotQuery{Dims: []string{"dept", "user", "api_key", "day"}, Level: 3,
		Filter: usage.BusinessPivotFilter{DeptSelf: true, UserID: 2, APIKeyID: 3}}
	require.NoError(t, good.Normalize())
	withDay := usage.BusinessPivotQuery{Dims: []string{"dept", "day", "model"}, Level: 2,
		Filter: usage.BusinessPivotFilter{DeptSelf: true, Day: "2026-03-01"}}
	require.NoError(t, withDay.Normalize())
	// Five dimensions are the deepest hierarchy, for both the read and the
	// matrix; the matrix's defaults follow its column dimension.
	deep := usage.BusinessPivotQuery{Dims: []string{"dept", "user", "api_key", "model", "day"}, Level: 4}
	require.NoError(t, deep.Normalize())
	matrix := usage.BusinessPivotQuery{Dims: []string{"dept", "user"}, ColDim: "MODEL"}
	require.NoError(t, matrix.Normalize())
	require.Equal(t, "model", matrix.ColDim)
	require.Equal(t, 8, matrix.ColLimit)
	days := usage.BusinessPivotQuery{Dims: []string{"dept"}, ColDim: "day", ColKeys: []string{"2026-03-02", " 2026-03-02", "", "2026-03-01"}}
	require.NoError(t, days.Normalize())
	require.Equal(t, 31, days.ColLimit)
	require.Equal(t, []string{"2026-03-02", "2026-03-01"}, days.ColKeys)
	// Without a column dimension its parameters are dropped: the answer is the
	// tree it always was.
	plain := usage.BusinessPivotQuery{Dims: []string{"dept"}, ColLimit: 5, ColKeys: []string{"m"}}
	require.NoError(t, plain.Normalize())
	require.Zero(t, plain.ColLimit)
	require.Empty(t, plain.ColKeys)
}

// itoa is strconv.FormatInt, kept short in assertions.
func itoa(v int64) string { return strconv.FormatInt(v, 10) }
