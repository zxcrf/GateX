//go:build integration

package catalog_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Review fixes of slice S2: orphaned objects, granted codes, failure
// isolation, provider-only sources, detached reconciliation.

func (e *env) createOn(code, platform string, access string, srcs ...catalog.SourceInput) *catalog.Detail {
	e.t.Helper()
	for _, s := range srcs {
		e.serve(s.AccountID, code, s.UpstreamModel)
	}
	d, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: code, Platform: platform, Access: access, Version: baseVersion, Sources: srcs})
	require.NoError(e.t, err)
	return d
}

func TestOrphanedGroupAndChannelAreAdopted(t *testing.T) {
	e := newEnv(t)
	// A run created both upstream and stopped before recording them (the
	// group in the first S2 wording, the channel with the marker).
	g, err := e.up.CreateGroup(e.ctx, &service.CreateGroupInput{Name: catalog.PublicGroupName, Platform: service.PlatformComposite,
		Description: "GateX 模型目录的公共分组，由 GateX 发布对账维护，请勿手工修改。", RateMultiplier: 2,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{catalog.NoModelsSentinel}}})
	require.NoError(t, err)
	ch, err := e.up.CreateChannel(e.ctx, &service.CreateChannelInput{Name: catalog.PublicChannelName, Description: "x " + catalog.PublicMarker})
	require.NoError(t, err)

	m := e.create("gpt-fast", src(1, "gpt-5"))
	e.publishOK(m.ID)
	st := e.gateway()
	require.Equal(t, g.ID, *st.GroupID, "the orphaned group is adopted, not duplicated")
	require.Equal(t, ch.ID, *st.ChannelID)
	require.Equal(t, 1.0, e.up.group(g.ID).RateMultiplier, "and its settings restored")
	require.Equal(t, []int64{g.ID, *st.SubGroupID}, e.up.channel(ch.ID).GroupIDs, "and the subscription group made next to it")
	e.noDrift()

	// A group under the public name that GateX did not make is not taken.
	e2 := newEnv(t)
	_, err = e2.up.CreateGroup(e2.ctx, &service.CreateGroupInput{Name: catalog.PublicGroupName, Platform: service.PlatformComposite, RateMultiplier: 1,
		Description: "someone else's"})
	require.NoError(t, err)
	m2 := e2.create("gpt-fast", src(1, "gpt-5"))
	d, err := e2.svc.Publish(e2.ctx, 8, m2.ID, m2.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.ErrorIs(t, err, catalog.ErrForeignPublicObject)
	require.Contains(t, d.LastPublishError, "not made by GateX")
	require.Nil(t, e2.gateway().GroupID)
}

func TestDeletedGroupAndChannelAreReplaced(t *testing.T) {
	e := newEnv(t)
	m := e.create("gpt-fast", src(1, "gpt-5"))
	e.publishOK(m.ID)
	st := e.gateway()
	oldG, oldC := *st.GroupID, *st.ChannelID

	// An admin deletes both upstream (upstream soft-deletes the group).
	e.up.deleteGroup(oldG)
	e.up.deleteChannel(oldC)
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	st = e.gateway()
	require.NotEqual(t, oldG, *st.GroupID)
	require.NotEqual(t, oldC, *st.ChannelID)
	require.Contains(t, strings.Join(res.Changes, "\n"), "is gone")
	require.Equal(t, []string{"gpt-fast"}, e.up.group(*st.GroupID).ModelAllowlist.Models)
	require.Equal(t, map[string]string{"gpt-fast": "openai"}, e.up.routeMap(*st.GroupID))
	require.Contains(t, e.up.account(1).GroupIDs, *st.GroupID)
	e.noDrift()
}

func TestGrantedCodesAreServedAndVariantsAreRefused(t *testing.T) {
	e := newEnv(t)
	pub := e.createOn("qwen3", "openai", catalog.AccessAll, src(1, "gpt-5"))
	e.publishOK(pub.ID)
	gid := *e.gateway().GroupID
	cid := *e.gateway().ChannelID

	// A granted variant of a public code would pass the allowlist through it.
	v := e.createOn("qwen3-thinking", "openai", catalog.AccessGranted, src(1, "gpt-5"))
	_, err := e.svc.Publish(e.ctx, 8, v.ID, v.RowVersion)
	require.ErrorIs(t, err, catalog.ErrAccessConflict)
	var ac *catalog.AccessConflictError
	require.ErrorAs(t, err, &ac)
	require.Equal(t, "qwen3", ac.Other)
	require.Empty(t, e.get(v.ID).PendingAction)
	require.Nil(t, e.get(v.ID).Draft.FrozenAt)

	// The other direction: a granted code first, then its public variant.
	g := e.createOn("zeta-thinking", "openai", catalog.AccessGranted, src(1, "gpt-5"))
	e.publishOK(g.ID)
	z := e.createOn("zeta", "openai", catalog.AccessAll, src(1, "gpt-5"))
	_, err = e.svc.Publish(e.ctx, 8, z.ID, z.RowVersion)
	require.ErrorIs(t, err, catalog.ErrAccessConflict)

	// A draft is not served: its access changes freely. Public like qwen3, the
	// variant publishes.
	vd, err := e.svc.SetAccess(e.ctx, 8, v.ID, v.RowVersion, catalog.AccessAll)
	require.NoError(t, err)
	e.publishOK(vd.ID)
	// An access change on a served model that would create the collision.
	_, err = e.svc.SetAccess(e.ctx, 8, pub.ID, e.get(pub.ID).RowVersion, catalog.AccessGranted)
	require.ErrorIs(t, err, catalog.ErrAccessConflict)
	require.Equal(t, catalog.AccessAll, e.get(pub.ID).Access)

	// A granted code is served like a public one (slice S3): its route, price,
	// and binding are written; it is NOT on the group allowlist (fail closed
	// where the member grant hook is absent), the hook adds it per member.
	g2 := e.createOn("private-model", "openai", catalog.AccessGranted, src(1, "gpt-5"))
	e.publishOK(g2.ID)
	require.Contains(t, e.up.routeMap(gid), "private-model")
	require.Contains(t, e.up.pricedCodes(cid), "openai/private-model")
	require.NotContains(t, e.up.group(gid).ModelAllowlist.Models, "private-model")
	require.Contains(t, e.summary().Accounts["1"].Uses, "private-model")
	e.noDrift()

	// Two granted models may not be variants of each other either: the
	// holders of one would pass admission for the other.
	g3 := e.createOn("private-model-thinking", "openai", catalog.AccessGranted, src(1, "gpt-5"))
	_, err = e.svc.Publish(e.ctx, 8, g3.ID, g3.RowVersion)
	require.ErrorIs(t, err, catalog.ErrAccessConflict)
	require.ErrorAs(t, err, &ac)
	require.Equal(t, "private-model", ac.Other)
	// Through an alias too.
	_, err = e.svc.CreateAliases(e.ctx, 8, g.ID, []string{"models/private-model"})
	require.ErrorIs(t, err, catalog.ErrAliasConflict)
	var ae *catalog.AliasError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, catalog.AliasReasonVariant, ae.Reason)
	// Open models may share candidate forms: qwen3 and qwen3-thinking are both open above.
	require.Equal(t, catalog.StatusPublished, e.get(vd.ID).Status)
}

func TestOneBadSourceDoesNotBlockTheRest(t *testing.T) {
	e := newEnv(t)
	e.acc.put(service.Account{ID: 10, Name: "openai-flaky", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true,
		Credentials: map[string]any{"model_mapping": map[string]any{"gpt-5": "gpt-5"}}})
	_, err := e.db.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, vendor_name) VALUES (10, 'vendor', 'test', 'test')`)
	require.NoError(t, err)
	good := e.create("gpt-fast", src(1, "gpt-5"))
	both := e.create("gpt-both", src(1, "gpt-5"), src(10, "gpt-5"))
	e.publishOK(good.ID)
	e.publishOK(both.ID)

	// Account 10 can no longer be read upstream.
	e.up.broken = map[int64]error{10: errors.New("dial tcp 10.0.0.9: refused")}
	flaky := e.create("gpt-flaky", src(10, "gpt-5"))
	d, err := e.svc.Publish(e.ctx, 8, flaky.ID, flaky.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	var se *catalog.SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 10, se.AccountID)
	require.Equal(t, "account 10: read account: upstream error", d.LastPublishError)
	require.Equal(t, catalog.PendingPublish, d.PendingAction)

	// A source the provider mapping sends elsewhere is refused before anything
	// is queued, and the mapping is left as it is.
	wrong, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "gpt-4o", Platform: "openai", Version: baseVersion,
		Sources: []catalog.SourceInput{src(1, "gpt-4o-mini")}})
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, wrong.ID, wrong.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotInProviderMapping)
	require.Empty(t, e.get(wrong.ID).PendingAction)
	require.Equal(t, "gpt-4o-2024-08-06", e.up.mapping(1)["gpt-4o"])

	// Every other model converged: a new one publishes, the published ones stay.
	other := e.create("gpt-other", src(1, "gpt-5"))
	d, err = e.svc.Publish(e.ctx, 8, other.ID, other.RowVersion)
	require.NoError(t, err, "another model's failure is not this one's")
	require.Equal(t, catalog.StatusPublished, d.Status)
	gid := *e.gateway().GroupID
	require.ElementsMatch(t, []string{"gpt-fast", "gpt-both", "gpt-other"}, e.up.group(gid).ModelAllowlist.Models)
	require.NotContains(t, e.up.routeMap(gid), "gpt-flaky")
	require.Contains(t, e.get(both.ID).LastPublishError, "account 10", "served by account 1; account 10 is reported on it")
	require.Contains(t, e.up.account(10).GroupIDs, gid, "an unreadable account is left as it is")
	st := e.gateway()
	require.Equal(t, 1, st.PendingModels)
	require.Less(t, st.AppliedRev, st.DesiredRev, "not converged while models fail")
	require.Contains(t, st.LastError, "gpt-flaky")

	// Account 10 is back: everything converges.
	e.up.broken = nil
	res, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{flaky.ID}, res.Published)
	require.Empty(t, e.get(both.ID).LastPublishError)
	st = e.gateway()
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	require.Empty(t, st.LastError)
	e.noDrift()
}

func TestRepublishFailureFallsBackToThePublishedVersion(t *testing.T) {
	e := newEnv(t)
	m := e.create("gpt-fast", src(1, "gpt-5"))
	d := e.publishOK(m.ID)
	gid := *e.gateway().GroupID
	// The new version adds a source whose account fails.
	e.up.broken = map[int64]error{3: errors.New("down")}
	e.acc.put(service.Account{ID: 3, Name: "openai-3", Platform: "openai", Type: "apikey", Status: "active", Schedulable: true})
	e.serve(3, "gpt-fast", "gpt-fast")
	in := same(d)
	srcs := append(*in.Sources, src(3, "gpt-fast"))
	in.Sources = &srcs
	in.Version.Prices.InputPrice = f(5e-6)
	d, err := e.svc.Update(e.ctx, 7, d.ID, in)
	require.NoError(t, err)
	d, err = e.svc.Publish(e.ctx, 8, d.ID, d.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	require.Equal(t, catalog.PendingPublish, d.PendingAction)
	// Still served as published: the old price, the old source.
	require.Contains(t, e.up.routeMap(gid), "gpt-fast")
	require.InDelta(t, 2.5e-6, *e.up.channel(*e.gateway().ChannelID).ModelPricing[0].InputPrice, 1e-15)
	require.NotContains(t, e.up.account(3).GroupIDs, gid)
}

func TestProviderCredentialsAndExtrasAreNeverWritten(t *testing.T) {
	e := newEnv(t)
	// A chat-only provider: the provider record turned Responses WebSocket off.
	e.up.editAccount(1, func(a *service.Account) {
		a.Credentials["api_key"] = "sk-1"
		a.Extra = map[string]any{wsExtraKey: false, "openai_responses_mode": "chat"}
	})
	before := e.up.account(1).Credentials
	extras := e.up.account(1).Extra

	// A code the provider mapping does not serve is refused at publication.
	alias, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "gpt-fast", Platform: "openai", Version: baseVersion,
		Sources: []catalog.SourceInput{src(1, "gpt-5")}})
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, alias.ID, alias.RowVersion)
	require.ErrorIs(t, err, catalog.ErrNotInProviderMapping)
	var se *catalog.SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 1, se.AccountID)

	// One it serves (gpt-5 -> gpt-5): the account joins the group; its
	// credentials and extras are untouched (WebSocket stays off).
	ok := e.create("gpt-5", src(1, "gpt-5"))
	e.publishOK(ok.ID)
	gid := *e.gateway().GroupID
	require.Equal(t, before, e.up.account(1).Credentials)
	require.Equal(t, extras, e.up.account(1).Extra)
	require.Contains(t, e.up.account(1).GroupIDs, gid)
	require.Equal(t, map[string]string{"gpt-5": "gpt-5"}, e.summary().Accounts["1"].Uses)
	e.noDrift()

	codes, err := catalog.PublishedCodesOnAccount(e.ctx, e.db, 1)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"gpt-5": "gpt-5"}, codes)

	// The provider drops the code later: drift says so, that source fails
	// alone at the next run, another model converges, nothing is written back.
	e.up.editAccount(1, func(a *service.Account) { delete(a.Credentials["model_mapping"].(map[string]any), "gpt-5") })
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, ds)
	require.Contains(t, ds[0].Detail, "provider mapping gpt-5")
	after := e.up.account(1).Credentials
	e.serve(3, "claude-x", "claude-x")
	cl, err := e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "claude-x", Platform: "anthropic",
		Version: catalog.VersionInput{DisplayName: "x", BillingMode: catalog.BillingPerRequest, Prices: catalog.Prices{PerRequestPrice: f(0.02)}},
		Sources: []catalog.SourceInput{src(3, "claude-x")}})
	require.NoError(t, err)
	_, err = e.svc.Publish(e.ctx, 8, cl.ID, cl.RowVersion)
	require.NoError(t, err)
	require.Contains(t, e.get(ok.ID).LastPublishError, "provider account's model mapping")
	require.Contains(t, e.up.group(gid).ModelAllowlist.Models, "claude-x")
	require.Equal(t, after, e.up.account(1).Credentials, "the catalog never writes the provider's mapping")
	require.Empty(t, e.get(cl.ID).LastPublishError)

	// A delist takes the accounts out of the group and writes no credentials.
	_, err = e.svc.Delist(e.ctx, 8, cl.ID, e.get(cl.ID).RowVersion)
	require.NoError(t, err)
	require.NotContains(t, e.up.account(3).GroupIDs, gid)
	require.Zero(t, e.up.credWrites.Load(), "every account update carried group ids only")
	require.Equal(t, extras, e.up.account(1).Extra)
	require.Nil(t, e.up.account(3).Extra[wsExtraKey])
}

func TestOnlyProviderAccountsAreSources(t *testing.T) {
	e := newEnv(t)
	// Account 12 has no provider row: not offered, not accepted.
	cs, err := e.svc.Candidates(e.ctx, "openai")
	require.NoError(t, err)
	for _, c := range cs {
		require.NotEqual(t, int64(12), c.AccountID)
	}
	_, err = e.svc.Create(e.ctx, 7, catalog.CreateInput{Code: "gpt-5", Platform: "openai", Sources: []catalog.SourceInput{src(12, "gpt-5")}})
	require.ErrorIs(t, err, catalog.ErrAccountNotProvider)
	var se *catalog.SourceError
	require.ErrorAs(t, err, &se)
	require.EqualValues(t, 12, se.AccountID)
	m := e.create("gpt-5", src(1, "gpt-5"))
	_, err = e.svc.AddSource(e.ctx, 7, m.ID, m.RowVersion, src(12, "gpt-5"))
	require.ErrorIs(t, err, catalog.ErrAccountNotProvider)

	// A published source whose provider row goes away fails at the next run
	// (and the account leaves the group); the model's other source serves it.
	both := e.create("gpt-both", src(1, "gpt-5"), src(6, "gpt-5"))
	e.publishOK(both.ID)
	gid := *e.gateway().GroupID
	_, err = e.db.Exec(`DELETE FROM gatex_providers WHERE account_id = 6`)
	require.NoError(t, err)
	_, err = e.svc.Reconcile(e.ctx)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	var mf *catalog.ModelFailures
	require.ErrorAs(t, err, &mf)
	require.ErrorIs(t, mf.Errs[both.ID], catalog.ErrAccountNotProvider)
	require.Contains(t, e.up.routeMap(gid), "gpt-both")
	require.Contains(t, e.get(both.ID).LastPublishError, "account 6")
	require.NotContains(t, e.up.account(6).GroupIDs, gid)
}

func TestCancelledRequestStillRecordsTheOutcome(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(e.ctx)
	var once sync.Once
	e.up.hook = func(op string) {
		if op == "CreateCompositeRoute" {
			once.Do(cancel) // the tab closes mid-run
		}
	}
	m := e.create("gpt-fast", src(1, "gpt-5"))
	_, err := e.svc.Publish(ctx, 8, m.ID, m.RowVersion)
	require.ErrorIs(t, err, context.Canceled, "the caller is gone")
	d := e.get(m.ID)
	require.Equal(t, catalog.StatusPublished, d.Status, "the run finished and was recorded")
	st := e.gateway()
	require.Equal(t, st.DesiredRev, st.AppliedRev)
	e.noDrift()

	// The same with a failure: the error is recorded although the caller left.
	e2 := newEnv(t)
	ctx2, cancel2 := context.WithCancel(e2.ctx)
	var once2 sync.Once
	e2.up.hook = func(op string) {
		if op == "CreateCompositeRoute" {
			once2.Do(cancel2)
		}
	}
	e2.up.failNext("CreateCompositeRoute", 1, errors.New("down"))
	m2 := e2.create("gpt-fast", src(1, "gpt-5"))
	_, _ = e2.svc.Publish(ctx2, 8, m2.ID, m2.RowVersion)
	d2 := e2.get(m2.ID)
	require.Equal(t, catalog.PendingPublish, d2.PendingAction)
	require.Equal(t, "create route gpt-fast: upstream error", d2.LastPublishError)
	require.Equal(t, d2.LastPublishError, e2.gateway().LastError)
}

func TestWatchAlertsOnStuckPublicationAndGroupPricing(t *testing.T) {
	e := newEnv(t)
	var buf bytes.Buffer
	svc, err := catalog.New(e.db, e.acc, e.up, slog.New(slog.NewTextHandler(&buf, nil)))
	require.NoError(t, err)
	m := e.create("gpt-fast", src(1, "gpt-5"))
	e.publishOK(m.ID)
	gid := *e.gateway().GroupID

	// The group gains prices of its own (they override the channel's).
	p := 1e-6
	e.up.editGroup(gid, func(g *service.Group) {
		g.ModelPricing = []service.ChannelModelPricing{{Platform: "openai", Models: []string{"gpt-fast"}, InputPrice: &p}}
	})
	ds, err := e.svc.Drift(e.ctx)
	require.NoError(t, err)
	require.NotEmpty(t, ds)
	require.Contains(t, ds[0].Detail, "model price")

	// A publication that keeps failing.
	e.up.failNext("CreateCompositeRoute", 1000, errors.New("down"))
	m2 := e.create("gpt-stuck", src(1, "gpt-5"))
	_, err = e.svc.Publish(e.ctx, 8, m2.ID, m2.RowVersion)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)

	ctx, cancel := context.WithTimeout(e.ctx, 150*time.Millisecond)
	defer cancel()
	svc.WatchDrift(ctx, 20*time.Millisecond)
	require.Contains(t, buf.String(), "publication is stuck")
	require.Contains(t, buf.String(), "gatex public gateway drift")

	// 重新对账 (once upstream is back) clears the group's own prices.
	e.up.failNext("CreateCompositeRoute", 0, nil)
	_, err = e.svc.Reconcile(e.ctx)
	require.NoError(t, err)
	require.Empty(t, e.up.group(gid).ModelPricing)
	e.noDrift()
}
