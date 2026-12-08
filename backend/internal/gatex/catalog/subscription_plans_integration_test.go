//go:build integration

package catalog_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func ptr(v float64) *float64 { return &v }

// addPlan inserts a subscription plan as the plans API does (gatex_0029): the
// first plan's group is SubscriptionGroupName, the others' their own.
func (e *env) addPlan(name string, tier int, l catalog.Limits) int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`SELECT nextval('gatex_subscription_plans_id_seq')`).Scan(&id))
	var n int
	require.NoError(e.t, e.db.QueryRow(`SELECT COUNT(*) FROM gatex_subscription_plans WHERE group_name = $1`, catalog.SubscriptionGroupName).Scan(&n))
	_, err := e.db.Exec(`INSERT INTO gatex_subscription_plans (id, name, tier, daily_limit, weekly_limit, monthly_limit, group_name)
VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, name, tier, l.Daily, l.Weekly, l.Monthly, catalog.SubscriptionGroupNameFor(id, n == 0))
	require.NoError(e.t, err)
	return id
}

// planGroup is the group recorded for plan id (0: none yet).
func (e *env) planGroup(id int64) int64 {
	e.t.Helper()
	var gid *int64
	require.NoError(e.t, e.db.QueryRow(`SELECT group_id FROM gatex_subscription_plans WHERE id = $1`, id).Scan(&gid))
	if gid == nil {
		return 0
	}
	return *gid
}

func (e *env) driftSet() map[string]bool {
	e.t.Helper()
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(e.t, err)
	got := map[string]bool{}
	for _, x := range ds {
		got[x.Kind+" "+x.Ref+": "+x.Detail] = true
	}
	return got
}

// 订阅套餐: every subscription plan is a group of upstream's subscription type
// serving the same catalog as the public group: allowlist, routes, the
// channel binding, the source accounts. Plans differ in their quota only,
// which is the plan's: made with it, restored when edited upstream.
func TestSubscriptionPlansServeTheSameCatalog(t *testing.T) {
	e := newEnv(t)
	plus := e.addPlan("Plus", 1, catalog.Limits{Daily: ptr(30), Monthly: ptr(600)})
	pro := e.addPlan("Pro", 2, catalog.Limits{Daily: ptr(100)})
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publishOK(gpt.ID)
	_, err := e.svc.CreateAliases(e.ctx, 7, gpt.ID, []string{"gpt-4o-old"})
	require.NoError(t, err)

	st := e.gateway()
	gid, cid := *st.GroupID, *st.ChannelID
	pg, rg := e.planGroup(plus), e.planGroup(pro)
	require.NotZero(t, pg)
	require.NotZero(t, rg)
	require.Equal(t, pg, *st.SubGroupID, "the first plan's group is the gateway's sub_group_id (the version before plans)")
	require.Zero(t, st.PendingPlans)
	pub := e.up.group(gid)
	for _, sid := range []int64{pg, rg} {
		sub := e.up.group(sid)
		require.Equal(t, service.SubscriptionTypeSubscription, sub.SubscriptionType)
		require.Equal(t, service.PlatformComposite, sub.Platform)
		require.True(t, sub.AllowMessagesDispatch)
		require.Equal(t, 1.0, sub.RateMultiplier)
		require.Contains(t, sub.Description, catalog.PublicMarker)
		require.Equal(t, pub.ModelAllowlist, sub.ModelAllowlist)
		require.Equal(t, map[string]string{"gpt-4o": "openai", "gpt-4o-old": "openai"}, e.up.routeMap(sid))
	}
	require.Equal(t, catalog.SubscriptionGroupName, e.up.group(pg).Name)
	require.Equal(t, fmt.Sprintf("%s-%d", catalog.SubscriptionGroupName, pro), e.up.group(rg).Name)
	require.Equal(t, 30.0, *e.up.group(pg).DailyLimitUSD)
	require.Nil(t, e.up.group(pg).WeeklyLimitUSD)
	require.Equal(t, 600.0, *e.up.group(pg).MonthlyLimitUSD)
	require.Equal(t, 100.0, *e.up.group(rg).DailyLimitUSD)
	require.ElementsMatch(t, []int64{gid, pg, rg}, e.up.channel(cid).GroupIDs)
	require.Subset(t, e.up.account(1).GroupIDs, []int64{gid, pg, rg})
	require.Equal(t, []int64{pg, rg}, e.summary().PlanGroupIDs)
	require.Equal(t, pg, e.summary().SubGroupID)
	e.noDrift()

	// The quota is the plan's: edited upstream it is drift, and a run puts it back.
	e.up.editGroup(rg, func(g *service.Group) { g.DailyLimitUSD, g.WeeklyLimitUSD = ptr(999), ptr(5) })
	require.True(t, e.driftSet()[fmt.Sprintf("group %d: quota is daily 999 / weekly 5 / monthly -, the plan's is daily 100 / weekly - / monthly -", rg)])
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Contains(t, res.Changes, fmt.Sprintf("plan Pro group %d settings restored", rg))
	require.Equal(t, 100.0, *e.up.group(rg).DailyLimitUSD)
	require.Nil(t, e.up.group(rg).WeeklyLimitUSD)
	e.noDrift()

	// A plan's quota changed (the plans API) is written by the next run; an
	// unchanged gateway writes nothing.
	_, err = e.db.Exec(`UPDATE gatex_subscription_plans SET daily_limit = NULL, weekly_limit = 200 WHERE id = $1`, plus)
	require.NoError(t, err)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Nil(t, e.up.group(pg).DailyLimitUSD)
	require.Equal(t, 200.0, *e.up.group(pg).WeeklyLimitUSD)
	require.Equal(t, 600.0, *e.up.group(pg).MonthlyLimitUSD)
	writes := e.up.writes.Load()
	res, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, res.Changes)
	require.Equal(t, writes, e.up.writes.Load())

	// Delisting closes every group; republishing opens them all.
	d := e.get(gpt.ID)
	_, err = e.svc.Delist(e.ctx, 8, gpt.ID, d.RowVersion)
	require.NoError(t, err)
	for _, sid := range []int64{pg, rg} {
		require.Equal(t, []string{catalog.NoModelsSentinel}, e.up.group(sid).ModelAllowlist.Models)
		require.Empty(t, e.up.routeMap(sid))
		require.NotContains(t, e.up.account(1).GroupIDs, sid)
	}
	e.publishOK(gpt.ID)
	require.ElementsMatch(t, []string{"gpt-4o", "gpt-4o-old"}, e.up.group(rg).ModelAllowlist.Models)

	// Edited upstream: drift names the plan's group; a run restores it.
	e.up.editGroup(rg, func(g *service.Group) { g.SubscriptionType = service.SubscriptionTypeStandard; g.RateMultiplier = 3 })
	e.up.dropRoute(rg, "gpt-4o")
	e.up.editAccount(1, func(a *service.Account) {
		var keep []int64
		for _, id := range a.GroupIDs {
			if id != rg {
				keep = append(keep, id)
			}
		}
		a.GroupIDs = keep
	})
	got := e.driftSet()
	for _, want := range []string{
		fmt.Sprintf("group %d: subscription type is standard, the plan Pro group is subscription", rg),
		fmt.Sprintf("group %d: rate_multiplier is 3", rg),
		"route gpt-4o: route missing in the plan Pro group",
		"account 1: not in the plan Pro group",
	} {
		require.True(t, got[want], "drift %q missing from %v", want, got)
	}
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	e.noDrift()
	sub := e.up.group(rg)
	require.Equal(t, service.SubscriptionTypeSubscription, sub.SubscriptionType)
	require.Equal(t, 1.0, sub.RateMultiplier)
	require.Equal(t, 100.0, *sub.DailyLimitUSD)
	require.Contains(t, e.up.routeMap(rg), "gpt-4o")
	require.Contains(t, e.up.account(1).GroupIDs, rg)
}

// A plan added to a gateway that serves already: the gateway counts it as
// pending, the next run makes its group and serves the published catalog
// there, the other groups untouched. A group under its name that GateX did not
// make is not taken.
func TestSubscriptionPlanAddedToAnExistingGateway(t *testing.T) {
	e := newEnv(t)
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publishOK(gpt.ID)
	st := e.gateway()
	gid := *st.GroupID
	require.Nil(t, st.SubGroupID, "no plan, no subscription group")
	require.Equal(t, []int64{gid}, e.up.channel(*st.ChannelID).GroupIDs)
	pubBefore := e.up.group(gid)

	plus := e.addPlan("Plus", 1, catalog.Limits{Monthly: ptr(300)})
	require.Equal(t, 1, e.gateway().PendingPlans)
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	sid := e.planGroup(plus)
	require.NotZero(t, sid)
	require.Contains(t, res.Changes, fmt.Sprintf("plan Plus group %d created", sid))
	st = e.gateway()
	require.Zero(t, st.PendingPlans)
	require.Equal(t, sid, *st.SubGroupID)
	require.Equal(t, []string{"gpt-4o"}, e.up.group(sid).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-4o": "openai"}, e.up.routeMap(sid))
	require.Equal(t, 300.0, *e.up.group(sid).MonthlyLimitUSD)
	require.Contains(t, e.up.account(1).GroupIDs, sid)
	require.ElementsMatch(t, []int64{gid, sid}, e.up.channel(*st.ChannelID).GroupIDs)
	require.Equal(t, pubBefore.ModelAllowlist, e.up.group(gid).ModelAllowlist)
	e.noDrift()

	// A recorded group that was deleted upstream is made again under the plan.
	e.up.editGroup(sid, func(g *service.Group) { g.Name = "renamed-away" })
	_, err = e.db.Exec(`UPDATE gatex_subscription_plans SET group_id = NULL WHERE id = $1`, plus)
	require.NoError(t, err)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.NotEqual(t, sid, e.planGroup(plus))
	require.Equal(t, e.planGroup(plus), *e.gateway().SubGroupID)

	// Someone else's group under a plan's group name: refused, named.
	e2 := newEnv(t)
	_, err = e2.up.CreateGroup(e2.ctx, &service.CreateGroupInput{Name: catalog.SubscriptionGroupName, Platform: service.PlatformComposite, RateMultiplier: 1,
		Description: "someone else's"})
	require.NoError(t, err)
	p := e2.addPlan("Plus", 1, catalog.Limits{})
	m := e2.create("gpt-fast", src(1, "gpt-5"))
	d, err := e2.svc.Publish(e2.ctx, 8, m.ID, m.RowVersion)
	require.ErrorIs(t, err, catalog.ErrForeignPublicObject)
	require.Contains(t, d.LastPublishError, "plan Plus group")
	require.Contains(t, e2.gateway().LastError, "plan Plus group")
	require.Zero(t, e2.planGroup(p))
}
