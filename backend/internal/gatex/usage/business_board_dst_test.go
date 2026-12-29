//go:build integration

// The business board's time zone buckets (DST).
package usage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// A zone that switches offset (DST) still buckets by natural local days: two
// rows at the same UTC hour land on consecutive local dates, one on each side of
// the transition, and no single offset can place both.
func TestBusinessActivityAcrossDST(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	root := e.team(0, "")
	ann := e.person(root.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann")
	// 2026-03-08 02:00 local: EST (-05) before, EDT (-04) after.
	before := time.Date(2026, 3, 8, 3, 30, 0, 0, time.UTC) // 2026-03-07 22:30 EST
	after := time.Date(2026, 3, 9, 3, 30, 0, 0, time.UTC)  // 2026-03-08 23:30 EDT
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{10, 0, 0, 0}, 1, 100, before)
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{20, 0, 0, 0}, 1, 100, after)

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, time.Date(2026, 4, 1, 0, 0, 0, 0, loc))

	act, err := e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	byDate := map[string]usage.BusinessDaily{}
	for _, d := range act.Daily {
		byDate[d.Date] = d
	}
	require.EqualValues(t, 10, byDate["2026-03-07"].TotalTokens)
	require.EqualValues(t, 20, byDate["2026-03-08"].TotalTokens)
	require.EqualValues(t, 0, byDate["2026-03-09"].TotalTokens)
}
