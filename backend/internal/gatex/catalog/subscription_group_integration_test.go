//go:build integration

package catalog_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// 订阅: the catalog is served by two groups, the public group (keys billed
// against the balance) and the subscription group (keys billed against the
// member's subscription quota). Every run keeps them equal: allowlist, routes,
// the channel binding, the source accounts. The subscription group's quota is
// the administrators' and is never written.
func TestSubscriptionGroupServesTheSameCatalog(t *testing.T) {
	e := newEnv(t)
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publishOK(gpt.ID)
	_, err := e.svc.CreateAliases(e.ctx, 7, gpt.ID, []string{"gpt-4o-old"})
	require.NoError(t, err)

	st := e.gateway()
	require.NotNil(t, st.SubGroupID)
	gid, sid, cid := *st.GroupID, *st.SubGroupID, *st.ChannelID
	pub, sub := e.up.group(gid), e.up.group(sid)
	require.Equal(t, catalog.PublicGroupName, pub.Name)
	require.Equal(t, service.SubscriptionTypeStandard, pub.SubscriptionType)
	require.Equal(t, catalog.SubscriptionGroupName, sub.Name)
	require.Equal(t, service.SubscriptionTypeSubscription, sub.SubscriptionType)
	require.Equal(t, service.PlatformComposite, sub.Platform)
	require.True(t, sub.AllowMessagesDispatch)
	require.Equal(t, 1.0, sub.RateMultiplier)
	require.Contains(t, sub.Description, catalog.PublicMarker)
	require.Equal(t, pub.ModelAllowlist, sub.ModelAllowlist)
	require.Equal(t, e.up.routeMap(gid), e.up.routeMap(sid))
	require.Equal(t, map[string]string{"gpt-4o": "openai", "gpt-4o-old": "openai"}, e.up.routeMap(sid))
	require.ElementsMatch(t, []int64{gid, sid}, e.up.channel(cid).GroupIDs)
	require.Subset(t, e.up.account(1).GroupIDs, []int64{gid, sid})
	require.Equal(t, sid, e.summary().SubGroupID)
	e.noDrift()

	// The quota is the administrators': a run leaves it alone.
	daily, monthly := 30.0, 600.0
	e.up.editGroup(sid, func(g *service.Group) { g.DailyLimitUSD, g.MonthlyLimitUSD = &daily, &monthly })
	writes := e.up.writes.Load()
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, res.Changes)
	require.Equal(t, writes, e.up.writes.Load())
	e.noDrift()

	// Delisting closes both groups; republishing opens both.
	d := e.get(gpt.ID)
	_, err = e.svc.Delist(e.ctx, 8, gpt.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, []string{catalog.NoModelsSentinel}, e.up.group(sid).ModelAllowlist.Models)
	require.Empty(t, e.up.routeMap(sid))
	require.NotContains(t, e.up.account(1).GroupIDs, sid)
	e.publishOK(gpt.ID)
	require.ElementsMatch(t, []string{"gpt-4o", "gpt-4o-old"}, e.up.group(sid).ModelAllowlist.Models)

	// Edited upstream: drift names the subscription group; a run restores it,
	// the quota still untouched.
	e.up.editGroup(sid, func(g *service.Group) { g.SubscriptionType = service.SubscriptionTypeStandard; g.RateMultiplier = 3 })
	e.up.dropRoute(sid, "gpt-4o")
	e.up.editAccount(1, func(a *service.Account) {
		var keep []int64
		for _, id := range a.GroupIDs {
			if id != sid {
				keep = append(keep, id)
			}
		}
		a.GroupIDs = keep
	})
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(t, err)
	got := map[string]bool{}
	for _, x := range ds {
		got[x.Kind+" "+x.Ref+": "+x.Detail] = true
	}
	for _, want := range []string{
		fmt.Sprintf("group %d: subscription type is standard, the subscription group is subscription", sid),
		fmt.Sprintf("group %d: rate_multiplier is 3", sid),
		"route gpt-4o: route missing in the subscription group",
		"account 1: not in the subscription group",
	} {
		require.True(t, got[want], "drift %q missing from %+v", want, ds)
	}
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	e.noDrift()
	sub = e.up.group(sid)
	require.Equal(t, service.SubscriptionTypeSubscription, sub.SubscriptionType)
	require.Equal(t, 1.0, sub.RateMultiplier)
	require.Equal(t, 30.0, *sub.DailyLimitUSD)
	require.Equal(t, 600.0, *sub.MonthlyLimitUSD)
	require.Contains(t, e.up.routeMap(sid), "gpt-4o")
	require.Contains(t, e.up.account(1).GroupIDs, sid)
}

// A gateway made before the subscription group existed (gatex_0027): the next
// run makes it and serves the published catalog there, the public group
// untouched; a group under its name that GateX did not make is not taken.
func TestSubscriptionGroupAddedToAnExistingGateway(t *testing.T) {
	e := newEnv(t)
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e.publishOK(gpt.ID)
	st := e.gateway()
	gid, oldSub := *st.GroupID, *st.SubGroupID
	// As before the upgrade: no subscription group.
	_, err := e.db.Exec(`UPDATE gatex_public_gateway SET sub_group_id = NULL, applied_summary = applied_summary - 'sub_group_id' WHERE id = 1`)
	require.NoError(t, err)
	e.up.editGroup(oldSub, func(g *service.Group) { g.Name = "renamed-away" })
	pubBefore := e.up.group(gid)

	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st = e.gateway()
	require.NotNil(t, st.SubGroupID)
	sid := *st.SubGroupID
	require.NotEqual(t, oldSub, sid)
	require.Contains(t, res.Changes, fmt.Sprintf("subscription group %d created", sid))
	require.Equal(t, []string{"gpt-4o"}, e.up.group(sid).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-4o": "openai"}, e.up.routeMap(sid))
	require.Contains(t, e.up.account(1).GroupIDs, sid)
	require.Contains(t, e.up.channel(*st.ChannelID).GroupIDs, sid)
	require.Equal(t, pubBefore.ModelAllowlist, e.up.group(gid).ModelAllowlist)

	// Someone else's group under the subscription name: refused, named.
	e2 := newEnv(t)
	_, err = e2.up.CreateGroup(e2.ctx, &service.CreateGroupInput{Name: catalog.SubscriptionGroupName, Platform: service.PlatformComposite, RateMultiplier: 1,
		Description: "someone else's"})
	require.NoError(t, err)
	m := e2.create("gpt-fast", src(1, "gpt-5"))
	d, err := e2.svc.Publish(e2.ctx, 8, m.ID, m.RowVersion)
	require.ErrorIs(t, err, catalog.ErrForeignPublicObject)
	require.Contains(t, d.LastPublishError, "subscription group")
	require.Contains(t, e2.gateway().LastError, "subscription group")
	require.Nil(t, e2.gateway().SubGroupID)
}
