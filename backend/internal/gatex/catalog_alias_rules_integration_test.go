//go:build integration

package gatex_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// The rules an alias follows from its model, over HTTP (correctness review
// S2): its access, its price, a failed publication, a draft's code and
// platform, and the limits.

func (g *grantsEnv) setAccess(id int64, access string) *reply {
	g.t.Helper()
	d := g.catalogModel(id)
	return g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", id), g.adm, map[string]any{"row_version": d["row_version"], "access": access})
}

// draftUpdate sends the model's draft back with code, platform and the
// per-request price changed (sources kept).
func (g *grantsEnv) draftUpdate(id int64, code, platform string, perRequest float64) *reply {
	g.t.Helper()
	d := g.catalogModel(id)
	return g.call("PUT", fmt.Sprintf("/admin/catalog/models/%d", id), g.adm, map[string]any{"row_version": d["row_version"],
		"code": code, "platform": platform, "display_name": code, "billing_mode": "per_request",
		"prices": map[string]any{"per_request_price": perRequest}})
}

func (g *grantsEnv) publishAgain(id int64) *reply {
	g.t.Helper()
	d := g.catalogModel(id)
	return g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", id), g.adm, map[string]any{"row_version": d["row_version"]})
}

// An alias has its model's access: it enters and leaves the group allowlist
// and every member's projection with it.
func TestAliasFollowsItsModelsAccess(t *testing.T) {
	g := newGrantsEnv(t)
	m := g.publishPriced("acc-model", "per_request", map[string]any{"per_request_price": 0.01})
	r, _ := g.aliases(m, "Acc-Old")
	require.Equal(t, 201, r.Status, r.raw)
	require.Contains(t, g.groupAllowlist(), `"Acc-Old"`)
	g.eventually(g.carol.NativeUserID, "Acc-Old", true)

	// granted: off the allowlist, holders only.
	require.Equal(t, 200, g.setAccess(m, "granted").Status)
	require.NotContains(t, g.groupAllowlist(), `"Acc-Old"`)
	require.NotContains(t, g.groupAllowlist(), `"acc-model"`)
	g.eventually(g.carol.NativeUserID, "Acc-Old", false)
	g.eventually(g.bob.NativeUserID, "Acc-Old", false)
	require.Equal(t, 200, g.grant(g.adm, m, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "Acc-Old", true)
	require.NotContains(t, g.allowed(g.carol.NativeUserID), "Acc-Old")
	require.Equal(t, "openai>acc-model", g.upstreamRoutes()["Acc-Old"], "still routed: the hook admits the holders")
	require.Equal(t, "active", g.listAliases()["Acc-Old"].State)
	g.noDrift()

	// Back to all: everybody again.
	require.Equal(t, 200, g.setAccess(m, "all").Status)
	require.Contains(t, g.groupAllowlist(), `"Acc-Old"`)
	g.eventually(g.carol.NativeUserID, "Acc-Old", true)
	g.noDrift()
}

// An alias is priced like its model: a new price published moves the alias's
// entry with the code's; a publication that fails moves neither (the model is
// served on its published version, aliases included), and 重新对账 completes it.
func TestAliasFollowsItsModelsPrice(t *testing.T) {
	g := newGrantsEnv(t)
	m := g.publishPriced("price-model", "per_request", map[string]any{"per_request_price": 0.01})
	r, _ := g.aliases(m, "Price-Old")
	require.Equal(t, 201, r.Status, r.raw)
	price := func(name string) float64 {
		_, p, _ := g.channelPrice(name)
		require.NotNil(t, p, name)
		return *p
	}

	require.Equal(t, 200, g.draftUpdate(m, "price-model", "openai", 0.03).Status)
	require.Equal(t, 200, g.publishAgain(m).Status)
	require.InDelta(t, 0.03, price("price-model"), 1e-9)
	require.InDelta(t, 0.03, price("Price-Old"), 1e-9)
	g.noDrift()

	restore := g.failWrites("channel_model_pricing")
	require.Equal(t, 200, g.draftUpdate(m, "price-model", "openai", 0.07).Status)
	r = g.publishAgain(m)
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_PUBLISH_FAILED", r.Reason)
	require.InDelta(t, 0.03, price("price-model"), 1e-9, "the published price stays")
	require.InDelta(t, 0.03, price("Price-Old"), 1e-9, "and the alias's with it")
	require.Equal(t, "publish", g.catalogModel(m)["pending_action"])
	require.Equal(t, "openai>price-model", g.upstreamRoutes()["Price-Old"])
	g.eventually(g.carol.NativeUserID, "Price-Old", true)
	restore()
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.InDelta(t, 0.07, price("price-model"), 1e-9)
	require.InDelta(t, 0.07, price("Price-Old"), 1e-9)
	g.noDrift()
}

// A draft's code and platform are checked against its aliases and the others':
// a code may not take an alias's name, and a move to Gemini is refused while
// one of its aliases has a '/', naming the alias.
func TestDraftRenameAndPlatformAgainstAliases(t *testing.T) {
	g := newGrantsEnv(t)
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "draft-model", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(t, &d)
	draft := int64(d["id"].(float64))
	r, _ = g.aliases(g.open, "Pub-Legacy")
	require.Equal(t, 201, r.Status, r.raw)
	r, _ = g.aliases(draft, "vendor/Draft-Old")
	require.Equal(t, 201, r.Status, r.raw)

	// Another model's alias, without regard to case.
	r = g.draftUpdate(draft, "pub-legacy", "openai", 0.02)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_CODE_TAKEN", r.Reason)
	require.Contains(t, string(r.Data), `"conflict_alias":"Pub-Legacy"`)
	require.Contains(t, string(r.Data), `"field":"code"`)
	// Another spelling of one of its own aliases is allowed.
	r = g.draftUpdate(draft, "vendor/draft-old", "openai", 0.02)
	require.Equal(t, 200, r.Status, "another spelling of its own alias is allowed: %s", r.raw)
	require.Equal(t, 200, g.draftUpdate(draft, "draft-model", "openai", 0.02).Status)

	r = g.draftUpdate(draft, "draft-model", "gemini", 0.02)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_ALIAS_INVALID", r.Reason)
	require.JSONEq(t, `{"field":"aliases","reason":"gemini_slash","alias":"vendor/Draft-Old"}`, string(r.Data))
	require.Equal(t, "openai", g.catalogModel(draft)["platform"], "nothing changed")
}

// At most 50 names a request and 100 a model, moves included.
func TestAliasLimits(t *testing.T) {
	g := newGrantsEnv(t)
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "many-model", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(t, &d)
	many := int64(d["id"].(float64))
	names := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s-%03d", prefix, i)
		}
		return out
	}

	r, _ = g.aliases(many, names("a", 51)...)
	require.Equal(t, 400, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"reason":"too_many"`)
	for _, p := range []string{"a", "b"} {
		r, _ = g.aliases(many, names(p, 50)...)
		require.Equal(t, 201, r.Status, r.raw)
	}
	r, _ = g.aliases(many, "c-000")
	require.Equal(t, 400, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"reason":"model_limit"`)

	// Moving one more onto it is refused the same way.
	r, rows := g.aliases(g.open, "Mover")
	require.Equal(t, 201, r.Status, r.raw)
	mv := rows[0]
	r = g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", mv.ID), g.adm, map[string]any{"row_version": mv.RowVersion, "model_id": many})
	require.Equal(t, 400, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"reason":"model_limit"`)
	var target string
	require.NoError(t, g.db.QueryRow(`SELECT m.code FROM gatex_model_aliases a JOIN gatex_models m ON m.id = a.model_id WHERE a.id = $1`, mv.ID).Scan(&target))
	require.Equal(t, "pub-model", target)
	require.True(t, slices.Contains(g.allowed(g.carol.NativeUserID), "Mover"))
}
