//go:build integration

package usage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TaskBreakdown splits one task's calls by model, by caller (named by the
// member row) and by the caller's current team, rolled up the tree on request.
func TestTaskBreakdown(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	pay := e.team(alpha.ID, "pay")
	beta := e.team(root.ID, "beta")
	p1 := e.person(pay.ID, "p1@x.co", "Pay One")
	p2 := e.person(alpha.ID, "p2@x.co", "Alpha Two")
	p3 := e.person(beta.ID, "p3@x.co", "Beta Three")
	stray := e.native(ctx, "stray@x.co") // no member row

	keyOf := map[int64]int64{}
	n := 0
	call := func(user int64, model, tag string, cost float64) {
		n++
		if keyOf[user] == 0 {
			keyOf[user] = e.key(user, "k")
		}
		id := "tb-" + string(rune('a'+n))
		_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, created_at)
VALUES ($1, $7, $2, $3, $4, 10, 10, 0, 0, 0, 0, $5, $5, 1, 0, 0, false, $6)`, user, e.acct, id, model, cost, h1, keyOf[user])
		require.NoError(t, err)
		if tag == "" {
			return
		}
		_, err = e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro, task_tag, task_source, task_version)
VALUES ($1, 1, 200, NOW(), split_part($2, ':', 1), $2, 'rule', 1)`, id, tag)
		require.NoError(t, err)
	}
	const dbg = "software:debugging"
	call(p1.NativeUserID, "m-a", dbg, 4)
	call(p1.NativeUserID, "m-b", dbg, 1)
	call(p2.NativeUserID, "m-a", dbg, 2)
	call(p3.NativeUserID, "m-b", dbg, 3)
	call(stray, "m-c", dbg, 0.5)
	call(p1.NativeUserID, "m-a", "writing:translation", 100) // another task
	call(p2.NativeUserID, "m-a", "", 100)                    // unlabelled

	split := func(by string, level int) *usage.TaskBreakdownResult {
		got, err := e.svc.TaskBreakdown(ctx, dashStart, dashEnd, usage.DashboardFilter{}, usage.TaskBreakdownQuery{Tag: dbg, By: by, Level: level})
		require.NoError(t, err)
		require.EqualValues(t, 5, got.Total.Requests)
		require.InDelta(t, 10.5, got.Total.ActualCost, 1e-9)
		return got
	}
	keys := func(r *usage.TaskBreakdownResult) (ks, names []string, costs []float64) {
		for _, g := range r.Groups {
			ks, names, costs = append(ks, g.Key), append(names, g.Name), append(costs, g.ActualCost)
		}
		return
	}

	_, names, costs := keys(split(usage.TaskByModel, 0))
	require.Equal(t, []string{"m-a", "m-b", "m-c"}, names)
	require.Equal(t, []float64{6, 4, 0.5}, costs)

	users := split(usage.TaskByUser, 0)
	_, names, costs = keys(users)
	require.Equal(t, []string{"Pay One", "Beta Three", "Alpha Two", ""}, names, "a caller without member row has no person")
	require.Equal(t, []float64{5, 3, 2, 0.5}, costs)
	require.Equal(t, "p1@x.co", users.Groups[0].Detail)
	require.Equal(t, "pay", users.Groups[0].Team)
	require.Equal(t, "stray@x.co", users.Groups[3].Detail, "the upstream e-mail stands in")

	ks, names, costs := keys(split(usage.TaskByTeam, 0))
	require.Equal(t, []string{"pay", "beta", "alpha", ""}, names)
	require.Equal(t, []float64{5, 3, 2, 0.5}, costs)
	require.Equal(t, "0", ks[3], "no team")

	// Level 1: pay rolls up into alpha.
	_, names, costs = keys(split(usage.TaskByTeam, 1))
	require.Equal(t, []string{"alpha", "beta", ""}, names)
	require.Equal(t, []float64{7, 3, 0.5}, costs)

	// The dashboard filter applies.
	got, err := e.svc.TaskBreakdown(ctx, dashStart, dashEnd, usage.DashboardFilter{Model: "m-b"}, usage.TaskBreakdownQuery{Tag: dbg, By: usage.TaskByUser})
	require.NoError(t, err)
	require.EqualValues(t, 2, got.Total.Requests)

	_, err = e.svc.TaskBreakdown(ctx, dashStart, dashEnd, usage.DashboardFilter{}, usage.TaskBreakdownQuery{Tag: dbg, By: "nope"})
	require.Error(t, err)
	_, err = e.svc.TaskBreakdown(ctx, dashEnd, dashStart, usage.DashboardFilter{}, usage.TaskBreakdownQuery{Tag: dbg, By: usage.TaskByModel})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}
