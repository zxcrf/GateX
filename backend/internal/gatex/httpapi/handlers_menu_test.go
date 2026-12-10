//go:build unit

package httpapi

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

func menuPaths(items []menuItemResp) (keys []string, paths map[string]string) {
	paths = map[string]string{}
	for _, g := range items {
		for _, i := range g.Children {
			keys = append(keys, i.Key)
			paths[i.Key] = i.Path
		}
	}
	return keys, paths
}

func TestMenuPerRole(t *testing.T) {
	keys, paths := menuPaths(menuFor(portalMenu, domain.RoleTeamMember, nil))
	require.Equal(t, []string{"dashboard", "keys", "catalog", "usage", "bills"}, keys)
	require.Equal(t, "/app/gatex/dashboard", paths["dashboard"])
	require.Equal(t, "/app/gatex/usage", paths["usage"])

	keys, paths = menuPaths(menuFor(portalMenu, domain.RoleTeamAdmin, nil))
	require.Equal(t, []string{"dashboard", "keys", "catalog", "usage", "bills", "team-manage", "model-grants"}, keys)
	require.Equal(t, "/app/gatex/team/dashboard", paths["dashboard"])
	require.Equal(t, "/app/gatex/usage/team", paths["usage"])

	keys, paths = menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, nil))
	require.Len(t, keys, 43)
	require.NotContains(t, keys, "catalog")
	require.Equal(t, "/app/gatex/platform/dashboard", paths["dashboard"])
	require.Equal(t, "/app/aistack/admin/models/benchmark", paths["aistack-benchmark-tasks"])
}

func TestMenuHidesWhatAIStackHasOff(t *testing.T) {
	keys, _ := menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{"benchpilot": false}))
	require.Len(t, keys, 35)
	require.Contains(t, keys, "aistack-benchmark-tasks")
	require.NotContains(t, keys, "aistack-host-checks")

	keys, _ = menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{"benchpilot": true}))
	require.Len(t, keys, 43)
}

// A misspelt role or a duplicate key would hide an entry or break the sidebar.
func TestMenuFileIsConsistent(t *testing.T) {
	roles := []string{menuRolePlatformAdmin, domain.RoleTeamAdmin, domain.RoleTeamMember}
	seen := map[string]bool{}
	var check func(es []menuEntry)
	check = func(es []menuEntry) {
		for _, e := range es {
			require.False(t, seen[e.Key], "duplicate key %s", e.Key)
			seen[e.Key] = true
			require.NotEmpty(t, e.LabelKey, e.Key)
			require.NotEmpty(t, e.Icon, e.Key)
			require.Subset(t, roles, e.Roles, e.Key)
			for r := range e.PathFor {
				require.Contains(t, roles, r, e.Key)
			}
			require.NotEqual(t, e.Path == "", len(e.Children) == 0, "%s: a page or a group", e.Key)
			check(e.Children)
		}
	}
	check(portalMenu)
}
