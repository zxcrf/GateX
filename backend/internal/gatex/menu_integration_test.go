//go:build integration

package gatex_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Pages AIStack has switched off are not offered; AIStack is asked without a ticket.
func TestPortalMenuFollowsAIStackCapabilities(t *testing.T) {
	e, fake := newAIStackEnv(t)
	r := e.do("GET", base+"/team/menu", e.admin().jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, "/app/aistack/admin/models/benchmark\"")
	require.NotContains(t, r.raw, "/app/aistack/admin/clusters/host-checks")
	require.Equal(t, []string{""}, fake.tickets)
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
	require.Contains(t, paths, "/app/aistack/admin/models")
	require.Contains(t, paths, "/app/gatex/platform/settings")

	for want, dashboard := range map[string]string{"team_admin": "/app/gatex/team/dashboard", "team_member": "/app/gatex/dashboard"} {
		s := e.firstLogin(e.createMember(adm, team, want+"@example.com", want))
		role, paths = read(s)
		require.Equal(t, want, role)
		require.Contains(t, paths, dashboard)
		for _, p := range paths {
			require.False(t, strings.HasPrefix(p, "/app/aistack/") || strings.HasPrefix(p, "/app/gatex/platform/"), "%s sees %s", want, p)
		}
		require.Equal(t, want == "team_admin", strings.Contains(strings.Join(paths, " "), "/app/gatex/team/teams"))
	}
	require.Equal(t, 401, e.do("GET", base+"/team/menu", "", nil).Status)
}
