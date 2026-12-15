//go:build unit

package usage

import (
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
	require.Equal(t, PivotQuery{Dim: PivotDimModel, SortBy: "total_tokens", SortOrder: "desc", Page: 1, PageSize: DefaultPivotPageSize}, q)
	require.NoError(t, q.Normalize())
	q = PivotQuery{Dim: PivotDimKey, SortBy: "cost", SortOrder: "asc"}
	order, err := q.normalize()
	require.NoError(t, err)
	require.Equal(t, "cost ASC, total_tokens DESC, requests DESC, kid ASC, kname ASC", order)
}
