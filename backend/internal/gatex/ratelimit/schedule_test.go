//go:build unit

package ratelimit

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := LoadZone(name)
	require.NoError(t, err)
	return loc
}

func clockOf(t *testing.T, v string) int {
	t.Helper()
	m, err := ParseClock(v)
	require.NoError(t, err)
	return m
}

// mow: minute of the week for an ISO weekday and "HH:MM".
func mow(t *testing.T, day int, hhmm string) int { return (day-1)*minutesPerDay + clockOf(t, hhmm) }

func TestParseClock(t *testing.T) {
	for v, want := range map[string]int{"00:00": 0, "08:30": 510, "22:00": 1320, "23:59": 1439} {
		got, err := ParseClock(v)
		require.NoError(t, err, v)
		require.Equal(t, want, got, v)
		require.Equal(t, v, FormatClock(got))
	}
	for _, v := range []string{"", "24:00", "8:00", "08:60", "ab:cd", "08-00", " 08:00", "08:00 ", "-1:00", "0８:00"} {
		_, err := ParseClock(v)
		require.ErrorIs(t, err, ErrInvalidPolicy, "%q", v)
	}
}

func TestMinuteOfWeek(t *testing.T) {
	sh := mustZone(t, "Asia/Shanghai")
	require.Equal(t, 0, MinuteOfWeek(time.Date(2026, 12, 7, 0, 0, 0, 0, sh)), "Monday 00:00")
	require.Equal(t, minutesPerWeek-1, MinuteOfWeek(time.Date(2026, 12, 13, 23, 59, 59, 0, sh)), "Sunday 23:59")
	// The same instant is another minute of the week in another zone.
	at := time.Date(2026, 12, 7, 23, 0, 0, 0, sh) // Monday 23:00 in Shanghai = Monday 15:00 UTC
	require.Equal(t, mow(t, 1, "23:00"), MinuteOfWeek(at))
	require.Equal(t, mow(t, 1, "15:00"), MinuteOfWeek(at.In(time.UTC)))
}

func TestScheduleCovers(t *testing.T) {
	sched := func(days []int, start, end string) Schedule {
		return Schedule{Days: days, Start: clockOf(t, start), End: clockOf(t, end)}
	}
	everyDay := []int{1, 2, 3, 4, 5, 6, 7}
	weekdays := []int{1, 2, 3, 4, 5}
	cases := []struct {
		name string
		s    Schedule
		in   [][2]any // {day, "HH:MM"} inside
		out  [][2]any // outside
	}{
		{"daytime on weekdays", sched(weekdays, "08:00", "22:00"),
			[][2]any{{1, "08:00"}, {1, "21:59"}, {5, "12:00"}},
			[][2]any{{1, "07:59"}, {1, "22:00"}, {6, "12:00"}, {7, "12:00"}}},
		{"overnight every day", sched(everyDay, "22:00", "08:00"),
			[][2]any{{1, "22:00"}, {1, "23:59"}, {2, "00:00"}, {2, "07:59"}, {1, "03:00"}},
			[][2]any{{1, "08:00"}, {1, "21:59"}, {4, "12:00"}}},
		{"weekday nights belong to the day they start on", sched(weekdays, "22:00", "08:00"),
			[][2]any{{6, "03:00"}, {2, "03:00"}, {5, "23:00"}},
			[][2]any{{1, "03:00"}, {6, "23:00"}, {7, "23:00"}}},
		{"Sunday night runs into Monday", sched([]int{7}, "22:00", "08:00"),
			[][2]any{{7, "22:00"}, {7, "23:59"}, {1, "00:00"}, {1, "07:59"}},
			[][2]any{{1, "08:00"}, {7, "21:59"}, {6, "23:00"}}},
		{"00:00-00:00 is the whole day", sched([]int{6, 7}, "00:00", "00:00"),
			[][2]any{{6, "00:00"}, {6, "12:00"}, {7, "23:59"}},
			[][2]any{{1, "00:00"}, {5, "23:59"}}},
		{"equal start and end is 24 hours from start", sched([]int{1}, "08:00", "08:00"),
			[][2]any{{1, "08:00"}, {2, "07:59"}},
			[][2]any{{1, "07:59"}, {2, "08:00"}}},
		{"22:00-00:00 ends at midnight", sched([]int{1}, "22:00", "00:00"),
			[][2]any{{1, "22:00"}, {1, "23:59"}},
			[][2]any{{2, "00:00"}, {1, "21:59"}}},
	}
	for _, c := range cases {
		for _, p := range c.in {
			require.True(t, c.s.Covers(mow(t, p[0].(int), p[1].(string))), "%s: %v should be inside", c.name, p)
		}
		for _, p := range c.out {
			require.False(t, c.s.Covers(mow(t, p[0].(int), p[1].(string))), "%s: %v should be outside", c.name, p)
		}
		// Exhaustive: a period covers exactly len(days) × its length minutes of
		// the week (no case above overlaps itself).
		n := 0
		for m := 0; m < minutesPerWeek; m++ {
			if c.s.Covers(m) {
				n++
			}
		}
		require.Equal(t, len(c.s.Days)*c.s.length(), n, c.name)
	}
}

func TestNormalizeSchedules(t *testing.T) {
	out, err := NormalizeSchedules([]Schedule{
		{Name: "  夜间  ", Days: []int{7, 1, 1, 3}, Start: 1320, End: 480, Rules: Rules{Request: []Rule{{5000, 60}}, Token: []Rule{{10_000_000, 60}}}},
		{Days: []int{6}, Rules: Rules{}},
	})
	require.NoError(t, err)
	require.Equal(t, "夜间", out[0].Name)
	require.Equal(t, []int{1, 3, 7}, out[0].Days, "sorted, no repeats")
	require.NotNil(t, out[1].Rules.Request, "an absent list becomes empty")
	empty, err := NormalizeSchedules(nil)
	require.NoError(t, err)
	require.NotNil(t, empty)

	ok := Schedule{Days: []int{1}, Start: 0, End: 60}
	bad := map[string][]Schedule{
		"no days":       {{Start: 0, End: 60}},
		"day 0":         {{Days: []int{0}}},
		"day 8":         {{Days: []int{8}}},
		"start bound":   {{Days: []int{1}, Start: minutesPerDay}},
		"end bound":     {{Days: []int{1}, End: -1}},
		"name too long": {{Name: strings.Repeat("名", MaxScheduleNameLen+1), Days: []int{1}}},
		"bad rule":      {ok, {Days: []int{1}, Rules: Rules{Request: []Rule{{0, 60}}}}},
		"too many":      make([]Schedule, MaxSchedules+1),
	}
	for name, in := range bad {
		_, err := NormalizeSchedules(in)
		require.ErrorIs(t, err, ErrInvalidPolicy, name)
	}
	_, err = NormalizeSchedules([]Schedule{ok, {Days: []int{1}, Rules: Rules{Request: []Rule{{0, 60}}}}})
	require.Contains(t, err.Error(), "period 2: request limit", "the message names the period")
}

func TestSchedulesRoundTrip(t *testing.T) {
	in := []Schedule{{Name: "夜间低谷", Days: []int{1, 2, 3, 4, 5, 6, 7}, Start: 1320, End: 480,
		Rules: Rules{Request: []Rule{{5000, 60}}, Token: []Rule{{10_000_000, 60}}}}}
	raw, err := marshalSchedules(in)
	require.NoError(t, err)
	require.JSONEq(t, `[{"name":"夜间低谷","days":[1,2,3,4,5,6,7],"start":"22:00","end":"08:00",
		"request_rules":[{"limit":5000,"window_seconds":60}],"token_rules":[{"limit":10000000,"window_seconds":60}]}]`, string(raw))
	out, err := parseSchedules(raw)
	require.NoError(t, err)
	require.Equal(t, in, out)

	for _, broken := range []string{`not json`, `[{"days":[1],"start":"25:00","end":"08:00"}]`, `[{"days":[],"start":"22:00","end":"08:00"}]`} {
		_, err := parseSchedules([]byte(broken))
		require.Error(t, err, broken)
	}
	none, err := parseSchedules(nil)
	require.NoError(t, err)
	require.Empty(t, none)
}

func TestLoadZone(t *testing.T) {
	for _, ok := range []string{"Asia/Shanghai", "UTC", "America/New_York"} {
		_, err := LoadZone(ok)
		require.NoError(t, err, ok)
	}
	for _, bad := range []string{"", "Local", "Mars/Olympus", strings.Repeat("A", maxZoneLen+1)} {
		_, err := LoadZone(bad)
		require.ErrorIs(t, err, ErrInvalidPolicy, "%q: a replica-dependent or unknown zone is refused", bad)
	}
	require.Equal(t, "Asia/Shanghai", zoneName(mustZone(t, "Asia/Shanghai")))
	require.Equal(t, "UTC", zoneName(time.Local), "Local is not stored: it differs per replica")
	require.Equal(t, "UTC", zoneName(time.FixedZone("X", 3600)))
	require.Equal(t, "UTC", zoneName(nil))
}

func TestPolicyInputNormalizeSchedules(t *testing.T) {
	night := Schedule{Days: []int{1}, Start: 1320, End: 480}
	in, err := PolicyInput{Name: "p", Schedules: []Schedule{night}}.normalize("Asia/Shanghai")
	require.NoError(t, err)
	require.Equal(t, "Asia/Shanghai", in.Timezone, "no zone given: the server's, stored by name")

	in, err = PolicyInput{Name: "p", Schedules: []Schedule{night}, Timezone: " UTC "}.normalize("Asia/Shanghai")
	require.NoError(t, err)
	require.Equal(t, "UTC", in.Timezone)

	_, err = PolicyInput{Name: "p", Timezone: "Local"}.normalize("Asia/Shanghai")
	require.ErrorIs(t, err, ErrInvalidPolicy)
	_, err = PolicyInput{Name: "p", Schedules: []Schedule{{Start: 0}}}.normalize("UTC")
	require.ErrorIs(t, err, ErrInvalidPolicy)

	in, err = PolicyInput{Name: "p", KeepSchedules: true, Schedules: []Schedule{{}}, Timezone: "Local"}.normalize("UTC")
	require.NoError(t, err, "kept periods are not looked at")
	require.Nil(t, in.Schedules)
	require.Empty(t, in.Timezone)
}

// tidal is the scenario the feature is for: 200 requests a minute by day,
// 5000 at night (22:00-08:00 Shanghai), scaled down.
func tidal(t *testing.T) *Policy {
	return &Policy{ID: 1, Name: "TokenGo", Timezone: "Asia/Shanghai", loc: mustZone(t, "Asia/Shanghai"),
		Rules: Rules{Request: []Rule{{2, 60}}, Token: []Rule{{500, 60}}},
		Schedules: []Schedule{{Name: "夜间低谷", Days: []int{1, 2, 3, 4, 5, 6, 7}, Start: 1320, End: 480,
			Rules: Rules{Request: []Rule{{5, 60}}, Token: []Rule{{1000, 60}}}}}}
}

func TestRulesAtReadsThePolicyZone(t *testing.T) {
	p := tidal(t)
	sh := mustZone(t, "Asia/Shanghai")
	night := time.Date(2026, 12, 7, 23, 0, 0, 0, sh)
	day := time.Date(2026, 12, 7, 12, 0, 0, 0, sh)

	r, i := p.RulesAt(night, time.UTC)
	require.Equal(t, 0, i)
	require.Equal(t, []Rule{{5, 60}}, r.Request)
	r, i = p.RulesAt(day, time.UTC)
	require.Equal(t, -1, i)
	require.Equal(t, []Rule{{2, 60}}, r.Request)
	// The fallback never overrides a stored zone: 23:00 Shanghai is 15:00 UTC.
	_, i = p.RulesAt(night.In(time.UTC), time.UTC)
	require.Equal(t, 0, i)

	// A policy without a stored zone (a legacy row) is read in the fallback.
	p.loc, p.Timezone = nil, ""
	_, i = p.RulesAt(night, time.UTC)
	require.Equal(t, -1, i, "15:00 UTC is daytime")
	_, i = p.RulesAt(night, sh)
	require.Equal(t, 0, i)

	// First match wins.
	p.Schedules = append([]Schedule{{Days: []int{1}, Start: 0, End: 0, Rules: Rules{Request: []Rule{{9, 60}}}}}, p.Schedules...)
	r, i = p.RulesAt(night, sh)
	require.Equal(t, 0, i)
	require.Equal(t, []Rule{{9, 60}}, r.Request)
}

// tidalService: a service on miniredis whose clock starts on Monday
// 2026-12-07 21:59:00 in Shanghai, one minute before the night period.
func tidalService(t *testing.T, mr *miniredis.Miniredis, loc *time.Location, c *clock) *Service {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	s := New(nil, rdb, Options{Now: c.now, Location: loc})
	snap := emptySnapshot()
	snap.policies[1] = tidal(t)
	snap.keys[70] = 1
	install(s, snap)
	return s
}

func eveningClock(t *testing.T) *clock {
	c := &clock{}
	c.set(time.Date(2026, 12, 7, 21, 59, 0, 0, mustZone(t, "Asia/Shanghai")).Unix())
	return c
}

func TestAdmitFollowsTheSchedule(t *testing.T) {
	mr := miniredis.RunT(t)
	c := eveningClock(t)
	s := tidalService(t, mr, time.UTC, c)
	ctx := context.Background()

	// 21:59: daytime rules, 2 a minute.
	require.NoError(t, s.Admit(ctx, 0, 70))
	require.NoError(t, s.Admit(ctx, 0, 70))
	err := s.Admit(ctx, 0, 70)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	require.Contains(t, err.Error(), "2 per 60s")
	require.Equal(t, -1, s.ActiveSchedule(s.snap.Load().policies[1]))

	// 22:00: the night period, 5 a minute. Periods start on a whole minute,
	// so a 1-minute window never straddles a switch.
	c.advance(60)
	require.Equal(t, 0, s.ActiveSchedule(s.snap.Load().policies[1]))
	for i := 0; i < 5; i++ {
		require.NoError(t, s.Admit(ctx, 0, 70), "night request %d", i+1)
	}
	err = s.Admit(ctx, 0, 70)
	require.ErrorIs(t, err, service.ErrGatexRateLimited)
	require.Contains(t, err.Error(), "5 per 60s")

	// Tokens go to the windows of the rules in force when the request is billed.
	c.advance(60)
	require.NoError(t, s.Admit(ctx, 0, 70))
	s.AddTokens(ctx, 0, 70, 999)
	require.NoError(t, s.Admit(ctx, 0, 70), "999 < the night's 1000")
	s.AddTokens(ctx, 0, 70, 1)
	require.Error(t, s.Admit(ctx, 0, 70))

	// 08:00 the next morning: back to the base rules.
	c.set(time.Date(2026, 12, 8, 8, 0, 0, 0, mustZone(t, "Asia/Shanghai")).Unix())
	require.Equal(t, -1, s.ActiveSchedule(s.snap.Load().policies[1]))
	require.NoError(t, s.Admit(ctx, 0, 70))
	require.NoError(t, s.Admit(ctx, 0, 70))
	require.Error(t, s.Admit(ctx, 0, 70))
}

// Multi-instance: two replicas configured with different TZ settings share
// Redis and the same policy rows. Both read the policy's stored zone, so they
// switch at the same instant and enforce one shared budget.
func TestReplicasWithDifferentTZAgree(t *testing.T) {
	mr := miniredis.RunT(t)
	c := eveningClock(t)
	a := tidalService(t, mr, mustZone(t, "Asia/Shanghai"), c)
	b := tidalService(t, mr, time.UTC, c)
	ctx := context.Background()

	pa, pb := a.snap.Load().policies[1], b.snap.Load().policies[1]
	require.Equal(t, -1, a.ActiveSchedule(pa))
	require.Equal(t, -1, b.ActiveSchedule(pb))
	require.NoError(t, a.Admit(ctx, 0, 70))
	require.NoError(t, b.Admit(ctx, 0, 70))
	require.Error(t, a.Admit(ctx, 0, 70), "one budget across replicas")
	require.Error(t, b.Admit(ctx, 0, 70))

	c.advance(60) // 22:00 Shanghai
	require.Equal(t, 0, a.ActiveSchedule(pa))
	require.Equal(t, 0, b.ActiveSchedule(pb), "a UTC replica switches at the same instant")
	for i := 0; i < 5; i++ {
		s := a
		if i%2 == 1 {
			s = b
		}
		require.NoError(t, s.Admit(ctx, 0, 70), "night request %d", i+1)
	}
	require.Error(t, a.Admit(ctx, 0, 70))
	require.Error(t, b.Admit(ctx, 0, 70))
}

// The switch needs neither Redis nor the database: with Redis down requests
// pass (fail open, as before) and the period still follows the clock.
func TestSwitchNeedsNoStorage(t *testing.T) {
	mr := miniredis.RunT(t)
	c := eveningClock(t)
	s := tidalService(t, mr, time.UTC, c)
	p := s.snap.Load().policies[1]
	mr.Close()
	require.Equal(t, -1, s.ActiveSchedule(p))
	c.advance(60)
	require.Equal(t, 0, s.ActiveSchedule(p))
	require.NoError(t, s.Admit(context.Background(), 0, 70))
}

// A stored zone that no longer resolves drops the periods (read in another
// zone they would switch at the wrong hour, differently per replica) and is
// logged like unusable rules; the base rules still apply.
func TestReloadDropsPeriodsOfAnUnknownZone(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr(), MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	buf := &bytes.Buffer{}
	s := New(db, rdb, Options{Logger: slog.New(slog.NewTextHandler(buf, nil))})

	at := time.Unix(1_700_000_000, 0)
	night := []byte(`[{"name":"夜间","days":[1,2,3,4,5,6,7],"start":"22:00","end":"08:00","request_rules":[{"limit":5,"window_seconds":60}],"token_rules":[]}]`)
	expectSnapshot(mock, sqlmock.NewRows(policyColumns).
		AddRow(1, "ok", "", []byte(`[{"limit":2,"window_seconds":60}]`), []byte(`[]`), night, "Asia/Shanghai", false, at, at).
		AddRow(2, "bad zone", "", []byte(`[{"limit":2,"window_seconds":60}]`), []byte(`[]`), night, "Mars/Olympus", false, at, at).
		AddRow(3, "bad periods", "", []byte(`[{"limit":2,"window_seconds":60}]`), []byte(`[]`), []byte(`[{"days":[]}]`), "UTC", false, at, at))
	require.NoError(t, s.Reload(context.Background()))
	snap := s.snap.Load()
	require.Len(t, snap.policies[1].Schedules, 1)
	require.Equal(t, "Asia/Shanghai", snap.policies[1].loc.String())
	require.Empty(t, snap.policies[2].Schedules)
	require.Equal(t, []Rule{{2, 60}}, snap.policies[2].Rules.Request, "the base rules still apply")
	require.Empty(t, snap.policies[3].Schedules)
	require.Equal(t, 2, strings.Count(buf.String(), "unusable stored rules"))
	require.NoError(t, mock.ExpectationsWereMet())
}
