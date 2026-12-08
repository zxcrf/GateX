//go:build integration

package usage_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

// Fixed instants: dashStart is before every seeded row, h1 is the busy hour,
// h2 is a day later.
var (
	dashStart = time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC)
	dashEnd   = time.Date(2025, 3, 13, 0, 0, 0, 0, time.UTC)
	h1        = time.Date(2025, 3, 10, 6, 10, 0, 0, time.UTC)
	h2        = time.Date(2025, 3, 11, 12, 10, 0, 0, time.UTC)
)

type lrow struct {
	user, key, group int64
	model, requested string
	stream           bool
	in, out          int
	cost             float64
	duration, ttft   any // nil = NULL
	at               time.Time
	// account (0 = the env's account) and the cache token kinds.
	account, cc, cr int64
}

func (e *env) lput(r lrow) {
	e.t.Helper()
	e.seq++
	var grp any
	if r.group != 0 {
		grp = r.group
	}
	acct := e.acct
	if r.account != 0 {
		acct = r.account
	}
	_, err := e.db.Exec(`
INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, group_id, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, input_cost, output_cost, total_cost, actual_cost, rate_multiplier,
  billing_type, request_type, stream, duration_ms, first_token_ms, created_at, requested_model)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$15,$16,0,0,$9,$9,1,0,0,$10,$11,$12,$13,NULLIF($14,''))`,
		r.user, r.key, acct, fmt.Sprintf("dash-%d", e.seq),
		r.model, grp, r.in, r.out, r.cost, r.stream, r.duration, r.ttft, r.at, r.requested, r.cc, r.cr)
	require.NoError(e.t, err)
}

type dashEnv struct {
	*env
	u1, u2, u3 int64
	g, k1      int64
}

// newDashEnv seeds (all in [dashStart, dashEnd) unless noted):
//
//	u1: A  stream ttft 100 dur 1100 out 20 (sample: tpot 50, rate 20)    model m-a
//	    B  stream ttft 200 dur 2200 out 50 (sample: tpot 40, rate 25)    model m-a
//	    C  stream ttft 300 dur 3300 out 30 (sample: tpot 100, rate 10)   model m-b
//	    D  stream ttft 400 dur 4400 out 5  (out < 10: no tpot/rate)      model m-b
//	    F  stream ttft 500 dur 500  out 20 (dur = ttft: no tpot/rate)    model m-b
//	    all at h1, input 10, cost 0.5
//	u2: E  not streamed, no first token, dur 500, out 100, cost 10, group g, at h2
//	u3: two rows at h1 without duration and first token, 500 tokens, cost 0.1
//	u1: G  before dashStart, ttft 9999 dur 9999 (out of range)
func newDashEnv(t *testing.T) *dashEnv {
	e := &dashEnv{env: newEnv(t)}
	ctx := context.Background()
	e.u1, e.u2, e.u3 = e.native(ctx, "u1@x.co"), e.native(ctx, "u2@x.co"), e.native(ctx, "u3@x.co")
	e.g = e.group("g-dash")
	k1, k2, k3 := e.key(e.u1, "k1"), e.key(e.u2, "k2"), e.key(e.u3, "k3")
	e.k1 = k1
	row := func(model string, ttft, dur, out int) lrow {
		return lrow{user: e.u1, key: k1, model: model, stream: true, in: 10, out: out, cost: 0.5, duration: dur, ttft: ttft, at: h1}
	}
	e.lput(row("m-a", 100, 1100, 20))
	e.lput(row("m-a", 200, 2200, 50))
	e.lput(row("m-b", 300, 3300, 30))
	e.lput(row("m-b", 400, 4400, 5))
	e.lput(row("m-b", 500, 500, 20))
	e.lput(lrow{user: e.u2, key: k2, group: e.g, model: "m-b", out: 100, cost: 10, duration: 500, at: h2})
	e.lput(lrow{user: e.u3, key: k3, model: "m-c", out: 500, cost: 0.1, at: h1})
	e.lput(lrow{user: e.u3, key: k3, model: "m-c", out: 500, cost: 0.1, at: h1.Add(time.Minute)})
	g := row("m-a", 9999, 9999, 99)
	g.at = dashStart.Add(-time.Hour)
	e.lput(g)
	return e
}

func ptr(v float64) *float64 { return &v }

func requireStats(t *testing.T, name string, n int64, want [5]*float64, got usage.LatencyStats) {
	t.Helper()
	require.Equal(t, n, got.SampleCount, name+" count")
	for i, g := range [5]*float64{got.Avg, got.P50, got.P90, got.P95, got.P99} {
		if want[i] == nil {
			require.Nil(t, g, "%s[%d]", name, i)
			continue
		}
		require.NotNil(t, g, "%s[%d]", name, i)
		require.InDelta(t, *want[i], *g, 1e-9, "%s[%d]", name, i)
	}
}

func TestLatencySummaryPercentiles(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	got, err := e.svc.LatencySummary(ctx, dashStart, dashEnd, usage.DashboardFilter{})
	require.NoError(t, err)
	// TTFT: 100..500 (every row with a first token), linear interpolation.
	requireStats(t, "ttft", 5, [5]*float64{ptr(300), ptr(300), ptr(460), ptr(480), ptr(496)}, got.TTFT)
	// TPOT: 40, 50, 100 (only A, B, C are samples).
	requireStats(t, "tpot", 3, [5]*float64{ptr(190.0 / 3), ptr(50), ptr(90), ptr(95), ptr(99)}, got.TPOT)
	// Duration: every row with a duration: 500, 500, 1100, 2200, 3300, 4400.
	requireStats(t, "duration", 6, [5]*float64{ptr(2000), ptr(1650), ptr(3850), ptr(4125), ptr(4345)}, got.Duration)
	// Rate 10, 20, 25, percentiles descending: P90 is the rate 90% reach.
	tps := got.TokensPerSecond
	require.EqualValues(t, 3, tps.SampleCount)
	for i, c := range []struct {
		want float64
		got  *float64
	}{{55.0 / 3, tps.Avg}, {20, tps.P50}, {12, tps.P90}, {11, tps.P95}, {10.2, tps.P99}} {
		require.NotNil(t, c.got, i)
		require.InDelta(t, c.want, *c.got, 1e-9, "rate[%d]", i)
	}
}

func TestLatencySummaryFilters(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	sum := func(f usage.DashboardFilter) *usage.LatencySummary {
		got, err := e.svc.LatencySummary(ctx, dashStart, dashEnd, f)
		require.NoError(t, err)
		return got
	}
	byModel := sum(usage.DashboardFilter{Model: "m-a"})
	requireStats(t, "m-a ttft", 2, [5]*float64{ptr(150), ptr(150), ptr(190), ptr(195), ptr(199)}, byModel.TTFT)
	require.EqualValues(t, 2, byModel.TPOT.SampleCount)

	// A user with no first token: TTFT/TPOT/rate are empty, null not zero.
	u2 := sum(usage.DashboardFilter{UserID: e.u2})
	requireStats(t, "u2 ttft", 0, [5]*float64{}, u2.TTFT)
	requireStats(t, "u2 tpot", 0, [5]*float64{}, u2.TPOT)
	requireStats(t, "u2 duration", 1, [5]*float64{ptr(500), ptr(500), ptr(500), ptr(500), ptr(500)}, u2.Duration)
	require.EqualValues(t, 0, u2.TokensPerSecond.SampleCount)
	require.Nil(t, u2.TokensPerSecond.P99)

	require.EqualValues(t, 1, sum(usage.DashboardFilter{GroupID: e.g}).Duration.SampleCount)
	var k1 int64
	require.NoError(t, e.db.QueryRow(`SELECT id FROM api_keys WHERE user_id=$1`, e.u1).Scan(&k1))
	require.EqualValues(t, 5, sum(usage.DashboardFilter{APIKeyID: k1}).TTFT.SampleCount)
	require.EqualValues(t, 0, sum(usage.DashboardFilter{Model: "nope"}).Duration.SampleCount)

	// Range: [start, end) and the row before start is out.
	narrow, err := e.svc.LatencySummary(ctx, h1, h1.Add(time.Minute), usage.DashboardFilter{})
	require.NoError(t, err)
	require.EqualValues(t, 5, narrow.TTFT.SampleCount, "the five first-token rows are at h1; the u3 row at h1+1m is outside")

	_, err = e.svc.LatencySummary(ctx, dashEnd, dashStart, usage.DashboardFilter{})
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.LatencySummary(ctx, dashStart, dashStart.Add(usage.MaxRange+time.Second), usage.DashboardFilter{})
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
}

// sessionLocation is the time zone of the database session: the zone of
// upstream's TO_CHAR bucket keys.
func (e *env) sessionLocation() *time.Location {
	var name string
	require.NoError(e.t, e.db.QueryRow(`SHOW TimeZone`).Scan(&name))
	loc, err := time.LoadLocation(name)
	require.NoError(e.t, err)
	return loc
}

func TestLatencyTrendBucketsMatchUpstreamTrend(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	drv := entsql.OpenDB(dialect.Postgres, e.db.DB)
	upstream := repository.NewUsageLogRepository(dbent.NewClient(dbent.Driver(drv)), e.db.DB)
	loc := e.sessionLocation()

	for _, gran := range []string{usage.GranularityDay, usage.GranularityHour} {
		layout := map[string]string{usage.GranularityDay: "2006-01-02", usage.GranularityHour: "2006-01-02 15:00"}[gran]
		for name, f := range map[string]usage.DashboardFilter{
			"all":   {},
			"user":  {UserID: e.u1},
			"model": {Model: "m-b"},
		} {
			up, err := upstream.GetUsageTrendWithFilters(ctx, dashStart, dashEnd, gran, f.UserID, f.APIKeyID, 0, f.GroupID, f.Model, nil, nil, nil)
			require.NoError(t, err)
			mine, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, gran, f)
			require.NoError(t, err)
			upKeys, myKeys := []string{}, []string{}
			for _, p := range up {
				upKeys = append(upKeys, p.Date)
			}
			for _, b := range mine.Buckets {
				myKeys = append(myKeys, b.Date)
			}
			require.NotEmpty(t, upKeys)
			require.Equal(t, upKeys, myKeys, "%s/%s: same bucket keys, same order", gran, name)
			// The key is the bucket of the row's instant in the session zone.
			if name == "all" {
				require.Equal(t, []string{h1.In(loc).Format(layout), h2.In(loc).Format(layout)}, myKeys)
			}
		}
	}

	day, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, usage.GranularityDay, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Len(t, day.Buckets, 2)
	b1, b2 := day.Buckets[0], day.Buckets[1]
	// Day of h1: ttft rows 100..500 (G is out of range), durations 1100+2200+3300+4400+500.
	require.EqualValues(t, 5, b1.TTFTSampleCount)
	require.InDelta(t, 300, *b1.AverageTTFTMS, 1e-9)
	require.InDelta(t, 2300, *b1.AverageDurationMS, 1e-9)
	// Its first-token percentiles and the mean prefill input of the same rows (10 uncached input each, no cache).
	require.InDelta(t, 300, *b1.TTFTP50MS, 1e-9)
	require.InDelta(t, 460, *b1.TTFTP90MS, 1e-9)
	require.InDelta(t, 10, *b1.PrefillInputAvg, 1e-9)
	// Day of h2: no first token (null, count 0), one duration.
	require.EqualValues(t, 0, b2.TTFTSampleCount)
	require.Nil(t, b2.AverageTTFTMS)
	require.InDelta(t, 500, *b2.AverageDurationMS, 1e-9)
	require.Nil(t, b2.TTFTP50MS)
	require.Nil(t, b2.PrefillInputAvg, "no first-token sample: no prefill figure")

	// Filtered to the model: m-b rows only (C, D, F at h1; E at h2).
	mb, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, usage.GranularityDay, usage.DashboardFilter{Model: "m-b"})
	require.NoError(t, err)
	require.EqualValues(t, 3, mb.Buckets[0].TTFTSampleCount)
	require.InDelta(t, 400, *mb.Buckets[0].AverageTTFTMS, 1e-9)

	_, err = e.svc.LatencyTrend(ctx, dashStart, dashEnd, "week", usage.DashboardFilter{})
	require.Error(t, err)
	empty, err := e.svc.LatencyTrend(ctx, dashEnd, dashEnd.Add(time.Hour), usage.GranularityDay, usage.DashboardFilter{})
	require.NoError(t, err)
	require.NotNil(t, empty.Buckets)
	require.Empty(t, empty.Buckets)
}

// rankActive is the platform ranking of the users with usage in the dashboard
// window (the dashboard users are upstream accounts without a member row);
// q.Usage must be left empty.
func (e *dashEnv) rankActive(t *testing.T, f usage.DashboardFilter, q usage.RankingQuery) *usage.Ranking {
	t.Helper()
	require.Empty(t, q.Usage, "rankActive sets the usage filter itself")
	q.Usage = usage.RankUsageActive
	r, err := e.svc.PlatformRanking(context.Background(), dashStart, dashEnd, f, q)
	require.NoError(t, err)
	return r
}

func rankIDs(r *usage.Ranking) []int64 {
	out := []int64{}
	for _, x := range r.Items {
		out = append(out, x.NativeUserID)
	}
	return out
}

// The platform ranking over the dashboard rows: the orders, each user's token
// split and latency over the window's rows, and the totals over every row.
func TestPlatformRankingOnDashboardRows(t *testing.T) {
	e := newDashEnv(t)
	none := usage.DashboardFilter{}
	// cost: u2 10, u1 2.5, u3 0.2. requests: u1 5, u3 2, u2 1. tokens: u3 1000, u1 175, u2 100.
	require.Equal(t, []int64{e.u2, e.u1, e.u3}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "cost"})))
	require.Equal(t, []int64{e.u1, e.u3, e.u2}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "requests"})))
	r := e.rankActive(t, none, usage.RankingQuery{})
	require.Equal(t, []int64{e.u3, e.u1, e.u2}, rankIDs(r))
	require.EqualValues(t, 3, r.Total)
	// A user or key in the filter means nothing for the platform ranking: ignored.
	require.Equal(t, rankIDs(r), rankIDs(e.rankActive(t, usage.DashboardFilter{UserID: e.u3, APIKeyID: e.k1}, usage.RankingQuery{})))
	// ttft: the slowest first token first; users without a sample last (by tokens).
	require.Equal(t, []int64{e.u1, e.u3, e.u2}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "ttft"})))

	// u1's TTFT over its five streamed rows (100..500), its TPOT over the three samples (50, 40, 100).
	u1 := r.Items[1]
	require.False(t, u1.Known)
	require.Equal(t, "u1@x.co", u1.Email)
	require.Equal(t, usage.Metrics{Requests: 5, InputTokens: 50, OutputTokens: 125, TotalTokens: 175}, u1.Metrics)
	require.InDelta(t, 2.5, u1.Cost, 1e-9)
	require.Equal(t, usage.UserLatency{
		TTFTSamples: 5, TTFTP50: ptr(300), TTFTP75: ptr(400), TTFTP90: ptr(460), TTFTP95: ptr(480), TTFTP99: ptr(496),
		TPOTSamples: 3, TPOTP50: ptr(50), TPOTP75: ptr(75), TPOTP90: ptr(90), TPOTP95: ptr(95), TPOTP99: ptr(99),
		StreamRequests: 5,
	}, u1.Latency)
	// The request shape over its five rows with usage: 10 input each, 125 output.
	require.EqualValues(t, 5, u1.UsageRequests)
	require.Equal(t, ptr(10), u1.ISL)
	require.Equal(t, ptr(10), u1.PrefillISL)
	require.Equal(t, ptr(25), u1.OSL)
	// No streamed row: no sample, null percentiles.
	require.Equal(t, usage.UserLatency{}, r.Items[0].Latency)
	require.Equal(t, ptr(500), r.Items[0].OSL)
	// Every percentile sorts: P99 of TTFT as P90 does; TPOT P75: u1 is the only sample.
	require.Equal(t, []int64{e.u1, e.u3, e.u2}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "ttft_p99"})))
	require.Equal(t, []int64{e.u1, e.u3, e.u2}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "tpot_p75", SortOrder: "asc"})))
	// The shape sorts: u3 has the longest output, u1 the only input.
	require.Equal(t, []int64{e.u3, e.u2, e.u1}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "osl"})))
	require.Equal(t, []int64{e.u1, e.u3, e.u2}, rankIDs(e.rankActive(t, none, usage.RankingQuery{SortBy: "prefill_isl"})))
	// The totals cover every row of the window.
	require.Equal(t, usage.Metrics{Requests: 8, InputTokens: 50, OutputTokens: 1225, TotalTokens: 1275}, r.Totals.Metrics)
	require.InDelta(t, 12.7, r.Totals.Cost, 1e-9)

	// The model filter narrows the rows, the latency and the totals: rows A
	// (ttft 100, tpot 50) and B (ttft 200, tpot 40) only.
	ma := e.rankActive(t, usage.DashboardFilter{Model: "m-a"}, usage.RankingQuery{})
	require.Equal(t, []int64{e.u1}, rankIDs(ma))
	require.Equal(t, usage.Metrics{Requests: 2, InputTokens: 20, OutputTokens: 70, TotalTokens: 90}, ma.Items[0].Metrics)
	require.Equal(t, 2, int(ma.Items[0].Latency.TTFTSamples))
	for i, c := range []struct {
		want float64
		got  *float64
	}{
		{150, ma.Items[0].Latency.TTFTP50}, {175, ma.Items[0].Latency.TTFTP75}, {190, ma.Items[0].Latency.TTFTP90},
		{195, ma.Items[0].Latency.TTFTP95}, {199, ma.Items[0].Latency.TTFTP99},
		{45, ma.Items[0].Latency.TPOTP50}, {47.5, ma.Items[0].Latency.TPOTP75}, {49, ma.Items[0].Latency.TPOTP90},
		{49.5, ma.Items[0].Latency.TPOTP95}, {49.9, ma.Items[0].Latency.TPOTP99},
		{35, ma.Items[0].OSL},
	} {
		require.NotNil(t, c.got, i)
		require.InDelta(t, c.want, *c.got, 1e-9, "m-a[%d]", i)
	}
	require.Equal(t, ma.Items[0].Metrics, ma.Totals.Metrics)
	require.Empty(t, e.rankActive(t, usage.DashboardFilter{Model: "nope"}, usage.RankingQuery{}).Items)
	// The group filter: only u2's row.
	require.Equal(t, []int64{e.u2}, rankIDs(e.rankActive(t, usage.DashboardFilter{GroupID: e.g}, usage.RankingQuery{})))
	// Filters combine.
	require.Equal(t, []int64{e.u2}, rankIDs(e.rankActive(t, usage.DashboardFilter{Model: "m-b", GroupID: e.g}, usage.RankingQuery{})))
	require.Empty(t, e.rankActive(t, usage.DashboardFilter{Model: "m-a", GroupID: e.g}, usage.RankingQuery{}).Items)

	// An empty window: no row.
	empty, err := e.svc.PlatformRanking(context.Background(), dashEnd, dashEnd.Add(time.Hour), none, usage.RankingQuery{Usage: usage.RankUsageActive})
	require.NoError(t, err)
	require.NotNil(t, empty.Items)
	require.Empty(t, empty.Items)
}

// The ranking's prefill ISL leaves the cache hits out, its ISL keeps them (as
// every 输入 does); a stream cut before its usage is no ISL sample.
func TestPlatformRankingPrefillISL(t *testing.T) {
	e := newDashEnv(t)
	h3 := time.Date(2025, 3, 12, 8, 0, 0, 0, time.UTC)
	e.lput(lrow{user: e.u2, key: e.k1, model: "m-a", stream: true, in: 100, cc: 50, cr: 1000, out: 20, duration: 900, ttft: 400, at: h3})
	e.lput(lrow{user: e.u2, key: e.k1, model: "m-a", stream: true, in: 300, cc: 0, cr: 5000, out: 40, duration: 900, ttft: 600, at: h3})
	// Cut before the final chunk: no usage, a stream without a first token (its TTFT is its duration).
	e.lput(lrow{user: e.u2, key: e.k1, model: "m-a", stream: true, duration: 700, at: h3})
	r := e.rankActive(t, usage.DashboardFilter{Model: "m-a"}, usage.RankingQuery{SortBy: "isl"})
	require.Equal(t, []int64{e.u2, e.u1}, rankIDs(r))
	u2 := r.Items[0]
	require.EqualValues(t, 3, u2.Requests)
	require.EqualValues(t, 2, u2.UsageRequests)
	require.InDelta(t, 3225, *u2.ISL, 1e-9, "(100+50+1000 + 300+0+5000) / 2")
	require.InDelta(t, 225, *u2.PrefillISL, 1e-9, "(100+50 + 300+0) / 2")
	require.InDelta(t, 30, *u2.OSL, 1e-9)
	require.EqualValues(t, 3, u2.Latency.StreamRequests)
	require.EqualValues(t, 1, u2.Latency.TTFTCensored)
	require.EqualValues(t, 1, u2.Latency.Incomplete)
	require.EqualValues(t, 3, u2.Latency.TTFTSamples)
	require.InDelta(t, 600, *u2.Latency.TTFTP50, 1e-9, "400, 600 and the censored 700")
}

// The prefill input of the trend counts what the model had to process before
// its first token: uncached input and cache writes, not cache hits; only rows
// with a first token (the TTFT samples) count.
func TestLatencyTrendPrefillInputExcludesCacheHits(t *testing.T) {
	e := newDashEnv(t)
	ctx := context.Background()
	h3 := time.Date(2025, 3, 12, 8, 0, 0, 0, time.UTC)
	e.lput(lrow{user: e.u1, key: e.k1, model: "m-a", stream: true, in: 100, cc: 50, cr: 1000, out: 20, duration: 900, ttft: 400, at: h3})
	e.lput(lrow{user: e.u1, key: e.k1, model: "m-a", stream: true, in: 300, cc: 0, cr: 5000, out: 20, duration: 900, ttft: 600, at: h3})
	// Not a sample (no first token): its large input is left out.
	e.lput(lrow{user: e.u1, key: e.k1, model: "m-a", in: 90000, out: 20, duration: 900, at: h3})
	day, err := e.svc.LatencyTrend(ctx, dashStart, dashEnd, usage.GranularityDay, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Len(t, day.Buckets, 3)
	b := day.Buckets[2]
	require.EqualValues(t, 2, b.TTFTSampleCount)
	require.InDelta(t, 225, *b.PrefillInputAvg, 1e-9, "(100+50 + 300+0) / 2")
	require.InDelta(t, 500, *b.TTFTP50MS, 1e-9)
	require.InDelta(t, 580, *b.TTFTP90MS, 1e-9)
}
