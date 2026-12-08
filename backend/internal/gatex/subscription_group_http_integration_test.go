//go:build integration

package gatex_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The subscription group (订阅模式): a second public composite group of
// subscription type, kept by the publisher exactly like the public group (the
// same routes, allowlist and channel), so a key bound to it calls the same
// catalog and upstream bills it against the member's subscription. Here with
// the real upstream services: the group, its routes and channel binding as
// upstream stores them, the id GET /team/me/model-aliases hands the web, and
// the grant projection on the plaza.
func TestSubscriptionGroupWithTheRealUpstream(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "secret-x", true)

	var pub, sub int64
	require.NoError(t, g.db.QueryRow(`SELECT group_id, sub_group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&pub, &sub))
	require.NotEqual(t, pub, sub)
	var name, subType, pubType string
	require.NoError(t, g.db.QueryRow(`SELECT name, subscription_type FROM groups WHERE id = $1 AND deleted_at IS NULL`, sub).Scan(&name, &subType))
	require.Equal(t, "gatex-public-sub", name)
	require.Equal(t, service.SubscriptionTypeSubscription, subType)
	require.NoError(t, g.db.QueryRow(`SELECT subscription_type FROM groups WHERE id = $1`, pub).Scan(&pubType))
	require.Equal(t, service.SubscriptionTypeStandard, pubType, "the public group stays the balance group")

	// The same routes and allowlist on both groups, and one channel pricing both.
	routes := func(gid int64) []string {
		rows, err := g.db.Query(`SELECT public_model || '=' || target_platform || '>' || upstream_model FROM composite_model_routes
WHERE group_id = $1 AND deleted_at IS NULL ORDER BY 1`, gid)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var s string
			require.NoError(t, rows.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, rows.Err())
		return out
	}
	require.Equal(t, []string{"pub-model=openai>pub-model", "secret-x=openai>secret-x", "secret-y=openai>secret-y"}, routes(pub))
	require.Equal(t, routes(pub), routes(sub))
	allowlist := func(gid int64) string {
		var al string
		require.NoError(t, g.db.QueryRow(`SELECT model_allowlist::text FROM groups WHERE id = $1`, gid).Scan(&al))
		return al
	}
	require.Equal(t, allowlist(pub), allowlist(sub))
	rows, err := g.db.Query(`SELECT group_id FROM channel_groups WHERE channel_id = (SELECT channel_id FROM gatex_public_gateway WHERE id = 1) ORDER BY group_id`)
	require.NoError(t, err)
	bound := []int64{}
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		bound = append(bound, id)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	want := []int64{pub, sub}
	slices.Sort(want)
	require.Equal(t, want, bound)
	g.noDrift()

	// The web learns the subscription group's id with the aliases (the plaza
	// shows it once, not as a second copy of the catalog).
	r := g.call("GET", "/team/me/model-aliases", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var p struct {
		GroupID    *int64 `json:"group_id"`
		SubGroupID *int64 `json:"subscription_group_id"`
	}
	r.into(t, &p)
	require.NotNil(t, p.GroupID)
	require.NotNil(t, p.SubGroupID)
	require.Equal(t, pub, *p.GroupID)
	require.Equal(t, sub, *p.SubGroupID)
	id, known := g.module.Grants.SubscriptionGroup()
	require.True(t, known)
	require.Equal(t, sub, id)

	// The plaza projects the subscription group like the public group: the
	// granted model reaches its holder only.
	plaza := func(native int64) map[string][]string {
		models := []service.PlazaModel{}
		for _, n := range g.pricedNames() {
			models = append(models, service.PlazaModel{Name: n, Platform: "openai"})
		}
		out := map[string][]string{}
		for _, grp := range servermiddleware.GatexPlazaGroups([]service.PlazaGroup{{ID: sub, Name: name, Models: models}}, native) {
			names := []string{}
			for _, m := range grp.Models {
				names = append(names, m.Name)
			}
			slices.Sort(names)
			out[grp.Name] = names
		}
		return out
	}
	require.Equal(t, map[string][]string{name: {"pub-model", "secret-x"}}, plaza(g.bob.NativeUserID))
	require.Equal(t, map[string][]string{name: {"pub-model"}}, plaza(g.carol.NativeUserID))
	require.Equal(t, map[string][]string{name: {"pub-model"}}, plaza(0))
}
