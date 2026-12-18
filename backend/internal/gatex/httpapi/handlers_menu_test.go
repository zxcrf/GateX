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
	require.Equal(t, []string{"dashboard", "keys", "catalog", "playground", "usage", "bills"}, keys)
	require.Equal(t, "/app/gatex/dashboard", paths["dashboard"])
	require.Equal(t, "/app/gatex/playground", paths["playground"])
	require.Equal(t, "/app/gatex/usage", paths["usage"])

	keys, paths = menuPaths(menuFor(portalMenu, domain.RoleTeamAdmin, nil))
	require.Equal(t, []string{"dashboard", "keys", "catalog", "playground", "usage", "pivot", "bills", "team-manage", "model-grants"}, keys)
	require.Equal(t, "/app/gatex/team/dashboard", paths["dashboard"])
	require.Equal(t, "/app/gatex/usage/team", paths["usage"])

	keys, paths = menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, nil))
	require.Len(t, keys, 47)
	require.Contains(t, keys, "p-auto-router")
	require.Contains(t, keys, "aistack-ops-dashboard")
	require.Contains(t, keys, "pivot")
	require.Contains(t, keys, "p-subscriptions")
	require.Contains(t, keys, "p-finops")
	require.Contains(t, keys, "catalog")
	require.Contains(t, keys, "playground")
	require.Equal(t, "/app/gatex/platform/dashboard", paths["dashboard"])
	require.Equal(t, "/app/aistack/admin/models/benchmark", paths["aistack-benchmark-tasks"])
}

func TestMenuHidesWhatAIStackHasOff(t *testing.T) {
	keys, _ := menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{"benchpilot": false}))
	require.Len(t, keys, 42)
	require.Contains(t, keys, "aistack-benchmark-tasks")
	require.NotContains(t, keys, "aistack-datasets")

	keys, _ = menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{"benchpilot": true}))
	require.Len(t, keys, 47)
}

// Higress 迁移 follows gatex.higress_import.enabled, as in the standalone menu: off, the entry goes.
func TestMenuHidesHigressImportWhileSwitchedOff(t *testing.T) {
	keys, _ := menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{capabilityHigressImport: false}))
	require.NotContains(t, keys, "p-higress-import")
	require.Len(t, keys, 46)

	keys, _ = menuPaths(menuFor(portalMenu, menuRolePlatformAdmin, map[string]bool{capabilityHigressImport: true}))
	require.Contains(t, keys, "p-higress-import")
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

// The composed-prefix scheme: portal_menu.json stays the authored /app/* source, the handler rewrites the
// prefixes it answers with. The parsed file's slices must not be mutated.
func TestMenuRequiresExplicitRoleAndEnabledAncestors(t *testing.T) {
	entries := []menuEntry{{
		Key: "group", LabelKey: "nav.group", Labels: map[string]string{"zh-CN": "分组"}, Enabled: true,
		Roles: []string{menuRolePlatformAdmin, domain.RoleTeamAdmin, domain.RoleTeamMember},
		Children: []menuEntry{
			{Key: "hidden", LabelKey: "nav.hidden", Labels: map[string]string{"zh-CN": "隐藏"}, App: "gatex", Path: "/hidden", Enabled: true},
			{Key: "shown", LabelKey: "nav.shown", Labels: map[string]string{"zh-CN": "显示"}, App: "gatex", Path: "/shown", Roles: []string{domain.RoleTeamMember}, Enabled: true},
		},
	}}
	items := menuFor(entries, domain.RoleTeamMember, nil)
	require.Len(t, items, 1)
	require.Equal(t, []string{"shown"}, []string{items[0].Children[0].Key})
	require.Equal(t, map[string]string{"zh-CN": "显示"}, items[0].Children[0].Labels)

	entries[0].Enabled = false
	require.Empty(t, menuFor(entries, domain.RoleTeamMember, nil), "a disabled group hides all descendants")
}

func TestMenuComposesRelativePaths(t *testing.T) {
	entries := []menuEntry{{Key: "group", Enabled: true, Roles: []string{menuRolePlatformAdmin}, Children: []menuEntry{{
		Key: "page", App: "aistack", Path: "/models", Roles: []string{menuRolePlatformAdmin}, Enabled: true,
		PathFor: map[string]string{menuRolePlatformAdmin: "/models/benchmark"}, ActiveFor: []string{"/models", "/models/benchmark"},
	}}}}
	items := menuFor(entries, menuRolePlatformAdmin, nil)
	require.Equal(t, "/app/aistack/models/benchmark", items[0].Children[0].Path)
	require.Equal(t, []string{"/app/aistack/models", "/app/aistack/models/benchmark"}, items[0].Children[0].ActiveFor)

	items = withMenuPrefixes(items, "/custom/gx", "/custom/ai")
	require.Equal(t, "/custom/ai/models/benchmark", items[0].Children[0].Path)
	require.Equal(t, []string{"/custom/ai/models", "/custom/ai/models/benchmark"}, items[0].Children[0].ActiveFor)
}

func TestWithMenuPrefixes(t *testing.T) {
	items := []menuItemResp{
		{Path: "/app/gatex/dashboard", ActiveFor: []string{"/app/gatex/dashboard", "/app/gatex/team/dashboard"}},
		{Path: "/app/aistack/admin/models", ActiveFor: []string{"/app/aistack/admin/models"}},
		{Children: []menuItemResp{{Path: "/app/gatex/platform/ops"}}},
	}

	rewritten := withMenuPrefixes(items, "/portal/gatex", "/portal/aistack")
	require.Equal(t, "/portal/gatex/dashboard", rewritten[0].Path)
	require.Equal(t, []string{"/portal/gatex/dashboard", "/portal/gatex/team/dashboard"}, rewritten[0].ActiveFor)
	require.Equal(t, "/portal/aistack/admin/models", rewritten[1].Path)
	require.Equal(t, []string{"/portal/aistack/admin/models"}, rewritten[1].ActiveFor)
	require.Equal(t, "/portal/gatex/platform/ops", rewritten[2].Children[0].Path)
	require.Equal(t, "/app/gatex/dashboard", items[0].ActiveFor[0], "the parsed file's slice is not mutated")
	require.Equal(t, "/app/aistack/admin/models", items[1].ActiveFor[0], "the parsed file's slice is not mutated")

	// Unset prefixes keep the authored destinations as they are.
	unchanged := withMenuPrefixes(items, "", "")
	require.Equal(t, "/app/gatex/dashboard", unchanged[0].Path)
	require.Equal(t, "/app/gatex/platform/ops", unchanged[2].Children[0].Path)
}
