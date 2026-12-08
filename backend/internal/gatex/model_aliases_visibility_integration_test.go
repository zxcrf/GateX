//go:build integration

package gatex_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// What a member learns about aliases (映射) and models outside their reach:
// GET /team/me/model-aliases (the model plaza's 兼容名称) and the model plaza's
// public group (servermiddleware.GatexPlazaGroups) both read the member's own
// projection, so a granted model, its code and its aliases reach its holders
// only, and a draft's aliases nobody.

var ownAliasKeys = []string{"alias", "model"}

func (g *grantsEnv) ownAliases(s *session) (map[string]string, *reply) {
	g.t.Helper()
	r := g.call("GET", "/team/me/model-aliases", s, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var p struct {
		GroupID *int64           `json:"group_id"`
		Items   []map[string]any `json:"items"`
	}
	r.into(g.t, &p)
	gid, _, known := g.module.Grants.PublicGroup()
	require.True(g.t, known)
	require.NotNil(g.t, p.GroupID)
	require.Equal(g.t, gid, *p.GroupID, "the public group the aliases are served on")
	out := map[string]string{}
	for _, it := range p.Items {
		require.Equal(g.t, ownAliasKeys, jsonKeys(it))
		out[it["alias"].(string)] = it["model"].(string)
	}
	return out, r
}

// plaza runs the plaza's public group (every priced name of the public
// channel, as upstream lists it) and an unrelated group through the hook.
func (g *grantsEnv) plaza(native int64) map[string][]string {
	g.t.Helper()
	gid, _, _ := g.module.Grants.PublicGroup()
	var name string
	require.NoError(g.t, g.db.QueryRow(`SELECT name FROM groups WHERE id = $1`, gid).Scan(&name))
	models := []service.PlazaModel{}
	for _, n := range g.pricedNames() {
		models = append(models, service.PlazaModel{Name: n, Platform: "openai"})
	}
	in := []service.PlazaGroup{{ID: gid, Name: name, Models: models}, {ID: gid + 1000, Name: "elsewhere", Models: []service.PlazaModel{{Name: "secret-y"}}}}
	out := map[string][]string{}
	for _, grp := range servermiddleware.GatexPlazaGroups(in, native) {
		names := []string{}
		for _, m := range grp.Models {
			names = append(names, m.Name)
		}
		slices.Sort(names)
		key := grp.Name
		if grp.ID == gid {
			key = "public"
		}
		out[key] = names
	}
	return out
}

// availableChannels is what the 可用渠道 page keeps of the public channel (its
// priced names, bound to the public group) and of another channel, for native.
func (g *grantsEnv) availableChannels(native int64) map[string][]string {
	g.t.Helper()
	gid, _, _ := g.module.Grants.PublicGroup()
	var name string
	require.NoError(g.t, g.db.QueryRow(`SELECT name FROM groups WHERE id = $1`, gid).Scan(&name))
	models := []service.SupportedModel{}
	for _, n := range g.pricedNames() {
		models = append(models, service.SupportedModel{Name: n, Platform: "openai"})
	}
	in := []service.AvailableChannel{
		{ID: 1, Name: "public", Groups: []service.AvailableGroupRef{{ID: gid, Name: name}}, SupportedModels: models},
		{ID: 2, Name: "elsewhere", Groups: []service.AvailableGroupRef{{ID: gid + 1000, Name: "elsewhere"}}, SupportedModels: []service.SupportedModel{{Name: "secret-y"}}},
	}
	out := map[string][]string{}
	for _, ch := range servermiddleware.GatexAvailableChannels(in, native) {
		names := []string{}
		for _, m := range ch.SupportedModels {
			names = append(names, m.Name)
		}
		slices.Sort(names)
		out[ch.Name] = names
	}
	return out
}

func TestOwnModelAliasesAndPlazaShowOnlyWhatTheCallerMayCall(t *testing.T) {
	g := newGrantsEnv(t)
	require.True(t, servermiddleware.GatexModelGrantSourceInstalled())

	// pub-model (open): a case-only alias and another name; secret-x and
	// secret-y (granted): one each; a draft: one.
	for _, c := range []struct {
		model int64
		names []string
	}{{g.open, []string{"Pub-Model", "pub-legacy"}}, {g.x, []string{"X-Old"}}, {g.y, []string{"y-old"}}} {
		r, _ := g.aliases(c.model, c.names...)
		require.Equal(t, 201, r.Status, r.raw)
	}
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": "draft-z", "platform": "openai",
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.02}})
	require.Equal(t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(t, &d)
	r, _ = g.aliases(int64(d["id"].(float64)), "z-old")
	require.Equal(t, 201, r.Status, r.raw)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "X-Old", true)
	g.eventually(g.carol.NativeUserID, "pub-legacy", true)
	require.Equal(t, []string{"X-Old", "pub-legacy", "pub-model", "secret-x", "secret-y", "y-old"}, g.pricedNames(),
		"upstream's plaza would list every one of these on the public group")

	open := map[string]string{"Pub-Model": "pub-model", "pub-legacy": "pub-model"}
	hidden := []string{"secret-x", "X-Old", "secret-y", "y-old", "draft-z", "z-old"}

	// The holder: the open aliases, the case-only one included, and the held model's.
	got, _ := g.ownAliases(g.bs)
	require.Equal(t, map[string]string{"Pub-Model": "pub-model", "pub-legacy": "pub-model", "X-Old": "secret-x"}, got)
	require.Equal(t, map[string][]string{"public": {"X-Old", "pub-legacy", "pub-model", "secret-x"}, "elsewhere": {"secret-y"}}, g.plaza(g.bob.NativeUserID))

	// Members without a grant, a team admin and the platform admin included:
	// nothing of a granted model, not even its name.
	for name, s := range map[string]*session{"alice": g.as, "carol": g.cs, "admin": g.adm} {
		got, r := g.ownAliases(s)
		require.Equal(t, open, got, name)
		for _, h := range hidden {
			require.NotContains(t, r.raw, h, "%s: %s", name, h)
		}
	}
	for _, native := range []int64{g.alice.NativeUserID, g.carol.NativeUserID, g.erin.NativeUserID} {
		require.Equal(t, map[string][]string{"public": {"pub-legacy", "pub-model"}, "elsewhere": {"secret-y"}}, g.plaza(native),
			"the granted codes and aliases are off the public group; other groups are upstream's")
	}
	require.Equal(t, map[string][]string{"public": {"pub-legacy", "pub-model"}, "elsewhere": {"secret-y"}}, g.plaza(0),
		"anonymous: the names open to everybody")
	// The 可用渠道 page the same way (it needs a signed-in user).
	require.Equal(t, map[string][]string{"public": {"X-Old", "pub-legacy", "pub-model", "secret-x"}, "elsewhere": {"secret-y"}}, g.availableChannels(g.bob.NativeUserID))
	for _, native := range []int64{g.alice.NativeUserID, g.carol.NativeUserID, g.erin.NativeUserID} {
		require.Equal(t, map[string][]string{"public": {"pub-legacy", "pub-model"}, "elsewhere": {"secret-y"}}, g.availableChannels(native))
	}
	require.Equal(t, map[string][]string{"elsewhere": {"secret-y"}}, g.availableChannels(0))

	// Revoking takes the held model's aliases away again.
	require.Equal(t, 200, g.revoke(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "X-Old", false)
	got, _ = g.ownAliases(g.bs)
	require.Equal(t, open, got)
	require.Equal(t, []string{"pub-legacy", "pub-model"}, g.plaza(g.bob.NativeUserID)["public"])

	// Signed out: refused like every /team route.
	require.Equal(t, 401, g.call("GET", "/team/me/model-aliases", nil, nil).Status)
}
