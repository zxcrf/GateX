//go:build integration

package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
)

// Correctness re-review N1: since the aliases slice, two granted models whose
// names are variants of each other conflict too (before, only granted x open
// did), and the reconciliation drops both. The models the preview serves now
// must not be such a pair.

// The preview catalog as it is: deepseek-v4.1-flash-1017 open, glm-5.3 and
// glm-5.3-flash granted, all published. A reconciliation keeps all three.
func TestThePreviewCatalogStaysServed(t *testing.T) {
	e := newEnv(t)
	ids := map[string]int64{}
	for _, c := range []struct{ code, access string }{
		{"deepseek-v4.1-flash-1017", catalog.AccessAll},
		{"glm-5.3", catalog.AccessGranted},
		{"glm-5.3-flash", catalog.AccessGranted},
	} {
		d := e.createOn(c.code, "openai", c.access, src(1, "gpt-5"))
		e.publishOK(d.ID)
		ids[c.code] = d.ID
	}
	gid := *e.gateway().GroupID

	_, err := e.svc.Reconcile(e.ctx)
	require.NoError(t, err, "no model failed, a conflict included")
	routes := e.up.routeMap(gid)
	for code, id := range ids {
		require.Contains(t, routes, code)
		d := e.get(id)
		require.Equal(t, catalog.StatusPublished, d.Status, code)
		require.Empty(t, d.LastPublishError, code)
		require.Contains(t, e.summary().Accounts["1"].Uses, code)
	}
	require.Empty(t, e.gateway().LastError)
	e.noDrift()
}

// What the first reconciliation does to such a pair served from before: both
// leave the gateway, and each model's last_publish_error names the other
// side. The catalog list and the 并发 card (Serving) carry that error.
func TestAGrantedPairFromBeforeIsDroppedAndNamed(t *testing.T) {
	e := newEnv(t)
	a := e.createOn("zeta", "openai", catalog.AccessAll, src(1, "gpt-5"))
	e.publishOK(a.ID)
	b := e.createOn("zeta-thinking", "openai", catalog.AccessAll, src(1, "gpt-5"))
	e.publishOK(b.ID)
	gid := *e.gateway().GroupID
	require.Contains(t, e.up.routeMap(gid), "zeta-thinking")
	// Granted both, as the old rule let them be.
	_, err := e.db.Exec(`UPDATE gatex_models SET access = 'granted' WHERE id = ANY(ARRAY[$1, $2]::bigint[])`, a.ID, b.ID)
	require.NoError(t, err)

	_, err = e.svc.Reconcile(e.ctx)
	require.ErrorIs(t, err, catalog.ErrReconcileFailed)
	routes := e.up.routeMap(gid)
	require.NotContains(t, routes, "zeta")
	require.NotContains(t, routes, "zeta-thinking")
	require.Equal(t, "gatex catalog: zeta and zeta-thinking are variants of one model name, and their models are not both open", e.get(a.ID).LastPublishError)
	require.Equal(t, "gatex catalog: zeta-thinking and zeta are variants of one model name, and their models are not both open", e.get(b.ID).LastPublishError)
	require.Contains(t, e.gateway().LastError, "zeta-thinking and zeta are variants")

	s, err := e.svc.Serving(e.ctx)
	require.NoError(t, err)
	seen := 0
	for _, m := range s.Models {
		if m.ID != a.ID && m.ID != b.ID {
			continue
		}
		seen++
		require.Contains(t, m.LastPublishError, "are variants of one model name", m.Code)
		require.Len(t, m.Sources, 1)
		require.False(t, m.Sources[0].Applied, "the card shows the source 未生效 with this error")
	}
	require.Equal(t, 2, seen)
}
