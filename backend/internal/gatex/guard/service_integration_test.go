//go:build integration

package guard_test

// Service-level integration tests: the window rules live in the service, above
// the store, so they need a real database to be observed end to end.

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
)

// TestServiceGroupedViewUsesTheSevenDayWindow: the grouped view folds every row
// of its window, so it is capped at MaxEventGroupRangeDays — and its default
// window is that cap, not the detail list's 93 days.
func TestServiceGroupedViewUsesTheSevenDayWindow(t *testing.T) {
	ctx := context.Background()
	st, _ := newGuardStore(t)
	svc := guard.NewService(st, nil, nil)

	now := time.Now().UTC().Truncate(time.Second)
	hit := func(requestID, key string, at time.Time) guard.AuditEvent {
		ev := gatewayEvent(requestID)
		ev.FinalAction = guard.ActionMask
		ev.DataLevel = 3
		ev.HitCount = 1
		ev.DedupKey = key
		ev.CreatedAt = at
		return ev
	}
	require.NoError(t, st.BatchInsertEvents(ctx, []guard.AuditEvent{
		hit("req-recent", "key-recent", now.Add(-time.Hour)),
		hit("req-old", "key-old", now.Add(-8*24*time.Hour)),
	}))

	// The default window is the grouped cap: the row from eight days ago is out.
	groups, total, err := svc.ListEventGroups(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Len(t, groups, 1)
	require.Equal(t, "key-recent", groups[0].DedupKey)

	// The detail list keeps the longer window, so the same row is there.
	rows, rowsTotal, err := svc.ListEvents(ctx, guard.EventFilter{}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 2, rowsTotal)
	require.Len(t, rows, 2)

	// A range longer than the grouped cap is refused before the query runs.
	from, to := now.Add(-8*24*time.Hour), now
	_, _, err = svc.ListEventGroups(ctx, guard.EventFilter{From: &from, To: &to}, guard.Page{Limit: 10})
	require.ErrorIs(t, err, guard.ErrInvalidInput)
	require.Contains(t, err.Error(), "7 days")

	// The same range is fine for the detail list.
	_, detailTotal, err := svc.ListEvents(ctx, guard.EventFilter{From: &from, To: &to}, guard.Page{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, 2, detailTotal)
}
