//go:build integration

// The business board's snapshot/shape split: one read of the rankings answers
// every shaping of it (department order, key/application rows, keyword, limits)
// without touching the database again.
package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// Every shaping of one snapshot has the answer of its query, and a second round
// after the pool is closed reproduces them exactly: the shaping reads no SQL.
func TestBusinessRankingsShapeReusesSnapshot(t *testing.T) {
	f := newBoardFixture(t)
	ctx := context.Background()
	// ann and bob share one application, so the app mode folds their two keys.
	f.e.bizApp(f.keys[f.ann.NativeUserID], "team-app")
	f.e.bizApp(f.keys[f.bob.NativeUserID], "team-app")

	snap, err := f.e.svc.BusinessRankingsSnapshot(ctx, bizPlatform(), f.window)
	require.NoError(t, err)

	queries := []usage.BusinessRankingsQuery{
		{},
		{DeptSort: usage.BusinessDeptSortLowPenetration},
		{KeyMode: usage.BusinessKeyModeApp},
		{Q: "lega"},
		{DeptLimit: 1},
	}
	shaped := make([]*usage.BusinessRankingsResult, len(queries))
	for i := range queries {
		require.NoError(t, queries[i].Normalize())
		shaped[i] = usage.ShapeBusinessRankings(snap, queries[i])
	}

	byTokens := shaped[0]
	require.Equal(t, "alpha", byTokens.Departments.Items[0].TeamCode, "heaviest first")
	require.Equal(t, "legal", byTokens.Departments.Items[3].TeamCode)
	require.True(t, byTokens.Departments.Items[4].IsFallback)
	require.Equal(t, []string{"model-a"}, byTokens.ModelPaletteOrder)

	require.Equal(t, "legal", shaped[1].Departments.Items[0].TeamCode, "least penetration first")

	app := shaped[2].Keys.Items
	require.Len(t, app, 7, "the two team-app keys fold into one row")
	var teamApp *usage.BusinessKey
	for i := range app {
		if app[i].AppName == "team-app" {
			teamApp = &app[i]
		}
	}
	require.NotNil(t, teamApp, "one application row")
	require.Equal(t, 2, teamApp.KeyCount)
	require.EqualValues(t, 300, teamApp.TotalTokens)

	require.Len(t, shaped[3].Departments.Items, 1, "the keyword narrows the named rows and drops the fallback")
	require.Equal(t, "legal", shaped[3].Departments.Items[0].TeamCode)

	require.True(t, shaped[4].Departments.Truncated)
	require.NotNil(t, shaped[4].Departments.Others)
	require.EqualValues(t, 80, shaped[4].Departments.Others.TotalTokens)
	require.Len(t, shaped[4].Departments.Items, 2, "the kept department and the fallback")

	// No SQL is left in the shaping: the pool is closed.
	require.NoError(t, f.e.db.Close())
	for i := range queries {
		require.Equal(t, shaped[i], usage.ShapeBusinessRankings(snap, queries[i]), "shaping %d", i)
	}
}

// A zone that switches offset (DST) still buckets by natural local days: two
// rows at the same UTC hour land on consecutive local dates, one on each side of
// the transition, and no single offset can place both.
func TestBusinessRankingsAcrossDST(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	root := e.team(0, "")
	ann := e.person(root.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann")
	// 2026-03-08 02:00 local: EST (-05) before, EDT (-04) after.
	before := time.Date(2026, 3, 8, 3, 30, 0, 0, time.UTC) // 2026-03-07 22:30 EST
	after := time.Date(2026, 3, 9, 3, 30, 0, 0, time.UTC)  // 2026-03-08 23:30 EDT
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{10, 0, 0, 0}, 1, 100, before)
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{20, 0, 0, 0}, 1, 100, after)

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, time.Date(2026, 4, 1, 0, 0, 0, 0, loc))

	res, err := e.svc.BusinessRankings(ctx, bizPlatform(), w, usage.BusinessRankingsQuery{})
	require.NoError(t, err)
	require.Len(t, res.Users.Items, 1)
	require.Equal(t, 2, res.Users.Items[0].ActiveDays, "one natural day each")

	act, err := e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	byDate := map[string]usage.BusinessDaily{}
	for _, d := range act.Daily {
		byDate[d.Date] = d
	}
	require.EqualValues(t, 10, byDate["2026-03-07"].TotalTokens)
	require.EqualValues(t, 20, byDate["2026-03-08"].TotalTokens)
	require.EqualValues(t, 0, byDate["2026-03-09"].TotalTokens)
}
