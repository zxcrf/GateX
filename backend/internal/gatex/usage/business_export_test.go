package usage

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The export's request rules, its CSV shape and its manifest (#167): no
// database is needed for any of them.

func TestBusinessPivotExportQueryNormalize(t *testing.T) {
	q := BusinessPivotExportQuery{}
	require.NoError(t, q.Normalize())
	require.Equal(t, businessExportDefaultDims, q.Dims, "no dims dumps the full six")
	require.Equal(t, MaxBusinessPivotExportRows, q.MaxRows)

	blank := BusinessPivotExportQuery{Dims: []string{" ", ""}}
	require.NoError(t, blank.Normalize())
	require.Equal(t, businessExportDefaultDims, blank.Dims)

	require.NoError(t, (&BusinessPivotExportQuery{Dims: []string{"MODEL", " day "}}).Normalize())
	dims := BusinessPivotExportQuery{Dims: []string{"MODEL", " day "}}
	require.NoError(t, dims.Normalize())
	require.Equal(t, []string{"model", "day"}, dims.Dims)

	bad := []BusinessPivotExportQuery{
		{Dims: []string{"team"}},
		{Dims: []string{"dept", "dept"}},
		{Dims: []string{"dept", "user", "api_key", "model", "day", "task_category", "day"}},
		{Day: "2026-13-01"},
		{Q: strings.Repeat("a", MaxBusinessQueryLen+1)},
		{MaxRows: -1},
	}
	for i := range bad {
		require.ErrorIs(t, bad[i].Normalize(), ErrInvalidBusinessQuery, "case %d", i)
	}

	day := BusinessPivotExportQuery{Day: "2026-03-01", Q: " ann ", MaxRows: 10}
	require.NoError(t, day.Normalize())
	require.Equal(t, "2026-03-01", day.Day)
	require.Equal(t, "ann", day.Q)
	require.Equal(t, 10, day.MaxRows)
}

func TestBusinessExportHeaderAndCells(t *testing.T) {
	all := businessExportHeader(businessExportDefaultDims, true)
	require.Equal(t, []string{"day", "dept", "dept_code", "user_name", "user_email",
		"api_key_name", "api_key_masked", "model", "task_category"}, all[:9])
	require.Contains(t, all, "usage_requests")
	require.Contains(t, all, businessExportCostColumn)
	require.NotContains(t, all, businessExportActiveUsersColumn, "a user row is always one account")

	byModel := businessExportHeader([]string{"model"}, false)
	require.Equal(t, "model", byModel[0])
	require.NotContains(t, byModel, businessExportCostColumn, "zero billing leaves the column out")
	require.Equal(t, businessExportActiveUsersColumn, byModel[len(byModel)-1])

	// A text cell that a spreadsheet would evaluate is neutralised, a plain name
	// is kept as it is.
	require.Equal(t, "'=SUM(A1)", businessCSVSafe("=SUM(A1)"))
	require.Equal(t, "'+1234", businessCSVSafe("+1234"))
	require.Equal(t, "'-ann", businessCSVSafe("-ann"))
	require.Equal(t, "'@cmd", businessCSVSafe("@cmd"))
	require.Equal(t, "'\tcmd", businessCSVSafe("\tcmd"))
	require.Equal(t, "Ann", businessCSVSafe("Ann"))
	require.Equal(t, "", businessCSVSafe(""))

	// Derived cells: an empty string is a missing sample, never 0.
	require.Equal(t, "", businessCellOpt(nil))
	require.Equal(t, "0.5", businessCellOpt(ptr(0.5)))
	require.Equal(t, "150", businessCellFloat(150))
	require.Equal(t, "150.25", businessCellFloat(150.25))
}

func TestBusinessExportManifest(t *testing.T) {
	w := BusinessWindow{
		Period: "custom",
		Start:  time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Loc:    time.UTC,
	}
	q := BusinessPivotExportQuery{Dims: businessExportDefaultDims, MaxRows: MaxBusinessPivotExportRows}
	require.NoError(t, q.Normalize())
	stats := BusinessPivotExportStats{CSVName: "ops-report-platform-2026-03-01_2026-04-01.csv", Rows: 42, Truncated: true}
	md := businessExportManifest("platform", w, q, stats.CSVName, stats, true)

	for _, want := range []string{
		"scope: `platform`",
		"dims: `day,dept,user,api_key,model,task_category`",
		"exported_rows: 42",
		"max_rows: 500000",
		"truncated: true",
		"the cost column is present",
		"SUM(cache_read_tokens) / SUM(prompt_tokens)",
		"SUM(ttft_sum_ms) / SUM(ttft_samples)",
		"SUM(decode_output_tokens) * 1000 / SUM(decode_duration_ms)",
	} {
		require.Contains(t, md, want)
	}
	require.NotContains(t, md, "active_users |", "a user-keyed export has no distinct count")

	// Without billing the cost row is gone; without the user dimension the
	// distinct count is described and marked non-additive.
	byModel := BusinessPivotExportQuery{Dims: []string{"model"}, MaxRows: 10}
	require.NoError(t, byModel.Normalize())
	md = businessExportManifest("team-7", w, byModel, "x.csv", BusinessPivotExportStats{Rows: 1}, false)
	require.Contains(t, md, "the cost column is absent")
	require.NotContains(t, md, "| cost |")
	require.Contains(t, md, "active_users")
	require.Contains(t, md, "不可跨行相加")
	require.Contains(t, md, "scope: `team-7`")
}

func TestBusinessExportFilename(t *testing.T) {
	w := BusinessWindow{
		Start: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		End:   time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Loc:   time.UTC,
	}
	require.Equal(t, "ops-report-platform-2026-03-01_2026-04-01.zip", BusinessExportFilename("platform", w))
	require.Equal(t, "team-7", BusinessExportScopeName(BusinessScope{TeamID: 7}))
	require.Equal(t, "platform", BusinessExportScopeName(BusinessScope{Platform: true}))
}

func ptr[T any](v T) *T { return &v }
