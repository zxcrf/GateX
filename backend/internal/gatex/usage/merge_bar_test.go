//go:build unit

package usage

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMergeBar(t *testing.T) {
	i64 := func(v int64) *int64 { return &v }
	f64 := func(v float64) *float64 { return &v }

	// A day by the minute in 360 cells: four minutes each, every request kept.
	day := make([]BarBucket, 1440)
	var requests int64
	for i := range day {
		day[i] = BarBucket{Start: fmt.Sprintf("m%04d", i), Requests: int64(i % 3), Errors: i64(0)}
		requests += day[i].Requests
		if i%4 == 0 {
			day[i].TTFTMs, day[i].TTFTSamples = f64(100), 1
		}
	}
	cells := MergeBar(day, 360)
	require.Len(t, cells, 360)
	require.Equal(t, "m0000", cells[0].Start)
	require.Equal(t, "m0003", cells[0].End)
	require.Equal(t, "m1436", cells[359].Start)
	require.Equal(t, "m1439", cells[359].End)
	var got int64
	for _, c := range cells {
		got += c.Requests
	}
	require.Equal(t, requests, got)

	// The first token is the mean of the samples (1 of 400, 3 of 800: 700), not of the buckets or the requests;
	// errors are summed where known, nil only where none is.
	mixed := MergeBar([]BarBucket{
		{Start: "a", Requests: 9, Errors: nil, TTFTMs: f64(400), TTFTSamples: 1},
		{Start: "b", Requests: 3, Errors: i64(2), TTFTMs: f64(800), TTFTSamples: 3},
		{Start: "c", Requests: 0, Errors: nil},
	}, 1)
	require.Len(t, mixed, 1)
	require.Equal(t, BarBucket{Start: "a", End: "c", Requests: 12, Errors: i64(2), TTFTMs: f64(700), TTFTSamples: 4}, mixed[0])
	none := MergeBar([]BarBucket{{Start: "a", Requests: 1}, {Start: "b", Requests: 1}}, 1)
	require.Nil(t, none[0].Errors)
	require.Nil(t, none[0].TTFTMs)

	// Merging merged cells keeps the last key; a cell of one bucket has no End; few buckets, or no max, stay as they are.
	again := MergeBar(cells, 180)
	require.Equal(t, "m0007", again[0].End)
	odd := MergeBar([]BarBucket{{Start: "a"}, {Start: "b"}, {Start: "c"}}, 2)
	require.Equal(t, []string{"a", "c"}, []string{odd[0].Start, odd[1].Start})
	require.Equal(t, []string{"b", ""}, []string{odd[0].End, odd[1].End})
	require.Len(t, MergeBar(day[:360], 360), 360)
	require.Len(t, MergeBar(day, 0), 1440)
}
