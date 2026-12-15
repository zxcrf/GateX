//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/tasktag"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// requestIDs names the request ids of newDashEnv's rows dash-1..dash-9.
func requestIDs(t *testing.T, e *dashEnv) map[string]string {
	t.Helper()
	ids := map[string]string{}
	rs, err := e.db.Query(`SELECT request_id FROM usage_logs ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rs.Close() }()
	for n := 1; rs.Next(); n++ {
		var id string
		require.NoError(t, rs.Scan(&id))
		ids[fmt.Sprintf("dash-%d", n)] = id
	}
	require.NoError(t, rs.Err())
	require.Len(t, ids, 9)
	return ids
}

// The application of a call is composed when read (key name, declared title,
// referer host, User-Agent client, 未声明); the rules split each one, and its
// samples estimate it once there are enough of them.
func TestTaskApps(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	ids := requestIDs(t, e)
	resp := func(name, tag, title, referer string, at time.Time) {
		_, err := e.db.Exec(`INSERT INTO gatex_response_ids (request_id, api_key_id, status_code, created_at, task_macro, task_tag, task_source, task_version,
  app_title, app_referer) VALUES ($1, 1, 200, $2, split_part($3, ':', 1), $3, 'rule', 2, NULLIF($4, ''), NULLIF($5, ''))`, ids[name], at, tag, title, referer)
		require.NoError(t, err)
	}
	sample := func(name, tag string) {
		_, err := e.db.Exec(`INSERT INTO gatex_task_samples (request_id, api_key_id, llm_tag, llm_conf, created_at) VALUES ($1, 1, $2, 0.9, NOW())`, ids[name], tag)
		require.NoError(t, err)
	}
	_, err := e.db.Exec(`INSERT INTO gatex_api_key_apps (api_key_id, app_name) VALUES ($1, '工单系统')`, e.k1)
	require.NoError(t, err)
	_, err = e.db.Exec(`UPDATE usage_logs SET user_agent = 'claude-cli/2.1.0 (external, cli)' WHERE request_id = $1`, ids["dash-8"])
	require.NoError(t, err)

	live := h1.Add(30 * time.Second)
	// k1 (dash-1..5): the key's name wins over a declared title.
	resp("dash-1", "software:debugging", "ignored", "", live)
	resp("dash-2", "software:debugging", "", "", live.Add(time.Hour))
	resp("dash-3", "software:debugging", "", "", live.Add(time.Hour))
	resp("dash-4", "writing:translation", "", "", live.Add(time.Hour))
	resp("dash-5", "writing:translation", "", "", live.Add(time.Hour))
	resp("dash-6", "unknown:unknown", "标题A", "https://ignored.example.com", live.Add(time.Hour))
	resp("dash-7", "writing:translation", "", "https://x.example.com", live.Add(time.Hour))
	resp("dash-8", "software:debugging", "", "", live.Add(time.Hour))
	resp("dash-9", "writing:drafting", "", "", live.Add(time.Hour)) // out of the window
	sample("dash-1", "writing:translation")
	sample("dash-2", "writing:translation")
	sample("dash-3", "software:debugging")
	sample("dash-6", "writing:summarization")
	sample("dash-9", "writing:drafting") // out of the window

	got, err := e.svc.TaskApps(ctx, dashStart, dashEnd, usage.DashboardFilter{}, 3)
	require.NoError(t, err)
	require.Equal(t, 3, got.MinSamples)
	require.EqualValues(t, 8, got.Total.Requests)
	require.EqualValues(t, 4, got.Samples)
	byName := map[string]usage.TaskApp{}
	for _, a := range got.Apps {
		byName[a.Name] = a
	}
	claude, ok := tasktag.LookupClient("claude-cli/2.1.0 (external, cli)")
	require.True(t, ok)
	require.Len(t, got.Apps, 4)
	require.Equal(t, "标题A", got.Apps[0].Name, "by cost")

	k1 := byName["工单系统"]
	require.Equal(t, usage.TaskAppSourceKey, k1.Source)
	require.EqualValues(t, 5, k1.Requests)
	require.InDelta(t, 2.5, k1.ActualCost, 1e-9)
	require.Len(t, k1.Rules, 2)
	require.Equal(t, "software:debugging", k1.Rules[0].Tag)
	require.EqualValues(t, 3, k1.Rules[0].Requests)
	require.EqualValues(t, 3, k1.Samples)
	require.False(t, k1.Insufficient)
	require.Len(t, k1.Estimate, 2)
	require.Equal(t, "writing:translation", k1.Estimate[0].Tag)
	require.EqualValues(t, 2, k1.Estimate[0].Samples)
	require.InDelta(t, 2.0/3, k1.Estimate[0].Share, 1e-9)
	require.InDelta(t, 2.5*2/3, k1.Estimate[0].ActualCost, 1e-9)
	require.EqualValues(t, 3, k1.Estimate[0].Requests, "2/3 of 5, rounded")

	title := byName["标题A"]
	require.Equal(t, usage.TaskAppSourceTitle, title.Source)
	require.EqualValues(t, 1, title.Samples)
	require.True(t, title.Insufficient, "样本不足")
	require.Empty(t, title.Estimate)

	require.Equal(t, usage.TaskAppSourceReferer, byName["x.example.com"].Source)
	require.Equal(t, usage.TaskAppSourceClient, byName[claude.Name].Source)

	// The filter applies: u3's calls only (dash-7, dash-8).
	u3, err := e.svc.TaskApps(ctx, dashStart, dashEnd, usage.DashboardFilter{UserID: e.u3}, 3)
	require.NoError(t, err)
	require.Len(t, u3.Apps, 2)
	require.Zero(t, u3.Samples)

	// Without a key name, title, referer or known client: 未声明.
	name, src := usage.TaskAppName("", "", "", "")
	require.Equal(t, usage.TaskAppUndeclared, name)
	require.Equal(t, usage.TaskAppSourceNone, src)

	// The task card: tagging went live with the first labelled row; the
	// labelled share counts the rows from then on.
	stats, err := e.svc.TaskStats(ctx, dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	require.NotNil(t, stats.TaggingSince)
	require.True(t, stats.TaggingSince.Equal(live), "%v", stats.TaggingSince)
	// dash-6 (h2) and dash-8 (h1 + 1 min) are after h1 + 30 s.
	require.EqualValues(t, 2, stats.SinceTagging.Requests)
	require.EqualValues(t, 8, stats.Total.Requests)
}

// No labelled call: no start, nothing after it.
func TestTaskStatsBeforeTagging(t *testing.T) {
	e := newDashEnv(t)
	got, err := e.svc.TaskStats(context.Background(), dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Nil(t, got.TaggingSince)
	require.Zero(t, got.SinceTagging.Requests)
}
