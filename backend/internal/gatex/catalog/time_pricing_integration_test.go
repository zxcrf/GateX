//go:build integration

package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// 峰谷定价: a model's time pricing is published into its channel price entry
// (and its aliases'), read back without drift, restored when edited upstream,
// and removed with the next version that has none.
func TestPublishCarriesTimePricing(t *testing.T) {
	e := newEnv(t)
	e.serve(1, "deepseek-v4", "gpt-5")
	v := baseVersion
	v.DisplayName = "DeepSeek V4"
	v.Prices.TimePricing = catalog.DeepSeekPeak()
	d, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "deepseek-v4", Platform: "openai", Version: v,
		Sources: []catalog.SourceInput{src(1, "gpt-5")}})
	require.NoError(t, err)
	require.Equal(t, catalog.DeepSeekPeak(), e.get(d.ID).Draft.Prices.TimePricing, "stored with the prices")
	_, err = e.svc.CreateAliases(e.ctx, 7, d.ID, []string{"ds-v4"})
	require.NoError(t, err)
	e.publishOK(d.ID)

	cid := *e.gateway().ChannelID
	entry := func(name string) service.ChannelModelPricing {
		for _, p := range e.up.channel(cid).ModelPricing {
			if p.Models[0] == name {
				return p
			}
		}
		t.Fatalf("no price entry for %s", name)
		return service.ChannelModelPricing{}
	}
	for _, name := range []string{"deepseek-v4", "ds-v4"} {
		tp := entry(name).TimePricing
		require.NotNil(t, tp, name)
		require.Equal(t, "Asia/Shanghai", tp.Timezone)
		require.True(t, tp.WeekdaysOnly)
		require.Equal(t, []service.ChannelTimePricingPeriod{{StartTime: "09:00", EndTime: "12:00", Multiplier: 2}, {StartTime: "14:00", EndTime: "18:00", Multiplier: 2}}, tp.Periods)
		require.InDelta(t, 2.5e-6, *entry(name).InputPrice, 1e-15, "the off-peak price is the base")
	}
	require.Equal(t, catalog.DeepSeekPeak(), e.summary().Pricing["deepseek-v4"].Prices.TimePricing)
	e.noDrift()
	writes := e.up.writes.Load()
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, res.Changes)
	require.Equal(t, writes, e.up.writes.Load(), "nothing to rewrite")

	// Edited upstream: drift on the channel, and 重新对账 puts it back.
	e.up.editChannel(cid, func(c *service.Channel) {
		for i := range c.ModelPricing {
			if c.ModelPricing[i].Models[0] == "deepseek-v4" {
				c.ModelPricing[i].TimePricing = &service.ChannelTimePricing{Timezone: "UTC", Periods: []service.ChannelTimePricingPeriod{{StartTime: "00:00", EndTime: "00:00", Multiplier: 0.5}}}
			}
		}
	})
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(t, err)
	require.Len(t, ds, 1)
	require.Equal(t, "pricing deepseek-v4", ds[0].Kind+" "+ds[0].Ref)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	e.noDrift()
	require.Equal(t, "Asia/Shanghai", entry("deepseek-v4").TimePricing.Timezone)

	// The next version without periods removes them.
	d = e.get(d.ID)
	up := same(d)
	up.Version.Prices.TimePricing = nil
	_, err = e.svc.Update(e.ctx, 7, d.ID, up)
	require.NoError(t, err)
	e.publishOK(d.ID)
	require.Nil(t, entry("deepseek-v4").TimePricing)
	require.Nil(t, entry("ds-v4").TimePricing)
	e.noDrift()

	// Per-request billing takes no periods (upstream refuses them).
	pv := catalog.VersionInput{DisplayName: "x", BillingMode: catalog.BillingPerRequest,
		Prices: catalog.Prices{PerRequestPrice: f(0.1), TimePricing: catalog.DeepSeekPeak()}}
	_, err = e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "img-peak", Platform: "openai", Version: pv})
	var ie *catalog.InputError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prices.time_pricing", ie.Field)
}
