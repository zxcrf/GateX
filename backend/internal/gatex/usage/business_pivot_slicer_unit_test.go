//go:build unit

// Slicers of the operations report (#200): the three multi-select lists are
// validated like the rest of the pivot query, carried into the SQL of both read
// paths and never restricted to the row hierarchy's ancestors.
package usage

import (
	"database/sql/driver"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func slicerWindow(t *testing.T) BusinessWindow {
	t.Helper()
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, businessShanghai)
	w, err := BusinessWindowOf(PivotPeriodMonth, start, start.AddDate(0, 1, 0), start.AddDate(0, -1, 0), start, start.AddDate(0, 0, 3), businessShanghai)
	require.NoError(t, err)
	return w
}

func TestBusinessPivotSlicersNormalize(t *testing.T) {
	q := BusinessPivotQuery{
		Dims:   []string{BusinessPivotDimUser},
		Models: []string{" m-a ", "m-a", "", "m-b"},
		// A macro is case-insensitive, like the singular filter.
		TaskCategories: []string{"Software", "unlabelled", "software"},
		Days:           []string{"2026-03-01", " 2026-03-01 ", "2026-03-02"},
	}
	require.NoError(t, q.normalize())
	require.Equal(t, []string{"m-a", "m-b"}, q.Models)
	require.Equal(t, []string{"software", "unlabelled"}, q.TaskCategories)
	require.Equal(t, []string{"2026-03-01", "2026-03-02"}, q.Days)
	// Normalizing twice changes nothing.
	require.NoError(t, q.normalize())
	require.Len(t, q.Models, 2)
}

func TestBusinessPivotSlicersValidation(t *testing.T) {
	valid := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}}
	require.NoError(t, valid.normalize(), "no slicer is the untouched query")

	for _, tc := range []struct {
		name string
		q    BusinessPivotQuery
	}{
		{"unknown macro", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, TaskCategories: []string{"nope"}}},
		{"macro too long", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, TaskCategories: []string{strings.Repeat("a", MaxBusinessPivotTaskLen+1)}}},
		{"bad day", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, Days: []string{"2026-3-1"}}},
		{"bad model", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, Models: []string{"\xff"}}},
		{"model too long", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, Models: []string{strings.Repeat("m", MaxBusinessPivotModelLen+1)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.q
			require.ErrorIs(t, q.normalize(), ErrInvalidBusinessQuery)
		})
	}
}

func TestBusinessPivotSlicersAreCapped(t *testing.T) {
	q := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}}
	for i := 0; i <= MaxBusinessPivotSlicers; i++ {
		q.Models = append(q.Models, "m-"+time.Duration(i).String())
	}
	require.ErrorIs(t, q.normalize(), ErrInvalidBusinessQuery)

	q.Models = q.Models[:MaxBusinessPivotSlicers]
	require.NoError(t, q.normalize())
	require.Len(t, q.Models, MaxBusinessPivotSlicers)
}

// The src path never mentions usage_logs: a slicer on the pre-aggregated source
// is a plain array predicate, and the day is the local date of the bucket.
func TestBusinessPivotSlicerCondsOnSrc(t *testing.T) {
	a := &sqlArgs{}
	conds := businessPivotSlicerConds(nil, a, businessPivotSlicers{
		Models:         []string{"m-a", "m-b"},
		TaskCategories: []string{"software"},
		Days:           []string{"2026-03-01"},
	}, true, slicerWindow(t), businessPivotDeptPick{})
	sql := strings.Join(conds, " AND ")
	require.Contains(t, sql, `src.model = ANY($1::text[])`)
	require.Contains(t, sql, `src.task_macro = ANY($2::text[])`)
	require.Contains(t, sql, `(src.bucket_ts::date)::text = ANY($3::text[])`)
	require.NotContains(t, sql, "usage_logs")
	require.Len(t, a.args, 3)
}

// The raw path mirrors the day filter: the OR of the per-day window bounds, or
// FALSE when every day falls outside the window.
func TestBusinessPivotSlicerCondsDayRanges(t *testing.T) {
	w := slicerWindow(t)
	a := newSQLArgs(w.Start, w.effectiveEnd())
	conds := businessPivotSlicerConds(nil, a, businessPivotSlicers{Days: []string{"2026-03-01", "2026-02-01", "2026-03-02"}}, false, w, businessPivotDeptPick{})
	require.Len(t, conds, 1)
	// 2026-03-01 and 2026-03-02 are in the window, 2026-02-01 is before it: two
	// spans survive, OR'd.
	require.Equal(t, 2, strings.Count(conds[0], "ul.created_at >="))
	require.Contains(t, conds[0], " OR ")

	outside := businessPivotSlicerConds(nil, newSQLArgs(w.Start, w.effectiveEnd()),
		businessPivotSlicers{Days: []string{"2025-01-01"}}, false, w, businessPivotDeptPick{})
	require.Equal(t, []string{"FALSE"}, outside, "a day outside the window matches nothing")
}

// A task slicer needs the task join even when task_category is not a dimension.
func TestBusinessPivotJoinAddsTaskJoinForSlicer(t *testing.T) {
	plain := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}}
	require.Empty(t, businessPivotJoin(plain))

	sliced := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, businessPivotSlicers: businessPivotSlicers{TaskCategories: []string{"software"}}}
	require.Equal(t, businessPivotTaskJoin, businessPivotJoin(sliced))
}

// The organisation and identity pickers accept a positive id plus their own
// words ("self"/"fallback" for dept, "none" for api_key), and nothing else.
func TestBusinessPivotOrgSlicersNormalize(t *testing.T) {
	q := BusinessPivotQuery{
		Dims:      []string{BusinessPivotDimModel},
		DeptIDs:   []string{" self ", "2", "2", "FALLBACK", "3"},
		UserIDs:   []string{" 7 ", "7", "8"},
		APIKeyIDs: []string{"none", "12", "none"},
	}
	require.NoError(t, q.normalize())
	require.Equal(t, []string{"self", "2", "fallback", "3"}, q.DeptIDs)
	require.Equal(t, []string{"7", "8"}, q.UserIDs)
	require.Equal(t, []string{"none", "12"}, q.APIKeyIDs, "0 is not a key id; 'none' is the no-key bucket")

	for _, tc := range []struct {
		name string
		q    BusinessPivotQuery
	}{
		{"dept not an id", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, DeptIDs: []string{"aic"}}},
		{"dept zero", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, DeptIDs: []string{"0"}}},
		{"dept negative", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, DeptIDs: []string{"-3"}}},
		{"user self", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, UserIDs: []string{"self"}}},
		{"user fallback", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, UserIDs: []string{"fallback"}}},
		{"key fallback", BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, APIKeyIDs: []string{"fallback"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.q
			require.ErrorIs(t, q.normalize(), ErrInvalidBusinessQuery)
		})
	}

	capped := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}}
	for i := 0; i <= MaxBusinessPivotSlicers; i++ {
		capped.UserIDs = append(capped.UserIDs, strconv.Itoa(i+1))
	}
	require.ErrorIs(t, capped.normalize(), ErrInvalidBusinessQuery)
}

// Each identity picker is one array predicate: the department resolved to the
// current members by the caller, the account and the key as themselves, and
// "none" as the 0 bucket.
func TestBusinessPivotSlicerCondsIdentityPicks(t *testing.T) {
	a := &sqlArgs{}
	conds := businessPivotSlicerConds(nil, a, businessPivotSlicers{
		DeptIDs:   []string{"self", "2"},
		UserIDs:   []string{"7"},
		APIKeyIDs: []string{"none", "12"},
	}, false, slicerWindow(t), businessPivotDeptPick{ids: []int64{31, 32}})
	sql := strings.Join(conds, " AND ")
	require.Contains(t, sql, `ul.user_id = ANY($1::bigint[])`, "the department pick resolves to accounts")
	require.Contains(t, sql, `ul.user_id = ANY($2::bigint[])`, "the account pick is the id itself")
	require.Contains(t, sql, `COALESCE(ul.api_key_id, 0) = ANY($3::bigint[])`)
	require.NotContains(t, sql, "usage_logs")

	keys, ok := a.args[2].(driver.Valuer)
	require.True(t, ok)
	keyValues, err := keys.Value()
	require.NoError(t, err)
	require.Equal(t, "{0,12}", keyValues, "'none' is the 0 the key dimension reads")
	require.Equal(t, []int64{0, 12}, businessPivotPickedKeyIDs([]string{"none", "12"}))

	// An empty resolved department set matches nothing, like any empty pick.
	empty := businessPivotSlicerConds(nil, &sqlArgs{}, businessPivotSlicers{DeptIDs: []string{"999"}}, false, slicerWindow(t), businessPivotDeptPick{})
	require.Equal(t, []string{"FALSE"}, empty)

	// Every account unlisted: "fallback" narrows nothing.
	loose := businessPivotSlicerConds(nil, &sqlArgs{}, businessPivotSlicers{DeptIDs: []string{"fallback"}}, false, slicerWindow(t),
		businessPivotDeptPick{fallback: true})
	require.Empty(t, loose)

	// Some listed: "fallback" is their complement.
	mixed := businessPivotSlicerConds(nil, &sqlArgs{}, businessPivotSlicers{DeptIDs: []string{"fallback"}}, false, slicerWindow(t),
		businessPivotDeptPick{fallback: true, listed: []int64{31}})
	require.Len(t, mixed, 1)
	require.Contains(t, mixed[0], "NOT (ul.user_id = ANY(")
}

// A dept slicer reads the team tree even when dept is not a dimension, so the
// pick resolves to the current members (SCD Type 1).
func TestBusinessPivotNeedsTeamsForDeptSlicer(t *testing.T) {
	plain := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}}
	require.False(t, businessPivotNeedsTeams(plain))

	sliced := BusinessPivotQuery{Dims: []string{BusinessPivotDimModel}, businessPivotSlicers: businessPivotSlicers{DeptIDs: []string{"self"}}}
	require.True(t, businessPivotNeedsTeams(sliced))
	require.True(t, sliced.narrowsIdentity())
	require.False(t, plain.narrowsIdentity())
}

// The export carries the same slice, validated the same way.
func TestBusinessPivotExportSlicers(t *testing.T) {
	q := BusinessPivotExportQuery{Models: []string{"m-b"}, Days: []string{"2026-03-01"}}
	require.NoError(t, q.Normalize())
	require.Equal(t, []string{"m-b"}, q.Models)
	require.Len(t, q.Dims, len(businessExportDefaultDims), "no slicer means no dims")

	bad := BusinessPivotExportQuery{TaskCategories: []string{"nope"}}
	require.ErrorIs(t, bad.Normalize(), ErrInvalidBusinessQuery)
}

// The manifest states the slice, so the file carries its own 筛选口径.
func TestBusinessExportManifestStatesSlicers(t *testing.T) {
	w := slicerWindow(t)
	q := BusinessPivotExportQuery{}
	require.NoError(t, q.Normalize())
	manifest := businessExportManifest("platform", w, q, "x.csv", BusinessPivotExportStats{}, false)
	require.NotContains(t, manifest, "- slicers:")

	q.Models, q.TaskCategories, q.Days = []string{"m-a", "m-b"}, []string{"software"}, []string{"2026-03-01"}
	require.NoError(t, q.Normalize())
	manifest = businessExportManifest("platform", w, q, "x.csv", BusinessPivotExportStats{}, false)
	require.Contains(t, manifest, "- slicers: models=`m-a,m-b`; task_categories=`software`; days=`2026-03-01`")
}
