//go:build integration

package gatex_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Public names are compared by upstream's channel pricing key: claude-*
// spellings that differ by '.' and '-' are one price entry upstream, and a
// channel listing both is refused (MODEL_PATTERN_CONFLICT), which would stop
// every reconciliation. Correctness review M1.
func TestAliasAndCodeNamesShareThePricingKey(t *testing.T) {
	g := newGrantsEnv(t)
	var acct int64
	require.NoError(t, g.db.QueryRow(`SELECT id FROM accounts WHERE name = 'grants-openai'`).Scan(&acct))

	// gatex_name_key() is service.GatexPricingNameKey in SQL.
	for _, n := range []string{"claude-sonnet-4.5", " Claude-Sonnet-4.5 ", "GLM-5.3", "gpt-5.1", "vendor/claude-x.1", "claude-"} {
		var k string
		require.NoError(t, g.db.QueryRow(`SELECT gatex_name_key($1)`, n).Scan(&k))
		require.Equal(t, service.GatexPricingNameKey(n), k, n)
	}
	// The key does not follow the caller's search_path (security re-review
	// S-d): a schema ahead of pg_catalog whose lower() and replace() answer
	// something else changes nothing.
	tx, err := g.db.Begin()
	require.NoError(t, err)
	for _, q := range []string{
		`CREATE SCHEMA gatex_shadow`,
		`CREATE FUNCTION gatex_shadow.lower(text) RETURNS text LANGUAGE sql AS $$ SELECT 'shadowed' $$`,
		`CREATE FUNCTION gatex_shadow.replace(text, text, text) RETURNS text LANGUAGE sql AS $$ SELECT 'shadowed' $$`,
		// The unqualified body the function had before, for comparison.
		`CREATE FUNCTION public.gatex_unqualified_key(name text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
		   SELECT CASE WHEN starts_with(k, 'claude-') THEN replace(k, '.', '-') ELSE k END FROM (SELECT lower(btrim(name)) AS k) s $$`,
		`SET LOCAL search_path = gatex_shadow, pg_catalog, public`,
	} {
		_, err = tx.Exec(q)
		require.NoError(t, err, q)
	}
	var unqualified, keyed string
	require.NoError(t, tx.QueryRow(`SELECT gatex_unqualified_key('Claude-Sonnet-4.5'), gatex_name_key('Claude-Sonnet-4.5')`).Scan(&unqualified, &keyed))
	require.Equal(t, "shadowed", unqualified, "the shadow is in effect for an unqualified body")
	require.Equal(t, "claude-sonnet-4-5", keyed)
	require.NoError(t, tx.Rollback())

	_, err = g.db.Exec(`UPDATE accounts SET credentials = jsonb_set(credentials, '{model_mapping,claude-x-1}', '"gpt-5"') WHERE id = $1`, acct)
	require.NoError(t, err)
	cx := g.publish(acct, "claude-x-1", "all")

	// Another model's alias or code with the same key: refused.
	r, _ := g.aliases(g.open, "claude-x.1")
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_ALIAS_CONFLICT", r.Reason)
	require.Contains(t, string(r.Data), `"conflict_with":"claude-x-1"`)
	r = g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "claude-x.1", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_CODE_TAKEN", r.Reason)
	require.Contains(t, string(r.Data), `"conflict_code":"claude-x-1"`)

	// Another spelling of its own code is allowed and priced by the code: the
	// reconciliation goes through.
	r, rows := g.aliases(cx, "claude-x.1")
	require.Equal(t, 201, r.Status, r.raw)
	require.Equal(t, "active", rows[0].State)
	require.Equal(t, "openai>claude-x-1", g.upstreamRoutes()["claude-x.1"])
	require.NotContains(t, g.pricedNames(), "claude-x.1")
	g.noDrift()

	// Two aliases with one key: refused, in one request and across requests.
	r, _ = g.aliases(g.open, "claude-y.2", "Claude-Y-2")
	require.Equal(t, 400, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"reason":"duplicate"`)
	r, _ = g.aliases(g.open, "claude-y.2")
	require.Equal(t, 201, r.Status, r.raw)
	r, _ = g.aliases(g.x, "claude-y-2")
	require.Equal(t, 409, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"conflict_with":"claude-y.2"`)
	// A new code may not take an alias's key either.
	r = g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "claude-y-2", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 409, r.Status, r.raw)
	require.Contains(t, string(r.Data), `"conflict_alias":"claude-y.2"`)
	// The unique index holds the rule without the service.
	_, err = g.db.Exec(`INSERT INTO gatex_model_aliases (alias, model_id) VALUES ('Claude-Y-2', $1)`, g.x)
	require.ErrorContains(t, err, "gatex_model_aliases_name_key")
	g.noDrift()
}

// A variant collision caused by an alias names the alias (data.name) and the
// other model's name (data.conflict_code): the code alone would not tell the
// administrator what to change. Correctness review S3.
func TestAccessConflictNamesTheAlias(t *testing.T) {
	g := newGrantsEnv(t)
	// Two open models may share candidate forms.
	b := g.publishPriced("other-open", "per_request", map[string]any{"per_request_price": 0.01})
	r, _ := g.aliases(b, "pub-model-thinking")
	require.Equal(t, 201, r.Status, r.raw)

	d := g.catalogModel(b)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", b), g.adm, map[string]any{"row_version": d["row_version"], "access": "granted"})
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_ACCESS_CONFLICT", r.Reason)
	require.JSONEq(t, `{"name":"pub-model-thinking","conflict_code":"pub-model"}`, string(r.Data))
	require.Equal(t, "all", g.catalogModel(b)["access"])
	g.noDrift()
}
