package middleware

// Tests of GatexPlazaGroups, the model plaza's view of the public group
// (GateX-owned file).

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func plazaNames(groups []service.PlazaGroup) map[string][]string {
	out := map[string][]string{}
	for _, g := range groups {
		names := []string{}
		for _, m := range g.Models {
			names = append(names, m.Name)
		}
		out[g.Name] = names
	}
	return out
}

func plazaModels(names ...string) []service.PlazaModel {
	out := make([]service.PlazaModel, 0, len(names))
	for _, n := range names {
		out = append(out, service.PlazaModel{Name: n, Platform: "openai"})
	}
	return out
}

func TestGatexPlazaGroupsShowsOnlyTheCallersProjection(t *testing.T) {
	// The public group's channel prices every published name: the open code
	// and its alias, and a granted code and its alias.
	groups := func() []service.PlazaGroup {
		return []service.PlazaGroup{
			{ID: 7, Name: "renamed-public", Models: plazaModels("Glm5.3-Chat", "glm-5.3", "glm5-legacy", "secret-qwen")},
			{ID: 3, Name: "other", Models: plazaModels("secret-qwen", "x")},
		}
	}
	src := &fakeGrantSource{group: 7, known: true, ready: true, users: map[int64][]string{}}
	src.set(0, "glm-5.3", "glm5-legacy")                               // open to everybody (PublicNames)
	src.set(1, "glm-5.3", "glm5-legacy")                               // a member without the grant
	src.set(2, "glm-5.3", "glm5-legacy", "secret-qwen", "Glm5.3-Chat") // the holder
	installGrantSource(t, src)

	in := groups()
	got := GatexPlazaGroups(in, 1)
	require.Equal(t, map[string][]string{"renamed-public": {"glm-5.3", "glm5-legacy"}, "other": {"secret-qwen", "x"}}, plazaNames(got),
		"the granted code and its alias are not shown to a member without the grant; other groups are untouched")
	require.Equal(t, groups(), in, "the input is not modified")

	got = GatexPlazaGroups(groups(), 2)
	require.Equal(t, []string{"Glm5.3-Chat", "glm-5.3", "glm5-legacy", "secret-qwen"}, plazaNames(got)["renamed-public"], "the holder sees them")

	// An anonymous visitor: the names open to everybody.
	require.Equal(t, []string{"glm-5.3", "glm5-legacy"}, plazaNames(GatexPlazaGroups(groups(), 0))["renamed-public"])

	// Nothing of the public group: a user with nothing, an unknown group id,
	// a snapshot not loaded (anonymous too), no source. Recognised by name as
	// well as by id.
	require.NotContains(t, plazaNames(GatexPlazaGroups(groups(), 99)), "renamed-public", "nothing left: the group is dropped")
	src.mu.Lock()
	src.known = false
	src.mu.Unlock()
	named := []service.PlazaGroup{{ID: 9, Name: GatexPublicGroupName, Models: plazaModels("glm-5.3")}, {ID: 3, Name: "other", Models: plazaModels("x")}}
	require.Equal(t, map[string][]string{"other": {"x"}}, plazaNames(GatexPlazaGroups(named, 2)))
	src.mu.Lock()
	src.known, src.ready = true, false
	src.mu.Unlock()
	require.NotContains(t, plazaNames(GatexPlazaGroups(groups(), 2)), "renamed-public")
	require.NotContains(t, plazaNames(GatexPlazaGroups(groups(), 0)), "renamed-public")
	SetGatexModelGrantSource(nil)
	require.Equal(t, map[string][]string{"other": {"x"}}, plazaNames(GatexPlazaGroups(named, 2)))
	require.Equal(t, map[string][]string{"renamed-public": {"Glm5.3-Chat", "glm-5.3", "glm5-legacy", "secret-qwen"}, "other": {"secret-qwen", "x"}},
		plazaNames(GatexPlazaGroups(groups(), 2)), "without a source only the name identifies the public group")
}
