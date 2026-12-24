//go:build unit

package usage

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPeriodWindow(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	at := func(s string, loc *time.Location) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		require.NoError(t, err)
		return v
	}
	// Wednesday 2026-12-16 00:30 in Shanghai is still Tuesday in UTC.
	anchor := at("2026-12-16 00:30", sh)

	w, err := PeriodWindow(PivotPeriodDay, anchor, sh)
	require.NoError(t, err)
	require.Equal(t, at("2026-12-16 00:00", sh), w.Start)
	require.Equal(t, at("2026-12-17 00:00", sh), w.End)
	require.Equal(t, at("2026-12-15 00:00", sh), w.PrevStart)
	require.Equal(t, w.Start, w.PrevEnd)

	w, err = PeriodWindow(PivotPeriodDay, anchor, time.UTC)
	require.NoError(t, err)
	require.Equal(t, at("2026-12-15 00:00", time.UTC), w.Start)

	// Weeks start on Monday; a Sunday belongs to the week before it.
	w, err = PeriodWindow(PivotPeriodWeek, anchor, sh)
	require.NoError(t, err)
	require.Equal(t, at("2026-12-14 00:00", sh), w.Start)
	require.Equal(t, at("2026-12-21 00:00", sh), w.End)
	require.Equal(t, at("2026-12-07 00:00", sh), w.PrevStart)
	w, err = PeriodWindow(PivotPeriodWeek, at("2026-12-20 23:59", sh), sh)
	require.NoError(t, err)
	require.Equal(t, at("2026-12-14 00:00", sh), w.Start)

	// Months are calendar months, of their own length.
	w, err = PeriodWindow(PivotPeriodMonth, at("2026-03-31 12:00", sh), sh)
	require.NoError(t, err)
	require.Equal(t, at("2026-03-01 00:00", sh), w.Start)
	require.Equal(t, at("2026-04-01 00:00", sh), w.End)
	require.Equal(t, at("2026-02-01 00:00", sh), w.PrevStart)
	require.Equal(t, w.Start, w.PrevEnd)

	_, err = PeriodWindow("year", anchor, sh)
	require.ErrorIs(t, err, ErrInvalidPivot)

	// A custom window is compared with the stretch of its length before it.
	c, err := CustomWindow(at("2026-12-10 00:00", sh), at("2026-12-13 00:00", sh))
	require.NoError(t, err)
	require.Equal(t, PivotPeriodCustom, c.Period)
	require.Equal(t, at("2026-12-07 00:00", sh), c.PrevStart)
	require.Equal(t, c.Start, c.PrevEnd)
	_, err = CustomWindow(c.End, c.Start)
	require.ErrorIs(t, err, ErrInvalidRange)
}

func TestPivotQueryNormalize(t *testing.T) {
	q := PivotQuery{}
	require.NoError(t, q.Normalize())
	require.Equal(t, PivotQuery{Dim: PivotDimModel, Presence: PivotPresenceActive, SortBy: "total_tokens", SortOrder: "desc", Page: 1, PageSize: DefaultPivotPageSize}, q)
	require.NoError(t, q.Normalize())
	q = PivotQuery{Dim: PivotDimKey, SortBy: "cost", SortOrder: "asc"}
	require.NoError(t, q.normalize())
	require.Equal(t, "p.cur_cost ASC NULLS LAST,\n    p.cur_total_tokens DESC, p.cur_requests DESC, p.kid ASC, p.kname ASC", orderOf(q.SortBy, q.SortOrder, "p"))
}

func TestPivotQueryNormalizeRefusesBadFields(t *testing.T) {
	long := strings.Repeat("m", MaxPivotKeyword+1)
	for name, q := range map[string]PivotQuery{
		"dim":         {Dim: "year"},
		"sort":        {SortBy: "rank"},
		"order":       {SortOrder: "up"},
		"page":        {Page: -1},
		"page size":   {PageSize: MaxRankPageSize + 1},
		"presence":    {Presence: "gone"},
		"long q":      {Q: long},
		"nul q":       {Q: "a\x00b"},
		"long app":    {Filter: PivotFilter{App: strings.Repeat("a", MaxPivotAppNameLen+1)}},
		"team+none":   {Filter: PivotFilter{TeamID: 1, Unassigned: true}},
		"group+none":  {Filter: PivotFilter{GroupID: 1, NoGroup: true}},
		"app+unnamed": {Filter: PivotFilter{App: "x", AppUnnamed: true}},
	} {
		require.ErrorIs(t, q.Normalize(), ErrInvalidPivot, name)
	}
	// Every dimension the pivot groups by is accepted.
	for _, dim := range []string{PivotDimModel, PivotDimTeam, PivotDimApp, PivotDimUser, PivotDimKey, PivotDimGroup} {
		require.NoError(t, (&PivotQuery{Dim: dim}).Normalize(), dim)
	}
}

// Both windows are summed by one scan of the usage rows: a completed period is
// one contiguous range, a running one two narrow ranges with the gap between
// them left out. Either way the statement reads usage_logs once.
func TestPivotAggregatesBothWindowsInOneScan(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	start := time.Date(2026, 12, 15, 0, 0, 0, 0, sh)
	prevStart := start.AddDate(0, 0, -7)

	contiguous := BusinessWindow{Start: start, End: start.AddDate(0, 0, 7), PrevStart: prevStart, PrevEnd: start, Loc: sh}
	require.Equal(t, "ul.created_at >= $3 AND ul.created_at < $2", pivotRange(contiguous))

	gap := BusinessWindow{Start: start, EffectiveEnd: start.Add(time.Hour), PrevStart: prevStart, PrevEnd: start,
		PrevEffectiveEnd: start.Add(-6 * 24 * time.Hour), Loc: sh}
	require.Contains(t, pivotRange(gap), ") OR (", "a running window leaves the days between the halves out")

	for name, w := range map[string]BusinessWindow{"contiguous": contiguous, "gap": gap} {
		q := PivotQuery{Presence: PivotPresenceAll, SortBy: "delta_tokens"}
		require.NoError(t, q.Normalize())
		sql, _ := pivotSnapshotSQL(nil, q, w, 10)
		require.Equal(t, 1, strings.Count(sql, "FROM usage_logs"), "%s: one scan, not one per window", name)
		require.Equal(t, 1, strings.Count(sql, "GROUP BY 1, 2"), name)
	}
}

// The team scope is a member-id array resolved before the statement, so the
// member row is joined only when the answer reads a team out of it: a team
// pivot's users and keys never need the extra join.
func TestPlanPivotJoinsTheMemberRowOnlyForATeam(t *testing.T) {
	scope := func(param func(any) string) string { return `ul.user_id = ANY(` + param([]int64{1, 2}) + `::bigint[])` }
	from := func(q PivotQuery) string {
		a := &sqlArgs{args: []any{time.Now(), time.Now(), time.Now(), time.Now()}}
		return planPivot(scope, q, a).from
	}
	require.NotContains(t, from(PivotQuery{Dim: PivotDimUser}), "gatex_members", "the scope alone does not read a team")
	require.NotContains(t, from(PivotQuery{Dim: PivotDimKey}), "gatex_members")
	require.Contains(t, from(PivotQuery{Dim: PivotDimTeam}), "gatex_members")
	require.Contains(t, from(PivotQuery{Dim: PivotDimUser, Filter: PivotFilter{TeamID: 7}}), "gatex_members")
	require.Contains(t, from(PivotQuery{Dim: PivotDimUser, Filter: PivotFilter{Unassigned: true}}), "gatex_members")
	// The application join follows the same rule.
	require.NotContains(t, from(PivotQuery{Dim: PivotDimUser}), "gatex_api_key_apps")
	require.Contains(t, from(PivotQuery{Dim: PivotDimApp}), "gatex_api_key_apps")
	require.Contains(t, from(PivotQuery{Dim: PivotDimUser, Filter: PivotFilter{AppUnnamed: true}}), "gatex_api_key_apps")
}

// The keyword and the application name are bounded in characters, not bytes: a
// Chinese search term or application name is not a quarter of the ASCII one.
func TestPivotQueryBoundsAreCharacters(t *testing.T) {
	for name, q := range map[string]PivotQuery{
		"keyword at the bound":  {Q: strings.Repeat("用", MaxPivotKeyword)},
		"app name at the bound": {Filter: PivotFilter{App: strings.Repeat("应", MaxPivotAppNameLen)}},
	} {
		require.NoError(t, q.Normalize(), name)
	}
	for name, q := range map[string]PivotQuery{
		"keyword past the bound":  {Q: strings.Repeat("用", MaxPivotKeyword+1)},
		"app name past the bound": {Filter: PivotFilter{App: strings.Repeat("应", MaxPivotAppNameLen+1)}},
	} {
		require.ErrorIs(t, q.Normalize(), ErrInvalidPivot, name)
	}
}
