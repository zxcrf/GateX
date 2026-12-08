//go:build integration

package usage_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"sort"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/repository"
)

const minuteLayout = "2006-01-02 15:04"

// hourOf is the hour bucket key of a minute bucket key (both are the wall clock
// of the session zone, so the hour is the minute key's own hour).
func hourOf(minuteKey string) string { return minuteKey[:13] + ":00" }

// minuteRows adds rows across the busy hour of newDashEnv: two in the minute of
// h1, one at the last second of the hour and one at the first of the next.
func minuteRows(e *dashEnv) {
	k := e.k1
	e.lput(lrow{user: e.u1, key: k, model: "m-b", stream: true, in: 7, out: 11, cost: 0.25, duration: 900, ttft: 150, at: h1.Add(30 * time.Second), cc: 3, cr: 5})
	e.lput(lrow{user: e.u1, key: k, model: "m-a", stream: true, in: 4, out: 12, cost: 0.75, duration: 800, ttft: 250, at: h1.Add(5 * time.Minute)})
	e.lput(lrow{user: e.u1, key: k, model: "m-b", in: 2, out: 3, cost: 1, at: h1.Add(49*time.Minute + 59*time.Second)})
	e.lput(lrow{user: e.u1, key: k, model: "m-a", stream: true, in: 1, out: 13, cost: 2, duration: 700, ttft: 350, at: h1.Add(50 * time.Minute)})
}

// TestUsageTrendIsUpstreamTrend: by day and by hour the GateX usage trend is
// upstream's trend, point for point, with and without filters. Unfiltered,
// upstream reads its pre-aggregated tables: they are filled first (as
// TestLatencyTrendBucketsMatchUpstreamPreaggregated), so "all" compares with
// them. Those tables hold whole days (and hours) of the session zone, so the
// window is whole days of that zone: GateX reads to the minute, upstream's
// aggregated read by the day.
func TestUsageTrendIsUpstreamTrend(t *testing.T) {
	e := newDashEnv(t)
	minuteRows(e)
	ctx := context.Background()
	var zone string
	require.NoError(t, e.db.QueryRow(`SHOW TimeZone`).Scan(&zone))
	orig := time.Local
	t.Cleanup(func() { time.Local = orig })
	require.NoError(t, timezone.Init(zone))
	require.NoError(t, repository.NewDashboardAggregationRepository(e.db.DB).AggregateRange(ctx, dashStart.Add(-48*time.Hour), dashEnd.Add(48*time.Hour)))
	var hourly, daily int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM usage_dashboard_hourly`).Scan(&hourly))
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM usage_dashboard_daily`).Scan(&daily))
	require.NotZero(t, hourly, "the hourly table is filled, so upstream's unfiltered trend reads it")
	require.NotZero(t, daily)
	loc, err := time.LoadLocation(zone)
	require.NoError(t, err)
	midnight := func(at time.Time) time.Time {
		y, m, d := at.In(loc).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, loc)
	}
	// the zone's days around the dashboard window: every row of newDashEnv and minuteRows is in them
	from, to := midnight(dashStart), midnight(dashEnd.Add(-time.Nanosecond)).AddDate(0, 0, 1)
	drv := entsql.OpenDB(dialect.Postgres, e.db.DB)
	upstream := repository.NewUsageLogRepository(dbent.NewClient(dbent.Driver(drv)), e.db.DB)
	for _, gran := range []string{usage.GranularityDay, usage.GranularityHour} {
		for name, f := range map[string]usage.DashboardFilter{
			"all":   {},
			"user":  {UserID: e.u1},
			"key":   {APIKeyID: e.k1},
			"model": {Model: "m-b"},
			"group": {GroupID: e.g},
		} {
			up, err := upstream.GetUsageTrendWithFilters(ctx, from, to, gran, f.UserID, f.APIKeyID, 0, f.GroupID, f.Model, nil, nil, nil)
			require.NoError(t, err)
			mine, err := e.svc.UsageTrend(ctx, from, to, gran, f)
			require.NoError(t, err)
			require.Equal(t, gran, mine.Granularity)
			require.NotEmpty(t, up, "%s/%s", gran, name)
			require.Equal(t, up, mine.Trend, "%s/%s: the same points", gran, name)
		}
	}
	empty, err := e.svc.UsageTrend(ctx, dashEnd, dashEnd.Add(time.Hour), usage.GranularityMinute, usage.DashboardFilter{})
	require.NoError(t, err)
	require.NotNil(t, empty.Trend)
	require.Empty(t, empty.Trend)
}

// TestMinuteTrendsSumToHours: minute buckets are the rows' wall-clock minutes in
// the session zone, every key is on the window's grid, and each hour of minutes
// adds up to that hour's bucket (tokens, requests, cost and first-token samples).
func TestMinuteTrendsSumToHours(t *testing.T) {
	e := newDashEnv(t)
	minuteRows(e)
	ctx := context.Background()
	loc := e.sessionLocation()
	start := h1.Add(-10 * time.Minute)
	end := start.Add(usage.MaxMinuteRange) // h2 (a day later) is outside
	grid := map[string]bool{}
	for _, k := range usage.BucketKeysIn(loc, start, end, usage.GranularityMinute) {
		grid[k] = true
	}
	require.Len(t, grid, 1440)

	for name, f := range map[string]usage.DashboardFilter{"all": {}, "model": {Model: "m-b"}, "user": {UserID: e.u3}} {
		minute, err := e.svc.UsageTrend(ctx, start, end, usage.GranularityMinute, f)
		require.NoError(t, err)
		hour, err := e.svc.UsageTrend(ctx, start, end, usage.GranularityHour, f)
		require.NoError(t, err)
		require.NotEmpty(t, minute.Trend, name)
		keys := []string{}
		sums := map[string]usagestats.TrendDataPoint{}
		for _, p := range minute.Trend {
			require.True(t, grid[p.Date], "%s: %s is on the grid", name, p.Date)
			keys = append(keys, p.Date)
			s := sums[hourOf(p.Date)]
			s.Date = hourOf(p.Date)
			s.Requests += p.Requests
			s.InputTokens += p.InputTokens
			s.OutputTokens += p.OutputTokens
			s.CacheCreationTokens += p.CacheCreationTokens
			s.CacheReadTokens += p.CacheReadTokens
			s.TotalTokens += p.TotalTokens
			s.Cost += p.Cost
			s.ActualCost += p.ActualCost
			sums[s.Date] = s
		}
		require.True(t, sort.StringsAreSorted(keys), name)
		require.Len(t, sums, len(hour.Trend), name)
		for _, h := range hour.Trend {
			got := sums[h.Date]
			require.InDelta(t, h.Cost, got.Cost, 1e-9, "%s %s", name, h.Date)
			require.InDelta(t, h.ActualCost, got.ActualCost, 1e-9, "%s %s", name, h.Date)
			got.Cost, got.ActualCost, h.Cost, h.ActualCost = 0, 0, 0, 0
			require.Equal(t, h, got, "%s: the minutes of %s add up to it", name, h.Date)
		}
	}

	// The keys are the rows' own minutes in the session zone.
	all, err := e.svc.UsageTrend(ctx, start, end, usage.GranularityMinute, usage.DashboardFilter{})
	require.NoError(t, err)
	byKey := map[string]int64{}
	for _, p := range all.Trend {
		byKey[p.Date] = p.Requests
	}
	require.Equal(t, map[string]int64{
		h1.In(loc).Format(minuteLayout):                                      7, // A-F (five rows), u3's first row, the row 30 s later
		h1.Add(time.Minute).In(loc).Format(minuteLayout):                     1, // u3's second row
		h1.Add(5 * time.Minute).In(loc).Format(minuteLayout):                 1,
		h1.Add(49*time.Minute + 59*time.Second).In(loc).Format(minuteLayout): 1,
		h1.Add(50 * time.Minute).In(loc).Format(minuteLayout):                1,
	}, byKey)

	// The latency trend by the minute, on the same keys, adds up to its hours too.
	lm, err := e.svc.LatencyTrend(ctx, start, end, usage.GranularityMinute, usage.DashboardFilter{})
	require.NoError(t, err)
	lh, err := e.svc.LatencyTrend(ctx, start, end, usage.GranularityHour, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Equal(t, "minute", lm.Granularity)
	samples := map[string]int64{}
	for _, b := range lm.Buckets {
		_, ok := byKey[b.Date]
		require.True(t, ok, "latency key %s is a usage key", b.Date)
		samples[hourOf(b.Date)] += b.TTFTSampleCount
	}
	for _, b := range lh.Buckets {
		require.Equal(t, b.TTFTSampleCount, samples[b.Date], b.Date)
	}
	first := lm.Buckets[0]
	require.Equal(t, h1.In(loc).Format(minuteLayout), first.Date)
	require.EqualValues(t, 6, first.TTFTSampleCount, "A-F's five first tokens and the row 30 s later")
	require.InDelta(t, (100+200+300+400+500+150)/6.0, *first.AverageTTFTMS, 1e-9)
}

// TestMinuteRangeLimit: minute buckets serve at most 24 hours, everywhere.
func TestMinuteRangeLimit(t *testing.T) {
	e := newMPEnv(t)
	ctx := context.Background()
	start := mpT1.Add(-time.Hour)
	ok, over := start.Add(usage.MaxMinuteRange), start.Add(usage.MaxMinuteRange+time.Second)
	f := usage.DashboardFilter{}
	_, err := e.svc.UsageTrend(ctx, start, ok, usage.GranularityMinute, f)
	require.NoError(t, err)
	_, err = e.svc.UsageTrend(ctx, start, over, usage.GranularityMinute, f)
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
	_, err = e.svc.UsageTrend(ctx, start, start.Add(usage.MaxHourlyRange+time.Second), usage.GranularityHour, f)
	require.ErrorIs(t, err, usage.ErrHourlyRangeTooLarge)
	_, err = e.svc.LatencyTrend(ctx, start, ok, usage.GranularityMinute, f)
	require.NoError(t, err)
	_, err = e.svc.LatencyTrend(ctx, start, over, usage.GranularityMinute, f)
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
	_, err = e.svc.ModelProviders(ctx, start, ok, "m-x", usage.GranularityMinute)
	require.NoError(t, err)
	_, err = e.svc.ModelProviders(ctx, start, over, "m-x", usage.GranularityMinute)
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
	_, err = e.svc.ProviderDetail(ctx, start, over, "m-x", usage.GranularityMinute, e.a)
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
	_, err = e.svc.UsageTrend(ctx, start, ok, "week", f)
	require.ErrorIs(t, err, usage.ErrInvalidGranularity)
}

// TestModelProvidersByMinute: the bar and the drawer trend have one bucket per
// minute of the window; requests and failed attempts land in their minute and
// add up to the hour.
func TestModelProvidersByMinute(t *testing.T) {
	e := newMPEnv(t)
	ctx := context.Background()
	start, end := mpT1.Add(-10*time.Minute), mpT1.Add(20*time.Minute)
	key := func(at time.Time) string { return at.In(e.loc).Format(minuteLayout) }

	res, err := e.svc.ModelProviders(ctx, start, end, "m-x", usage.GranularityMinute)
	require.NoError(t, err)
	require.Equal(t, "minute", res.Granularity)
	require.Equal(t, usage.BucketKeysIn(e.loc, start, end, usage.GranularityMinute), res.Buckets)
	require.Len(t, res.Buckets, 30)
	a := byAccount(res.Providers)[e.a]
	require.Len(t, a.Bar, 30)
	var requests, errs int64
	for i := 0; i < 4; i++ {
		b := barAt(t, a, key(mpT1.Add(time.Duration(i)*time.Minute)))
		require.EqualValues(t, 1, b.Requests, "A served one request a minute from T1")
		if i < 3 {
			fp(t, float64((i+1)*100), b.TTFTMs, "its first token")
			require.EqualValues(t, 1, b.TTFTSamples, "one first-token sample")
		} else {
			require.Nil(t, b.TTFTMs, "A4 is not streamed")
			require.EqualValues(t, 0, b.TTFTSamples, "A4 is not streamed")
		}
	}
	for _, b := range a.Bar {
		requests += b.Requests
		require.NotNil(t, b.Errors)
		errs += *b.Errors
	}
	require.EqualValues(t, 4, requests)
	require.EqualValues(t, 1, *barAt(t, a, key(mpT1.Add(10*time.Minute))).Errors, "E1's attempt on A, in its minute")
	require.EqualValues(t, 1, errs)

	hourly, err := e.svc.ModelProviders(ctx, mpT1.Add(-10*time.Minute), mpT1.Add(50*time.Minute), "m-x", usage.GranularityHour)
	require.NoError(t, err)
	ha := barAt(t, byAccount(hourly.Providers)[e.a], e.keyT1)
	require.Equal(t, requests, ha.Requests, "the minutes add up to the hour")
	require.Equal(t, errs, *ha.Errors)
	// the hour's first token is its samples' mean (100, 200, 300 ms: three samples), as merging the minutes by their samples gives
	require.EqualValues(t, 3, ha.TTFTSamples)
	fp(t, 200, ha.TTFTMs, "the hour's first token")

	d, err := e.svc.ProviderDetail(ctx, start, end, "m-x", usage.GranularityMinute, e.a)
	require.NoError(t, err)
	require.Len(t, d.Trend, 30)
	var dr int64
	for _, p := range d.Trend {
		dr += p.Requests
	}
	require.EqualValues(t, 4, dr)
	require.Equal(t, key(mpT1), d.Trend[10].Start)
	fp(t, 100, d.Trend[10].TTFTP50, "T1's first token")
}

// TestMinuteKeysInAHalfHourZone: a database session in Asia/Kolkata (+05:30)
// keys the minutes on its own clock, and the grid built in Go has every key.
func TestMinuteKeysInAHalfHourZone(t *testing.T) {
	e := newDashEnv(t)
	minuteRows(e)
	u, err := url.Parse(e.db.DSN)
	require.NoError(t, err)
	q := u.Query()
	q.Set("timezone", "Asia/Kolkata")
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	var zone string
	require.NoError(t, db.QueryRow(`SHOW TimeZone`).Scan(&zone))
	require.Equal(t, "Asia/Kolkata", zone)
	svc := usage.New(store.New(db), nil)
	kolkata, err := time.LoadLocation(zone)
	require.NoError(t, err)

	ctx := context.Background()
	start := h1.Add(-10 * time.Minute)
	end := start.Add(2 * time.Hour)
	got, err := svc.UsageTrend(ctx, start, end, usage.GranularityMinute, usage.DashboardFilter{})
	require.NoError(t, err)
	grid := usage.BucketKeysIn(kolkata, start, end, usage.GranularityMinute)
	require.Equal(t, "2025-03-10 11:30", grid[0], "06:00 UTC is 11:30 in Kolkata")
	on := map[string]bool{}
	for _, k := range grid {
		on[k] = true
	}
	keys := []string{}
	for _, p := range got.Trend {
		require.True(t, on[p.Date], p.Date)
		keys = append(keys, p.Date)
	}
	require.Equal(t, []string{"2025-03-10 11:40", "2025-03-10 11:41", "2025-03-10 11:45", "2025-03-10 12:29", "2025-03-10 12:30"}, keys)
	// By the hour the half hour splits the busy UTC hour in two Kolkata hours.
	hour, err := svc.UsageTrend(ctx, start, end, usage.GranularityHour, usage.DashboardFilter{})
	require.NoError(t, err)
	require.Equal(t, []string{"2025-03-10 11:00", "2025-03-10 12:00"}, []string{hour.Trend[0].Date, hour.Trend[1].Date})
	require.EqualValues(t, 9, hour.Trend[0].Requests, "11:40 (7), 11:41, 11:45")
	require.EqualValues(t, 2, hour.Trend[1].Requests, "12:29, 12:30")
}

// TestTeamTrendByMinute: the team trend has minute buckets too, zero-filled,
// on the wall clock of the requested zone; at most 24 hours.
func TestTeamTrendByMinute(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	root := e.team(0, "")
	m := e.first(root.ID, "minute@x.co")
	at := time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC)
	e.put(rec{native: m.NativeUserID, at: at.Add(30 * time.Second), in: 10, cost: 1})
	e.put(rec{native: m.NativeUserID, at: at.Add(2 * time.Minute), in: 5, cost: 0})
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	require.NoError(t, err)
	tr, err := e.svc.Trend(ctx, root.Path, true, root.ID, false, at.Add(-time.Minute), at.Add(3*time.Minute), usage.GranularityMinute, kolkata)
	require.NoError(t, err)
	require.Equal(t, "minute", tr.Granularity)
	got := []string{}
	for _, b := range tr.Buckets {
		got = append(got, fmt.Sprintf("%s=%d", b.Start.Format(time.RFC3339), b.Requests))
	}
	require.Equal(t, []string{"2026-03-11T01:29:00+05:30=0", "2026-03-11T01:30:00+05:30=1", "2026-03-11T01:31:00+05:30=0", "2026-03-11T01:32:00+05:30=1"}, got)
	require.EqualValues(t, 2, tr.Totals.Requests)
	_, err = e.svc.Trend(ctx, root.Path, true, root.ID, false, at, at.Add(usage.MaxMinuteRange+time.Second), usage.GranularityMinute, kolkata)
	require.ErrorIs(t, err, usage.ErrMinuteRangeTooLarge)
	_, err = e.svc.Trend(ctx, root.Path, true, root.ID, false, at, at.Add(time.Hour), "week", kolkata)
	require.ErrorIs(t, err, usage.ErrInvalidGranularity)
}
