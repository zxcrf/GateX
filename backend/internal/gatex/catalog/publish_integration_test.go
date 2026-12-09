//go:build integration

package catalog_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Publication (slice S2) against an in-memory upstream: catalog state in a
// real database, upstream writes observed and fault-injected.

func (e *env) gateway() *catalog.GatewayState {
	e.t.Helper()
	st, err := e.svc.Gateway(e.ctx)
	require.NoError(e.t, err)
	return st
}

func (e *env) publishOK(id int64) *catalog.Detail {
	e.t.Helper()
	d := e.get(id)
	d, err := e.svc.Publish(e.ctx, 8, id, d.RowVersion)
	require.NoError(e.t, err)
	require.Equal(e.t, catalog.StatusPublished, d.Status)
	require.Empty(e.t, d.PendingAction)
	return d
}

func (e *env) noDrift() {
	e.t.Helper()
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(e.t, err)
	require.Empty(e.t, ds)
}

func (e *env) summary() catalog.Summary {
	e.t.Helper()
	var raw []byte
	require.NoError(e.t, e.db.QueryRow(`SELECT applied_summary FROM gatex_public_gateway WHERE id = 1`).Scan(&raw))
	var s catalog.Summary
	require.NoError(e.t, json.Unmarshal(raw, &s))
	return s
}

func TestPublishThenReconcileIsIdempotent(t *testing.T) {
	e := newEnv(t)
	// The provider mappings already serve every source; the catalog only binds
	// the accounts to the public group.
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	fast := e.create("gpt-fast", src(1, "gpt-5"))
	e.serve(3, "claude-sonnet-5-5", "claude-sonnet-5-5")
	cl, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "claude-sonnet-5-5", Platform: "anthropic",
		Version: catalog.VersionInput{DisplayName: "Claude Sonnet", BillingMode: catalog.BillingPerRequest, Prices: catalog.Prices{PerRequestPrice: f(0.02)}},
		Sources: []catalog.SourceInput{src(3, "claude-sonnet-5-5")}})
	require.NoError(t, err)

	d := e.publishOK(gpt.ID)
	require.NotNil(t, d.PublishedVersionID)
	require.True(t, d.Published.FrozenAt != nil)
	require.NotNil(t, d.PublishedAt)
	e.publishOK(fast.ID)
	e.publishOK(cl.ID)

	st := e.gateway()
	require.NotNil(t, st.GroupID)
	require.NotNil(t, st.ChannelID)
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	require.Empty(t, st.LastError)
	require.Zero(t, st.PendingModels)

	g := e.up.group(*st.GroupID)
	require.Equal(t, service.PlatformComposite, g.Platform)
	require.True(t, g.AllowMessagesDispatch)
	require.Equal(t, 1.0, g.RateMultiplier)
	require.True(t, g.ModelAllowlist.Enabled)
	require.ElementsMatch(t, []string{"claude-sonnet-5-5", "gpt-4o", "gpt-fast"}, g.ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-4o": "openai", "gpt-fast": "openai", "claude-sonnet-5-5": "anthropic"}, e.up.routeMap(*st.GroupID))

	ch := e.up.channel(*st.ChannelID)
	require.True(t, ch.RestrictModels)
	require.Equal(t, service.BillingModelSourceRequested, ch.BillingModelSource)
	require.Equal(t, []int64{*st.GroupID}, ch.GroupIDs, "one channel prices every group (no subscription plan yet)")
	require.Nil(t, st.SubGroupID)
	require.Empty(t, ch.ModelMapping)
	require.Equal(t, []string{"anthropic/claude-sonnet-5-5", "openai/gpt-4o", "openai/gpt-fast"}, e.up.pricedCodes(*st.ChannelID))

	a1 := e.up.account(1)
	require.Contains(t, a1.GroupIDs, *st.GroupID)
	require.Equal(t, map[string]any{"gpt-4o": "gpt-4o-2024-08-06", "gpt-5": "gpt-5", "gpt-*": "gpt-5", "gpt-fast": "gpt-5"}, e.up.mapping(1),
		"the provider's mapping, as it was")
	require.Nil(t, a1.Extra[wsExtraKey], "account extras are the provider's")
	a3 := e.up.account(3)
	require.Contains(t, a3.GroupIDs, *st.GroupID)
	require.Equal(t, map[string]any{"claude-sonnet-5-5": "claude-sonnet-5-5"}, e.up.mapping(3))
	require.Nil(t, a3.Extra[wsExtraKey])
	require.Zero(t, e.up.credWrites.Load(), "account updates carry group ids only")

	// Reconciling again writes nothing and finds nothing to fix.
	writes := e.up.writes.Load()
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, res.Changes)
	require.Equal(t, writes, e.up.writes.Load())
	e.noDrift()

	// A code the provider mapping does not serve is refused before anything is
	// frozen.
	bad, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "sonnet-fast", Platform: "anthropic",
		Version: catalog.VersionInput{DisplayName: "x", BillingMode: catalog.BillingPerRequest, Prices: catalog.Prices{PerRequestPrice: f(0.02)}},
		Sources: []catalog.SourceInput{src(3, "claude-sonnet-5-5")}})
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, bad.ID, bad.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotInProviderMapping)
	var se *catalog.SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 3, se.AccountID)
	bad = e.get(bad.ID)
	require.Nil(t, bad.Draft.FrozenAt)
	require.Empty(t, bad.PendingAction)

	// A token-billed model needs both token prices.
	noPrice := e.create("gpt-noprice", src(1, "gpt-5"))
	_, err = e.db.Exec(`UPDATE gatex_model_versions SET prices = '{"input_price": 0.000001}' WHERE id = $1`, *noPrice.DraftVersionID)
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, noPrice.ID, noPrice.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotPublishable)
	var ie *catalog.InputError
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prices.output_price", ie.Field)

	// ... and both cache prices, so cache tokens are never billed by a guess.
	_, err = e.db.Exec(`UPDATE gatex_model_versions SET prices = '{"input_price": 0.000001, "output_price": 0.000002, "cache_read_price": 0.0000001}' WHERE id = $1`, *noPrice.DraftVersionID)
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, noPrice.ID, noPrice.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotPublishable)
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prices.cache_write_price", ie.Field)
	_, err = e.db.Exec(`UPDATE gatex_model_versions SET prices = '{"input_price": 0.000001, "output_price": 0.000002, "cache_write_price": 0.0000001}' WHERE id = $1`, *noPrice.DraftVersionID)
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, noPrice.ID, noPrice.RowVersion)
	require.ErrorAs(t, err, &ie)
	require.Equal(t, "prices.cache_read_price", ie.Field)
	require.Nil(t, e.get(noPrice.ID).Draft.FrozenAt, "refused before anything is frozen")
}

// An alias written on a model whose queued version cannot be applied: the
// model is still served on its published version, which carries the alias,
// so the write is in effect and is not reported as failed. On a model that is
// not served at all it is.
func TestAliasWriteOnAModelServedOnItsPublishedVersion(t *testing.T) {
	e := newEnv(t)
	m := e.create("gpt-fast", src(1, "gpt-5"))
	e.publishOK(m.ID)
	gid := *e.gateway().GroupID
	// A new version that adds a source whose account fails.
	e.up.broken = map[int64]error{3: errors.New("down")}
	e.acc.put(service.Account{ID: 3, Name: "openai-3", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true})
	e.serve(3, "gpt-fast", "gpt-fast")
	e.serve(3, "gpt-new", "gpt-new")
	in := same(e.get(m.ID))
	srcs := append(*in.Sources, src(3, "gpt-fast"))
	in.Sources = &srcs
	d, err := e.svc.Update(e.ctx, 7, m.ID, in)
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, m.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.Equal(t, catalog.PendingPublish, e.get(m.ID).PendingAction)

	_, err = e.svc.CreateAliases(e.ctx, 8, m.ID, []string{"Fast-Old"})
	require.NoError(t, err, "served on its published version: the alias is in effect")
	require.Equal(t, "openai", e.up.routeMap(gid)["Fast-Old"])
	require.Equal(t, catalog.PendingPublish, e.get(m.ID).PendingAction)
	require.NotEmpty(t, e.get(m.ID).LastPublishError, "the model's own failure still shows")

	// Never published and its only source fails: not served.
	n := e.create("gpt-new", src(3, "gpt-new"))
	_, err = e.svc.Publish(e.ctx, 8, n.ID, n.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	created, err := e.svc.CreateAliases(e.ctx, 8, n.ID, []string{"New-Old"})
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.NotContains(t, e.up.routeMap(gid), "New-Old")

	// The alias moves to the served model: in effect, whatever the old
	// model's own failure (correctness re-review N3).
	require.Len(t, created, 1)
	moved, err := e.svc.UpdateAlias(e.ctx, 8, created[0].ID, created[0].RowVersion, m.ID)
	require.NoError(t, err, "gpt-new's own failure is not this write's")
	require.Equal(t, m.ID, moved.ModelID)
	require.Equal(t, "openai", e.up.routeMap(gid)["New-Old"])
	require.NotEmpty(t, e.get(n.ID).LastPublishError, "it shows on gpt-new")
	// And back: now the model it names is the one not served.
	_, err = e.svc.UpdateAlias(e.ctx, 8, moved.ID, moved.RowVersion, n.ID)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.NotContains(t, e.up.routeMap(gid), "New-Old")
}

func TestPublishPartialFailureRecordsAndRetryConverges(t *testing.T) {
	e := newEnv(t)
	fast := e.create("gpt-fast", src(1, "gpt-5"))
	leak := errors.New("pq: connection refused to 10.1.2.3:5432 password=hunter2")
	e.up.failNext("CreateCompositeRoute", 1, leak)

	d, err := e.svc.Publish(e.ctx, 8, fast.ID, fast.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.NotNil(t, d)
	require.Equal(t, catalog.StatusDraft, d.Status, "not published until upstream has it all")
	require.Nil(t, d.PublishedVersionID)
	require.Equal(t, catalog.PendingPublish, d.PendingAction)
	require.Equal(t, "create route gpt-fast: upstream error", d.LastPublishError)
	require.NotContains(t, d.LastPublishError, "hunter2")
	require.NotNil(t, d.Draft.FrozenAt, "the version was frozen with the intent")

	st := e.gateway()
	require.Equal(t, d.LastPublishError, st.LastError)
	require.Less(t, st.AppliedRev, st.DesiredRev)
	require.Equal(t, 1, st.PendingModels)
	// No rollback: the account was bound, the allowlist was not opened.
	require.Contains(t, e.up.account(1).GroupIDs, *st.GroupID)
	require.Equal(t, []string{catalog.NoModelsSentinel}, e.up.group(*st.GroupID).ModelAllowlist.Models)
	require.Contains(t, e.summary().Accounts, "1", "the bound account is recorded at once")

	// Editing the draft meanwhile starts a new draft; the queued version stays.
	in := same(d)
	in.Version.DisplayName = "renamed"
	d2, err := e.svc.Update(e.ctx, 7, d.ID, in)
	require.NoError(t, err)
	require.NotEqual(t, *d.PendingVersionID, d2.Draft.ID)
	require.Equal(t, *d.PendingVersionID, *d2.PendingVersionID)

	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{d.ID}, res.Published)
	d = e.get(d.ID)
	require.Equal(t, catalog.StatusPublished, d.Status)
	require.Empty(t, d.LastPublishError)
	require.Empty(t, d.PendingAction)
	require.Equal(t, *d2.PendingVersionID, *d.PublishedVersionID)
	require.True(t, catalog.PendingDraft(&d.Model), "the renamed draft waits for its own publication")
	st = e.gateway()
	require.Empty(t, st.LastError)
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	require.Equal(t, []string{"gpt-fast"}, e.up.group(*st.GroupID).ModelAllowlist.Models)
	e.noDrift()

	// Delisting unbinds the account and leaves the provider's mapping alone.
	d, err = e.svc.Delist(e.ctx, 8, d.ID, d.RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusDelisted, d.Status)
	require.NotContains(t, e.up.account(1).GroupIDs, *st.GroupID)
	require.Equal(t, map[string]any{"gpt-4o": "gpt-4o-2024-08-06", "gpt-5": "gpt-5", "gpt-*": "gpt-5", "gpt-fast": "gpt-5"}, e.up.mapping(1))

	// A failure on the first step (the group) is retried the same way.
	e2 := newEnv(t)
	m := e2.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	e2.up.failNext("CreateGroup", 2, errors.New("down"))
	_, err = e2.svc.Publish(e2.ctx, 8, m.ID, m.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	_, err = e2.svc.Reconcile(e2.ctx)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.Nil(t, e2.gateway().GroupID)
	_, err = e2.svc.Reconcile(e2.ctx)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusPublished, e2.get(m.ID).Status)
	e2.noDrift()
}

func TestDelistRemovesFromAllowlistAndRoutes(t *testing.T) {
	e := newEnv(t)
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	fast := e.create("gpt-fast", src(1, "gpt-5"))
	e.serve(3, "claude-sonnet-5-5", "claude-sonnet-5-5")
	cl, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "claude-sonnet-5-5", Platform: "anthropic",
		Version: catalog.VersionInput{DisplayName: "Claude", BillingMode: catalog.BillingPerRequest, Prices: catalog.Prices{PerRequestPrice: f(0.02)}},
		Sources: []catalog.SourceInput{src(3, "claude-sonnet-5-5")}})
	require.NoError(t, err)
	e.publishOK(gpt.ID)
	e.publishOK(fast.ID)
	e.publishOK(cl.ID)
	gid := *e.gateway().GroupID
	cid := *e.gateway().ChannelID

	d, err := e.svc.Delist(e.ctx, 8, fast.ID, e.get(fast.ID).RowVersion)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusDelisted, d.Status)
	require.ElementsMatch(t, []string{"gpt-4o", "claude-sonnet-5-5"}, e.up.group(gid).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-4o": "openai", "claude-sonnet-5-5": "anthropic"}, e.up.routeMap(gid))
	require.Equal(t, []string{"anthropic/claude-sonnet-5-5", "openai/gpt-4o"}, e.up.pricedCodes(cid))
	require.NotContains(t, e.summary().Accounts["1"].Uses, "gpt-fast")
	require.Contains(t, e.up.account(1).GroupIDs, gid, "account 1 still serves gpt-4o")

	// The anthropic model was account 3's only one: it leaves the group.
	_, err = e.svc.Delist(e.ctx, 8, cl.ID, e.get(cl.ID).RowVersion)
	require.NoError(t, err)
	require.NotContains(t, e.up.account(3).GroupIDs, gid)
	require.NotContains(t, e.summary().Accounts, "3")

	// Delisting the last one closes the allowlist (upstream refuses an empty one).
	_, err = e.svc.Delist(e.ctx, 8, gpt.ID, e.get(gpt.ID).RowVersion)
	require.NoError(t, err)
	require.Equal(t, []string{catalog.NoModelsSentinel}, e.up.group(gid).ModelAllowlist.Models)
	require.Empty(t, e.up.routeMap(gid))
	require.Empty(t, e.up.channel(cid).ModelPricing)
	require.NotContains(t, e.up.account(1).GroupIDs, gid)
	require.Equal(t, map[string]any{"gpt-4o": "gpt-4o-2024-08-06", "gpt-5": "gpt-5", "gpt-*": "gpt-5", "gpt-fast": "gpt-5"}, e.up.mapping(1),
		"the provider's mapping is what it was")
	require.Zero(t, e.up.credWrites.Load())
	require.Nil(t, e.up.account(1).Extra[wsExtraKey])
	e.noDrift()

	// Relisted: back in.
	e.publishOK(fast.ID)
	require.Equal(t, []string{"gpt-fast"}, e.up.group(gid).ModelAllowlist.Models)
	require.Contains(t, e.up.account(1).GroupIDs, gid)

	// A model for granted members only stays served upstream (slice S3) but
	// leaves the group allowlist (fail closed); the member grant hook adds it
	// per member.
	fd := e.get(fast.ID)
	fd, err = e.svc.SetAccess(e.ctx, 8, fd.ID, fd.RowVersion, catalog.AccessGranted)
	require.NoError(t, err)
	require.Equal(t, catalog.StatusPublished, fd.Status)
	require.Equal(t, []string{catalog.NoModelsSentinel}, e.up.group(gid).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-fast": "openai"}, e.up.routeMap(gid))
	require.NotEmpty(t, e.up.channel(cid).ModelPricing)
	require.Contains(t, e.up.account(1).GroupIDs, gid)
	e.noDrift()
	_, err = e.svc.SetAccess(e.ctx, 8, fd.ID, fd.RowVersion, catalog.AccessAll)
	require.NoError(t, err)
	require.Equal(t, []string{"gpt-fast"}, e.up.group(gid).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-fast": "openai"}, e.up.routeMap(gid))
}

func TestDriftDetectedAfterUpstreamEdit(t *testing.T) {
	e := newEnv(t)
	gpt := e.create("gpt-4o", src(1, "gpt-4o-2024-08-06"))
	fast := e.create("gpt-fast", src(1, "gpt-5"))
	e.publishOK(gpt.ID)
	e.publishOK(fast.ID)
	e.noDrift()
	st := e.gateway()
	gid, cid := *st.GroupID, *st.ChannelID

	// Admin edits upstream behind GateX's back.
	e.up.editAccount(1, func(a *service.Account) {
		a.Credentials["model_mapping"].(map[string]any)["gpt-fast"] = "gpt-5-mini"
	})
	e.up.editAccount(6, func(a *service.Account) { a.GroupIDs = append(a.GroupIDs, gid) })
	e.up.editGroup(gid, func(g *service.Group) { g.RateMultiplier = 2 })
	e.up.editChannel(cid, func(c *service.Channel) { c.BillingModelSource = service.BillingModelSourceUpstream })
	e.up.dropRoute(gid, "gpt-4o")
	e.up.addRoute(gid, "gpt-extra", "openai")

	writes := e.up.writes.Load()
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(t, err)
	require.Equal(t, writes, e.up.writes.Load(), "the drift check never writes")
	got := map[string]bool{}
	for _, x := range ds {
		got[x.Kind+" "+x.Ref] = true
	}
	for _, want := range []string{"account 1", "account 6", fmt.Sprintf("group %d", gid), fmt.Sprintf("channel %d", cid), "route gpt-4o", "route gpt-extra"} {
		require.True(t, got[want], "drift %q missing from %+v", want, ds)
	}

	// The background watcher only logs.
	ctx, cancel := context.WithTimeout(e.ctx, 200*time.Millisecond)
	defer cancel()
	e.svc.WatchDrift(ctx, 20*time.Millisecond)
	require.Equal(t, writes, e.up.writes.Load())

	// 重新对账 restores GateX's part. The provider mapping is not written:
	// gpt-fast reports that account 1 no longer serves it (and keeps being
	// served, it is published), everything else converges.
	res, err := e.svc.Reconcile(e.ctx)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	var mf *catalog.ModelFailures
	require.ErrorAs(t, err, &mf)
	require.Len(t, mf.Errs, 1)
	require.ErrorIs(t, mf.Errs[fast.ID], catalog.ErrNotInProviderMapping)
	require.Contains(t, res.Failed[fast.ID], "account 1")
	e.noDrift()
	require.Equal(t, "gpt-5-mini", e.up.mapping(1)["gpt-fast"], "the provider's value stands")
	require.NotContains(t, e.up.account(6).GroupIDs, gid, "a foreign account leaves the public group")
	require.Equal(t, 1.0, e.up.group(gid).RateMultiplier)
	require.Equal(t, map[string]string{"gpt-4o": "openai", "gpt-fast": "openai"}, e.up.routeMap(gid))
	require.Contains(t, e.get(fast.ID).LastPublishError, "provider account's model mapping")
	require.Empty(t, e.get(gpt.ID).LastPublishError)
	require.NotEmpty(t, e.gateway().LastError)

	// The provider puts the entry back: the next run converges and clears it.
	e.up.editAccount(1, func(a *service.Account) {
		a.Credentials["model_mapping"].(map[string]any)["gpt-fast"] = "gpt-5"
	})
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, e.get(fast.ID).LastPublishError)
	st = e.gateway()
	require.Empty(t, st.LastError)
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	e.noDrift()
}

func TestConcurrentPublishesSerialize(t *testing.T) {
	e := newEnv(t)
	// A second service on the same database and upstream: another instance.
	other, err := catalog.New(e.db, e.acc, e.up, nil)
	require.NoError(t, err)
	e.up.delay = 2 * time.Millisecond

	const n = 6
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = e.create(fmt.Sprintf("gpt-c%d", i), src(1, "gpt-5")).ID
	}
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i, id := range ids {
		svc := e.svc
		if i%2 == 1 {
			svc = other
		}
		wg.Add(1)
		go func(i int, id int64, svc *catalog.Service) {
			defer wg.Done()
			d := e.get(id)
			_, errs[i] = svc.Publish(e.ctx, 8, id, d.RowVersion)
		}(i, id, svc)
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, e.up.maxInFlight.Load(), "two reconciliations overlapped upstream")
	st := e.gateway()
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	require.Zero(t, st.PendingModels)
	models := e.up.group(*st.GroupID).ModelAllowlist.Models
	require.Len(t, models, n)
	routes := e.up.routeMap(*st.GroupID)
	require.Len(t, routes, n)
	for _, id := range ids {
		require.Equal(t, catalog.StatusPublished, e.get(id).Status)
	}
	e.noDrift()
}
