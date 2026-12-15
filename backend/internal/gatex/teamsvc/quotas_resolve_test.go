//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func f64(v float64) *float64 { return &v }

// quotaRow is one live user_platform_quotas row, limits as text ("-" = NULL).
func (k *keyEnv) quotaRows(native int64) []string {
	k.t.Helper()
	rows, err := k.db.Query(`SELECT platform || ' ' || COALESCE(daily_limit_usd::float8::text, '-') || ' ' || COALESCE(weekly_limit_usd::float8::text, '-') || ' ' ||
  COALESCE(monthly_limit_usd::float8::text, '-') || ' used ' || daily_usage_usd::float8::text || '/' || monthly_usage_usd::float8::text
FROM user_platform_quotas WHERE user_id = $1 AND deleted_at IS NULL ORDER BY platform`, native)
	require.NoError(k.t, err)
	defer func() { _ = rows.Close() }()
	out := []string{}
	for rows.Next() {
		var s string
		require.NoError(k.t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(k.t, rows.Err())
	return out
}

func allPlatforms(native int64) []string {
	out := make([]string, len(service.AllowedQuotaPlatforms))
	for i, p := range service.AllowedQuotaPlatforms {
		out[i] = fmt.Sprintf("%d/%s", native, p)
	}
	return out
}

// Quota writes land on the member's upstream row through upstream's own
// repository, replace the whole set as upstream's handler does, and invalidate
// the quota cache of every platform afterwards.
func TestMemberPlatformQuotasWrite(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	al := k.al.NativeUserID
	_, err := k.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd, monthly_limit_usd, daily_usage_usd, monthly_usage_usd, daily_window_start, monthly_window_start)
VALUES ($1, 'anthropic', 10, 200, 4, 50, NOW(), NOW()), ($1, 'openai', NULL, 0, 0, 0, NULL, NULL)`, al)
	require.NoError(t, err)
	set := func(a teamsvc.Actor, m *domain.MemberDetail, qs ...teamsvc.PlatformQuotaInput) (*teamsvc.MemberLimits, error) {
		if qs == nil {
			qs = []teamsvc.PlatformQuotaInput{}
		}
		return k.svc.SetMemberLimits(bg, a, m.ID, teamsvc.LimitsInput{Quotas: &qs})
	}
	k.cache.takeQuota()

	// A replacement: anthropic keeps its usage and gets new limits, gemini is
	// new, openai is not listed and goes away. The answer is the updated item.
	l, err := set(admA, k.al,
		teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(25), WeeklyLimitUSD: f64(0)},
		teamsvc.PlatformQuotaInput{Platform: "gemini", MonthlyLimitUSD: f64(7.5)})
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic 25 0 - used 4/50", "gemini - - 7.5 used 0/0"}, k.quotaRows(al))
	require.Len(t, l.Quotas, 2)
	require.Equal(t, []any{"anthropic", 25.0, 0.0, 4.0}, []any{l.Quotas[0].Platform, *l.Quotas[0].DailyLimitUSD, *l.Quotas[0].WeeklyLimitUSD, l.Quotas[0].DailyUsageUSD})
	require.Nil(t, l.Quotas[0].MonthlyLimitUSD)
	require.Equal(t, []int{3, 0}, []int{l.Concurrency, l.RPMLimit}, "the request limits were not touched")
	require.ElementsMatch(t, allPlatforms(al), k.cache.takeQuota(), "every platform is invalidated: a replacement can drop one the request did not name")

	// A platform listed with no limit at all is not stored (and removes its row).
	_, err = set(admA, k.al, teamsvc.PlatformQuotaInput{Platform: "anthropic"}, teamsvc.PlatformQuotaInput{Platform: "gemini", MonthlyLimitUSD: f64(7.5)})
	require.NoError(t, err)
	require.Equal(t, []string{"gemini - - 7.5 used 0/0"}, k.quotaRows(al))
	k.cache.takeQuota()

	// Together with request limits: both are stored.
	n := 6
	qs := []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}}
	l, err = k.svc.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: &n, Quotas: &qs})
	require.NoError(t, err)
	require.Equal(t, 6, l.Concurrency)
	require.Equal(t, 6, k.upstream(al).Concurrency)
	require.Equal(t, []string{"openai 1 - - used 0/0"}, k.quotaRows(al))
	k.cache.takeQuota()

	// A failing cache invalidation does not undo or fail the stored write.
	k.cache.quotaErr = errors.New("redis down")
	_, err = set(admA, k.al, teamsvc.PlatformQuotaInput{Platform: "openai", DailyLimitUSD: f64(2)})
	k.cache.quotaErr = nil
	require.NoError(t, err)
	require.Equal(t, []string{"openai 2 - - used 0/0"}, k.quotaRows(al))
	// Once started, the write is not cut short by the request going away ...
	gone, cancel := context.WithCancel(bg)
	cancel()
	_, err = k.svc.SetMemberLimits(gone, admA, k.al.ID, teamsvc.LimitsInput{Quotas: &qs})
	require.ErrorIs(t, err, context.Canceled, "... but a request that is already gone starts nothing")
	require.Equal(t, []string{"openai 2 - - used 0/0"}, k.quotaRows(al))
	k.cache.takeQuota()

	// Refusals: nothing is written, nothing is invalidated.
	tooMany := make([]teamsvc.PlatformQuotaInput, len(service.AllowedQuotaPlatforms)+1)
	for i := range tooMany {
		tooMany[i] = teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(1)}
	}
	for name, c := range map[string]struct {
		a  teamsvc.Actor
		m  *domain.MemberDetail
		qs []teamsvc.PlatformQuotaInput
		is error
	}{
		"own quotas (team admin)": {admA, k.adm, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}}, teamsvc.ErrSelfTarget},
		"sibling team":            {admB, k.al, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}}, domain.ErrNotFound},
		"same person, other team": {admA, k.sameB, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}}, domain.ErrNotFound},
		"plain member":            {k.actor(k.al), k.sameA, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}}, teamsvc.ErrNotTeamAdmin},
		"unknown platform":        {admA, k.al, []teamsvc.PlatformQuotaInput{{Platform: "composite", DailyLimitUSD: f64(1)}}, teamsvc.ErrInvalidInput},
		"empty platform":          {admA, k.al, []teamsvc.PlatformQuotaInput{{DailyLimitUSD: f64(1)}}, teamsvc.ErrInvalidInput},
		"duplicate platform":      {admA, k.al, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(1)}, {Platform: "openai"}}, teamsvc.ErrInvalidInput},
		"negative":                {admA, k.al, []teamsvc.PlatformQuotaInput{{Platform: "openai", WeeklyLimitUSD: f64(-0.01)}}, teamsvc.ErrInvalidInput},
		"infinite":                {admA, k.al, []teamsvc.PlatformQuotaInput{{Platform: "openai", MonthlyLimitUSD: f64(math.Inf(1))}}, teamsvc.ErrInvalidInput},
		"not a number":            {admA, k.al, []teamsvc.PlatformQuotaInput{{Platform: "openai", DailyLimitUSD: f64(math.NaN())}}, teamsvc.ErrInvalidInput},
		"too many":                {admA, k.al, tooMany, teamsvc.ErrInvalidInput},
	} {
		_, err := set(c.a, c.m, c.qs...)
		require.ErrorIs(t, err, c.is, name)
	}
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	_, err = set(admA, k.gone, teamsvc.PlatformQuotaInput{Platform: "openai", DailyLimitUSD: f64(1)})
	require.ErrorIs(t, err, domain.ErrInvalidState)
	require.Equal(t, []string{"openai 2 - - used 0/0"}, k.quotaRows(al))
	require.Empty(t, k.quotaRows(k.adm.NativeUserID))
	require.Empty(t, k.cache.takeQuota())

	// The platform admin may change anyone, a team admin's own row included; an
	// empty list removes every quota.
	_, err = set(k.rootAdm, k.adm, teamsvc.PlatformQuotaInput{Platform: "anthropic", DailyLimitUSD: f64(0)})
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic 0 - - used 0/0"}, k.quotaRows(k.adm.NativeUserID))
	l, err = set(admA, k.al)
	require.NoError(t, err)
	require.Empty(t, l.Quotas)
	require.Empty(t, k.quotaRows(al))

	// A Service built without the quota store says so instead of pretending.
	d := k.deps()
	bare, err := teamsvc.New(k.st, d)
	require.NoError(t, err)
	_, err = bare.SetMemberLimits(bg, admA, k.al.ID, teamsvc.LimitsInput{Quotas: &qs})
	require.ErrorIs(t, err, teamsvc.ErrQuotasUnavailable)
	_, err = bare.ResetMemberQuotaWindow(bg, admA, k.al.ID, "openai", teamsvc.QuotaWindowDaily)
	require.ErrorIs(t, err, teamsvc.ErrQuotasUnavailable)
	d.QuotaCache = k.cache
	_, err = teamsvc.New(k.st, d)
	require.Error(t, err, "a quota cache without the store (or the reverse) is a wiring mistake")
}

func TestMemberQuotaWindowReset(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	al := k.al.NativeUserID
	_, err := k.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd, monthly_limit_usd, daily_usage_usd, monthly_usage_usd, daily_window_start, monthly_window_start)
VALUES ($1, 'anthropic', 10, 200, 4, 50, NOW() - interval '3 hours', NOW() - interval '3 days'), ($2, 'anthropic', 10, NULL, 9, 0, NOW(), NULL)`, al, k.adm.NativeUserID)
	require.NoError(t, err)
	k.cache.takeQuota()

	l, err := k.svc.ResetMemberQuotaWindow(bg, admA, k.al.ID, "anthropic", teamsvc.QuotaWindowDaily)
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic 10 - 200 used 0/50"}, k.quotaRows(al), "only the daily window; limits untouched")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND daily_window_start > NOW() - interval '1 minute'
  AND monthly_window_start < NOW() - interval '2 days'`, al), "the window starts anew")
	require.Len(t, l.Quotas, 1)
	require.Equal(t, []float64{0, 50}, []float64{l.Quotas[0].DailyUsageUSD, l.Quotas[0].MonthlyUsageUSD})
	require.Equal(t, []string{fmt.Sprintf("%d/anthropic", al)}, k.cache.takeQuota(), "that platform's cache only")
	_, err = k.svc.ResetMemberQuotaWindow(bg, k.rootAdm, k.al.ID, "anthropic", teamsvc.QuotaWindowMonthly)
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic 10 - 200 used 0/0"}, k.quotaRows(al))
	k.cache.takeQuota()

	for name, c := range map[string]struct {
		a                teamsvc.Actor
		m                *domain.MemberDetail
		platform, window string
		is               error
	}{
		"no quota for the platform": {admA, k.al, "openai", "daily", teamsvc.ErrQuotaNotFound},
		"no quota at all":           {admA, k.sameA, "anthropic", "daily", teamsvc.ErrQuotaNotFound},
		"unknown platform":          {admA, k.al, "nope", "daily", teamsvc.ErrInvalidInput},
		"unknown window":            {admA, k.al, "anthropic", "hourly", teamsvc.ErrInvalidInput},
		"own quota (team admin)":    {admA, k.adm, "anthropic", "daily", teamsvc.ErrSelfTarget},
		"sibling team":              {admB, k.al, "anthropic", "daily", domain.ErrNotFound},
		"plain member":              {k.actor(k.al), k.sameA, "anthropic", "daily", teamsvc.ErrNotTeamAdmin},
	} {
		_, err := k.svc.ResetMemberQuotaWindow(bg, c.a, c.m.ID, c.platform, c.window)
		require.ErrorIs(t, err, c.is, name)
	}
	require.Empty(t, k.cache.takeQuota())
	require.Equal(t, []string{"anthropic 10 - - used 9/0"}, k.quotaRows(k.adm.NativeUserID), "the team admin's own usage stands")
	_, err = k.svc.ResetMemberQuotaWindow(bg, k.rootAdm, k.adm.ID, "anthropic", teamsvc.QuotaWindowDaily)
	require.NoError(t, err, "the platform admin may")
	require.Equal(t, []string{"anthropic 10 - - used 0/0"}, k.quotaRows(k.adm.NativeUserID))
}

// The platform admin resolves upstream user ids to the person and team behind them.
func TestResolveNativeUsers(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	// A removed member, and a member of a team that is then deleted with its
	// purge interrupted (the row still exists upstream, claimed).
	_, err := k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	leaf := k.team(k.root, "leaf")
	_, lm := k.memberEmail(leaf, "leafy@example.com", domain.RoleTeamMember)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, lm.ID)
	require.NoError(t, err)
	restore := teamsvc.SetPurgeCrashHookForTest(func(int64) error { return errors.New("process died") })
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	// An upstream user GateX does not manage.
	var stranger int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('stranger@upstream.test', 'x', 'user') RETURNING id`).Scan(&stranger))
	_, err = k.db.Exec(`UPDATE gatex_users SET display_name = 'Al Example' WHERE email = 'al@example.com'`)
	require.NoError(t, err)
	alPerson, err := k.st.GetUserByEmail(bg, "al@example.com")
	require.NoError(t, err)

	ids := []int64{k.al.NativeUserID, stranger, k.gone.NativeUserID, k.al.NativeUserID, 999999, lm.NativeUserID, k.adminNID, stranger, 0, -3}
	res, err := k.svc.ResolveNativeUsers(bg, k.rootAdm, ids)
	require.NoError(t, err)
	require.Equal(t, []int64{stranger, 999999, 0, -3}, res.Unknown, "once each, in the order first asked")
	by := map[int64]store.ResolvedNativeUser{}
	for _, r := range res.Resolved {
		by[r.NativeUserID] = r
	}
	require.Len(t, res.Resolved, 4, "duplicates are answered once")
	require.Len(t, by, 4)
	require.Equal(t, store.ResolvedNativeUser{NativeUserID: k.al.NativeUserID, MemberID: k.al.ID, MemberStatus: domain.StatusActive,
		PersonID: alPerson.ID, PersonEmail: "al@example.com", PersonDisplayName: "Al Example",
		TeamID: k.a.ID, TeamCode: "aa", TeamName: k.a.Name, TeamPath: k.a.Path}, by[k.al.NativeUserID])
	g := by[k.gone.NativeUserID]
	require.Equal(t, []any{k.gone.ID, domain.StatusRemoved, false, false, "aa"}, []any{g.MemberID, g.MemberStatus, g.MemberPurged, g.TeamDeleted, g.TeamCode})
	lf := by[lm.NativeUserID]
	require.Equal(t, []any{lm.ID, domain.StatusRemoved, true, true, "leaf", "leafy@example.com"},
		[]any{lf.MemberID, lf.MemberStatus, lf.MemberPurged, lf.TeamDeleted, lf.TeamCode, lf.PersonEmail}, "a deleted team is still resolved, and flagged")
	root := by[k.adminNID]
	require.Equal(t, []any{k.root.ID, k.root.Path, "admin@aistack.gatex"}, []any{root.TeamID, root.TeamPath, root.PersonEmail},
		"the platform admin's own row is a member row of the root team")

	// A deleted person is still resolved, and flagged.
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.al.ID)
	require.NoError(t, err)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, alPerson.ID)
	require.NoError(t, err)
	res, err = k.svc.ResolveNativeUsers(bg, k.rootAdm, []int64{k.al.NativeUserID})
	require.NoError(t, err)
	require.Len(t, res.Resolved, 1)
	require.Equal(t, []any{true, true, "al@example.com"}, []any{res.Resolved[0].PersonDeleted, res.Resolved[0].MemberPurged, res.Resolved[0].PersonEmail})

	// Bounds and emptiness.
	res, err = k.svc.ResolveNativeUsers(bg, k.rootAdm, nil)
	require.NoError(t, err)
	require.Equal(t, &teamsvc.ResolvedNativeUsers{Resolved: []store.ResolvedNativeUser{}, Unknown: []int64{}}, res)
	many := make([]int64, teamsvc.MaxResolveIDs+1)
	for i := range many {
		many[i] = k.al.NativeUserID // duplicates count: the bound is on the call
	}
	_, err = k.svc.ResolveNativeUsers(bg, k.rootAdm, many)
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	res, err = k.svc.ResolveNativeUsers(bg, k.rootAdm, many[:teamsvc.MaxResolveIDs])
	require.NoError(t, err)
	require.Len(t, res.Resolved, 1)

	// Platform only: a team admin learns nothing, not even about its own team.
	_, err = k.svc.ResolveNativeUsers(bg, k.actor(k.adm), []int64{k.sameA.NativeUserID})
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)
	_, err = k.svc.ResolveNativeUsers(bg, k.actor(k.sameA), []int64{k.sameA.NativeUserID})
	require.ErrorIs(t, err, teamsvc.ErrForbidden)
}

// The platform admin finds upstream users by the person's display name or
// e-mail, or by the upstream address and username of users GateX does not
// manage; each membership is its own upstream user.
func TestSearchNativeUsers(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	_, err := k.db.Exec(`UPDATE gatex_users SET display_name = '张三丰' WHERE email = 'same@example.com'`)
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE gatex_users SET display_name = 'Al Example' WHERE email = 'al@example.com'`)
	require.NoError(t, err)
	var stranger int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, username, password_hash, role) VALUES ('stranger@upstream.test', 'console_zhang', 'x', 'user') RETURNING id`).Scan(&stranger))

	ids := func(rows []store.NativeUserMatch) []int64 {
		out := make([]int64, len(rows))
		for i, r := range rows {
			out[i] = r.NativeUserID
		}
		return out
	}

	// By display name: the person in two teams is found once per membership, each with its team.
	rows, err := k.svc.SearchNativeUsers(bg, k.rootAdm, "  三丰 ")
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{k.sameA.NativeUserID, k.sameB.NativeUserID}, ids(rows))
	codes := map[string]bool{}
	for _, r := range rows {
		require.Equal(t, []any{"same@example.com", "张三丰", false}, []any{r.PersonEmail, r.PersonDisplayName, r.NativeDeleted})
		require.NotZero(t, r.MemberID)
		codes[r.TeamCode] = true
	}
	require.Equal(t, map[string]bool{"aa": true, "bb": true}, codes)
	byA := rows[0]
	if byA.TeamCode != "aa" {
		byA = rows[1]
	}
	require.Equal(t, "aa-same@example.com", byA.NativeEmail, "the upstream row's own address is given too")

	// Case-insensitive, by the person's e-mail and display name alike.
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "al EXAMPLE")
	require.NoError(t, err)
	require.Equal(t, []int64{k.al.NativeUserID}, ids(rows))
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "AL@example")
	require.NoError(t, err)
	require.Equal(t, []int64{k.al.NativeUserID}, ids(rows))

	// An upstream user GateX does not manage: by its address or username, with no member row.
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "console_zh")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, store.NativeUserMatch{ResolvedNativeUser: store.ResolvedNativeUser{NativeUserID: stranger}, NativeEmail: "stranger@upstream.test"}, rows[0])
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "stranger@")
	require.NoError(t, err)
	require.Equal(t, []int64{stranger}, ids(rows))

	// LIKE metacharacters are literal.
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "%")
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "a_a") // unescaped, it would match "aa-al@…"
	require.NoError(t, err)
	require.Empty(t, rows)

	// A removed member is still found (its calls are listed), after the live ones.
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.sameA.ID)
	require.NoError(t, err)
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "张三丰")
	require.NoError(t, err)
	require.Equal(t, []int64{k.sameB.NativeUserID, k.sameA.NativeUserID}, ids(rows))
	require.Equal(t, domain.StatusRemoved, rows[1].MemberStatus)

	// Nothing asked, nothing found; too long a query is refused; at most MaxNativeUserSearch rows.
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "   ")
	require.NoError(t, err)
	require.Equal(t, []store.NativeUserMatch{}, rows)
	_, err = k.svc.SearchNativeUsers(bg, k.rootAdm, strings.Repeat("张", teamsvc.MaxNativeUserQuery+1))
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	_, err = k.svc.SearchNativeUsers(bg, k.rootAdm, strings.Repeat("张", teamsvc.MaxNativeUserQuery))
	require.NoError(t, err)
	for i := 0; i < teamsvc.MaxNativeUserSearch+5; i++ {
		k.memberEmail(k.a, fmt.Sprintf("bulk%02d@example.com", i), domain.RoleTeamMember)
	}
	rows, err = k.svc.SearchNativeUsers(bg, k.rootAdm, "bulk")
	require.NoError(t, err)
	require.Len(t, rows, teamsvc.MaxNativeUserSearch)

	// Platform only.
	_, err = k.svc.SearchNativeUsers(bg, k.actor(k.adm), "same")
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)
	_, err = k.svc.SearchNativeUsers(bg, k.actor(k.al), "same")
	require.ErrorIs(t, err, teamsvc.ErrForbidden)
}
