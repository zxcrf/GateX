//go:build integration

package gatex_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/portalmenu"
	"github.com/Wei-Shaw/sub2api/internal/web"
)

// Pages AIStack has switched off are not offered; AIStack is asked without a ticket.
func TestPortalMenuFollowsAIStackCapabilities(t *testing.T) {
	e, fake := newAIStackEnv(t)
	r := e.do("GET", base+"/team/menu", e.admin().jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, "/portal/aistack/admin/models/benchmark\"")
	require.NotContains(t, r.raw, "/portal/aistack/admin/clusters/host-checks")
	require.Equal(t, []string{""}, fake.tickets)
}

type publicMenuItem struct {
	Key       string            `json:"key"`
	Icon      string            `json:"icon"`
	Labels    map[string]string `json:"labels"`
	Path      string            `json:"path"`
	ActiveFor []string          `json:"active_for"`
	Children  []publicMenuItem  `json:"children"`
}

type publicMenuResponse struct {
	Role  string           `json:"role"`
	Items []publicMenuItem `json:"items"`
}

func publicMenu(t *testing.T, e *env, token string) publicMenuResponse {
	t.Helper()
	r := e.do("GET", base+"/team/menu", token, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var out publicMenuResponse
	r.into(t, &out)
	return out
}

func findPublicMenu(items []publicMenuItem, key string) *publicMenuItem {
	for i := range items {
		if items[i].Key == key {
			return &items[i]
		}
		if found := findPublicMenu(items[i].Children, key); found != nil {
			return found
		}
	}
	return nil
}

func TestPortalMenuFollowsTheRole(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	team := e.createTeam(adm, adm.teamID, "menu-team")

	read := func(s *session) (role string, paths []string) {
		r := e.do("GET", base+"/team/menu", s.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var d struct {
			Role  string `json:"role"`
			Items []struct {
				Children []struct {
					Path string `json:"path"`
				} `json:"children"`
			} `json:"items"`
		}
		r.into(t, &d)
		for _, g := range d.Items {
			for _, i := range g.Children {
				paths = append(paths, i.Path)
			}
		}
		return d.Role, paths
	}

	role, paths := read(adm)
	require.Equal(t, "platform_admin", role)
	require.Contains(t, paths, "/portal/aistack/admin/models")
	require.Contains(t, paths, "/portal/gatex/platform/settings")
	require.Contains(t, paths, "/portal/gatex/pivot")

	for want, dashboard := range map[string]string{"team_admin": "/portal/gatex/team/dashboard", "team_member": "/portal/gatex/dashboard"} {
		s := e.firstLogin(e.createMember(adm, team, want+"@example.com", want))
		role, paths = read(s)
		require.Equal(t, want, role)
		require.Contains(t, paths, dashboard)
		for _, p := range paths {
			require.False(t, strings.HasPrefix(p, "/portal/aistack/") || strings.HasPrefix(p, "/portal/gatex/platform/"), "%s sees %s", want, p)
		}
		require.Equal(t, want == "team_admin", strings.Contains(strings.Join(paths, " "), "/portal/gatex/team/teams"))
		require.Equal(t, want == "team_admin", strings.Contains(strings.Join(paths, " "), "/portal/gatex/pivot"))
	}
	require.Equal(t, 401, e.do("GET", base+"/team/menu", "", nil).Status)
}

func TestPortalMenuAdminCRUDAndVisibility(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	require.Equal(t, 401, e.do("GET", base+"/admin/portal-menus", "", nil).Status)
	team := e.createTeam(adm, adm.teamID, "menu-admin-auth")
	member := e.firstLogin(e.createMember(adm, team, "menu-admin-auth@example.com", "team_member"))
	require.Equal(t, 403, e.do("GET", base+"/admin/portal-menus", member.jwt, nil).Status)

	r := e.do("GET", base+"/admin/portal-menus", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var listed struct {
		Items []portalmenu.Item `json:"items"`
	}
	r.into(t, &listed)
	require.NotEmpty(t, listed.Items)
	var overview *portalmenu.Item
	for i := range listed.Items {
		if listed.Items[i].Key == "overview" {
			overview = &listed.Items[i]
		}
	}
	require.NotNil(t, overview)
	require.NotEmpty(t, overview.Children)

	groupBody := map[string]any{"parent_id": nil, "key": "managed-group",
		"labels": map[string]string{"zh-CN": "管理分组", "en": "Managed"}, "icon": "customGroup", "app": "", "path": nil,
		"roles": []string{"platform_admin"}, "path_for": map[string]string{}, "active_for": []string{},
		"capability": "", "sort_order": 90, "enabled": true}
	r = e.do("POST", base+"/admin/portal-menus", adm.jwt, groupBody)
	require.Equal(t, 200, r.Status, r.raw)
	// reply.Data is the answer's data already (env_integration_test.go: into).
	var group portalmenu.Item
	r.into(t, &group)
	require.NotZero(t, group.ID)
	require.NotZero(t, group.CreatedAt)

	pageBody := map[string]any{"parent_id": group.ID, "key": "managed-page",
		"labels": map[string]string{"zh-CN": "管理页面"}, "icon": "customIcon", "app": "gatex", "path": "/managed",
		"roles": []string{"platform_admin"}, "path_for": map[string]string{"platform_admin": "/managed-admin"},
		"active_for": []string{"/managed"}, "capability": "", "sort_order": 0, "enabled": true}
	r = e.do("POST", base+"/admin/portal-menus", adm.jwt, pageBody)
	require.Equal(t, 200, r.Status, r.raw)
	var page portalmenu.Item
	r.into(t, &page)

	r = e.do("GET", base+"/team/menu", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, `"roles"`)
	require.NotContains(t, r.raw, `"path_for"`)
	require.NotContains(t, r.raw, `"capability"`)
	menu := publicMenu(t, e, adm.jwt)
	managed := findPublicMenu(menu.Items, "managed-page")
	require.NotNil(t, managed)
	// each entry answers with its own labels: the page has only zh-CN, its group also en
	require.Equal(t, "管理页面", managed.Labels["zh-CN"])
	require.Equal(t, "Managed", findPublicMenu(menu.Items, "managed-group").Labels["en"])
	require.Equal(t, "customIcon", managed.Icon)
	require.True(t, strings.HasSuffix(managed.Path, "/managed-admin"), managed.Path)

	pageBody["enabled"] = false
	pageBody["roles"] = []string{}
	pageBody["sort_order"] = 7
	r = e.do("PUT", base+"/admin/portal-menus/"+strconv.FormatInt(page.ID, 10), adm.jwt, pageBody)
	require.Equal(t, 200, r.Status, r.raw)
	require.Nil(t, findPublicMenu(publicMenu(t, e, adm.jwt).Items, "managed-page"))

	r = e.do("DELETE", base+"/admin/portal-menus/"+strconv.FormatInt(group.ID, 10), adm.jwt, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_PORTAL_MENU_HAS_CHILDREN", r.Reason)
	require.Equal(t, 200, e.do("DELETE", base+"/admin/portal-menus/"+strconv.FormatInt(page.ID, 10), adm.jwt, nil).Status)
	require.Equal(t, 200, e.do("DELETE", base+"/admin/portal-menus/"+strconv.FormatInt(group.ID, 10), adm.jwt, nil).Status)
}

func TestPortalMenuDisabledGroupHidesDescendants(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	r := e.do("GET", base+"/admin/portal-menus", adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var listed struct {
		Items []portalmenu.Item `json:"items"`
	}
	r.into(t, &listed)
	var overview portalmenu.Item
	for _, item := range listed.Items {
		if item.Key == "overview" {
			overview = item
		}
	}
	body := map[string]any{"parent_id": nil, "key": overview.Key, "labels": overview.Labels,
		"icon": overview.Icon, "app": "", "path": nil, "roles": overview.Roles, "path_for": overview.PathFor, "active_for": overview.ActiveFor,
		"capability": overview.Capability, "sort_order": overview.SortOrder, "enabled": false}
	r = e.do("PUT", base+"/admin/portal-menus/"+strconv.FormatInt(overview.ID, 10), adm.jwt, body)
	require.Equal(t, 200, r.Status, r.raw)
	require.Nil(t, findPublicMenu(publicMenu(t, e, adm.jwt).Items, "dashboard"))
}

func TestPortalMenuUsesCustomRoutePrefixesEverywhere(t *testing.T) {
	t.Setenv("PORTAL_CONTEXT_PATH", "/custom-portal")
	t.Setenv("AISTACK_CONTEXT_PATH", "/custom-ai")
	// The GateX segment is web.ContextPath(), read once per process: the test cannot change it, so it reads it.
	gx := web.ContextPath()
	e := newEnv(t, envOpts{})
	menu := publicMenu(t, e, e.admin().jwt)
	dashboard := findPublicMenu(menu.Items, "dashboard")
	require.NotNil(t, dashboard)
	require.Equal(t, "/custom-portal"+gx+"/platform/dashboard", dashboard.Path)
	require.Equal(t, []string{"/custom-portal" + gx + "/dashboard", "/custom-portal" + gx + "/team/dashboard",
		"/custom-portal" + gx + "/platform/dashboard"}, dashboard.ActiveFor)
	benchmark := findPublicMenu(menu.Items, "aistack-benchmark-tasks")
	require.NotNil(t, benchmark)
	require.Equal(t, "/custom-portal/custom-ai/admin/models/benchmark", benchmark.Path)
	require.Equal(t, []string{"/custom-portal/custom-ai/admin/models/benchmark"}, benchmark.ActiveFor)
}
