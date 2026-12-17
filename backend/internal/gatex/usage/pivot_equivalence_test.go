//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TestPivotMergedWindowsMatchesLegacy runs the same fixture through the legacy
// two-window statement builder and the merged-window one (the default) and
// requires the whole answer to match, over every dimension, sort, page and
// scope shape. It proves the one-pass rewrite changes no semantics.
func TestPivotMergedWindowsMatchesLegacy(t *testing.T) {
	f := newPivotFixture(t)
	ctx := context.Background()

	platform := []usage.PivotQuery{
		{},
		{SortBy: "requests", SortOrder: "asc"},
		{SortBy: "cost", SortOrder: "asc"},
		{Page: 2, PageSize: 1},
		{Page: 9, PageSize: 10},
		{Dim: usage.PivotDimTeam},
		{Dim: usage.PivotDimUser, Filter: usage.PivotFilter{Unassigned: true}},
		{Dim: usage.PivotDimTeam, Filter: usage.PivotFilter{Model: "model-a"}},
		{Dim: usage.PivotDimUser, Filter: usage.PivotFilter{Model: "model-a", TeamID: f.alpha.ID}},
		{Dim: usage.PivotDimKey, Filter: usage.PivotFilter{UserID: f.ann.NativeUserID}},
		{Dim: usage.PivotDimModel, Filter: usage.PivotFilter{APIKeyID: f.annK}},
	}
	runPlatform := func() map[string]*usage.Pivot {
		out := make(map[string]*usage.Pivot, len(platform))
		for i, q := range platform {
			p, err := f.e.svc.PlatformPivot(ctx, f.window, q)
			require.NoError(t, err)
			out[fmt.Sprintf("platform-%d", i)] = p
		}
		return out
	}

	team := []struct {
		platform bool
		subtree  bool
		q        usage.PivotQuery
	}{
		{false, false, usage.PivotQuery{Dim: usage.PivotDimUser}},
		{false, true, usage.PivotQuery{Dim: usage.PivotDimTeam}},
		{true, false, usage.PivotQuery{}},
		{false, true, usage.PivotQuery{Filter: usage.PivotFilter{UserID: f.dan.NativeUserID}}},
	}
	runTeam := func() map[string]*usage.Pivot {
		out := make(map[string]*usage.Pivot, len(team))
		for i, s := range team {
			p, err := f.e.svc.TeamPivot(ctx, f.alpha.Path, s.platform, f.alpha.ID, s.subtree, f.window, s.q)
			require.NoError(t, err)
			out[fmt.Sprintf("team-%d", i)] = p
		}
		return out
	}

	// The legacy builder first...
	restore := usage.SetPivotSQLForTest(true)
	legacy := runPlatform()
	legacyTeam := runTeam()
	restore()

	// ...then the merged builder (the default).
	restore = usage.SetPivotSQLForTest(false)
	merged := runPlatform()
	mergedTeam := runTeam()
	restore()

	for k, want := range legacy {
		require.Equal(t, want, merged[k], "platform %s differs", k)
	}
	for k, want := range legacyTeam {
		require.Equal(t, want, mergedTeam[k], "team %s differs", k)
	}
}
