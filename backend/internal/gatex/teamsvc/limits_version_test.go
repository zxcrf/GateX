//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (k *keyEnv) limitsOf(a teamsvc.Actor, m *domain.MemberDetail) *teamsvc.MemberLimits {
	k.t.Helper()
	l, err := k.svc.GetMemberLimits(context.Background(), a, m.ID)
	require.NoError(k.t, err)
	return l
}

func quotasOf(qs ...teamsvc.PlatformQuotaInput) *[]teamsvc.PlatformQuotaInput { return &qs }

// The version follows the limits and nothing else.
func TestLimitsVersionFollowsTheLimits(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	al := k.al.NativeUserID
	n := func(v int) *int { return &v }
	set := func(in teamsvc.LimitsInput) string {
		t.Helper()
		l, err := k.svc.SetMemberLimits(bg, admA, k.al.ID, in)
		require.NoError(t, err)
		require.Equal(t, k.limitsOf(admA, k.al).Version, l.Version, "the answer of a change carries the new version")
		return l.Version
	}
	seen := map[string]string{}
	distinct := func(what, v string) {
		t.Helper()
		require.NotEmpty(t, v)
		require.Regexp(t, `^[0-9a-f]{16}$`, v)
		prev, dup := seen[v]
		require.False(t, dup, "%s has the version of %s", what, prev)
		seen[v] = what
	}

	v0 := k.limitsOf(admA, k.al).Version
	distinct("the initial limits", v0)
	require.Equal(t, v0, k.limitsOf(k.rootAdm, k.al).Version, "the same for every viewer")
	// The list and the single read agree.
	ls, _, err := k.svc.ListMemberLimits(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	for _, l := range ls {
		require.Equal(t, k.limitsOf(admA, k.detail(l.Member.ID)).Version, l.Version)
	}
	// Members with the same limits have the same version: it is derived from the values.
	require.Equal(t, v0, k.limitsOf(admA, k.sameA).Version)

	// Every kind of limit change changes it.
	distinct("concurrency", set(teamsvc.LimitsInput{Concurrency: n(9)}))
	distinct("rpm", set(teamsvc.LimitsInput{RPMLimit: n(60)}))
	distinct("a daily quota", set(teamsvc.LimitsInput{Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(10)})}))
	distinct("the daily value", set(teamsvc.LimitsInput{Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(11)})}))
	distinct("daily moved to weekly", set(teamsvc.LimitsInput{Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", WeeklyLimitUSD: f64(11)})}))
	distinct("weekly plus monthly", set(teamsvc.LimitsInput{Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", WeeklyLimitUSD: f64(11), MonthlyLimitUSD: f64(0)})}))
	distinct("another platform", set(teamsvc.LimitsInput{Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "openai", WeeklyLimitUSD: f64(11), MonthlyLimitUSD: f64(0)})}))
	two := set(teamsvc.LimitsInput{Quotas: quotasOf(
		teamsvc.PlatformQuotaInput{Platform: "openai", DailyLimitUSD: f64(1)}, teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(2)})})
	distinct("two platforms", two)
	// Writing the same limits again (in another order) does not.
	require.Equal(t, two, set(teamsvc.LimitsInput{Concurrency: n(9), Quotas: quotasOf(
		teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(2)}, teamsvc.PlatformQuotaInput{Platform: "openai", DailyLimitUSD: f64(1)})}))

	// Usage accumulating, a window moving and a window reset do not change it.
	_, err = k.db.Exec(`UPDATE user_platform_quotas SET daily_usage_usd = 0.75, weekly_usage_usd = 3, monthly_usage_usd = 9,
  daily_window_start = NOW(), weekly_window_start = NOW(), monthly_window_start = NOW(), updated_at = NOW() WHERE user_id = $1`, al)
	require.NoError(t, err)
	used := k.limitsOf(admA, k.al)
	require.Equal(t, two, used.Version)
	require.Equal(t, 0.75, used.Quotas[0].DailyUsageUSD)
	reset, err := k.svc.ResetMemberQuotaWindow(bg, admA, k.al.ID, "anthropic", teamsvc.QuotaWindowDaily)
	require.NoError(t, err)
	require.Equal(t, two, reset.Version, "a reset changes usage, not limits")
	// Neither do the balance, the status or a key of the member.
	k.fund(al, 5)
	require.NoError(t, k.svc.SetMemberStatus(bg, admA, k.al.ID, domain.StatusDisabled))
	require.Equal(t, two, k.limitsOf(admA, k.al).Version)
	// A change made behind GateX's back (the upstream console) is seen as well.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET rpm_limit = 61 WHERE id = $1`, al)
	require.NoError(t, err)
	distinct("an upstream-side change", k.limitsOf(admA, k.al).Version)
	// Removing every quota is not the same as the initial limits only because
	// concurrency and rpm differ; with those back, the version is the initial one.
	back := set(teamsvc.LimitsInput{Concurrency: n(3), RPMLimit: n(0), Quotas: quotasOf()})
	require.Equal(t, v0, back)
}

func TestLimitsVersionGuardsTheWrite(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	al := k.al.NativeUserID
	n := func(v int) *int { return &v }
	stored := func() []any {
		u := k.upstream(al)
		return []any{u.Concurrency, u.RPMLimit, k.quotaRows(al)}
	}
	_, err := k.svc.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{RPMLimit: n(30),
		Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(10)})})
	require.NoError(t, err)
	v1 := k.limitsOf(admA, k.al).Version

	// Somebody else changes the limits; the first editor's version is stale.
	_, err = k.svc.SetMemberLimits(bg, k.rootAdm, k.al.ID, teamsvc.LimitsInput{Concurrency: n(7)})
	require.NoError(t, err)
	before := stored()
	updates := 0
	k.admin.setHooks(nil, func(int64, *service.UpdateUserInput) { updates++ })
	k.cache.takeQuota()
	for name, in := range map[string]teamsvc.LimitsInput{
		"request limits": {Concurrency: n(1), RPMLimit: n(1), Version: v1},
		"quotas":         {Quotas: quotasOf(), Version: v1},
		"both":           {Concurrency: n(2), Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "openai", DailyLimitUSD: f64(5)}), Version: v1},
		"garbage":        {Concurrency: n(2), Version: "not-a-version"},
	} {
		l, err := k.svc.SetMemberLimits(bg, admA, k.al.ID, in)
		require.ErrorIs(t, err, teamsvc.ErrLimitsChanged, name)
		require.Nil(t, l, name)
		var changed *teamsvc.LimitsChangedError
		require.ErrorAs(t, err, &changed, name)
		// The refusal carries the member's CURRENT limits and their version.
		require.Equal(t, []any{k.al.ID, 7, 30, k.limitsOf(admA, k.al).Version}, []any{changed.Current.Member.ID, changed.Current.Concurrency, changed.Current.RPMLimit, changed.Current.Version}, name)
		require.Len(t, changed.Current.Quotas, 1, name)
		require.NotEqual(t, v1, changed.Current.Version)
	}
	require.Equal(t, before, stored(), "nothing was written")
	require.Zero(t, updates, "upstream was not called")
	require.Empty(t, k.cache.takeQuota(), "and no cache was invalidated")

	// With the current version the change goes through, and its answer is the next version.
	cur := k.limitsOf(admA, k.al).Version
	l, err := k.svc.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: n(4), Quotas: quotasOf(), Version: cur})
	require.NoError(t, err)
	require.Equal(t, []any{4, 30, 0}, []any{l.Concurrency, l.RPMLimit, len(l.Quotas)})
	require.NotEqual(t, cur, l.Version)
	require.Equal(t, []any{4, 30, []string{}}, stored())
	// Without a version the change is applied whatever happened in between (as before).
	_, err = k.svc.SetMemberLimits(bg, k.rootAdm, k.al.ID, teamsvc.LimitsInput{RPMLimit: n(99)})
	require.NoError(t, err)
	l, err = k.svc.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: n(5)})
	require.NoError(t, err)
	require.Equal(t, []int{5, 99}, []int{l.Concurrency, l.RPMLimit})

	// The other refusals come first and are unchanged by a version, stale or not.
	for name, c := range map[string]struct {
		a  teamsvc.Actor
		m  *domain.MemberDetail
		in teamsvc.LimitsInput
		is error
	}{
		"own row":       {admA, k.adm, teamsvc.LimitsInput{Concurrency: n(9), Version: v1}, teamsvc.ErrSelfTarget},
		"out of scope":  {k.actor(k.admB), k.al, teamsvc.LimitsInput{Concurrency: n(9), Version: v1}, domain.ErrNotFound},
		"invalid value": {admA, k.al, teamsvc.LimitsInput{Concurrency: n(0), Version: v1}, teamsvc.ErrInvalidInput},
		"version alone": {admA, k.al, teamsvc.LimitsInput{Version: l.Version}, teamsvc.ErrInvalidInput},
	} {
		_, err := k.svc.SetMemberLimits(bg, c.a, c.m.ID, c.in)
		require.ErrorIs(t, err, c.is, name)
		require.NotErrorIs(t, err, teamsvc.ErrLimitsChanged, name)
	}
}

// Changes carrying the same version, at once: exactly one finds it current.
func TestConcurrentLimitChangesWithOneVersion(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	_, second := k.member(k.a, domain.RoleTeamAdmin)
	other := k.actor(second)
	al := k.al.NativeUserID
	for i := 0; i < 15; i++ {
		v := k.limitsOf(admA, k.al).Version
		change := func(a teamsvc.Actor, concurrency int, daily float64) func() error {
			return func() error {
				_, err := k.svc.SetMemberLimits(bg, a, k.al.ID, teamsvc.LimitsInput{Concurrency: &concurrency,
					Quotas: quotasOf(teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: &daily}), Version: v})
				return err
			}
		}
		// Four editors, four different sets of limits (none equal to the current one).
		base := 100 + 10*i
		errs := parallel(change(admA, base+1, 1), change(other, base+2, 2), change(k.rootAdm, base+3, 3), change(admA, base+4, 4))
		won := -1
		for j, err := range errs {
			if err == nil {
				require.Equal(t, -1, won, "iteration %d: more than one change was applied", i)
				won = j
				continue
			}
			require.True(t, errors.Is(err, teamsvc.ErrLimitsChanged), "iteration %d: %v", i, err)
		}
		require.NotEqual(t, -1, won, "iteration %d: nobody won", i)
		// What is stored is the winner's whole change, not a mix of two.
		l := k.limitsOf(admA, k.al)
		require.Equal(t, base+won+1, l.Concurrency, "iteration %d", i)
		require.Len(t, l.Quotas, 1)
		require.Equal(t, float64(won+1), *l.Quotas[0].DailyLimitUSD, "iteration %d: concurrency and quota are from the same change", i)
		require.Equal(t, base+won+1, k.upstream(al).Concurrency)
		require.NotEqual(t, v, l.Version)
	}
}

func TestGetMemberLimitsIsolation(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	k.tamper(k.bad.NativeUserID)
	_, err := k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	_, err = k.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd, daily_usage_usd, daily_window_start) VALUES ($1, 'anthropic', 10, 4, NOW())`, k.dv.NativeUserID)
	require.NoError(t, err)

	l, err := k.svc.GetMemberLimits(bg, admA, k.dv.ID)
	require.NoError(t, err, "a member of a team below")
	require.Equal(t, []any{k.dv.ID, 3, 0, "aa1", 1, 4.0}, []any{l.Member.ID, l.Concurrency, l.RPMLimit, l.Team.Code, len(l.Quotas), l.Quotas[0].DailyUsageUSD})
	own, err := k.svc.GetMemberLimits(bg, admA, k.adm.ID)
	require.NoError(t, err, "reading one's own limits is allowed (changing them is not)")
	require.Equal(t, k.adm.ID, own.Member.ID)
	for name, c := range map[string]struct {
		a  teamsvc.Actor
		m  int64
		is error
	}{
		"sibling team":             {admB, k.al.ID, domain.ErrNotFound},
		"same person, other team":  {admA, k.sameB.ID, domain.ErrNotFound},
		"upstream-admin row":       {admA, k.bad.ID, domain.ErrNotFound},
		"removed member":           {admA, k.gone.ID, domain.ErrNotFound},
		"removed, platform":        {k.rootAdm, k.gone.ID, domain.ErrNotFound},
		"missing":                  {admA, 999999, domain.ErrNotFound},
		"a plain member":           {k.actor(k.al), k.sameA.ID, teamsvc.ErrNotTeamAdmin},
		"a plain member, own row":  {k.actor(k.al), k.al.ID, teamsvc.ErrNotTeamAdmin},
		"a plain member, a secret": {k.actor(k.al), k.ca.ID, teamsvc.ErrNotTeamAdmin},
	} {
		_, err := k.svc.GetMemberLimits(bg, c.a, c.m)
		require.ErrorIs(t, err, c.is, name)
	}
	seen, err := k.svc.GetMemberLimits(bg, k.rootAdm, k.bad.ID)
	require.NoError(t, err, "the platform admin sees the upstream-admin row")
	require.Equal(t, k.bad.ID, seen.Member.ID)
}
