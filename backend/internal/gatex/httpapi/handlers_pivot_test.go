//go:build unit

package httpapi

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// A slice too wide to hold is read once and answered per shaping: the marker it
// leaves in the slice cache keeps a repeat request from scanning the window
// again just to find out it is still too wide.
func TestPivotReadCachesTheWideSliceMarker(t *testing.T) {
	a := &API{}
	ctx := context.Background()
	reads := 0
	wide := func(context.Context) (*usage.PivotSnapshot, bool, error) {
		reads++
		return &usage.PivotSnapshot{}, true, nil
	}
	for i := 1; i <= 3; i++ {
		snap, _, err := a.pivotRead(ctx, "pivot:k", "shape", wide)
		require.NoError(t, err)
		require.NotNil(t, snap)
	}
	require.Equal(t, 1, reads, "the wide slice is read once, not once per request")

	// Another shaping of the same wide slice is a page of its own: it reads the
	// store again rather than being handed the first shaping's page.
	_, _, err := a.pivotRead(ctx, "pivot:k", "shape2", wide)
	require.NoError(t, err)
	require.Equal(t, 2, reads)
	_, _, err = a.pivotRead(ctx, "pivot:k", "shape2", wide)
	require.NoError(t, err)
	require.Equal(t, 2, reads, "and it is cached from then on")

	// A slice small enough to hold answers every shaping from one read.
	narrow := 0
	small := func(context.Context) (*usage.PivotSnapshot, bool, error) {
		narrow++
		return &usage.PivotSnapshot{}, false, nil
	}
	for _, shape := range []string{"a", "b", "c"} {
		_, _, err := a.pivotRead(ctx, "pivot:small", shape, small)
		require.NoError(t, err)
	}
	require.Equal(t, 1, narrow)

	// Renaming a key's application clears the whole prefix, marker included.
	a.dash.invalidatePrefix(pivotCachePrefix)
	_, _, err = a.pivotRead(ctx, "pivot:k", "shape", wide)
	require.NoError(t, err)
	require.Equal(t, 3, reads)
}
