//go:build integration

package gatex_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The platform admin's own root-team row is the only platform-admin row. No
// role change, disable or removal of it may pass through the team API: a
// demoted row stops being protected and the next projection would demote the
// upstream admin itself.
func TestPlatformAdminRowIsProtectedThroughHTTP(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	row := fmt.Sprintf("%s/team/members/%d", base, adm.memberID)
	state := func() (role, status, upRole, upStatus string) {
		require.NoError(t, e.db.QueryRow(`SELECT m.role, m.status, u.role, u.status FROM gatex_members m
JOIN gatex_gateway_users u ON u.id = m.native_user_id WHERE m.id = $1`, adm.memberID).Scan(&role, &status, &upRole, &upStatus))
		return
	}
	intact := func(step string) {
		t.Helper()
		role, status, upRole, upStatus := state()
		require.Equal(t, []string{"team_admin", "active", "admin", "active"}, []string{role, status, upRole, upStatus}, step)
	}

	for _, c := range []struct {
		name, method string
		body         any
	}{
		{"demote", "PATCH", gin.H{"role": "team_member"}},
		{"disable", "PATCH", gin.H{"status": "disabled"}},
		{"remove", "DELETE", nil},
	} {
		r := e.do(c.method, row, adm.jwt, c.body)
		t.Logf("%s -> %d %s", c.name, r.Status, r.Reason)
		require.Equal(t, 409, r.Status, "%s: %s", c.name, r.raw)
		require.Equal(t, "GATEX_PLATFORM_ADMIN_HOLDER", r.Reason, c.name)
		intact(c.name)
	}
	// Re-stating the current role changes nothing and is not refused.
	same := e.do("PATCH", row, adm.jwt, gin.H{"role": "team_admin"})
	require.Equal(t, 200, same.Status, same.raw)
	intact("same role")
	// The platform admin still works afterwards.
	require.Equal(t, 200, e.do("GET", base+"/team/context", adm.jwt, nil).Status)

	// Nobody else can reach the row: a team admin gets 404 for it.
	ta := e.createTeam(adm, adm.teamID, "alpha")
	as := e.firstLogin(e.createMember(adm, ta, "alice@example.com", "team_admin"))
	for _, c := range []struct {
		method string
		body   any
	}{{"PATCH", gin.H{"role": "team_member"}}, {"PATCH", gin.H{"status": "disabled"}}, {"DELETE", nil}, {"GET", nil}} {
		require.Equal(t, 404, e.do(c.method, row, as.jwt, c.body).Status, c.method)
	}
	intact("team admin attempts")
}

type memberRow struct {
	ID           int64   `json:"id"`
	Role         string  `json:"role"`
	Status       string  `json:"status"`
	NativeUserID int64   `json:"native_user_id"`
	Balance      float64 `json:"balance"`
	Person       struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
	} `json:"person"`
}

type memberPage struct {
	Items []memberRow `json:"items"`
	Total int         `json:"total"`
	Pages int         `json:"pages"`
}

func (p memberPage) emails() []string {
	out := []string{}
	for _, it := range p.Items {
		out = append(out, it.Person.Email)
	}
	return out
}

// gapsEnv: root > alpha > sub, root > beta.
//
//	alpha: alice (admin), bob, a_b, axb, promo ("50% Club"), plain ("50 Club")
//	sub:   dave          beta: carol
type gapsEnv struct {
	*env
	adm, alice              *session
	alpha, sub, beta        int64
	bob, ab, axb, dave, car created
	promo, plain            created
}

func newGapsEnv(t *testing.T) *gapsEnv {
	e := newEnv(t, envOpts{})
	g := &gapsEnv{env: e, adm: e.admin()}
	g.alpha = e.createTeam(g.adm, g.adm.teamID, "alpha")
	g.sub = e.createTeam(g.adm, g.alpha, "sub")
	g.beta = e.createTeam(g.adm, g.adm.teamID, "beta")
	al := e.createMember(g.adm, g.alpha, "alice@example.com", "team_admin")
	g.bob = e.createMember(g.adm, g.alpha, "bob@example.com", "team_member")
	g.ab = e.createMember(g.adm, g.alpha, "a_b@example.com", "team_member")
	g.axb = e.createMember(g.adm, g.alpha, "axb@example.com", "team_member")
	g.promo = g.named(g.alpha, "promo@example.com", "50% Club")
	g.plain = g.named(g.alpha, "plain@example.com", "50 Club")
	g.dave = e.createMember(g.adm, g.sub, "dave@example.com", "team_member")
	g.car = e.createMember(g.adm, g.beta, "carol@example.com", "team_member")
	g.alice = e.firstLogin(al)
	return g
}

func (g *gapsEnv) named(team int64, email, name string) created {
	g.t.Helper()
	r := g.do("POST", fmt.Sprintf("%s/team/teams/%d/members", base, team), g.adm.jwt,
		gin.H{"email": email, "display_name": name, "role": "team_member"})
	require.Equal(g.t, 201, r.Status, r.raw)
	var d struct {
		Member struct {
			ID           int64 `json:"id"`
			NativeUserID int64 `json:"native_user_id"`
		} `json:"member"`
	}
	r.into(g.t, &d)
	return created{MemberID: d.Member.ID, NativeUserID: d.Member.NativeUserID, Email: email}
}

func (g *gapsEnv) setBalance(native int64, v float64) {
	g.t.Helper()
	_, err := g.db.Exec(`UPDATE gatex_gateway_users SET balance = $1 WHERE id = $2`, v, native)
	require.NoError(g.t, err)
}

func (g *gapsEnv) list(s *session, team int64, query string) memberPage {
	g.t.Helper()
	r := g.do("GET", fmt.Sprintf("%s/team/teams/%d/members?%s", base, team, query), s.jwt, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var p memberPage
	r.into(g.t, &p)
	return p
}

func TestMemberViewCarriesBalance(t *testing.T) {
	g := newGapsEnv(t)
	g.setBalance(g.bob.NativeUserID, 12.5)
	g.setBalance(g.dave.NativeUserID, 3.25)
	g.setBalance(g.car.NativeUserID, 99)
	g.setBalance(g.adm.native, 7)

	byEmail := func(p memberPage) map[string]float64 {
		out := map[string]float64{}
		for _, it := range p.Items {
			out[it.Person.Email] = it.Balance
		}
		return out
	}
	// A team admin sees the balances of its own scope, and only those.
	direct := g.list(g.alice, g.alpha, "")
	require.Equal(t, 6, direct.Total)
	require.Equal(t, map[string]float64{"alice@example.com": 0, "bob@example.com": 12.5, "a_b@example.com": 0,
		"axb@example.com": 0, "promo@example.com": 0, "plain@example.com": 0}, byEmail(direct))
	sub := byEmail(g.list(g.alice, g.alpha, "subtree=1"))
	require.Len(t, sub, 7)
	require.Equal(t, 3.25, sub["dave@example.com"])
	require.Equal(t, 12.5, sub["bob@example.com"])
	require.NotContains(t, sub, "carol@example.com")

	one := g.do("GET", fmt.Sprintf("%s/team/members/%d", base, g.bob.MemberID), g.alice.jwt, nil)
	require.Equal(t, 200, one.Status, one.raw)
	require.Equal(t, 12.5, one.field(t, "balance"))
	// Every listed row carries the field, also when the balance is zero.
	raw := g.do("GET", fmt.Sprintf("%s/team/teams/%d/members?q=axb", base, g.alpha), g.alice.jwt, nil)
	require.Contains(t, raw.raw, `"balance":0`)

	// Out of scope stays 404 and leaks no balance.
	for _, p := range []string{
		fmt.Sprintf("%s/team/members/%d", base, g.car.MemberID),
		fmt.Sprintf("%s/team/teams/%d/members", base, g.beta),
		fmt.Sprintf("%s/team/members/%d", base, g.adm.memberID),
	} {
		r := g.do("GET", p, g.alice.jwt, nil)
		require.Equal(t, 404, r.Status, p)
		require.NotContains(t, r.raw, "balance", p)
	}
	// The response to a patch is the same view.
	pt := g.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, g.bob.MemberID), g.alice.jwt, gin.H{"role": "team_admin"})
	require.Equal(t, 200, pt.Status, pt.raw)
	require.Equal(t, 12.5, pt.field(t, "balance"))

	// The platform admin sees everything, its own row included.
	all := byEmail(g.list(g.adm, g.adm.teamID, "subtree=1"))
	require.Equal(t, float64(99), all["carol@example.com"])
	require.Equal(t, float64(7), all[adminEmail])
}

func TestMembersListSearchAndRoleFilter(t *testing.T) {
	g := newGapsEnv(t)
	q := func(s string) string { return "q=" + url.QueryEscape(s) }

	// Substring over the real email and the display name, case-insensitive.
	require.Equal(t, []string{"bob@example.com"}, g.list(g.alice, g.alpha, q("BOB@EXA")).emails())
	require.ElementsMatch(t, []string{"promo@example.com", "plain@example.com"}, g.list(g.alice, g.alpha, q("club")).emails())
	require.Equal(t, 6, g.list(g.alice, g.alpha, q("  ")).Total, "blank q is no filter")
	// The synthetic upstream address (alpha-bob@...) is not searched.
	require.Zero(t, g.list(g.alice, g.alpha, q("alpha-")).Total)

	// LIKE wildcards are literal.
	require.Equal(t, []string{"a_b@example.com"}, g.list(g.alice, g.alpha, q("a_b")).emails())
	require.Equal(t, []string{"promo@example.com"}, g.list(g.alice, g.alpha, q("50%")).emails())
	require.Equal(t, []string{"promo@example.com"}, g.list(g.alice, g.alpha, q("%")).emails())
	require.Equal(t, []string{"a_b@example.com"}, g.list(g.alice, g.alpha, q("_")).emails())
	require.Zero(t, g.list(g.alice, g.alpha, q(`\`)).Total)
	require.Zero(t, g.list(g.alice, g.alpha, q(`%' OR 1=1 --`)).Total)

	// Role filter.
	require.Equal(t, []string{"alice@example.com"}, g.list(g.alice, g.alpha, "role=team_admin").emails())
	require.Equal(t, 5, g.list(g.alice, g.alpha, "role=team_member").Total)
	require.Equal(t, 6, g.list(g.alice, g.alpha, "role=team_member&subtree=1").Total)
	for _, bad := range []string{"role=owner", "role=TEAM_ADMIN", "role=team_admin%20", "q=" + strings.Repeat("x", 101), "q=a%00b"} {
		r := g.do("GET", fmt.Sprintf("%s/team/teams/%d/members?%s", base, g.alpha, bad), g.alice.jwt, nil)
		require.Equal(t, 400, r.Status, "%s: %s", bad, r.raw)
		require.Equal(t, "GATEX_INVALID_REQUEST", r.Reason, bad)
	}
	require.Zero(t, g.list(g.alice, g.alpha, "q="+strings.Repeat("x", 100)).Total, "100 characters is allowed")
	require.Zero(t, g.list(g.alice, g.alpha, "q="+url.QueryEscape(strings.Repeat("字", 100))).Total, "the limit counts characters")

	// Totals and pages describe the filtered set, page by page.
	seen := []string{}
	for page := 1; page <= 3; page++ {
		p := g.list(g.alice, g.alpha, fmt.Sprintf("role=team_member&q=example.com&page=%d&page_size=2", page))
		require.Equal(t, 5, p.Total)
		require.Equal(t, 3, p.Pages)
		seen = append(seen, p.emails()...)
	}
	require.ElementsMatch(t, []string{"bob@example.com", "a_b@example.com", "axb@example.com", "promo@example.com", "plain@example.com"}, seen)
	require.Empty(t, g.list(g.alice, g.alpha, "role=team_member&page=4&page_size=2").Items)

	// Combined with the status filter.
	dis := g.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, g.axb.MemberID), g.alice.jwt, gin.H{"status": "disabled"})
	require.Equal(t, 200, dis.Status, dis.raw)
	rm := g.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, g.ab.MemberID), g.alice.jwt, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, []string{"axb@example.com"}, g.list(g.alice, g.alpha, "status=disabled&role=team_member&q=x").emails())
	require.Equal(t, 4, g.list(g.alice, g.alpha, "role=team_member").Total, "removed members stay out by default")
	require.Equal(t, []string{"a_b@example.com"}, g.list(g.alice, g.alpha, "status=removed&q=a_b").emails())
	require.Equal(t, 5, g.list(g.alice, g.alpha, "status=all&role=team_member").Total)

	// A filter never widens the scope.
	require.Equal(t, 404, g.do("GET", fmt.Sprintf("%s/team/teams/%d/members?q=carol", base, g.beta), g.alice.jwt, nil).Status)
	require.Zero(t, g.list(g.alice, g.alpha, "subtree=1&q=carol").Total)
	require.Zero(t, g.list(g.alice, g.alpha, "subtree=1&"+q(adminEmail)).Total)
	require.Equal(t, []string{"carol@example.com"}, g.list(g.adm, g.adm.teamID, "subtree=1&q=carol").emails())
}

func TestTeamsListCarriesMemberCount(t *testing.T) {
	g := newGapsEnv(t)
	counts := func(s *session) map[int64]int {
		r := g.do("GET", base+"/team/teams", s.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var ts []struct {
			ID          int64  `json:"id"`
			Code        string `json:"code"`
			MemberCount *int   `json:"member_count"`
		}
		r.into(t, &ts)
		out := map[int64]int{}
		for _, x := range ts {
			require.NotNil(t, x.MemberCount, "team %s has no member_count: %s", x.Code, r.raw)
			out[x.ID] = *x.MemberCount
		}
		return out
	}
	empty := g.createTeam(g.adm, g.alpha, "empty")
	require.Equal(t, map[int64]int{g.adm.teamID: 1, g.alpha: 6, g.sub: 1, g.beta: 1, empty: 0}, counts(g.adm))
	require.Equal(t, map[int64]int{g.alpha: 6, g.sub: 1, empty: 0}, counts(g.alice), "direct members of the teams in scope only")

	// Disabled members count, removed members do not.
	require.Equal(t, 200, g.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, g.axb.MemberID), g.alice.jwt, gin.H{"status": "disabled"}).Status)
	require.Equal(t, 6, counts(g.alice)[g.alpha])
	require.Equal(t, 200, g.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, g.ab.MemberID), g.alice.jwt, nil).Status)
	require.Equal(t, 200, g.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, g.dave.MemberID), g.alice.jwt, nil).Status)
	got := counts(g.alice)
	require.Equal(t, map[int64]int{g.alpha: 5, g.sub: 0, empty: 0}, got)

	// It agrees with /counts (active + disabled, direct) for every team.
	for id, n := range got {
		c := g.do("GET", fmt.Sprintf("%s/team/teams/%d/counts", base, id), g.alice.jwt, nil)
		require.Equal(t, 200, c.Status, c.raw)
		var m map[string]int
		c.into(t, &m)
		require.Equal(t, m["active"]+m["disabled"], n, "team %d", id)
	}
	// The single-team view is unchanged: no count there.
	one := g.do("GET", fmt.Sprintf("%s/team/teams/%d", base, g.alpha), g.alice.jwt, nil)
	require.Equal(t, 200, one.Status)
	require.NotContains(t, one.raw, "member_count")
}
