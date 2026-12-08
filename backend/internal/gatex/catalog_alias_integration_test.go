//go:build integration

package gatex_test

import (
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// Aliases (映射) over HTTP, written through upstream's real services: an alias
// of a published model gets an exact composite route that rewrites it to the
// model's code, the model's channel price and the model's access; the case
// variant of a code is routed but not priced or allowlisted twice (upstream
// refuses and folds case variants there); a granted model's aliases reach
// only its holders; delisting the model takes its aliases off.

type aliasRow struct {
	Kind       string         `json:"kind"`
	ID         int64          `json:"id"`
	Alias      string         `json:"alias"`
	RowVersion int64          `json:"row_version"`
	State      string         `json:"state"`
	Target     map[string]any `json:"target"`
}

func (g *grantsEnv) aliases(model int64, names ...string) (*reply, []aliasRow) {
	g.t.Helper()
	r := g.call("POST", "/admin/catalog/aliases", g.adm, map[string]any{"model_id": model, "aliases": names})
	var out []aliasRow
	if r.Status == 201 {
		r.into(g.t, &out)
	}
	return r, out
}

// upstreamRoutes reads the public group's live routes: name -> platform>upstream.
func (g *grantsEnv) upstreamRoutes() map[string]string {
	g.t.Helper()
	rows, err := g.db.Query(`SELECT public_model, target_platform || '>' || upstream_model FROM composite_model_routes
WHERE group_id = (SELECT group_id FROM gatex_public_gateway WHERE id = 1) AND deleted_at IS NULL`)
	require.NoError(g.t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		require.NoError(g.t, rows.Scan(&k, &v))
		out[k] = v
	}
	return out
}

// pricedNames reads the public channel's priced names, sorted.
func (g *grantsEnv) pricedNames() []string {
	g.t.Helper()
	rows, err := g.db.Query(`SELECT m FROM channel_model_pricing p, jsonb_array_elements_text(p.models) m
WHERE p.channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1)`)
	require.NoError(g.t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		require.NoError(g.t, rows.Scan(&m))
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func (g *grantsEnv) groupAllowlist() string {
	g.t.Helper()
	var al string
	require.NoError(g.t, g.db.QueryRow(`SELECT model_allowlist::text FROM groups WHERE id = (SELECT group_id FROM gatex_public_gateway WHERE id = 1)`).Scan(&al))
	return al
}

func (g *grantsEnv) noDrift() {
	g.t.Helper()
	r := g.call("GET", "/admin/catalog/gateway", g.adm, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	require.Contains(g.t, string(r.Data), `"drift":[]`, r.raw)
	require.Contains(g.t, string(r.Data), `"last_error":""`, r.raw)
}

func (g *grantsEnv) listAliases() map[string]aliasRow {
	g.t.Helper()
	r := g.call("GET", "/admin/catalog/models?kind=alias&page_size=100", g.adm, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var p struct {
		Items []map[string]any `json:"items"`
	}
	r.into(g.t, &p)
	out := map[string]aliasRow{}
	for _, it := range p.Items {
		require.Equal(g.t, catalogAliasKeys, jsonKeys(it))
		require.Equal(g.t, catalogTargetKeys, jsonKeys(it["target"].(map[string]any)))
		out[it["alias"].(string)] = aliasRow{Kind: it["kind"].(string), ID: int64(it["id"].(float64)), Alias: it["alias"].(string),
			RowVersion: int64(it["row_version"].(float64)), State: it["state"].(string), Target: it["target"].(map[string]any)}
	}
	return out
}

func TestCatalogAliasesOverHTTP(t *testing.T) {
	g := newGrantsEnv(t)
	var acct int64
	require.NoError(t, g.db.QueryRow(`SELECT id FROM accounts WHERE name = 'grants-openai'`).Scan(&acct))

	// A draft with aliases: nothing upstream, the aliases answer like unknown models.
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "glm-5.3", "platform": "openai", "display_name": "GLM 5.3",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02},
		"sources": []map[string]any{{"account_id": acct, "upstream_model": "gpt-5"}}})
	require.Equal(t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(t, &d)
	glm := int64(d["id"].(float64))
	_, err := g.db.Exec(`UPDATE accounts SET credentials = jsonb_set(credentials, '{model_mapping,glm-5.3}', '"gpt-5"') WHERE id = $1`, acct)
	require.NoError(t, err)

	r, rows := g.aliases(glm, "GLM-5.3", " glm5-old ")
	require.Equal(t, 201, r.Status, r.raw)
	require.Len(t, rows, 2)
	for _, x := range rows {
		require.Equal(t, "alias", x.Kind)
		require.Equal(t, "target_draft", x.State)
		require.Equal(t, "glm-5.3", x.Target["code"])
	}
	require.NotContains(t, g.upstreamRoutes(), "GLM-5.3")

	// Names: the model's own code exactly, another model's code or alias
	// without regard to case, a malformed name, a missing model.
	for _, c := range []struct {
		model  int64
		name   string
		status int
		reason string
		why    string
		with   string
	}{
		{glm, "glm-5.3", 409, "GATEX_ALIAS_CONFLICT", "own_code", "glm-5.3"},
		{glm, "PUB-model", 409, "GATEX_ALIAS_CONFLICT", "taken", "pub-model"},
		{g.open, "GLM5-OLD", 409, "GATEX_ALIAS_CONFLICT", "taken", "glm5-old"},
		{glm, "qwen3:32b", 400, "GATEX_ALIAS_INVALID", "format", ""},
		{glm, "gpt*", 400, "GATEX_ALIAS_INVALID", "format", ""},
	} {
		r, _ = g.aliases(c.model, c.name)
		require.Equal(t, c.status, r.Status, "%s: %s", c.name, r.raw)
		require.Equal(t, c.reason, r.Reason, c.name)
		var data map[string]any
		r.into(t, &data)
		require.Equal(t, "aliases", data["field"], c.name)
		require.Equal(t, c.why, data["reason"], c.name)
		if c.with != "" {
			require.Equal(t, c.with, data["conflict_with"], c.name)
		}
	}
	r, _ = g.aliases(999999, "x")
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_ALIAS_TARGET_INVALID", r.Reason)
	require.Contains(t, string(r.Data), `"field":"model_id"`)
	// All or none: one bad name keeps the others out.
	r, _ = g.aliases(glm, "fine-name", "glm-5.3")
	require.Equal(t, 409, r.Status, r.raw)
	require.NotContains(t, g.listAliases(), "fine-name")
	// A new code may not take an alias's name.
	r = g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "glm5-old", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_CODE_TAKEN", r.Reason)
	require.Contains(t, string(r.Data), `"conflict_alias":"glm5-old"`)

	// Publishing the model serves its aliases with it.
	d = g.catalogModel(glm)
	require.Equal(t, []any{"GLM-5.3", "glm5-old"}, d["aliases"])
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", glm), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(t, 200, r.Status, r.raw)
	routes := g.upstreamRoutes()
	require.Equal(t, "openai>glm-5.3", routes["glm-5.3"])
	require.Equal(t, "openai>glm-5.3", routes["GLM-5.3"], "the case variant has its own route: routes compare with case")
	require.Equal(t, "openai>glm-5.3", routes["glm5-old"])
	require.Equal(t, []string{"glm-5.3", "glm5-old", "pub-model", "secret-x", "secret-y"}, g.pricedNames(),
		"every name priced like its model, except a case variant (upstream prices without case)")
	require.JSONEq(t, `{"enabled":true,"models":["glm-5.3","glm5-old","pub-model"]}`, g.groupAllowlist())
	g.noDrift()
	for _, x := range g.listAliases() {
		require.Equal(t, "active", x.State, x.Alias)
	}
	for _, name := range []string{"glm-5.3", "GLM-5.3", "glm5-old"} {
		g.eventually(g.bob.NativeUserID, name, true)
	}
	var price float64
	require.NoError(t, g.db.QueryRow(`SELECT per_request_price FROM channel_model_pricing WHERE channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1)
AND models @> '["glm5-old"]'`).Scan(&price))
	require.Equal(t, 0.02, price)

	// An alias added to a served model applies at once.
	r, rows = g.aliases(glm, "Glm-Legacy")
	require.Equal(t, 201, r.Status, r.raw)
	require.Equal(t, "active", rows[0].State)
	require.Equal(t, "openai>glm-5.3", g.upstreamRoutes()["Glm-Legacy"])

	// A granted model's aliases reach its holders only, never the group allowlist.
	r, rows = g.aliases(g.x, "Secret-X-Legacy")
	require.Equal(t, 201, r.Status, r.raw)
	require.Equal(t, "openai>secret-x", g.upstreamRoutes()["Secret-X-Legacy"])
	require.NotContains(t, g.groupAllowlist(), "Secret-X-Legacy")
	require.NotContains(t, g.allowed(g.bob.NativeUserID), "Secret-X-Legacy")
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "Secret-X-Legacy", true)
	require.NotContains(t, g.allowed(g.carol.NativeUserID), "Secret-X-Legacy")
	// The allowlist could not tell a granted alias from an open name's variant.
	r, _ = g.aliases(g.x, "pub-model-thinking")
	require.Equal(t, 409, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"reason":"variant"`)
	require.Contains(t, string(r.Data), `"conflict_with":"pub-model"`)
	g.noDrift()

	// Pointing an alias at another model moves its route; a stale version is refused.
	legacy := g.listAliases()["Glm-Legacy"]
	r = g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", legacy.ID), g.adm, map[string]any{"row_version": legacy.RowVersion + 5, "model_id": g.open})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_ALIAS_CHANGED", r.Reason)
	r = g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", legacy.ID), g.adm, map[string]any{"row_version": legacy.RowVersion, "model_id": g.open})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "openai>pub-model", g.upstreamRoutes()["Glm-Legacy"])
	g.noDrift()
	// Moved from an open model to a granted one: its own (leaving) name is not
	// a variant conflict; it leaves the allowlist and reaches holders only.
	legacy = g.listAliases()["Glm-Legacy"]
	r = g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", legacy.ID), g.adm, map[string]any{"row_version": legacy.RowVersion, "model_id": g.x})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "openai>secret-x", g.upstreamRoutes()["Glm-Legacy"])
	require.NotContains(t, g.groupAllowlist(), "Glm-Legacy")
	g.eventually(g.bob.NativeUserID, "Glm-Legacy", true)
	g.eventually(g.carol.NativeUserID, "Glm-Legacy", false)
	g.noDrift()

	// Delisting the model takes its aliases off; listing it again brings them back.
	d = g.catalogModel(glm)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/delist", glm), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(t, 200, r.Status, r.raw)
	routes = g.upstreamRoutes()
	for _, name := range []string{"glm-5.3", "GLM-5.3", "glm5-old"} {
		require.NotContains(t, routes, name)
		g.eventually(g.bob.NativeUserID, name, false)
	}
	require.NotContains(t, g.pricedNames(), "glm5-old")
	require.Equal(t, "target_delisted", g.listAliases()["GLM-5.3"].State)
	g.noDrift()
	d = g.catalogModel(glm)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", glm), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "openai>glm-5.3", g.upstreamRoutes()["GLM-5.3"])

	// Deleting an alias removes its route.
	old := g.listAliases()["glm5-old"]
	r = g.call("DELETE", fmt.Sprintf("/admin/catalog/aliases/%d?row_version=%d", old.ID, old.RowVersion+1), g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	r = g.call("DELETE", fmt.Sprintf("/admin/catalog/aliases/%d?row_version=%d", old.ID, old.RowVersion), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, g.upstreamRoutes(), "glm5-old")
	require.NotContains(t, g.pricedNames(), "glm5-old")
	require.Equal(t, 404, g.call("DELETE", fmt.Sprintf("/admin/catalog/aliases/%d?row_version=%d", old.ID, old.RowVersion), g.adm, nil).Status)
	g.noDrift()

	// The list: both kinds by default, one with kind, searched by alias or code.
	r = g.call("GET", "/admin/catalog/models?page_size=100", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var all struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	r.into(t, &all)
	kinds := map[string]int{}
	for _, it := range all.Items {
		kinds[it["kind"].(string)]++
		if it["kind"] == "standard" {
			require.Equal(t, sortedKeys(catalogListKeys), jsonKeys(it))
		}
	}
	require.Equal(t, map[string]int{"standard": 4, "alias": 3}, kinds)
	require.Equal(t, 7, all.Total)
	r = g.call("GET", "/admin/catalog/models?kind=standard&search=legacy", g.adm, nil)
	require.Contains(t, r.raw, `"total":0`)
	r = g.call("GET", "/admin/catalog/models?kind=alias&search=glm-5", g.adm, nil)
	require.Contains(t, r.raw, `"total":1`, "GLM-5.3 by its name or its model's code; Glm-Legacy now names secret-x")
	require.Equal(t, 400, g.call("GET", "/admin/catalog/models?kind=other", g.adm, nil).Status)
	// Platform admin only.
	require.Equal(t, 403, g.call("POST", "/admin/catalog/aliases", g.as, map[string]any{"model_id": glm, "aliases": []string{"x"}}).Status)

	// An alias route changed behind GateX's back is drift; 重新对账 restores it.
	_, err = g.db.Exec(`UPDATE composite_model_routes SET upstream_model = 'pub-model' WHERE public_model = 'GLM-5.3' AND deleted_at IS NULL`)
	require.NoError(t, err)
	r = g.call("GET", "/admin/catalog/gateway", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"kind":"route","ref":"GLM-5.3","detail":"route changed"`, r.raw)
	r = g.call("POST", "/admin/catalog/reconcile", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "openai>glm-5.3", g.upstreamRoutes()["GLM-5.3"])
	g.noDrift()

	// Deleting a never-published model deletes its aliases with it.
	r = g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "draft-only", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 201, r.Status, r.raw)
	r.into(t, &d)
	draft := int64(d["id"].(float64))
	r, _ = g.aliases(draft, "Draft-Old")
	require.Equal(t, 201, r.Status, r.raw)
	r = g.call("DELETE", fmt.Sprintf("/admin/catalog/models/%d?row_version=%v", draft, d["row_version"]), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, g.listAliases(), "Draft-Old")
	require.False(t, slices.Contains(g.allowed(g.bob.NativeUserID), "Draft-Old"))
}
