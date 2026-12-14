//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// TaskStats splits the window's usage rows by the label of their
// gatex_response_ids row: unlabelled rows are counted apart, unknown shares
// count the labelled rows only, tasks and their models go by cost.
func TestTaskStats(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	// newDashEnv's rows dash-1..dash-8 are in the window (dash-9 is not):
	// dash-1, dash-2 m-a and dash-3..5 m-b of u1 at 0.5, dash-6 m-b of u2 at 10,
	// dash-7, dash-8 m-c of u3 at 0.1.
	// Their request ids, in insertion order, named dash-1.. here.
	ids := map[string]string{}
	rs, err := e.db.Query(`SELECT request_id FROM usage_logs ORDER BY id`)
	require.NoError(t, err)
	for n := 1; rs.Next(); n++ {
		var id string
		require.NoError(t, rs.Scan(&id))
		ids[fmt.Sprintf("dash-%d", n)] = id
	}
	require.NoError(t, rs.Err())
	require.NoError(t, rs.Close())
	require.Len(t, ids, 9)
	label := func(name, macro, tag string) {
		_, err := e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro, task_tag, task_source, task_version)
VALUES ($1, 1, 200, NOW(), $2, $3, 'rule', 1)`, ids[name], macro, tag)
		require.NoError(t, err)
	}
	label("dash-1", "software", "software:debugging")
	label("dash-2", "software", "software:unknown")
	label("dash-3", "software", "software:debugging")
	label("dash-6", "unknown", "unknown:unknown")
	label("dash-7", "writing", "writing:translation")
	label("dash-9", "writing", "writing:drafting") // out of the window
	// A response row without a label (written before tagging) is unlabelled.
	_, err = e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at) VALUES ($1, 1, 200, NOW())`, ids["dash-4"])
	require.NoError(t, err)

	got, err := e.svc.TaskStats(ctx, dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 8, got.Total.Requests)
	require.EqualValues(t, 5, got.Labelled.Requests)
	require.EqualValues(t, 3, got.Unlabelled.Requests)
	require.EqualValues(t, 1, got.Unknown.MacroUnknown.Requests)
	require.InDelta(t, 10, got.Unknown.MacroUnknown.ActualCost, 1e-9)
	require.EqualValues(t, 2, got.Unknown.SubUnknown.Requests)
	require.InDelta(t, 10.5, got.Unknown.SubUnknown.ActualCost, 1e-9)

	tags := []string{}
	for _, tg := range got.Tags {
		tags = append(tags, tg.Tag)
	}
	require.Equal(t, []string{"unknown:unknown", "software:debugging", "software:unknown", "writing:translation"}, tags, "by cost")
	dbg := got.Tags[1]
	require.EqualValues(t, 2, dbg.Requests)
	require.Len(t, dbg.Models, 2)
	require.Equal(t, "m-a", dbg.Models[0].Model, "same cost and requests: by name")

	macros := []string{}
	for _, m := range got.Macros {
		macros = append(macros, m.Macro)
	}
	require.Equal(t, []string{"unknown", "software", "writing"}, macros)

	// The dashboard filter applies: u3's rows only.
	u3, err := e.svc.TaskStats(ctx, dashStart, dashEnd, usage.DashboardFilter{UserID: e.u3})
	require.NoError(t, err)
	require.EqualValues(t, 2, u3.Total.Requests)
	require.EqualValues(t, 1, u3.Labelled.Requests)
	require.Len(t, u3.Tags, 1)
	require.Equal(t, "writing:translation", u3.Tags[0].Tag)
	require.Equal(t, "m-c", u3.Tags[0].Models[0].Model)

	_, err = e.svc.TaskStats(ctx, dashEnd, dashStart, usage.DashboardFilter{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}
