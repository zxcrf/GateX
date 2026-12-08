//go:build integration

package gatex_test

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// publishPriced publishes an open model on the grants account with the given
// billing mode and prices.
func (g *grantsEnv) publishPriced(code, mode string, prices map[string]any) int64 {
	g.t.Helper()
	var acct int64
	require.NoError(g.t, g.db.QueryRow(`SELECT id FROM accounts WHERE name = 'grants-openai'`).Scan(&acct))
	_, err := g.db.Exec(`UPDATE accounts SET credentials = jsonb_set(credentials, ARRAY['model_mapping', $2::text], '"gpt-5"') WHERE id = $1`, acct, code)
	require.NoError(g.t, err)
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": code, "platform": "openai", "display_name": code,
		"billing_mode": mode, "prices": prices, "sources": []map[string]any{{"account_id": acct, "upstream_model": "gpt-5"}}})
	require.Equal(g.t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(g.t, &d)
	id := int64(d["id"].(float64))
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", id), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(g.t, 200, r.Status, r.raw)
	return id
}

// channelPrice is the public channel's price entry for name: its billing mode
// and its per-request and input prices ("" when it has no entry).
func (g *grantsEnv) channelPrice(name string) (string, *float64, *float64) {
	g.t.Helper()
	var mode string
	var perReq, input sql.NullFloat64
	err := g.db.QueryRow(`SELECT billing_mode, per_request_price, input_price FROM channel_model_pricing
WHERE channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1) AND models @> jsonb_build_array($1::text)`, name).
		Scan(&mode, &perReq, &input)
	if err == sql.ErrNoRows {
		return "", nil, nil
	}
	require.NoError(g.t, err)
	f := func(v sql.NullFloat64) *float64 {
		if !v.Valid {
			return nil
		}
		return &v.Float64
	}
	return mode, f(perReq), f(input)
}

func (g *grantsEnv) retarget(name string, model int64) *reply {
	g.t.Helper()
	a := g.listAliases()[name]
	return g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", a.ID), g.adm, map[string]any{"row_version": a.RowVersion, "model_id": model})
}

// The public channel bills by the requested name, and an alias has one price
// entry: while an alias moves to another model, that entry bills calls served
// by the old model (its route not yet rewritten) and then by the new one. It
// is never below the price of the model serving the alias, even when the run
// stops between the steps (security review 中3).
func TestAliasRetargetNeverBillsBelowTheServingModel(t *testing.T) {
	g := newGrantsEnv(t)
	dear := g.publishPriced("dear-model", "per_request", map[string]any{"per_request_price": 0.5})
	r, _ := g.aliases(dear, "Old-Name")
	require.Equal(t, 201, r.Status, r.raw)
	mode, perReq, _ := g.channelPrice("Old-Name")
	require.Equal(t, "per_request", mode)
	require.InDelta(t, 0.5, *perReq, 1e-9)

	// Expensive -> cheap (pub-model costs 0.01), the routes cannot be written:
	// the entry stays at the higher price while the route serves dear-model.
	restore := g.failWrites("composite_model_routes")
	r = g.retarget("Old-Name", g.open)
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "openai>dear-model", g.upstreamRoutes()["Old-Name"])
	_, perReq, _ = g.channelPrice("Old-Name")
	require.InDelta(t, 0.5, *perReq, 1e-9, "not lowered before the route moves")
	restore()
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.Equal(t, "openai>pub-model", g.upstreamRoutes()["Old-Name"])
	_, perReq, _ = g.channelPrice("Old-Name")
	require.InDelta(t, 0.01, *perReq, 1e-9, "lowered once the route serves pub-model")
	g.noDrift()

	// Cheap -> expensive, the routes cannot be written: raised first.
	restore = g.failWrites("composite_model_routes")
	r = g.retarget("Old-Name", dear)
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "openai>pub-model", g.upstreamRoutes()["Old-Name"])
	_, perReq, _ = g.channelPrice("Old-Name")
	require.InDelta(t, 0.5, *perReq, 1e-9, "raised before the route moves")
	restore()
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.Equal(t, "openai>dear-model", g.upstreamRoutes()["Old-Name"])
	_, perReq, _ = g.channelPrice("Old-Name")
	require.InDelta(t, 0.5, *perReq, 1e-9)
	g.noDrift()

	// To a model billed per token: no entry is above both, so the route goes
	// first and the alias is refused (no route) until its new price and route
	// are written. The channel step fails here: the route is gone, the old
	// per-request entry is left.
	tok := g.publishPriced("tok-model", "token", map[string]any{"input_price": 0.0001, "output_price": 0.0002,
		"cache_write_price": 0.0001, "cache_read_price": 0.00001})
	restore = g.failWrites("channel_model_pricing")
	r = g.retarget("Old-Name", tok)
	require.Equal(t, 502, r.Status, r.raw)
	require.NotContains(t, g.upstreamRoutes(), "Old-Name", "no route: the composite group refuses the alias")
	mode, _, _ = g.channelPrice("Old-Name")
	require.Equal(t, "per_request", mode)
	restore()
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.Equal(t, "openai>tok-model", g.upstreamRoutes()["Old-Name"])
	mode, _, input := g.channelPrice("Old-Name")
	require.Equal(t, "token", mode)
	require.InDelta(t, 0.0001, *input, 1e-12)
	require.Equal(t, "active", g.listAliases()["Old-Name"].State)
	g.noDrift()
}
