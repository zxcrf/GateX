//go:build integration

// The business board reads (docs/gatex/design/business-token-board.md 8.1): the
// window cut, the unique onboarded predicate, the two token reuse rates and the
// time zone buckets. The data path is real: usage_logs, the team tree and the
// keys are seeded with SQL (as pivot_test.go does).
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

	// The shared semantics of business_metrics.go: the whole input, the mean
	// prompt/output tokens of the requests with usage and the per-million price.
	require.EqualValues(t, 6600, totals.PromptTokens)
	require.NotNil(t, totals.ISL)
	require.InDelta(t, 6600, *totals.ISL, 1e-9)
	require.NotNil(t, totals.OSL)
	require.InDelta(t, 446, *totals.OSL, 1e-9)
	require.NotNil(t, totals.CostPerMillionToken)
	require.InDelta(t, 4e6/7046, *totals.CostPerMillionToken, 1e-9)
	// This row is not streamed and carries no first token: no TTFT sample and no
	// decode sample, so the percentiles and the rate stay null.
	require.Zero(t, totals.TTFTSamples)
	require.Nil(t, totals.TTFTMs)
	require.Nil(t, totals.TTFTP50Ms)
	require.Nil(t, totals.TTFTP90Ms)
	require.Nil(t, totals.OutputTPS)

	// No usage in the comparison window: the previous sums are zero, not null.
	require.Zero(t, res.PrevTotals.Requests)
	require.Zero(t, res.PrevTotals.TotalTokens)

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
	_, err = e.svc.BusinessSummary(ctx, bizPlatform(), tooLarge)
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)
	// The comparison window is bounded too.
	badPrev := w
	badPrev.PrevStart = w.PrevEnd.Add(-94 * 24 * time.Hour)
	_, err = e.svc.BusinessSummary(ctx, bizPlatform(), badPrev)
	require.ErrorIs(t, err, usage.ErrRangeTooLarge)

	// A team outside the actor's scope is not found, like a missing one.
	_, err = e.svc.BusinessSummary(ctx, usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: beta.ID, Subtree: true}, w)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = e.svc.BusinessSummary(ctx, usage.BusinessScope{ActorScopePath: alpha.Path, TeamID: 999999}, w)
	require.ErrorIs(t, err, domain.ErrNotFound)
	// A team administrator reading its own team is fine.
	_, err = e.svc.BusinessSummary(ctx, bizTeamScope(alpha, true), w)
	require.NoError(t, err)
}

// The JSON contract of the two answers: the field names of the design document
// (4.2, 4.3), character for character.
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
	require.Equal(t, []string{"adoption", "prev_totals", "snapshot_at", "timezone", "totals", "window"},
		keys(usage.BusinessSummaryResult{}))
	require.Equal(t, []string{"avg_duration_ms", "context_reuse_rate", "context_reuse_share", "context_reuse_tokens",
		"cost", "cost_per_million_tokens", "duration_sample_count", "isl", "new_input_share", "new_input_tokens",
		"osl", "output_share", "output_tokens", "output_tps", "prompt_tokens", "requests", "total_tokens",
		"ttft_censored", "ttft_ms", "ttft_p50_ms", "ttft_p90_ms", "ttft_samples"}, keys(usage.BusinessTotals{}))
	require.Equal(t, []string{"cost", "cost_per_million_tokens", "isl", "osl", "output_tokens", "output_tps",
		"prompt_tokens", "requests", "total_tokens", "ttft_ms", "ttft_p50_ms", "ttft_p90_ms", "ttft_samples"},
		keys(usage.BusinessPrevTotals{}))
	require.Equal(t, []string{"active_keys", "active_members", "active_users_total", "covered_teams",
		"distinct_apps", "named_keys", "penetration", "total_members"}, keys(usage.BusinessAdoption{}))

	require.Equal(t, []string{"activity_tiers", "daily", "hours", "peak_date", "peak_dau", "peak_hour",
		"timezone", "weekdays", "window"}, keys(usage.BusinessActivityResult{
		Daily: []usage.BusinessDaily{}, Weekdays: []usage.BusinessWeekday{}, Hours: []usage.BusinessHour{},
	}))
	require.Equal(t, []string{"cost", "date", "dau", "output_tokens", "output_tps", "prompt_tokens", "requests",
		"total_tokens", "ttft_ms", "ttft_samples"}, keys(usage.BusinessDaily{}))
	require.Equal(t, []string{"mode", "tiers"}, keys(usage.BusinessActivityTiers{}))
	require.Equal(t, []string{"key", "max_days", "min_days", "share", "users"}, keys(usage.BusinessActivityTier{}))
	require.Equal(t, []string{"dow", "requests", "total_tokens"}, keys(usage.BusinessWeekday{}))
	require.Equal(t, []string{"hour", "requests", "total_tokens"}, keys(usage.BusinessHour{}))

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
