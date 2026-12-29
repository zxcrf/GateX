//go:build integration

// The optional column dimension of the pivot (#161): a level crossed with a
// model, day or dept axis, its cells, the folding of the columns past col_limit
// or outside col_keys, and the exact non-additive figures of a cell.
package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// matrixCol finds one column of an answer.
func matrixCol(t *testing.T, res *usage.BusinessPivotResult, key string) *usage.BusinessPivotColumn {
	t.Helper()
	for i := range res.Columns {
		if res.Columns[i].Key == key {
			return &res.Columns[i]
		}
	}
	t.Fatalf("matrix column %q not found in %+v", key, res.Columns)
	return nil
}

// matrixColKeys is the header's keys, in order.
func matrixColKeys(res *usage.BusinessPivotResult) []string {
	out := make([]string, 0, len(res.Columns))
	for _, c := range res.Columns {
		out = append(out, c.Key)
	}
	return out
}

func TestBusinessPivotMatrixModelColumns(t *testing.T) {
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
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")
	daveKey := e.apiKey(dave.NativeUserID, "dave key", "sk-dave-abcdefghijklmnopqrstuvwxyz")
	erinKey := e.apiKey(erin.NativeUserID, "erin key", "sk-erin-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 31))
	at := start.Add(36 * time.Hour)
	// [input, output, cache creation, cache read]
	e.bizUse(ann.NativeUserID, annKey, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, bobKey, "m-a", [4]int{10, 0, 0, 90}, 1, 0, at) // reuse 0.9
	e.bizUse(bob.NativeUserID, bobKey, "m-b", [4]int{200, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, bobKey, "m-c", [4]int{20, 0, 0, 0}, 1, 0, at)
	e.bizUse(dave.NativeUserID, daveKey, "m-c", [4]int{100, 0, 0, 0}, 1, 0, at)
	e.bizUse(erin.NativeUserID, erinKey, "m-d", [4]int{50, 0, 0, 0}, 1, 0, at)

	res := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}, ColDim: "model"})
	require.Equal(t, "model", res.ColDim)
	// The heaviest column first, and every real column: nothing is folded yet.
	require.Equal(t, []string{"m-a", "m-b", "m-c", "m-d"}, matrixColKeys(res))
	require.Equal(t, 4, res.TotalCols)
	require.False(t, res.ColsTruncated)

	// A cell is the row's part of one column, its ratios recomputed from the
	// summed primitives, never averaged over the accounts.
	mA := pivotItem(t, res, itoa(int64(alpha.ID)))
	require.EqualValues(t, 1420, mA.TotalTokens, "ann 1000, bob 320 and dave 100, the sub team rolled up")
	cellA := mA.Cells["m-a"]
	require.EqualValues(t, 2, cellA.Requests)
	require.EqualValues(t, 1100, cellA.TotalTokens)
	require.EqualValues(t, 2, cellA.ActiveUsers)
	require.NotNil(t, cellA.ContextReuseRate)
	require.InDelta(t, 90.0/1100, *cellA.ContextReuseRate, 1e-9)
	require.NotNil(t, cellA.AvgTokensPerRequest)
	require.InDelta(t, 550, *cellA.AvgTokensPerRequest, 1e-9)

	// The column's own totals and its exact account count.
	colA := matrixCol(t, res, "m-a")
	require.EqualValues(t, 1100, colA.TotalTokens)
	require.EqualValues(t, 2, colA.ActiveUsers)
	require.Equal(t, "m-a", colA.Label)
	require.False(t, colA.IsOther)
	colC := matrixCol(t, res, "m-c")
	require.EqualValues(t, 2, colC.ActiveUsers, "bob and dave")

	// The parts add up: every row to its total, the columns to the totals.
	for i := range res.Items {
		var tokens int64
		for _, cell := range res.Items[i].Cells {
			tokens += cell.TotalTokens
		}
		require.EqualValues(t, res.Items[i].TotalTokens, tokens, "row %q", res.Items[i].Key)
	}
	var colTokens int64
	for _, c := range res.Columns {
		colTokens += c.TotalTokens
	}
	require.EqualValues(t, res.Totals.TotalTokens, colTokens)
	require.EqualValues(t, 4, res.Totals.ActiveUsers, "ann, bob, dave and erin")

	// A level without a column dimension carries neither a header nor cells.
	plain := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept", "user"}})
	require.Empty(t, plain.Columns)
	require.Empty(t, plain.ColDim)
	require.Nil(t, plain.Items[0].Cells)
}

func TestBusinessPivotMatrixColLimitFolds(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	key := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 31))
	at := start.Add(36 * time.Hour)
	e.bizUse(bob.NativeUserID, key, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, key, "m-b", [4]int{200, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, key, "m-c", [4]int{20, 0, 0, 0}, 1, 0, at)

	// One column kept: the two lighter ones fold into the rightmost bucket. The
	// bucket's accounts are a union — bob is in both, so one, not two.
	res := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user"}, ColDim: "model", ColLimit: 1,
	})
	require.Equal(t, []string{"m-a", "__other__"}, matrixColKeys(res))
	require.True(t, res.ColsTruncated)
	require.Equal(t, 3, res.TotalCols)

	other := matrixCol(t, res, "__other__")
	require.True(t, other.IsOther)
	require.EqualValues(t, 220, other.TotalTokens)
	require.EqualValues(t, 1, other.ActiveUsers, "bob in both folded columns counts once")

	rowAlpha := pivotItem(t, res, itoa(int64(alpha.ID)))
	require.Len(t, rowAlpha.Cells, 2)
	require.EqualValues(t, 220, rowAlpha.Cells["__other__"].TotalTokens)
	require.EqualValues(t, 1, rowAlpha.Cells["__other__"].ActiveUsers)
	require.EqualValues(t, 1220, rowAlpha.TotalTokens)
}

func TestBusinessPivotMatrixDayColumns(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 4))
	e.bizUse(ann.NativeUserID, key, "m-a", [4]int{100, 0, 0, 0}, 1, 0, start.Add(10*time.Hour))
	e.bizUse(ann.NativeUserID, key, "m-a", [4]int{200, 0, 0, 0}, 1, 0, start.AddDate(0, 0, 1).Add(10*time.Hour))
	e.bizUse(ann.NativeUserID, key, "m-a", [4]int{400, 0, 0, 0}, 1, 0, start.AddDate(0, 0, 2).Add(10*time.Hour))

	// Two days kept, the earliest folded into the leftmost bucket: the parts
	// still add up to the row's total.
	res := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept"}, ColDim: "day", ColLimit: 2,
	})
	require.Equal(t, []string{"__earlier__", "2026-03-02", "2026-03-03"}, matrixColKeys(res))
	require.True(t, res.ColsTruncated)
	require.True(t, res.Columns[0].IsOther)
	require.EqualValues(t, 100, res.Columns[0].TotalTokens)

	alphaNode := pivotItem(t, res, itoa(int64(alpha.ID)))
	require.EqualValues(t, 700, alphaNode.TotalTokens)
	require.EqualValues(t, 700, alphaNode.Cells["2026-03-02"].TotalTokens+alphaNode.Cells["2026-03-03"].TotalTokens+
		alphaNode.Cells["__earlier__"].TotalTokens)
	require.Equal(t, "2026-03-03", res.Columns[2].Label, "a day column is labelled by its date")

	// Ascending days, no folding when the window fits.
	all := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept"}, ColDim: "day"})
	require.Equal(t, []string{"2026-03-01", "2026-03-02", "2026-03-03"}, matrixColKeys(all))
	require.False(t, all.ColsTruncated)
}

func TestBusinessPivotMatrixDeptColumns(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	beta := e.team(root.ID, "beta")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	erin := e.person(beta.ID, "erin@x.co", "Erin")
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	erinKey := e.apiKey(erin.NativeUserID, "erin key", "sk-erin-abcdefghijklmnopqrstuvwxyz")
	ghost := e.native(context.Background(), "ghost@native.test")
	ghostKey := e.apiKey(ghost, "ghost key", "sk-ghost-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 31))
	at := start.Add(36 * time.Hour)
	e.bizUse(ann.NativeUserID, annKey, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)
	e.bizUse(erin.NativeUserID, erinKey, "m-a", [4]int{300, 0, 0, 0}, 1, 0, at)
	e.bizUse(ghost, ghostKey, "m-b", [4]int{50, 0, 0, 0}, 1, 0, at)

	// Models down, departments across: the bucket keys are the ones the tree
	// level uses, so a row's filter and a column's key name the same team.
	res := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"model"}, ColDim: "dept"})
	require.Equal(t, "dept", res.ColDim)
	require.Equal(t, []string{itoa(int64(alpha.ID)), itoa(int64(beta.ID)), "fallback"}, matrixColKeys(res))
	alphaCol := matrixCol(t, res, itoa(int64(alpha.ID)))
	require.Equal(t, "alpha", alphaCol.Label)
	require.Equal(t, "alpha", alphaCol.SubLabel)
	require.EqualValues(t, 1000, alphaCol.TotalTokens)

	mA := pivotItem(t, res, "m-a")
	require.EqualValues(t, 1300, mA.TotalTokens)
	require.EqualValues(t, 1, mA.Cells[itoa(int64(alpha.ID))].ActiveUsers)
	require.EqualValues(t, 1, mA.Cells[itoa(int64(beta.ID))].ActiveUsers)
	mB := pivotItem(t, res, "m-b")
	fallbackCell := mB.Cells["fallback"]
	require.EqualValues(t, 50, fallbackCell.TotalTokens)

	// Departments down, models across: the same crossing read the other way.
	swapped := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{Dims: []string{"dept"}, ColDim: "model"})
	alphaRow := pivotItem(t, swapped, itoa(int64(alpha.ID)))
	require.EqualValues(t, 1000, alphaRow.Cells["m-a"].TotalTokens)
	fallbackRow := pivotItem(t, swapped, "fallback")
	require.True(t, fallbackRow.IsFallback)
	require.EqualValues(t, 50, fallbackRow.Cells["m-b"].TotalTokens)

	// A team view keeps its own subtree: beta disappears from the header, and
	// the members of the view root itself are its "self" column.
	team := pivotRead(t, e, bizTeamScope(alpha, true), w, usage.BusinessPivotQuery{Dims: []string{"model"}, ColDim: "dept"})
	require.Equal(t, []string{"self"}, matrixColKeys(team))
}

func TestBusinessPivotMatrixPinnedCols(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	annKey := e.apiKey(ann.NativeUserID, "ann key", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	bobKey := e.apiKey(bob.NativeUserID, "bob key", "sk-bob-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 31))
	at := start.Add(36 * time.Hour)
	e.bizUse(ann.NativeUserID, annKey, "m-a", [4]int{1000, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, bobKey, "m-b", [4]int{200, 0, 0, 0}, 1, 0, at)

	// The header a child row reuses: the pinned order, a missing column kept as
	// zeros, and the rest folded into the bucket the list names.
	pinned := []string{"m-b", "m-z", "__other__"}
	res := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user"}, ColDim: "model", ColKeys: pinned,
	})
	require.Equal(t, pinned, matrixColKeys(res))
	require.EqualValues(t, 200, res.Columns[0].TotalTokens)
	require.EqualValues(t, 0, res.Columns[1].TotalTokens, "a pinned column the window lacks is a zero column")
	require.EqualValues(t, 1000, res.Columns[2].TotalTokens)

	// The child level prints the same header, so its cells line up.
	child := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user"}, Level: 1, Filter: usage.BusinessPivotFilter{DeptID: alpha.ID},
		ColDim: "model", ColKeys: pinned,
	})
	require.Equal(t, pinned, matrixColKeys(child))
	annNode := pivotItem(t, child, itoa(ann.NativeUserID))
	require.EqualValues(t, 1000, annNode.Cells["__other__"].TotalTokens)
	require.NotContains(t, annNode.Cells, "m-z", "a cell is only the non-zero columns")

	// Without the bucket in the list the server still adds it, or the row's
	// cells would not add up to its total.
	open := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept"}, ColDim: "model", ColKeys: []string{"m-b"},
	})
	require.Equal(t, []string{"m-b", "__other__"}, matrixColKeys(open))
	alphaNode := pivotItem(t, open, itoa(int64(alpha.ID)))
	require.EqualValues(t, 1200, alphaNode.TotalTokens)
	require.EqualValues(t, 1200, alphaNode.Cells["m-b"].TotalTokens+alphaNode.Cells["__other__"].TotalTokens)
}

func TestBusinessPivotMatrixFiveDims(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, start.AddDate(0, 0, 31))
	at := start.Add(36 * time.Hour)
	e.bizUse(ann.NativeUserID, key, "m-a", [4]int{100, 0, 0, 0}, 1, 0, at)

	// The deepest hierarchy keeps the day as its fifth level.
	deep := pivotRead(t, e, bizPlatform(), w, usage.BusinessPivotQuery{
		Dims: []string{"dept", "user", "api_key", "model", "day"}, Level: 4,
		Filter: usage.BusinessPivotFilter{DeptID: alpha.ID, UserID: ann.NativeUserID, APIKeyID: key, Model: "m-a"},
	})
	require.Equal(t, "day", deep.Dim)
	require.Len(t, deep.Items, 1)
	require.Equal(t, "2026-03-02", deep.Items[0].Date)
	require.EqualValues(t, 100, deep.Totals.TotalTokens)

	// A matrix needs its column dimension outside the row hierarchy: with all
	// five taken there is none left.
	require.ErrorIs(t, (&usage.BusinessPivotQuery{
		Dims: []string{"dept", "user", "api_key", "model", "day"}, ColDim: "dept",
	}).Normalize(), usage.ErrInvalidBusinessQuery)
}
