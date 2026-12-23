//go:build integration

// The business board reads (docs/gatex/design/business-token-board.md 8.1): the
// window cut, the unique onboarded predicate and its fallback, the department
// roll-up with zero-usage teams, the key/application and user rankings with
// their model breakdown, the two token reuse rates and the time zone buckets.
// The data path is real: usage_logs, the team tree and the keys are seeded with
// SQL (as pivot_test.go and ranking_test.go do).
package usage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

// bizLocation is the zone of every bucket of these tests.
func bizLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	return loc
}

// bizWindow is the finished window [start, end) in loc compared with the
// stretch of the same length right before it.
func bizWindow(loc *time.Location, start, end time.Time) usage.BusinessWindow {
	return usage.BusinessWindow{
		Period: "custom", Start: start, End: end, EffectiveEnd: end,
		PrevStart: start.Add(-end.Sub(start)), PrevEnd: start, PrevEffectiveEnd: start,
		Loc: loc,
	}
}

// bizUse seeds one usage_logs row of a key: tokens (input, output, cache
// creation, cache read), cost, duration and model.
func (e *env) bizUse(native, key int64, model string, tok [4]int, cost float64, duration int, at time.Time) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens,
  cache_creation_tokens, cache_read_tokens, actual_cost, total_cost, duration_ms, created_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9,$10,$11)`,
		native, key, e.acct, model, tok[0], tok[1], tok[2], tok[3], cost, duration, at)
	require.NoError(e.t, err)
}

// bizAdmin makes an upstream user an administrator, as the upstream console can.
func (e *env) bizAdmin(native int64) {
	e.t.Helper()
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role = 'admin' WHERE id = $1`, native)
	require.NoError(e.t, err)
}

// bizApp names the application of a key (gatex_api_key_apps).
func (e *env) bizApp(key int64, name string) {
	e.t.Helper()
	_, err := e.db.Exec(`INSERT INTO gatex_api_key_apps (api_key_id, app_name) VALUES ($1, $2)
ON CONFLICT (api_key_id) DO UPDATE SET app_name = EXCLUDED.app_name`, key, name)
	require.NoError(e.t, err)
}

func bizPlatform() usage.BusinessScope { return usage.BusinessScope{Platform: true} }

// bizTeamScope is a team administrator's scope over a team and its subtree.
func bizTeamScope(team *domain.Team, subtree bool) usage.BusinessScope {
	return usage.BusinessScope{ActorScopePath: team.Path, TeamID: team.ID, Subtree: subtree}
}

// Test 7: the token identity and the two reuse rates. One row carries the
// document's sample numbers: 3,120 new input tokens (3,000 uncached + 120 cache
// writes), 3,480 cache reads and 446 output tokens.
func TestBusinessSummaryTokenIdentityAndReuseRates(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann-prod", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	at := start.Add(36 * time.Hour)
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{3000, 446, 120, 3480}, 4, 1200, at)

	w := bizWindow(loc, start, end)
	res, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.Equal(t, "Asia/Shanghai", res.Timezone)
	require.False(t, res.Window.IsPartial)
	require.False(t, res.SnapshotAt.IsZero())
	require.Equal(t, time.UTC, res.SnapshotAt.Location())

	totals := res.Totals
	require.EqualValues(t, 1, totals.Requests)
	require.EqualValues(t, 3120, totals.NewInputTokens)
	require.EqualValues(t, 3480, totals.ContextReuseTokens)
	require.EqualValues(t, 446, totals.OutputTokens)
	require.EqualValues(t, 7046, totals.TotalTokens)
	require.Equal(t, totals.TotalTokens, totals.NewInputTokens+totals.ContextReuseTokens+totals.OutputTokens)
	// context_reuse_rate is the input-side rate (cache reads over the whole
	// input: uncached, cache writes and cache reads), context_reuse_share the
	// token-side one.
	require.NotNil(t, totals.ContextReuseRate)
	require.InDelta(t, 3480.0/6600, *totals.ContextReuseRate, 1e-9)
	require.InDelta(t, 0.5272, *totals.ContextReuseRate, 1e-4)
	require.InDelta(t, 3120.0/7046, totals.NewInputShare, 1e-9)
	require.InDelta(t, 3480.0/7046, totals.ContextReuseShare, 1e-9)
	require.InDelta(t, 446.0/7046, totals.OutputShare, 1e-9)
	require.InDelta(t, 0.4938, totals.ContextReuseShare, 1e-4)
	require.InDelta(t, 1, totals.NewInputShare+totals.ContextReuseShare+totals.OutputShare, 1e-12)
	require.NotNil(t, totals.AvgDurationMs)
	require.InDelta(t, 1200, *totals.AvgDurationMs, 1e-9)
	require.EqualValues(t, 1, totals.DurationSampleCount)
	require.InDelta(t, 4, totals.Cost, 1e-9)

	// No usage in the comparison window: the previous sums are zero, not null.
	require.Zero(t, res.PrevTotals.Requests)
	require.Zero(t, res.PrevTotals.TotalTokens)

	// The model table follows the totals.
	require.Len(t, res.Models, 1)
	model := res.Models[0]
	require.Equal(t, "model-a", model.Model)
	require.EqualValues(t, 7046, model.TotalTokens)
	require.InDelta(t, 1, model.CallShare, 1e-9)
	require.InDelta(t, 1, model.TokenShare, 1e-9)
	require.NotNil(t, model.AvgTokensPerRequest)
	require.InDelta(t, 7046, *model.AvgTokensPerRequest, 1e-9)
	require.NotNil(t, model.ContextReuseRate)
	require.InDelta(t, 3480.0/6600, *model.ContextReuseRate, 1e-9)

	// Adoption: the member is onboarded and active; the request had a duration.
	require.EqualValues(t, 1, res.Adoption.TotalMembers)
	require.EqualValues(t, 1, res.Adoption.ActiveMembers)
	require.EqualValues(t, 1, res.Adoption.ActiveUsersTotal)
	require.EqualValues(t, 1, res.Adoption.CoveredTeams)
	require.EqualValues(t, 1, res.Adoption.ActiveKeys)
	require.EqualValues(t, 0, res.Adoption.NamedKeys)
	require.EqualValues(t, 0, res.Adoption.DistinctApps)
	require.NotNil(t, res.Adoption.Penetration)
	require.InDelta(t, 1, *res.Adoption.Penetration, 1e-9)

	// A request without a duration gives no average and no sample.
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{10, 0, 0, 0}, 1, 0, at.Add(time.Hour))
	res, err = e.svc.BusinessSummary(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.NotNil(t, res.Totals.AvgDurationMs, "the first row still has a duration")
	require.InDelta(t, 1200, *res.Totals.AvgDurationMs, 1e-9)
	require.EqualValues(t, 1, res.Totals.DurationSampleCount)
}

// Test 10: penetration is null without a member, and never above 1 when
// fallback accounts have usage.
func TestBusinessSummaryPenetrationBoundaries(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	w := bizWindow(loc, start, end)

	// An account with usage but no member row: active users without members.
	ghost := e.native(context.Background(), "ghost@native.test")
	key := e.apiKey(ghost, "ghost-key", "sk-ghost-abcdefghijklmnopqrstuvwxyz")
	e.bizUse(ghost, key, "model-a", [4]int{100, 0, 0, 0}, 1, 0, start.Add(time.Hour))

	res, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.Zero(t, res.Adoption.TotalMembers)
	require.Zero(t, res.Adoption.ActiveMembers)
	require.Nil(t, res.Adoption.Penetration, "no member: no penetration, never 0%")
	require.EqualValues(t, 1, res.Adoption.ActiveUsersTotal)

	// One onboarded member, active: the fallback account is not the numerator.
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	e.bizUse(ann.NativeUserID, e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz"),
		"model-a", [4]int{10, 0, 0, 0}, 1, 0, start.Add(2*time.Hour))
	res, err = e.svc.BusinessSummary(context.Background(), bizPlatform(), w)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Adoption.TotalMembers)
	require.EqualValues(t, 1, res.Adoption.ActiveMembers)
	require.EqualValues(t, 2, res.Adoption.ActiveUsersTotal, "both accounts have usage")
	require.NotNil(t, res.Adoption.Penetration)
	require.InDelta(t, 1, *res.Adoption.Penetration, 1e-9)
	require.LessOrEqual(t, res.Adoption.ActiveMembers, res.Adoption.TotalMembers)
	require.LessOrEqual(t, *res.Adoption.Penetration, 1.0)
}

// Test 8: the request size buckets cover every request including the zero-token
// ones, on the exact boundaries of the document.
func TestBusinessSummaryRequestSizeBuckets(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	at := start.Add(24 * time.Hour)
	for _, size := range []int{0, 2000, 2001, 10000, 10001, 50000, 50001} {
		e.bizUse(ann.NativeUserID, key, "model-a", [4]int{size, 0, 0, 0}, 0, 0, at)
	}

	res, err := e.svc.BusinessSummary(context.Background(), bizPlatform(), bizWindow(loc, start, end))
	require.NoError(t, err)
	b := res.RequestSizeBuckets
	require.EqualValues(t, 1, b.Light) // 2000
	require.EqualValues(t, 2, b.Medium)
	require.EqualValues(t, 2, b.Heavy)
	require.EqualValues(t, 1, b.Ultra)
	require.EqualValues(t, 1, b.ZeroTokenRequests)
	require.EqualValues(t, 7, res.Totals.Requests)
	require.Equal(t, res.Totals.Requests, b.Light+b.Medium+b.Heavy+b.Ultra+b.ZeroTokenRequests)
}

// Test 1: a period still running is cut at its effective end — no future day, no
// usage after the cut — and the comparison window is the same elapsed prefix.
func TestBusinessActivityPartialWindowTruncatesAtTheCut(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	prevStart := time.Date(2026, 2, 1, 0, 0, 0, 0, loc)
	cut := time.Date(2026, 3, 3, 12, 0, 0, 0, loc)
	w := usage.BusinessWindow{
		Period: "month", Start: start, End: end, EffectiveEnd: cut, IsPartial: true, ElapsedDays: 3,
		PrevStart: prevStart, PrevEnd: start, PrevEffectiveEnd: prevStart.Add(cut.Sub(start)),
		Loc: loc,
	}
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{100, 0, 0, 0}, 1, 0, start.Add(10*time.Hour))
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{200, 0, 0, 0}, 2, 0, time.Date(2026, 3, 3, 8, 0, 0, 0, loc))
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{400, 0, 0, 0}, 4, 0, time.Date(2026, 3, 5, 8, 0, 0, 0, loc)) // after the cut
	// The comparison window: only its first three days count.
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{70, 0, 0, 0}, 0.7, 0, time.Date(2026, 2, 2, 10, 0, 0, 0, loc))
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{7000, 0, 0, 0}, 70, 0, time.Date(2026, 2, 20, 10, 0, 0, 0, loc))

	ctx := context.Background()
	sum, err := e.svc.BusinessSummary(ctx, bizPlatform(), w)
	require.NoError(t, err)
	require.True(t, sum.Window.IsPartial)
	require.EqualValues(t, 3, sum.Window.ElapsedDays)
	require.EqualValues(t, 2, sum.Totals.Requests, "the row after the cut is not counted")
	require.EqualValues(t, 300, sum.Totals.TotalTokens)
	require.EqualValues(t, 1, sum.PrevTotals.Requests, "the comparison window ends at its prefix")
	require.EqualValues(t, 70, sum.PrevTotals.TotalTokens)

	act, err := e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	require.Len(t, act.Daily, 3, "only the elapsed natural days, no future bar")
	require.Equal(t, "2026-03-01", act.Daily[0].Date)
	require.EqualValues(t, 1, act.Daily[0].Requests)
	require.Equal(t, "2026-03-02", act.Daily[1].Date)
	require.Zero(t, act.Daily[1].Requests, "an elapsed day without usage is a zero bar")
	require.Equal(t, "2026-03-03", act.Daily[2].Date)
	require.EqualValues(t, 1, act.Daily[2].Requests)
	require.NotNil(t, act.PeakDate)
	require.Equal(t, "2026-03-03", *act.PeakDate, "200 tokens on the last elapsed day")

	// Test 2: a finished period compares with the whole period before it.
	finished := bizWindow(loc, start, end)
	sum, err = e.svc.BusinessSummary(ctx, bizPlatform(), finished)
	require.NoError(t, err)
	require.False(t, sum.Window.IsPartial)
	require.EqualValues(t, 3, sum.Totals.Requests, "the whole March window")
	require.EqualValues(t, 2, sum.PrevTotals.Requests, "February in full, not just its first days")
	require.EqualValues(t, 7070, sum.PrevTotals.TotalTokens)
	act, err = e.svc.BusinessActivity(ctx, bizPlatform(), finished)
	require.NoError(t, err)
	require.Len(t, act.Daily, 31)
}

// Test 15: the day, weekday and hour buckets follow the caller's zone, so a
// call just after midnight in Beijing is on the next day (and in hour 0).
func TestBusinessActivityTimeZoneBuckets(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 3, 12, 0, 0, 0, 0, loc)
	// 2026-03-10 23:30 and 2026-03-11 00:30 in Beijing, both 2026-03-10 UTC.
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{10, 0, 0, 0}, 1, 0, time.Date(2026, 3, 10, 15, 30, 0, 0, time.UTC))
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{20, 0, 0, 0}, 2, 0, time.Date(2026, 3, 10, 16, 30, 0, 0, time.UTC))

	act, err := e.svc.BusinessActivity(context.Background(), bizPlatform(), bizWindow(loc, start, end))
	require.NoError(t, err)
	require.Len(t, act.Daily, 11)
	byDate := map[string]usage.BusinessDaily{}
	for _, d := range act.Daily {
		byDate[d.Date] = d
	}
	require.EqualValues(t, 1, byDate["2026-03-10"].Requests)
	require.EqualValues(t, 1, byDate["2026-03-11"].Requests)
	require.EqualValues(t, 2, byDate["2026-03-10"].DAU+byDate["2026-03-11"].DAU)

	require.Len(t, act.Hours, 24)
	require.EqualValues(t, 1, act.Hours[23].Requests)
	require.EqualValues(t, 1, act.Hours[0].Requests)
	require.NotNil(t, act.PeakHour)
	require.Equal(t, 0, *act.PeakHour, "20 tokens at hour 0 beat 10 at hour 23")

	// 2026-03-10 is a Tuesday (2) and 2026-03-11 a Wednesday (3).
	require.Len(t, act.Weekdays, 7)
	for i, wd := range act.Weekdays {
		require.Equal(t, i+1, wd.DOW)
	}
	require.EqualValues(t, 1, act.Weekdays[1].Requests)
	require.EqualValues(t, 1, act.Weekdays[2].Requests)
	require.Zero(t, act.Weekdays[0].Requests)
}

// Test 11: a window without tokens has no peak hour and no peak date (null, not
// midnight), and the weekday and hour series keep their fixed lengths.
func TestBusinessActivityZeroTrafficPeaksAreNull(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	key := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	// Requests without tokens: the peak is still null.
	e.bizUse(ann.NativeUserID, key, "model-a", [4]int{0, 0, 0, 0}, 0, 0, start.Add(time.Hour))

	act, err := e.svc.BusinessActivity(context.Background(), bizPlatform(), bizWindow(loc, start, end))
	require.NoError(t, err)
	require.Nil(t, act.PeakHour)
	require.Nil(t, act.PeakDate)
	require.EqualValues(t, 1, act.PeakDAU, "the account was active, it just spent no token")
	require.Len(t, act.Daily, 7)
	require.Len(t, act.Weekdays, 7)
	require.Len(t, act.Hours, 24)
	require.EqualValues(t, 1, act.Daily[0].Requests)
	require.Zero(t, act.Daily[0].TotalTokens)
}

// Test 9: the activity tiers of the three modes, their exact boundaries, and the
// conservation low + regular + high == active members.
func TestBusinessActivityTiersModes(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	one := e.person(alpha.ID, "one@x.co", "One")
	six := e.person(alpha.ID, "six@x.co", "Six")
	ten := e.person(alpha.ID, "ten@x.co", "Ten")
	e.person(alpha.ID, "idle@x.co", "Idle")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	day := func(n int) time.Time { return start.AddDate(0, 0, n).Add(10 * time.Hour) }
	use := func(m *domain.Member, days int) {
		key := e.apiKey(m.NativeUserID, "k", fmt.Sprintf("sk-tier-%d-%s", m.NativeUserID, strings.Repeat("a", 20)))
		for i := 0; i < days; i++ {
			e.bizUse(m.NativeUserID, key, "model-a", [4]int{10, 0, 0, 0}, 1, 0, day(i))
		}
	}
	use(one, 1)
	use(six, 6)
	use(ten, 10)

	ctx := context.Background()
	w := bizWindow(loc, start, end)
	w.ElapsedDays = 30
	act, err := e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	// The finished window's elapsed days are the caller's; the service trusts
	// them for the mode.
	standard := act.ActivityTiers
	require.Equal(t, usage.BusinessTierStandard, standard.Mode)
	require.Len(t, standard.Tiers, 3)
	require.Equal(t, "low", standard.Tiers[0].Key)
	require.Equal(t, 1, standard.Tiers[0].MinDays)
	require.Equal(t, 2, *standard.Tiers[0].MaxDays)
	require.EqualValues(t, 1, standard.Tiers[0].Users)
	require.Equal(t, "regular", standard.Tiers[1].Key)
	require.Equal(t, 3, standard.Tiers[1].MinDays)
	require.Equal(t, 9, *standard.Tiers[1].MaxDays)
	require.EqualValues(t, 1, standard.Tiers[1].Users, "six days is regular from 15 elapsed days on")
	require.Equal(t, "high", standard.Tiers[2].Key)
	require.Equal(t, 10, standard.Tiers[2].MinDays)
	require.Nil(t, standard.Tiers[2].MaxDays)
	require.EqualValues(t, 1, standard.Tiers[2].Users)
	var active int64
	for _, tier := range standard.Tiers {
		active += tier.Users
		require.InDelta(t, 1.0/3, tier.Share, 1e-9)
	}

	sum, err := e.svc.BusinessSummary(ctx, bizPlatform(), w)
	require.NoError(t, err)
	require.EqualValues(t, active, sum.Adoption.ActiveMembers, "the tiers conserve the active members")
	require.EqualValues(t, 4, sum.Adoption.TotalMembers, "the idle member is onboarded too")
	require.EqualValues(t, 3, sum.Adoption.ActiveMembers)

	// An 8..14 day window: six days is high (never an empty tier).
	w.ElapsedDays = 8
	act, err = e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	medium := act.ActivityTiers
	require.Equal(t, usage.BusinessTierMedium, medium.Mode)
	require.Equal(t, 2, *medium.Tiers[0].MaxDays)
	require.Equal(t, 5, *medium.Tiers[1].MaxDays)
	require.Equal(t, 6, medium.Tiers[2].MinDays)
	require.EqualValues(t, 0, medium.Tiers[1].Users)
	require.EqualValues(t, 2, medium.Tiers[2].Users, "six and ten days")

	// Seven days or fewer: four days is already high.
	w.ElapsedDays = 7
	act, err = e.svc.BusinessActivity(ctx, bizPlatform(), w)
	require.NoError(t, err)
	short := act.ActivityTiers
	require.Equal(t, usage.BusinessTierShort, short.Mode)
	require.Equal(t, 1, *short.Tiers[0].MaxDays)
	require.Equal(t, 3, *short.Tiers[1].MaxDays)
	require.Equal(t, 4, short.Tiers[2].MinDays)
	require.EqualValues(t, 2, short.Tiers[2].Users)
}

// Test 16: the range and query guards, and the team scope (an out-of-scope team
// is not found).
func TestBusinessBoardValidationAndScope(t *testing.T) {
	e := newEnv(t)
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	beta := e.team(root.ID, "beta")
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)
	ctx := context.Background()
	w := bizWindow(loc, start, end)

	bad := w
	bad.Start, bad.EffectiveEnd = end, start
	_, err := e.svc.BusinessSummary(ctx, bizPlatform(), bad)
	require.ErrorIs(t, err, usage.ErrInvalidRange)
	_, err = e.svc.BusinessActivity(ctx, bizPlatform(), bad)
	require.ErrorIs(t, err, usage.ErrInvalidRange)

	tooLarge := bizWindow(loc, start, start.Add(94*24*time.Hour))
	_, err = e.svc.BusinessRankings(ctx, bizPlatform(), tooLarge, usage.BusinessRankingsQuery{})
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
	// The comparison window is bounded too.
	badPrev := w
	badPrev.PrevStart = w.PrevEnd.Add(-94 * 24 * time.Hour)
	_, err = e.svc.BusinessSummary(ctx, bizPlatform(), badPrev)
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)

	longQ := strings.Repeat("x", usage.MaxBusinessQueryLen+1)
	for _, q := range []usage.BusinessRankingsQuery{
		{DeptSort: "size"},
		{KeyMode: "team"},
		{DeptLimit: -1},
		{DeptLimit: usage.MaxBusinessLimit + 1},
		{KeyLimit: usage.MaxBusinessLimit + 1},
		{UserLimit: usage.MaxBusinessLimit + 1},
		{Q: longQ},
	} {
		_, err := e.svc.BusinessRankings(ctx, bizPlatform(), w, q)
		require.ErrorIs(t, err, usage.ErrInvalidBusinessQuery, "%+v", q)
	}
	// The defaults are filled in.
	res, err := e.svc.BusinessRankings(ctx, bizPlatform(), w, usage.BusinessRankingsQuery{})
	require.NoError(t, err)
	require.Equal(t, usage.BusinessKeyModeKey, res.Keys.Mode)

	// A team outside the actor's scope is not found, like a missing one.
	_, err = e.svc.BusinessSummary(ctx, usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: beta.ID, Subtree: true}, w)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.BusinessRankings(ctx, usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: beta.ID, Subtree: true}, w, usage.BusinessRankingsQuery{})
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.BusinessSummary(ctx, usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: 999999}, w)
	require.ErrorIs(t, err, domain.ErrNotFound)
	// A team administrator reading its own team is fine.
	_, err = e.svc.BusinessSummary(ctx, bizTeamScope(alpha, true), w)
	require.NoError(t, err)
}

// boardFixture: the team tree root > (alpha > sub, beta, legal), the onboarded
// members ann and bob (alpha), cat (sub), dan (beta), idle (legal, no usage),
// boss (root, an upstream admin), adm (alpha, an upstream admin), gone (alpha,
// removed) and the account ghost, which has no member row.
//
// Usage in the window: ann 100, bob 200, cat 400, dan 50, boss 30, adm 1000,
// gone 10, ghost 5 tokens — so the platform sees 1,795 tokens in 8 requests and
// a team administrator of alpha sees 710 in 4 (no upstream admin, no ghost).
type boardFixture struct {
	e                             *env
	loc                           *time.Location
	root, alpha, beta, legal, sub *domain.Team
	ann, bob, cat, dan            *domain.Member
	boss, adm, gone, idle         *domain.Member
	ghost                         int64
	keys                          map[int64]int64 // native user id -> key
	window                        usage.BusinessWindow
}

func newBoardFixture(t *testing.T) *boardFixture {
	e := newEnv(t)
	ctx := context.Background()
	f := &boardFixture{e: e, loc: bizLocation(t), keys: map[int64]int64{}}
	f.root = e.team(0, "")
	f.alpha = e.team(f.root.ID, "alpha")
	f.beta = e.team(f.root.ID, "beta")
	f.legal = e.team(f.root.ID, "legal")
	f.sub = e.team(f.alpha.ID, "sub")
	f.ann = e.person(f.alpha.ID, "ann@x.co", "Ann")
	f.bob = e.person(f.alpha.ID, "bob@x.co", "Bob")
	f.cat = e.person(f.sub.ID, "cat@x.co", "Cat")
	f.dan = e.person(f.beta.ID, "dan@x.co", "Dan")
	f.idle = e.person(f.legal.ID, "idle@x.co", "Idle")
	f.boss = e.person(f.root.ID, "boss@x.co", "Boss")
	f.adm = e.person(f.alpha.ID, "adm@x.co", "Adm")
	f.gone = e.person(f.alpha.ID, "gone@x.co", "Gone")
	f.ghost = e.native(ctx, "ghost@native.test")
	e.bizAdmin(f.boss.NativeUserID)
	e.bizAdmin(f.adm.NativeUserID)

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, f.loc)
	f.window = bizWindow(f.loc, start, time.Date(2026, 4, 1, 0, 0, 0, 0, f.loc))
	at := start.Add(36 * time.Hour)
	for _, x := range []struct {
		name   string
		native int64
		tokens int
		cost   float64
	}{
		{"ann", f.ann.NativeUserID, 100, 1},
		{"bob", f.bob.NativeUserID, 200, 2},
		{"cat", f.cat.NativeUserID, 400, 4},
		{"dan", f.dan.NativeUserID, 50, 0.5},
		{"boss", f.boss.NativeUserID, 30, 0.3},
		{"adm", f.adm.NativeUserID, 1000, 10},
		{"gone", f.gone.NativeUserID, 10, 0.1},
		{"ghost", f.ghost, 5, 0.05},
	} {
		key := e.apiKey(x.native, "key-"+x.name, fmt.Sprintf("sk-%s-%s", x.name, strings.Repeat("k", 24)))
		f.keys[x.native] = key
		e.bizUse(x.native, key, "model-a", [4]int{x.tokens, 0, 0, 0}, x.cost, 100, at)
	}
	// idle has a key but no usage.
	f.keys[f.idle.NativeUserID] = e.apiKey(f.idle.NativeUserID, "idle", "sk-"+strings.Repeat("i", 24))
	_, err := e.st.RemoveMember(ctx, f.gone.ID)
	require.NoError(t, err)
	return f
}

// Test 4, 5, 6: the department ranking starts from the onboarded teams (a
// staffed team without usage is listed and leads low_penetration), the fallback
// row takes the removed member's usage, and the items plus the truncation
// account for the whole window without a keyword.
func TestBusinessDepartmentsRanking(t *testing.T) {
	f := newBoardFixture(t)
	e := f.e
	ctx := context.Background()

	rank := func(sc usage.BusinessScope, q usage.BusinessRankingsQuery) *usage.BusinessRankingsResult {
		t.Helper()
		res, err := e.svc.BusinessRankings(ctx, sc, f.window, q)
		require.NoError(t, err)
		return res
	}
	sum, err := e.svc.BusinessSummary(ctx, bizPlatform(), f.window)
	require.NoError(t, err)

	res := rank(bizPlatform(), usage.BusinessRankingsQuery{})
	d := res.Departments
	require.EqualValues(t, 8, d.Totals.Requests)
	require.EqualValues(t, 1795, d.Totals.TotalTokens)
	require.InDelta(t, 17.95, d.Totals.Cost, 1e-9)
	require.False(t, d.Truncated)
	require.Nil(t, d.Others)
	require.Equal(t, 4, d.TotalDepartments, "alpha, beta, legal and the root's own members")
	require.Len(t, d.Items, 5, "the four departments and the fallback")

	byCode := map[string]usage.BusinessDepartment{}
	for _, item := range d.Items {
		if item.IsFallback {
			require.Zero(t, item.TeamID)
			continue
		}
		byCode[item.TeamCode] = item
	}
	alpha := byCode["alpha"]
	require.EqualValues(t, f.alpha.ID, alpha.TeamID)
	require.Equal(t, f.alpha.Path, alpha.Path)
	require.EqualValues(t, 1700, alpha.TotalTokens, "ann, bob, cat (sub) and the upstream admin adm")
	require.EqualValues(t, 4, alpha.Requests)
	require.EqualValues(t, 4, alpha.TotalMembers)
	require.EqualValues(t, 4, alpha.ActiveMembers)
	require.NotNil(t, alpha.Penetration)
	require.InDelta(t, 1, *alpha.Penetration, 1e-9)
	require.InDelta(t, 1700.0/1795, alpha.TokenShare, 1e-9)
	require.LessOrEqual(t, len(alpha.TopUsers), 3)
	require.Equal(t, "Adm", alpha.TopUsers[0].DisplayName, "the heaviest user first")
	require.EqualValues(t, 1000, alpha.TopUsers[0].TotalTokens)
	require.Equal(t, "Cat", alpha.TopUsers[1].DisplayName)
	require.Equal(t, []int64{1000, 400, 200}, []int64{alpha.TopUsers[0].TotalTokens, alpha.TopUsers[1].TotalTokens, alpha.TopUsers[2].TotalTokens})

	legal := byCode["legal"]
	require.Zero(t, legal.Requests, "a staffed team without a request is listed")
	require.EqualValues(t, 1, legal.TotalMembers)
	require.Zero(t, legal.ActiveMembers)
	require.NotNil(t, legal.Penetration)
	require.Zero(t, *legal.Penetration)

	// The root's own members (the platform administrator) are a row of their own,
	// otherwise the totals would not add up.
	self := byCode["root"]
	require.True(t, self.IsSelf)
	require.False(t, self.IsFallback)
	require.EqualValues(t, f.root.ID, self.TeamID)
	require.EqualValues(t, 30, self.TotalTokens)

	fallback := d.Items[len(d.Items)-1]
	require.True(t, fallback.IsFallback)
	require.EqualValues(t, 2, fallback.Requests, "the removed member and the account without a member row")
	require.EqualValues(t, 15, fallback.TotalTokens)
	require.Zero(t, fallback.TotalMembers)

	// Conservation without a keyword.
	var requests, tokens int64
	for _, item := range d.Items {
		requests += item.Requests
		tokens += item.TotalTokens
	}
	require.Equal(t, d.Totals.Requests, requests)
	require.Equal(t, d.Totals.TotalTokens, tokens)
	require.Equal(t, sum.Totals.Requests, d.Totals.Requests)
	require.Equal(t, sum.Totals.TotalTokens, d.Totals.TotalTokens)

	// The adoption does not count the removed member nor a fallback account.
	require.EqualValues(t, 7, sum.Adoption.TotalMembers)
	require.EqualValues(t, 6, sum.Adoption.ActiveMembers, "the idle member is onboarded but not active")

	// Test 4: low penetration lists the staffed team without usage first.
	low := rank(bizPlatform(), usage.BusinessRankingsQuery{DeptSort: usage.BusinessDeptSortLowPenetration})
	require.Equal(t, "legal", low.Departments.Items[0].TeamCode)
	require.Zero(t, low.Departments.Items[0].Requests)
	require.NotNil(t, low.Departments.Items[0].Penetration)
	require.Zero(t, *low.Departments.Items[0].Penetration)
	require.True(t, low.Departments.Items[len(low.Departments.Items)-1].IsFallback)

	// Test 5: the limit truncates, Others carries the rest, the sum is exact.
	trunc := rank(bizPlatform(), usage.BusinessRankingsQuery{DeptLimit: 1})
	td := trunc.Departments
	require.True(t, td.Truncated)
	require.NotNil(t, td.Others)
	require.Equal(t, 3, td.Others.TeamCount, "beta, the root's own members and legal")
	var gotReq, gotTok int64
	for i, item := range td.Items {
		if i == len(td.Items)-1 && item.IsFallback {
			continue
		}
		gotReq += item.Requests
		gotTok += item.TotalTokens
	}
	gotReq += td.Others.Requests
	gotTok += td.Others.TotalTokens
	for _, item := range td.Items {
		if item.IsFallback {
			gotReq += item.Requests
			gotTok += item.TotalTokens
		}
	}
	require.Equal(t, td.Totals.Requests, gotReq)
	require.Equal(t, td.Totals.TotalTokens, gotTok)
	require.Equal(t, sum.Totals.TotalTokens, gotTok)

	// A keyword narrows the named departments, never the fallback, and no
	// conservation is claimed (Others is null).
	searched := rank(bizPlatform(), usage.BusinessRankingsQuery{Q: "lega"})
	require.Len(t, searched.Departments.Items, 1)
	require.Equal(t, "legal", searched.Departments.Items[0].TeamCode)
	require.Nil(t, searched.Departments.Others)
	require.False(t, searched.Departments.Truncated)
	require.Equal(t, 1, searched.Departments.TotalDepartments)
	require.Equal(t, sum.Totals.TotalTokens, searched.Departments.Totals.TotalTokens, "the totals do not follow the keyword")

	// Test 16: a team administrator of alpha sees no upstream admin, no ghost
	// and no other team; the removed member stays in the fallback.
	team := rank(bizTeamScope(f.alpha, true), usage.BusinessRankingsQuery{})
	require.EqualValues(t, 4, team.Departments.Totals.Requests)
	require.EqualValues(t, 710, team.Departments.Totals.TotalTokens)
	// The view root is alpha: sub is its child department and alpha's own
	// members are the self row; the removed member is the fallback.
	require.Len(t, team.Departments.Items, 3)
	teamByCode := map[string]usage.BusinessDepartment{}
	for _, item := range team.Departments.Items {
		if !item.IsFallback {
			teamByCode[item.TeamCode] = item
		}
	}
	sub := teamByCode["sub"]
	require.EqualValues(t, f.sub.ID, sub.TeamID)
	require.EqualValues(t, 1, sub.Requests)
	require.EqualValues(t, 400, sub.TotalTokens)
	require.False(t, sub.IsSelf)
	ownSelf := teamByCode["alpha"]
	require.True(t, ownSelf.IsSelf)
	require.EqualValues(t, f.alpha.ID, ownSelf.TeamID)
	require.EqualValues(t, 2, ownSelf.Requests, "ann and bob, not adm (an upstream admin)")
	require.EqualValues(t, 2, ownSelf.TotalMembers)
	teamFallback := team.Departments.Items[len(team.Departments.Items)-1]
	require.True(t, teamFallback.IsFallback)
	require.EqualValues(t, 1, teamFallback.Requests)
	require.EqualValues(t, 10, teamFallback.TotalTokens)

	// Without the subtree only alpha's own members count.
	own := rank(bizTeamScope(f.alpha, false), usage.BusinessRankingsQuery{})
	require.EqualValues(t, 3, own.Departments.Totals.Requests, "ann, bob and the removed member")
	require.Len(t, own.Departments.Items, 2, "the team's own members and the fallback")
	require.True(t, own.Departments.Items[0].IsSelf)
	require.EqualValues(t, f.alpha.ID, own.Departments.Items[0].TeamID)
	require.EqualValues(t, 2, own.Departments.Items[0].Requests)
	require.True(t, own.Departments.Items[1].IsFallback)
}

// Test 12, 13: the key and application rankings, the merge of one application
// name across keys, owners and teams, the editing rule and the folded model
// breakdown.
func TestBusinessKeysRanking(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	beta := e.team(root.ID, "beta")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(beta.ID, "bob@x.co", "Bob")
	dan := e.person(beta.ID, "dan@x.co", "Dan")
	gone := e.person(alpha.ID, "gone@x.co", "Gone")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	window := bizWindow(loc, start, time.Date(2026, 4, 1, 0, 0, 0, 0, loc))
	at := start.Add(36 * time.Hour)

	k1 := e.apiKey(ann.NativeUserID, "ann-prod", "sk-ann1-abcdefghijklmnopqrstuvwx")
	k2 := e.apiKey(bob.NativeUserID, "bob-batch", "sk-bob2-abcdefghijklmnopqrstuvwx")
	k3 := e.apiKey(dan.NativeUserID, "dan-lower", "sk-dan3-abcdefghijklmnopqrstuvwx")
	k4 := e.apiKey(ann.NativeUserID, "", "sk-ann4-abcdefghijklmnopqrstuvwx")
	k5 := e.apiKey(bob.NativeUserID, "", "sk-bob5-abcdefghijklmnopqrstuvwx")
	k6 := e.apiKey(gone.NativeUserID, "gone-old", "sk-gon6-abcdefghijklmnopqrstuvwx")
	k7 := e.apiKey(dan.NativeUserID, "dan-deleted", "sk-dan7-abcdefghijklmnopqrstuvwx")
	e.bizApp(k1, "Report")
	e.bizApp(k2, "Report")
	e.bizApp(k3, "report")

	// k1 carries five models so one of them folds into "__other__".
	e.bizUse(ann.NativeUserID, k1, "m1", [4]int{500, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, k1, "m2", [4]int{400, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, k1, "m3", [4]int{300, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, k1, "m4", [4]int{200, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, k1, "m5", [4]int{100, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, k2, "m1", [4]int{500, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, k2, "m6", [4]int{200, 0, 0, 0}, 1, 0, at)
	e.bizUse(dan.NativeUserID, k3, "m1", [4]int{100, 0, 0, 0}, 1, 0, at)
	e.bizUse(ann.NativeUserID, k4, "m1", [4]int{10, 0, 0, 0}, 1, 0, at)
	e.bizUse(bob.NativeUserID, k5, "m1", [4]int{5, 0, 0, 0}, 1, 0, at)
	e.bizUse(gone.NativeUserID, k6, "m1", [4]int{7, 0, 0, 0}, 1, 0, at)
	e.bizUse(dan.NativeUserID, k7, "m1", [4]int{9, 0, 0, 0}, 1, 0, at)
	// The deleted key keeps its window usage; upstream overwrites its value.
	_, err := e.db.Exec(`UPDATE api_keys SET key = '__deleted__' || id || '__1765090000123456789', deleted_at = NOW() WHERE id = $1`, k7)
	require.NoError(t, err)
	_, err = e.st.RemoveMember(ctx, gone.ID)
	require.NoError(t, err)

	rank := func(q usage.BusinessRankingsQuery) *usage.BusinessRankingsResult {
		t.Helper()
		res, err := e.svc.BusinessRankings(ctx, bizPlatform(), window, q)
		require.NoError(t, err)
		return res
	}
	// The model palette is the window's four heaviest models.
	palette := rank(usage.BusinessRankingsQuery{}).ModelPaletteOrder
	require.Equal(t, []string{"m1", "m2", "m3", "m4"}, palette)

	keys := rank(usage.BusinessRankingsQuery{})
	require.Equal(t, usage.BusinessKeyModeKey, keys.Keys.Mode)
	require.EqualValues(t, 7, keys.Keys.TotalItems)
	require.False(t, keys.Keys.Truncated)
	require.Len(t, keys.Keys.Items, 7)
	require.EqualValues(t, 4, keys.Keys.UnnamedKeyCount, "four keys have no application name")
	byID := map[int64]usage.BusinessKey{}
	for _, item := range keys.Keys.Items {
		byID[item.KeyID] = item
		require.Equal(t, item.TotalTokens, businessBreakdownSum(item.ModelBreakdown), item.KeyName)
		require.NotContains(t, item.MaskedKey, "abcdefghij", "the key value never leaves the database")
	}
	k1Item := byID[k1]
	require.EqualValues(t, 1, k1Item.KeyCount)
	require.Equal(t, []int64{k1}, k1Item.KeyIDs)
	require.Equal(t, teamsvc.MaskKey("sk-ann1-abcdefghijklmnopqrstuvwx"), k1Item.MaskedKey)
	require.Equal(t, "Report", k1Item.AppName)
	require.EqualValues(t, 1, k1Item.OwnerCount)
	require.Equal(t, ann.NativeUserID, k1Item.OwnerUserID)
	require.Equal(t, "Ann", k1Item.OwnerName)
	require.Equal(t, "ann@x.co", k1Item.OwnerEmail)
	require.EqualValues(t, 1, k1Item.TeamCount)
	require.Equal(t, alpha.ID, k1Item.TeamID)
	require.Equal(t, "alpha", k1Item.TeamName)
	require.True(t, k1Item.Editable)
	// One model is outside the palette: it folds into "__other__" and the parts
	// still sum to the row's tokens.
	require.Len(t, k1Item.ModelBreakdown, 5)
	require.Equal(t, usage.BusinessModelOther, k1Item.ModelBreakdown[4].Model)
	require.EqualValues(t, 100, k1Item.ModelBreakdown[4].TotalTokens)
	require.EqualValues(t, 1500, businessBreakdownSum(k1Item.ModelBreakdown))

	// A key of a removed member cannot be edited; a deleted key neither, and it
	// shows no mask at all.
	require.False(t, byID[k6].Editable)
	require.False(t, byID[k7].Editable)
	require.Empty(t, byID[k7].MaskedKey)

	// App mode merges the two keys of one application across owners and teams.
	apps := rank(usage.BusinessRankingsQuery{KeyMode: usage.BusinessKeyModeApp})
	require.Equal(t, usage.BusinessKeyModeApp, apps.Keys.Mode)
	require.EqualValues(t, 6, apps.Keys.TotalItems, "Report, report and the four unnamed keys")
	require.Len(t, apps.Keys.Items, 6)
	reports := 0
	for _, item := range apps.Keys.Items {
		require.Equal(t, item.TotalTokens, businessBreakdownSum(item.ModelBreakdown))
		if item.AppName == "Report" {
			reports++
			require.EqualValues(t, 2, item.KeyCount)
			require.Equal(t, []int64{k1, k2}, item.KeyIDs)
			require.ElementsMatch(t, []string{"ann-prod", "bob-batch"}, item.KeyNames)
			require.Zero(t, item.KeyID, "a merged row has no single key")
			require.Empty(t, item.KeyName)
			require.Empty(t, item.MaskedKey)
			require.EqualValues(t, 2, item.OwnerCount)
			require.Zero(t, item.OwnerUserID)
			require.Empty(t, item.OwnerName)
			require.EqualValues(t, 2, item.TeamCount, "Ann is in alpha, Bob in beta")
			require.Zero(t, item.TeamID)
			require.False(t, item.Editable, "several keys: edit them one by one")
			require.EqualValues(t, 2200, item.TotalTokens)
			require.EqualValues(t, 7, item.Requests)
			// m1, m2, m3 and m4 are the palette; m5 and m6 fold together.
			require.Len(t, item.ModelBreakdown, 5)
			require.Equal(t, usage.BusinessModelOther, item.ModelBreakdown[4].Model)
			require.EqualValues(t, 300, item.ModelBreakdown[4].TotalTokens)
		}
	}
	require.Equal(t, 1, reports, "the lower-case application name is a group of its own")

	// A single key of one application keeps its mask and stays editable.
	singles := 0
	for _, item := range apps.Keys.Items {
		if item.KeyCount == 1 && item.AppName == "report" {
			singles++
			require.EqualValues(t, k3, item.KeyID)
			require.Equal(t, teamsvc.MaskKey("sk-dan3-abcdefghijklmnopqrstuvwx"), item.MaskedKey)
			require.True(t, item.Editable)
		}
		if item.KeyCount == 1 && item.AppName == "" {
			require.NotZero(t, item.KeyID, "an unnamed key is a group of its own")
		}
	}
	require.Equal(t, 1, singles)

	// The limit truncates the groups, not the totals of the window.
	limited := rank(usage.BusinessRankingsQuery{KeyMode: usage.BusinessKeyModeApp, KeyLimit: 2})
	require.True(t, limited.Keys.Truncated)
	require.Len(t, limited.Keys.Items, 2)
	require.EqualValues(t, 6, limited.Keys.TotalItems)
	require.Equal(t, "Report", limited.Keys.Items[0].AppName)
	require.EqualValues(t, 2200, limited.Keys.Items[0].TotalTokens)

	// Key mode never merges: every key is a row of its own.
	byKey := rank(usage.BusinessRankingsQuery{KeyLimit: 2})
	require.True(t, byKey.Keys.Truncated)
	require.EqualValues(t, 7, byKey.Keys.TotalItems)
	require.EqualValues(t, 1500, byKey.Keys.Items[0].TotalTokens)

	// The keyword selects the groups by key name, application or owner; a
	// selected application keeps the usage of every key it carries.
	search := rank(usage.BusinessRankingsQuery{KeyMode: usage.BusinessKeyModeApp, Q: " bob "})
	require.Len(t, search.Keys.Items, 2, "the Report application and Bob's unnamed key")
	require.Equal(t, "Report", search.Keys.Items[0].AppName)
	require.EqualValues(t, 2, search.Keys.Items[0].KeyCount)
	require.EqualValues(t, 2200, search.Keys.Items[0].TotalTokens, "a selected application keeps all its keys' usage")
	require.EqualValues(t, 2200, businessBreakdownSum(search.Keys.Items[0].ModelBreakdown))
	require.EqualValues(t, 2, search.Keys.TotalItems, "the count follows the keyword")
	require.Empty(t, rank(usage.BusinessRankingsQuery{Q: "sk-ann1"}).Keys.Items, "never the key value")
}

// businessBreakdownSum is the tokens of a model breakdown.
func businessBreakdownSum(models []usage.BusinessModelTokens) int64 {
	var sum int64
	for _, m := range models {
		sum += m.TotalTokens
	}
	return sum
}

// Test 13, 14: the user ranking with its real model breakdown, active days and
// the concentration shares that do not follow the keyword.
func TestBusinessUsersRanking(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	loc := bizLocation(t)
	root := e.team(0, "")
	alpha := e.team(root.ID, "alpha")
	ann := e.person(alpha.ID, "ann@x.co", "Ann")
	bob := e.person(alpha.ID, "bob@x.co", "Bob")
	cat := e.person(alpha.ID, "cat@x.co", "Cat")
	dave := e.person(alpha.ID, "dave@x.co", "Dave")
	erin := e.person(alpha.ID, "erin@x.co", "Erin")
	frank := e.person(alpha.ID, "frank@x.co", "Frank")
	ghost := e.native(ctx, "ghost@native.test")

	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)
	window := bizWindow(loc, start, time.Date(2026, 4, 1, 0, 0, 0, 0, loc))
	at := start.Add(36 * time.Hour)

	// ann: five models over three days, 100 tokens.
	annKey := e.apiKey(ann.NativeUserID, "ann", "sk-ann-abcdefghijklmnopqrstuvwxyz")
	for i, tokens := range []int{40, 25, 15, 12, 8} {
		e.bizUse(ann.NativeUserID, annKey, "m"+string(rune('1'+i)), [4]int{tokens, 0, 0, 0}, 1, 0,
			at.Add(time.Duration(i%3)*24*time.Hour))
	}
	use := func(native int64, model string, tokens int) {
		e.seq++
		key := e.apiKey(native, "k", fmt.Sprintf("sk-user-%d-%d-%s", native, e.seq, strings.Repeat("u", 20)))
		e.bizUse(native, key, model, [4]int{tokens, 0, 0, 0}, 1, 0, at)
	}
	use(bob.NativeUserID, "m1", 60)
	use(bob.NativeUserID, "m6", 30)
	use(cat.NativeUserID, "m1", 80)
	use(dave.NativeUserID, "m2", 70)
	use(erin.NativeUserID, "m3", 60)
	use(frank.NativeUserID, "m1", 10)
	use(ghost, "m2", 20)

	rank := func(q usage.BusinessRankingsQuery) *usage.BusinessRankingsResult {
		t.Helper()
		res, err := e.svc.BusinessRankings(ctx, bizPlatform(), window, q)
		require.NoError(t, err)
		return res
	}
	res := rank(usage.BusinessRankingsQuery{})
	users := res.Users
	require.Equal(t, 7, users.TotalUsers)
	require.False(t, users.Truncated)
	require.Len(t, users.Items, 7)
	require.Equal(t, ann.NativeUserID, users.Items[0].NativeUserID)
	// 400 of 430 tokens are in the top five accounts.
	require.InDelta(t, 400.0/430, users.Top5TokenShare, 1e-9)
	require.InDelta(t, 1, users.Top10TokenShare, 1e-9)

	top := users.Items[0]
	require.Equal(t, ann.ID, top.MemberID)
	require.Equal(t, "Ann", top.DisplayName)
	require.Equal(t, "ann@x.co", top.Email)
	require.Equal(t, alpha.ID, top.TeamID)
	require.Equal(t, "alpha", top.TeamName)
	require.False(t, top.IsFallback)
	require.EqualValues(t, 100, top.TotalTokens)
	require.EqualValues(t, 5, top.Requests)
	require.Equal(t, 3, top.ActiveDays)
	require.Equal(t, 5, top.ModelCount)
	require.EqualValues(t, 100, businessBreakdownSum(top.ModelBreakdown))
	require.Len(t, top.ModelBreakdown, 4, "three models of the palette plus __other__")
	require.Equal(t, usage.BusinessModelOther, top.ModelBreakdown[3].Model)
	require.EqualValues(t, 20, top.ModelBreakdown[3].TotalTokens, "m4 and m5 folded")
	require.NotNil(t, top.AvgTokensPerRequest)
	require.InDelta(t, 20, *top.AvgTokensPerRequest, 1e-9)

	// The account without a member row is the fallback row.
	var fallback *usage.BusinessUser
	for i := range users.Items {
		if users.Items[i].NativeUserID == ghost {
			fallback = &users.Items[i]
		}
	}
	require.NotNil(t, fallback)
	require.True(t, fallback.IsFallback)
	require.Zero(t, fallback.MemberID)
	require.Equal(t, "ghost@native.test", fallback.Email)
	require.Zero(t, fallback.TeamID)

	// Test 14: a keyword narrows the rows, never the concentration shares.
	searched := rank(usage.BusinessRankingsQuery{Q: "cat"})
	require.Len(t, searched.Users.Items, 1)
	require.Equal(t, cat.NativeUserID, searched.Users.Items[0].NativeUserID)
	require.Equal(t, 1, searched.Users.TotalUsers)
	require.InDelta(t, res.Users.Top5TokenShare, searched.Users.Top5TokenShare, 1e-9)
	require.InDelta(t, res.Users.Top10TokenShare, searched.Users.Top10TokenShare, 1e-9)
	require.EqualValues(t, 80, searched.Users.Items[0].TotalTokens)
	require.NotNil(t, searched.Users.Items[0].AvgTokensPerRequest)
	require.InDelta(t, 80, *searched.Users.Items[0].AvgTokensPerRequest, 1e-9)
	require.Equal(t, 1, searched.Users.Items[0].ModelCount)
	require.Equal(t, 1, searched.Users.Items[0].ActiveDays)

	// The limit truncates the rows only.
	limited := rank(usage.BusinessRankingsQuery{UserLimit: 2})
	require.True(t, limited.Users.Truncated)
	require.Len(t, limited.Users.Items, 2)
	require.Equal(t, 7, limited.Users.TotalUsers)

	// A team administrator of alpha does not see the account without a member
	// row.
	team, err := e.svc.BusinessRankings(ctx, bizTeamScope(alpha, true), window, usage.BusinessRankingsQuery{})
	require.NoError(t, err)
	require.Equal(t, 6, team.Users.TotalUsers)
	for _, item := range team.Users.Items {
		require.NotEqual(t, ghost, item.NativeUserID)
	}
}

// The JSON contract of the three answers: the field names of the design
// document (4.2, 4.3, 4.4), character for character.
func TestBusinessBoardJSONContract(t *testing.T) {
	keys := func(v any) []string {
		t.Helper()
		b, err := json.Marshal(v)
		require.NoError(t, err)
		var m map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(b, &m))
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	loc := bizLocation(t)
	w := usage.BusinessWindow{Loc: loc}

	require.Equal(t, []string{"effective_end", "elapsed_days", "end", "is_partial", "period", "prev_effective_end",
		"prev_end", "prev_start", "start"}, keys(w))
	require.Equal(t, []string{"adoption", "models", "prev_totals", "request_size_buckets", "snapshot_at",
		"timezone", "totals", "window"}, keys(usage.BusinessSummaryResult{Models: []usage.BusinessModelRow{}}))
	require.Equal(t, []string{"avg_duration_ms", "context_reuse_rate", "context_reuse_share", "context_reuse_tokens",
		"cost", "duration_sample_count", "new_input_share", "new_input_tokens", "output_share", "output_tokens",
		"requests", "total_tokens"}, keys(usage.BusinessTotals{}))
	require.Equal(t, []string{"cost", "requests", "total_tokens"}, keys(usage.BusinessPrevTotals{}))
	require.Equal(t, []string{"active_keys", "active_members", "active_users_total", "covered_teams",
		"distinct_apps", "named_keys", "penetration", "total_members"}, keys(usage.BusinessAdoption{}))
	require.Equal(t, []string{"heavy", "light", "medium", "ultra", "zero_token_requests"}, keys(usage.BusinessRequestSizeBuckets{}))
	require.Equal(t, []string{"avg_duration_ms", "avg_tokens_per_request", "call_share", "context_reuse_rate",
		"cost", "model", "requests", "token_share", "total_tokens"}, keys(usage.BusinessModelRow{}))

	require.Equal(t, []string{"activity_tiers", "daily", "hours", "peak_date", "peak_dau", "peak_hour",
		"timezone", "weekdays", "window"}, keys(usage.BusinessActivityResult{
		Daily: []usage.BusinessDaily{}, Weekdays: []usage.BusinessWeekday{}, Hours: []usage.BusinessHour{},
	}))
	require.Equal(t, []string{"cost", "date", "dau", "requests", "total_tokens"}, keys(usage.BusinessDaily{}))
	require.Equal(t, []string{"mode", "tiers"}, keys(usage.BusinessActivityTiers{}))
	require.Equal(t, []string{"key", "max_days", "min_days", "share", "users"}, keys(usage.BusinessActivityTier{}))
	require.Equal(t, []string{"dow", "requests", "total_tokens"}, keys(usage.BusinessWeekday{}))
	require.Equal(t, []string{"hour", "requests", "total_tokens"}, keys(usage.BusinessHour{}))

	require.Equal(t, []string{"departments", "keys", "model_palette_order", "timezone", "users", "window"},
		keys(usage.BusinessRankingsResult{ModelPaletteOrder: []string{}}))
	require.Equal(t, []string{"items", "others", "total_departments", "totals", "truncated"},
		keys(usage.BusinessDepartments{Items: []usage.BusinessDepartment{}}))
	require.Equal(t, []string{"cost", "requests", "total_tokens"}, keys(usage.BusinessDepartmentTotals{}))
	require.Equal(t, []string{"cost", "requests", "team_count", "total_tokens"}, keys(usage.BusinessDepartmentsOthers{}))
	require.Equal(t, []string{"active_members", "cost", "depth", "is_fallback", "is_self", "path", "penetration",
		"requests", "team_code", "team_id", "team_name", "token_share", "top_users", "total_members", "total_tokens"},
		keys(usage.BusinessDepartment{TopUsers: []usage.BusinessDepartmentUser{}}))
	require.Equal(t, []string{"display_name", "email", "native_user_id", "total_tokens"}, keys(usage.BusinessDepartmentUser{}))
	require.Equal(t, []string{"items", "mode", "total_items", "truncated", "unnamed_key_count"},
		keys(usage.BusinessKeys{Items: []usage.BusinessKey{}}))
	require.Equal(t, []string{"app_name", "cost", "editable", "key_count", "key_id", "key_ids", "key_name",
		"key_names", "masked_key", "model_breakdown", "owner_count", "owner_email", "owner_name", "owner_user_id",
		"requests", "team_count", "team_id", "team_name", "total_tokens"}, keys(usage.BusinessKey{
		KeyIDs: []int64{}, KeyNames: []string{}, ModelBreakdown: []usage.BusinessModelTokens{},
	}))
	require.Equal(t, []string{"model", "total_tokens"}, keys(usage.BusinessModelTokens{}))
	require.Equal(t, []string{"items", "top10_token_share", "top5_token_share", "total_users", "truncated"},
		keys(usage.BusinessUsers{Items: []usage.BusinessUser{}}))
	require.Equal(t, []string{"active_days", "avg_tokens_per_request", "cost", "display_name", "email",
		"is_fallback", "member_id", "model_breakdown", "model_count", "native_user_id", "requests", "team_id",
		"team_name", "total_tokens"}, keys(usage.BusinessUser{ModelBreakdown: []usage.BusinessModelTokens{}}))
}

// The window of a board read, computed once in the usage layer
// (usage.BusinessWindowOf): the cut of a running period, the comparison stretch
// that goes with it, the elapsed natural days and the refusals. No read is made.
func TestBusinessWindowOf(t *testing.T) {
	loc := bizLocation(t)
	at := func(y int, m time.Month, d, h, min, s int) time.Time {
		return time.Date(y, m, d, h, min, s, 0, loc)
	}
	// The 3rd of the month at 10:00: the month is running, cut to the minute,
	// and compared with the first three days of the previous month.
	now := at(2026, time.October, 3, 10, 0, 30)
	month, err := usage.PeriodWindow(usage.PivotPeriodMonth, now, loc)
	require.NoError(t, err)
	w, err := usage.BusinessWindowOf(month.Period, month.Start, month.End, month.PrevStart, month.PrevEnd, now, loc)
	require.NoError(t, err)
	require.True(t, w.IsPartial)
	require.Equal(t, 3, w.ElapsedDays)
	require.Equal(t, at(2026, time.October, 1, 0, 0, 0), w.Start)
	require.Equal(t, at(2026, time.October, 3, 10, 0, 0), w.EffectiveEnd, "cut to the minute")
	require.Equal(t, at(2026, time.September, 3, 10, 0, 0), w.PrevEffectiveEnd,
		"the comparison is the same elapsed stretch of the previous month")

	// A month that ended: whole, and compared with the whole month before it.
	last, err := usage.PeriodWindow(usage.PivotPeriodMonth, at(2026, time.September, 15, 12, 0, 0), loc)
	require.NoError(t, err)
	w, err = usage.BusinessWindowOf(last.Period, last.Start, last.End, last.PrevStart, last.PrevEnd, at(2026, time.October, 20, 9, 0, 0), loc)
	require.NoError(t, err)
	require.False(t, w.IsPartial)
	require.Equal(t, w.End, w.EffectiveEnd)
	require.Equal(t, w.PrevEnd, w.PrevEffectiveEnd)
	require.Equal(t, 30, w.ElapsedDays)

	// A window that has not begun has nothing to compare, and never begins at
	// the snapshot instant itself.
	for _, start := range []time.Time{now, now.Add(time.Hour)} {
		_, err = usage.BusinessWindowOf("custom", start, start.Add(24*time.Hour), start.Add(-48*time.Hour), start.Add(-24*time.Hour), now, loc)
		require.ErrorIs(t, err, usage.ErrInvalidRange, start.String())
	}

	// Both halves are bounded by usage.MaxRange.
	_, err = usage.BusinessWindowOf("custom", now.AddDate(0, 0, -94), now,
		now.AddDate(0, 0, -188), now.AddDate(0, 0, -94), now, loc)
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)

	// The first minute of a day keeps the exact instant: a cut to 00:00:00 would
	// leave today out of the elapsed days (and the daily average with it).
	midnight := at(2026, time.October, 3, 0, 0, 30)
	october, err := usage.PeriodWindow(usage.PivotPeriodMonth, midnight, loc)
	require.NoError(t, err)
	w, err = usage.BusinessWindowOf(october.Period, october.Start, october.End, october.PrevStart, october.PrevEnd, midnight, loc)
	require.NoError(t, err)
	require.Equal(t, midnight, w.EffectiveEnd, "not cut back to midnight")
	require.Equal(t, 3, w.ElapsedDays)

	// A minute later the cut is a cut again.
	minute := at(2026, time.October, 3, 0, 1, 30)
	w, err = usage.BusinessWindowOf(october.Period, october.Start, october.End, october.PrevStart, october.PrevEnd, minute, loc)
	require.NoError(t, err)
	require.Equal(t, at(2026, time.October, 3, 0, 1, 0), w.EffectiveEnd)
	require.Equal(t, 3, w.ElapsedDays)

	// No zone means UTC.
	w, err = usage.BusinessWindowOf(last.Period, last.Start.UTC(), last.End.UTC(),
		last.PrevStart.UTC(), last.PrevEnd.UTC(), at(2026, time.October, 20, 9, 0, 0), nil)
	require.NoError(t, err)
	require.Equal(t, time.UTC, w.Loc)
	require.False(t, w.IsPartial)
}
