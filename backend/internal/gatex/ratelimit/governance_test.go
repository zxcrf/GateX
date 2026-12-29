//go:build unit

package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPolicyOfKeyAndActiveRulesAndBoundIDs(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// Monday 10:00 in CST
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, loc)
	pol := &Policy{
		ID:    10,
		Name:  "高峰限速",
		Rules: Rules{Request: []Rule{{Limit: 300, WindowSeconds: 60}}},
		Schedules: []Schedule{
			{
				Name:  "工作日高峰",
				Days:  []int{1, 2, 3, 4, 5},
				Start: 9 * 60,
				End:   12 * 60,
				Rules: Rules{Request: []Rule{{Limit: 100, WindowSeconds: 60}}},
			},
		},
		loc: loc,
	}
	svc := New(nil, nil, Options{Now: func() time.Time { return now }, Location: loc})
	snap := emptySnapshot()
	snap.policies[10] = pol
	snap.members[1001] = 10
	snap.keys[2001] = 10
	svc.snap.Store(snap)

	var nilSvc *Service
	require.Equal(t, SourceNone, nilSvc.PolicyOfKey(2001).Source)
	require.Nil(t, nilSvc.BoundKeyIDs())
	require.Nil(t, nilSvc.BoundMemberNativeIDs())

	e := svc.PolicyOfKey(2001)
	require.NotNil(t, e.Policy)
	require.Equal(t, SourceBinding, e.Source)
	require.Equal(t, int64(10), e.Policy.ID)
	require.Equal(t, SourceNone, svc.PolicyOfKey(9999).Source)

	rules, active, schedName := svc.ActiveRulesOf(e)
	require.Equal(t, 0, active)
	require.Equal(t, "工作日高峰", schedName)
	require.Equal(t, int64(100), rules.Request[0].Limit)

	require.ElementsMatch(t, []int64{2001}, svc.BoundKeyIDs())
	require.ElementsMatch(t, []int64{1001}, svc.BoundMemberNativeIDs())

	// Nil Redis in counter.usage must return error cleanly (no panic).
	req, tok, err := svc.ctr.usage(context.Background(), subject{kind: subjectKey, id: 2001, rules: rules})
	require.Error(t, err)
	require.Len(t, req, 1)
	require.Empty(t, tok)
}
