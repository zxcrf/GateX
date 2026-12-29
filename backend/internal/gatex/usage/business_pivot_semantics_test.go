package usage

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// The pivot's request rules, the task category's lazy join and the derived
// figures of the shared metric layer (#167): none of them needs a database.

func TestBusinessPivotQuerySixDimensions(t *testing.T) {
	deep := BusinessPivotQuery{Dims: []string{"day", "dept", "user", "api_key", "model", "task_category"}, Level: 5}
	require.NoError(t, deep.Normalize())
	require.Equal(t, MaxBusinessPivotDims, len(deep.Dims))
	require.Equal(t, 6, MaxBusinessPivotDims)

	seven := BusinessPivotQuery{Dims: []string{"day", "dept", "user", "api_key", "model", "task_category", "day"}}
	require.ErrorIs(t, seven.Normalize(), ErrInvalidBusinessQuery)

	// A six-deep request is accepted, a filter for an unexpanded dimension is
	// not, and the task category filter must name the taxonomy or the
	// unlabelled bucket.
	bad := []BusinessPivotQuery{
		{Dims: []string{"task_category"}, Filter: BusinessPivotFilter{TaskCategory: "software"}},
		{Dims: []string{"task_category"}, Level: 0, Filter: BusinessPivotFilter{TaskCategory: "nope"}},
		{Dims: []string{"task_category"}, Level: 0, Filter: BusinessPivotFilter{TaskCategory: "software:debugging"}},
		{Dims: []string{"dept"}, Filter: BusinessPivotFilter{TaskCategory: "unknown"}},
	}
	for i := range bad {
		require.ErrorIs(t, bad[i].Normalize(), ErrInvalidBusinessQuery, "case %d", i)
	}
	under := BusinessPivotQuery{Dims: []string{"task_category", "model"}, Level: 1,
		Filter: BusinessPivotFilter{TaskCategory: "UNKNOWN"}}
	require.NoError(t, under.Normalize())
	require.Equal(t, "unknown", under.Filter.TaskCategory)
	unlabelled := BusinessPivotQuery{Dims: []string{"task_category", "model"}, Level: 1,
		Filter: BusinessPivotFilter{TaskCategory: "unlabelled"}}
	require.NoError(t, unlabelled.Normalize())
}

func TestBusinessPivotTaskJoinIsLazy(t *testing.T) {
	// Only a level that expands task_category, or a parent filter on it, joins.
	require.Empty(t, businessPivotJoin(BusinessPivotQuery{Dims: []string{"dept", "user", "model"}, Level: 2}))
	require.Empty(t, businessPivotJoin(BusinessPivotQuery{Dims: []string{"dept", "task_category"}, Level: 0}),
		"the join is not read before its level is expanded")
	require.Equal(t, businessPivotTaskJoin, businessPivotJoin(BusinessPivotQuery{Dims: []string{"dept", "task_category"}, Level: 1}))
	require.Equal(t, businessPivotTaskJoin, businessPivotJoin(BusinessPivotQuery{Dims: []string{"task_category"}, Level: 0}))
	require.Equal(t, businessPivotTaskJoin, businessPivotJoin(BusinessPivotQuery{
		Dims: []string{"dept", "task_category", "model"}, Level: 2,
		Filter: BusinessPivotFilter{TaskCategory: "software"},
	}))
}

func TestBusinessPivotSortDefaults(t *testing.T) {
	old := businessPivotNode{key: "2026-03-01", date: "2026-03-01"}
	newest := businessPivotNode{key: "2026-03-03", date: "2026-03-03"}
	middle := businessPivotNode{key: "2026-03-02", date: "2026-03-02"}

	// Without an explicit sort the day level is newest first, whether or not
	// the nodes carry usage.
	days := []businessPivotNode{old, newest, middle}
	businessPivotSort(days, BusinessPivotDimDay, "", "desc")
	require.Equal(t, []string{"2026-03-03", "2026-03-02", "2026-03-01"}, []string{days[0].date, days[1].date, days[2].date})

	// Every other level defaults to total tokens, descending.
	small := businessPivotNode{key: "a"}
	small.sums.output = 10
	large := businessPivotNode{key: "b"}
	large.sums.output = 100
	tokens := []businessPivotNode{small, large}
	businessPivotSort(tokens, BusinessPivotDimModel, "", "desc")
	require.Equal(t, "b", tokens[0].key)
}

func TestBusinessMetricsDerivations(t *testing.T) {
	m := businessMetrics{
		requests: 2, input: 100, cacheCreation: 20, cacheRead: 80, output: 40, cost: 3,
		usageRequests: 2, decodeTokens: 40, decodeMs: 1000,
		ttftSumMs: 600, ttftSamples: 2,
	}
	require.EqualValues(t, 200, m.promptTokens())
	require.EqualValues(t, 240, m.totalTokens())
	require.EqualValues(t, 120, m.newInputTokens())
	require.InDelta(t, 0.4, *m.contextReuseRate(), 1e-9, "cache reads over the whole input")
	require.InDelta(t, 100, *m.isl(), 1e-9)
	require.InDelta(t, 20, *m.osl(), 1e-9)
	require.InDelta(t, 300, *m.ttftMs(), 1e-9)
	require.InDelta(t, 40, *m.outputTPS(), 1e-9)
	require.InDelta(t, 3e6/240.0, *m.costPerMillionTokens(), 1e-9)

	empty := businessMetrics{}
	require.Nil(t, empty.contextReuseRate())
	require.Nil(t, empty.isl())
	require.Nil(t, empty.osl())
	require.Nil(t, empty.ttftMs())
	require.Nil(t, empty.outputTPS())
	require.Nil(t, empty.costPerMillionTokens())

	// Additivity: the parent's figures are the summed primitives divided once.
	parent := businessMetrics{}
	parent.add(m)
	half := businessMetrics{requests: 1, input: 10, output: 10, usageRequests: 1, ttftSumMs: 100, ttftSamples: 1}
	parent.add(half)
	require.EqualValues(t, 3, parent.requests)
	require.InDelta(t, 210.0/3, *parent.isl(), 1e-9, "never the mean of the two ISLs")
}

func TestShapeBusinessPivotPagination(t *testing.T) {
	// Five models, 5..1 output tokens: the default order is total tokens, so the
	// level reads m1..m5.
	snap := &BusinessPivotSnapshot{
		Dims:   []string{"model"},
		Dim:    "model",
		Totals: BusinessPivotTotals{TotalTokens: 15},
		nodes: []businessPivotNode{
			{key: "m1", label: "m1", model: "m1", sums: businessMetrics{output: 5}},
			{key: "m2", label: "m2", model: "m2", sums: businessMetrics{output: 4}},
			{key: "m3", label: "m3", model: "m3", sums: businessMetrics{output: 3}},
			{key: "m4", label: "m4", model: "m4", sums: businessMetrics{output: 2}},
			{key: "m5", label: "m5", model: "m5", sums: businessMetrics{output: 1}},
		},
	}
	shape := func(limit, offset int) *BusinessPivotResult {
		t.Helper()
		q := BusinessPivotQuery{Dims: []string{"model"}, Limit: limit, Offset: offset}
		require.NoError(t, q.Normalize())
		return ShapeBusinessPivot(snap, q)
	}
	keys := func(res *BusinessPivotResult) []string {
		t.Helper()
		out := make([]string, 0, len(res.Items))
		for i := range res.Items {
			out = append(out, res.Items[i].Key)
		}
		return out
	}

	first := shape(2, 0)
	require.Equal(t, []string{"m1", "m2"}, keys(first))
	require.Equal(t, 5, first.TotalRows)
	require.Equal(t, 0, first.Offset)
	require.True(t, first.HasMore)
	require.True(t, first.Truncated, "more rows than the page")

	middle := shape(2, 2)
	require.Equal(t, []string{"m3", "m4"}, keys(middle))
	require.Equal(t, 2, middle.Offset)
	require.True(t, middle.HasMore)

	last := shape(2, 4)
	require.Equal(t, []string{"m5"}, keys(last))
	require.False(t, last.HasMore, "the last row of the level")
	require.True(t, last.Truncated)

	// A page that starts at or past the end is an empty answer, not an error.
	for _, offset := range []int{5, 6, 9} {
		page := shape(2, offset)
		require.Empty(t, keys(page), "offset %d", offset)
		require.False(t, page.HasMore, "offset %d", offset)
		require.Equal(t, 5, page.TotalRows, "the level's size never depends on the page")
	}

	// The cap marks the level truncated even when the page itself is not cut.
	capped := &BusinessPivotSnapshot{Dims: []string{"model"}, Dim: "model", truncated: true}
	q := BusinessPivotQuery{Dims: []string{"model"}, Limit: 10}
	require.NoError(t, q.Normalize())
	require.True(t, ShapeBusinessPivot(capped, q).Truncated)

	// A negative offset is refused before any read.
	require.ErrorIs(t, (&BusinessPivotQuery{Dims: []string{"model"}, Offset: -1}).Normalize(), ErrInvalidBusinessQuery)
}

func TestBusinessPivotSnapshotCap(t *testing.T) {
	under := make([]businessPivotNode, MaxBusinessPivotSnapshotRows)
	kept, truncated := businessPivotCapSnapshot(under)
	require.Len(t, kept, MaxBusinessPivotSnapshotRows)
	require.False(t, truncated)

	over := make([]businessPivotNode, MaxBusinessPivotSnapshotRows+1)
	for i := range over {
		over[i].key = strconv.Itoa(i)
	}
	kept, truncated = businessPivotCapSnapshot(over)
	require.True(t, truncated, "the level held more rows than the cache keeps")
	require.Len(t, kept, MaxBusinessPivotSnapshotRows)
	require.Equal(t, "0", kept[0].key, "the first rows are kept in scan order")
}
