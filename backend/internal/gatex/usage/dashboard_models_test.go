//go:build integration

package usage_test

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

// Row for row the same as upstream's models endpoint over a whole-day window,
// for data where the requested model equals the model column (upstream has no
// "raw model column" source; it differs only where they differ, tested below).
func TestModelStatsMatchUpstream(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	upstream := repository.NewUsageLogRepository(dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, e.db.DB))), e.db.DB)

	for name, f := range map[string]usage.DashboardFilter{
		"all":     {},
		"user":    {UserID: e.u1},
		"api key": {APIKeyID: e.k1},
		"group":   {GroupID: e.g},
	} {
		up, err := upstream.GetModelStatsWithFilters(ctx, dashStart, dashEnd, f.UserID, f.APIKeyID, 0, f.GroupID, nil, nil, nil)
		require.NoError(t, err)
		mine, err := e.svc.ModelStats(ctx, dashStart, dashEnd, f)
		require.NoError(t, err)
		require.NotEmpty(t, up, name)
		require.Len(t, mine, len(up), name)
		for i, u := range up {
			m := mine[i]
			require.Equal(t, u.Model, m.Model, "%s row %d: same model, same order", name, i)
			require.Equal(t, []int64{u.Requests, u.InputTokens, u.OutputTokens, u.CacheCreationTokens, u.CacheReadTokens, u.TotalTokens},
				[]int64{m.Requests, m.InputTokens, m.OutputTokens, m.CacheCreationTokens, m.CacheReadTokens, m.TotalTokens}, "%s %s", name, u.Model)
			require.InDelta(t, u.Cost, m.Cost, 1e-9, name)
			require.InDelta(t, u.ActualCost, m.ActualCost, 1e-9, name)
			require.InDelta(t, u.AccountCost, m.AccountCost, 1e-9, name)
		}
	}

	// A mapped row (requested name differs from the model column) is grouped
	// under the raw model column, unlike upstream's requested-model default.
	e.lput(lrow{user: e.u1, key: e.k1, model: "claude-x-2025", requested: "claude-x", stream: true, in: 3, out: 18, cost: 0.2, duration: 600, ttft: 50, at: h1})
	all, err := e.svc.ModelStats(ctx, dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	names := []string{}
	for _, m := range all {
		names = append(names, m.Model)
	}
	require.Equal(t, []string{"m-c", "m-b", "m-a", "claude-x-2025"}, names, "by total tokens, most first; raw names")
	up, err := upstream.GetModelStatsWithFilters(ctx, dashStart, dashEnd, 0, 0, 0, 0, nil, nil, nil)
	require.NoError(t, err)
	upNames := []string{}
	for _, m := range up {
		upNames = append(upNames, m.Model)
	}
	require.Contains(t, upNames, "claude-x", "upstream groups the same row under the requested name")
	require.NotContains(t, upNames, "claude-x-2025")
}

// Every model name of the list, used as the model filter, gets back exactly its
// own requests from the other reads: the drill-down from the model split works
// for mapped models too.
func TestModelDrillDownIsConsistent(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	e.lput(lrow{user: e.u1, key: e.k1, model: "claude-x-2025", requested: "claude-x", stream: true, in: 3, out: 18, cost: 0.2, duration: 600, ttft: 50, at: h1})
	e.lput(lrow{user: e.u2, key: e.key(e.u2, "k2b"), model: "claude-x-2025", requested: "claude-x", stream: true, in: 3, out: 18, cost: 0.2, duration: 700, ttft: 70, at: h2})

	models, err := e.svc.ModelStats(ctx, dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Len(t, models, 4)
	for _, m := range models {
		f := usage.DashboardFilter{Model: m.Model}
		one, err := e.svc.ModelStats(ctx, dashStart, dashEnd, f)
		require.NoError(t, err)
		require.Len(t, one, 1, m.Model)
		require.Equal(t, m, one[0], m.Model)

		rank := e.rankActive(t, f, usage.RankingQuery{})
		require.Equal(t, m.Requests, rank.Totals.Requests, "ranking: "+m.Model)
		require.Equal(t, m.TotalTokens, rank.Totals.TotalTokens, "ranking tokens: "+m.Model)

		// Latency: the duration sample is every row with a duration, so it equals
		// the request count wherever all rows have one (u3's m-c rows have none).
		sum, err := e.svc.LatencySummary(ctx, dashStart, dashEnd, f)
		require.NoError(t, err)
		if m.Model != "m-c" {
			require.Equal(t, m.Requests, sum.Duration.SampleCount, "latency: "+m.Model)
		} else {
			require.Zero(t, sum.Duration.SampleCount)
		}
		trend, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, usage.GranularityDay, f)
		require.NoError(t, err)
		var trendTTFT int64
		for _, b := range trend.Buckets {
			trendTTFT += b.TTFTSampleCount
		}
		require.Equal(t, sum.TTFT.SampleCount, trendTTFT, "summary and trend agree: "+m.Model)
		if m.Model == "claude-x-2025" {
			require.EqualValues(t, 2, m.Requests)
			require.EqualValues(t, 2, sum.TTFT.SampleCount)
			require.EqualValues(t, 2, sum.Duration.SampleCount)
		}
	}
}

// A window that ends mid-day counts only its own minutes.
func TestModelStatsMinuteWindow(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	stats := func(from, to time.Time) map[string]int64 {
		t.Helper()
		rows, err := e.svc.ModelStats(ctx, from, to, usage.DashboardFilter{})
		require.NoError(t, err)
		out := map[string]int64{}
		for _, r := range rows {
			out[r.Model] = r.Requests
		}
		return out
	}
	// h1 holds A,B (m-a), C,D,F (m-b) and one m-c row; the second m-c row is a minute later.
	require.Equal(t, map[string]int64{"m-a": 2, "m-b": 3, "m-c": 1}, stats(h1, h1.Add(time.Minute)))
	require.Equal(t, map[string]int64{"m-c": 1}, stats(h1.Add(time.Minute), h1.Add(2*time.Minute)))
	require.Equal(t, map[string]int64{"m-a": 2, "m-b": 3, "m-c": 2}, stats(h1, h1.Add(2*time.Minute)))
	require.Empty(t, stats(h1.Add(2*time.Minute), h2), "nothing between")
	require.Equal(t, map[string]int64{"m-b": 1}, stats(h2, h2.Add(time.Minute)), "the row at h2 itself")
	_, err := e.svc.ModelStats(ctx, h2, h1, usage.DashboardFilter{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
}
