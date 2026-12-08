//go:build integration

package gatex_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// failWrites makes every write of the given upstream tables fail until the
// returned func runs: a reconciliation stops at the step that writes them.
func (g *grantsEnv) failWrites(tables ...string) func() {
	g.t.Helper()
	_, err := g.db.Exec(`CREATE OR REPLACE FUNCTION gatex_test_refuse() RETURNS trigger AS $$
BEGIN RAISE EXCEPTION 'write of % refused by the test', TG_TABLE_NAME; END $$ LANGUAGE plpgsql`)
	require.NoError(g.t, err)
	for _, tb := range tables {
		_, err := g.db.Exec(`CREATE TRIGGER gatex_test_refuse BEFORE INSERT OR UPDATE OR DELETE ON ` + tb + ` FOR EACH STATEMENT EXECUTE FUNCTION gatex_test_refuse()`)
		require.NoError(g.t, err)
	}
	return func() {
		for _, tb := range tables {
			_, err := g.db.Exec(`DROP TRIGGER gatex_test_refuse ON ` + tb)
			require.NoError(g.t, err)
		}
	}
}

func (g *grantsEnv) appliedAlias(name string) string {
	g.t.Helper()
	var code string
	require.NoError(g.t, g.db.QueryRow(`SELECT COALESCE(applied_summary->'aliases'->>$1, '') FROM gatex_public_gateway WHERE id = 1`, name).Scan(&code))
	return code
}

func (g *grantsEnv) gatewayError() string {
	g.t.Helper()
	var msg string
	require.NoError(g.t, g.db.QueryRow(`SELECT last_error FROM gatex_public_gateway WHERE id = 1`).Scan(&msg))
	return msg
}

func (g *grantsEnv) grantChanges() int {
	g.t.Helper()
	var n int
	require.NoError(g.t, g.db.QueryRow(`SELECT count(*) FROM gatex_grant_changes WHERE src = 'gatex_public_gateway'`).Scan(&n))
	return n
}

// An alias moved from a granted model to an open one is nobody's until the
// reconciliation has rewritten its route: while the route still sends the
// alias to the granted model, opening it to everybody would hand that model
// out. A run that stops before the routes keeps it withheld.
func TestAliasRetargetWaitsForItsRoute(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	r, _ := g.aliases(g.x, "X-Old")
	require.Equal(t, 201, r.Status, r.raw)
	g.eventually(g.bob.NativeUserID, "X-Old", true)
	g.eventually(g.carol.NativeUserID, "X-Old", false)
	require.Equal(t, "secret-x", g.appliedAlias("X-Old"))
	require.Equal(t, "secret-x", g.module.Grants.CanonicalModel("X-Old"))

	// Move it to the open model while the channel step fails (its price is
	// made to differ so the step has something to write).
	_, err := g.db.Exec(`UPDATE channel_model_pricing SET per_request_price = 0.5 WHERE models @> '["X-Old"]'`)
	require.NoError(t, err)
	restore := g.failWrites("channel_model_pricing", "composite_model_routes")
	before := g.grantChanges()
	old := g.listAliases()["X-Old"]
	r = g.call("PUT", fmt.Sprintf("/admin/catalog/aliases/%d", old.ID), g.adm, map[string]any{"row_version": old.RowVersion, "model_id": g.open})
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "GATEX_MODEL_PUBLISH_FAILED", r.Reason)
	require.Contains(t, g.gatewayError(), "channel", "the run stopped at the channel step")
	require.Equal(t, "openai>secret-x", g.upstreamRoutes()["X-Old"], "the route was not rewritten")
	require.Equal(t, "secret-x", g.appliedAlias("X-Old"))
	require.Equal(t, "pending", g.listAliases()["X-Old"].State)
	// Withheld from everybody, the holder of its old model included; the
	// gateway still knows where its route leads.
	g.eventually(g.carol.NativeUserID, "X-Old", false)
	g.eventually(g.bob.NativeUserID, "X-Old", false)
	require.NotContains(t, g.allowed(g.erin.NativeUserID), "X-Old")
	require.Equal(t, "secret-x", g.module.Grants.CanonicalModel("X-Old"))
	require.Equal(t, before, g.grantChanges(), "nothing applied: the summary's aliases did not change")

	// The next reconciliation completes the move.
	restore()
	r = g.call("POST", "/admin/catalog/reconcile", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "openai>pub-model", g.upstreamRoutes()["X-Old"])
	require.Equal(t, "pub-model", g.appliedAlias("X-Old"))
	require.Greater(t, g.grantChanges(), before, "the applied change of the aliases is logged for the other instances")
	g.eventually(g.carol.NativeUserID, "X-Old", true)
	g.eventually(g.bob.NativeUserID, "X-Old", true)
	require.Equal(t, "pub-model", g.module.Grants.CanonicalModel("X-Old"))
	require.Equal(t, "active", g.listAliases()["X-Old"].State)
	g.noDrift()

	// Deleted and created again on the granted model while the routes cannot
	// be written: the route keeps naming the open model, so the alias is
	// withheld again (it would otherwise reach its holders on the open model's
	// route, and nobody else must see it either way).
	restore = g.failWrites("channel_model_pricing", "composite_model_routes")
	cur := g.listAliases()["X-Old"]
	r = g.call("DELETE", fmt.Sprintf("/admin/catalog/aliases/%d?row_version=%d", cur.ID, cur.RowVersion), g.adm, nil)
	require.Equal(t, 502, r.Status, r.raw)
	r, _ = g.aliases(g.x, "X-Old")
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "openai>pub-model", g.upstreamRoutes()["X-Old"])
	g.eventually(g.carol.NativeUserID, "X-Old", false)
	g.eventually(g.bob.NativeUserID, "X-Old", false)
	restore()
	require.Equal(t, 200, g.call("POST", "/admin/catalog/reconcile", g.adm, nil).Status)
	require.Equal(t, "openai>secret-x", g.upstreamRoutes()["X-Old"])
	g.eventually(g.bob.NativeUserID, "X-Old", true)
	require.NotContains(t, g.allowed(g.carol.NativeUserID), "X-Old")
	g.noDrift()
}
