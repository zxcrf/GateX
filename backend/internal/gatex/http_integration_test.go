//go:build integration

package gatex_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/bootstrap"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestHappyPathThroughHTTP(t *testing.T) {
	e := newEnv(t, envOpts{})
	// login -> memberships -> select-team as the platform admin.
	adm := e.admin()
	code, uid := e.whoami(adm.jwt)
	require.Equal(t, 200, code)
	require.Equal(t, adm.native, uid, "the minted token resolves to the mapped upstream user through the real JWT middleware")

	ctx := e.do("GET", base+"/team/context", adm.jwt, nil)
	require.Equal(t, 200, ctx.Status, ctx.raw)
	require.Equal(t, true, ctx.field(t, "platform"))
	require.Equal(t, "team_admin", ctx.field(t, "role"))
	require.NotZero(t, ctx.id(t, "scope_root"))

	a := e.createTeam(adm, adm.teamID, "acme")
	c := e.createMember(adm, a, "Bob@Example.com", "team_member")
	require.True(t, c.NewPerson)
	require.NotEmpty(t, c.TempPassword, "temporary password is returned on creation")

	// The temporary password is shown once: a later read never carries it.
	g := e.do("GET", fmt.Sprintf("%s/team/members/%d", base, c.MemberID), adm.jwt, nil)
	require.Equal(t, 200, g.Status)
	require.NotContains(t, g.raw, c.TempPassword)
	require.NotContains(t, g.raw, "temp_password")

	// The new person is forced to change the password; afterwards the token maps to the new row.
	bob := e.firstLogin(c)
	require.Equal(t, c.NativeUserID, bob.native)
	code, uid = e.whoami(bob.jwt)
	require.Equal(t, 200, code)
	require.Equal(t, c.NativeUserID, uid)
	bctx := e.do("GET", base+"/team/context", bob.jwt, nil)
	require.Equal(t, 200, bctx.Status, bctx.raw)
	require.Equal(t, "team_member", bctx.field(t, "role"))
	require.Equal(t, false, bctx.field(t, "platform"))

	// The synthetic upstream address can never log in upstream, with any password.
	_, _, err := e.auth.Login(context.Background(), "acme-bob@example.com", goodPW)
	require.Error(t, err)

	// /auth/me and logout
	me := e.do("GET", base+"/auth/me", bob.gxs, nil)
	require.Equal(t, 200, me.Status)
	require.Equal(t, false, me.field(t, "must_change_password"))
	pm := e.do("PATCH", base+"/auth/me", bob.gxs, gin.H{"display_name": "Bobby"})
	require.Equal(t, 200, pm.Status, pm.raw)
	require.Equal(t, "Bobby", pm.field(t, "display_name"))
	require.Equal(t, 200, e.do("POST", base+"/auth/logout", bob.gxs, nil).Status)
	require.Equal(t, 401, e.do("GET", base+"/auth/me", bob.gxs, nil).Status)
}

func TestSameHumanTwoTeamsDisjoint(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	root := adm.teamID
	ta, tb := e.createTeam(adm, root, "alpha"), e.createTeam(adm, root, "beta")

	alicaA := e.createMember(adm, ta, "alice@example.com", "team_admin")
	bobA := e.createMember(adm, ta, "bob@example.com", "team_member")
	carolB := e.createMember(adm, tb, "carol@example.com", "team_member")
	// the same human joins B as an admin: existing person, no new password
	aliceB := e.createMember(adm, tb, "alice@example.com", "team_admin")
	require.False(t, aliceB.NewPerson)
	require.Empty(t, aliceB.TempPassword)
	require.Equal(t, alicaA.PersonID, aliceB.PersonID)
	require.NotEqual(t, alicaA.NativeUserID, aliceB.NativeUserID, "one upstream row per membership")

	// keys of the two rows
	for _, k := range []struct {
		native int64
		key    string
	}{{bobA.NativeUserID, "sk-bobbobbobbobbobbobbobbobbobbobbobbobbobbob"}, {carolB.NativeUserID, "sk-carolcarolcarolcarolcarolcarolcarolcarol"}} {
		_, err := e.db.Exec(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,'k')`, k.native, k.key)
		require.NoError(t, err)
	}

	s := e.firstLogin(alicaA)
	ms := e.memberships(s)
	require.Len(t, ms, 2)

	list := func(team int64, sub string) []string {
		r := e.do("GET", fmt.Sprintf("%s/team/teams/%d/members?%s", base, team, sub), s.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var d struct {
			Items []struct {
				Person struct {
					Email string `json:"email"`
				} `json:"person"`
			} `json:"items"`
		}
		r.into(t, &d)
		var out []string
		for _, it := range d.Items {
			out = append(out, it.Person.Email)
		}
		return out
	}

	// Selected team A.
	require.ElementsMatch(t, []string{"alice@example.com", "bob@example.com"}, list(ta, ""))
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/teams/%d", base, tb), s.jwt, nil).Status, "team B is outside A's scope")
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/members/%d", base, carolB.MemberID), s.jwt, nil).Status)
	keysA := e.do("GET", fmt.Sprintf("%s/team/members/%d/keys", base, bobA.MemberID), s.jwt, nil)
	require.Equal(t, 200, keysA.Status, keysA.raw)
	require.Contains(t, keysA.raw, "masked_key")
	require.NotContains(t, keysA.raw, "bobbobbobbobbobbobbobbob", "key values are masked")
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/members/%d/keys", base, carolB.MemberID), s.jwt, nil).Status)
	uA := e.do("GET", fmt.Sprintf("%s/team/teams/%d/usage", base, ta), s.jwt, nil)
	require.Equal(t, 200, uA.Status, uA.raw)
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/teams/%d/usage", base, tb), s.jwt, nil).Status)

	// Switch to B with the same GateX session.
	e.selectOK(s, aliceB.MemberID)
	require.ElementsMatch(t, []string{"alice@example.com", "carol@example.com"}, list(tb, ""))
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/teams/%d", base, ta), s.jwt, nil).Status)
	require.Equal(t, 404, e.do("GET", fmt.Sprintf("%s/team/members/%d/keys", base, bobA.MemberID), s.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", fmt.Sprintf("%s/team/members/%d/keys", base, carolB.MemberID), s.jwt, nil).Status)
	code, uid := e.whoami(s.jwt)
	require.Equal(t, 200, code)
	require.Equal(t, aliceB.NativeUserID, uid)

	// usage is attributed to exactly each team's own rows
	e.stats.mu.Lock()
	defer e.stats.mu.Unlock()
	for _, ids := range e.stats.asked {
		require.NotContains(t, ids, carolB.NativeUserID, "team A usage never asks for B's rows")
	}
}

func TestAuthorisationBoundaries(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta, tb := e.createTeam(adm, adm.teamID, "alpha"), e.createTeam(adm, adm.teamID, "beta")
	alice := e.createMember(adm, ta, "alice@example.com", "team_admin")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	carol := e.createMember(adm, tb, "carol@example.com", "team_member")
	as, bs := e.firstLogin(alice), e.firstLogin(bob)

	// team_member: management endpoints are 403, /context works.
	for _, p := range []string{
		fmt.Sprintf("/team/teams/%d", ta), "/team/teams", fmt.Sprintf("/team/teams/%d/members", ta),
		fmt.Sprintf("/team/teams/%d/usage", ta), fmt.Sprintf("/team/members/%d/keys", bob.MemberID),
		fmt.Sprintf("/team/teams/%d/counts", ta), fmt.Sprintf("/team/teams/%d/groups", ta),
	} {
		r := e.do("GET", base+p, bs.jwt, nil)
		require.Equal(t, 403, r.Status, "%s: %s", p, r.raw)
	}
	require.Equal(t, 200, e.do("GET", base+"/team/context", bs.jwt, nil).Status)
	require.Equal(t, 403, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), bs.jwt, gin.H{"amount": 1, "direction": "grant"}).Status)

	// A-admin cannot reach B in any form (404, not 403).
	for _, req := range []struct{ m, p string }{
		{"GET", fmt.Sprintf("/team/teams/%d", tb)},
		{"PATCH", fmt.Sprintf("/team/teams/%d", tb)},
		{"GET", fmt.Sprintf("/team/teams/%d/members", tb)},
		{"GET", fmt.Sprintf("/team/teams/%d/transfers", tb)},
		{"GET", fmt.Sprintf("/team/teams/%d/groups", tb)},
		{"GET", fmt.Sprintf("/team/members/%d", carol.MemberID)},
		{"DELETE", fmt.Sprintf("/team/members/%d", carol.MemberID)},
		{"POST", fmt.Sprintf("/team/members/%d/force-logout", carol.MemberID)},
	} {
		r := e.do(req.m, base+req.p, as.jwt, gin.H{"name": "x"})
		require.Equal(t, 404, r.Status, "%s %s: %s", req.m, req.p, r.raw)
		require.Equal(t, httpapi.ReasonNotFound, r.Reason)
	}
	// platform-only operations are refused for a team admin.
	require.Equal(t, 403, e.do("DELETE", fmt.Sprintf("%s/team/teams/%d", base, ta), as.jwt, nil).Status)
	require.Equal(t, 403, e.do("POST", fmt.Sprintf("%s/team/teams/%d/move", base, ta), as.jwt, gin.H{"new_parent_id": tb}).Status)

	// Upstream admin routes and /gatex/admin reject a team admin JWT.
	require.Equal(t, 403, e.do("GET", "/api/v1/admin/ping", as.jwt, nil).Status)
	require.Equal(t, 403, e.do("GET", base+"/admin/users", as.jwt, nil).Status)
	require.Equal(t, 403, e.do("GET", base+"/admin/pending", bs.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", base+"/admin/users", adm.jwt, nil).Status)

	// scoped / key admin credentials are not accepted on /admin
	r := e.do("GET", base+"/admin/users", "", nil, hdr("x-api-key", "adm_sc_whatever"))
	require.NotEqual(t, 200, r.Status)
}

func TestNonGenuineAdminRowRejected(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	bob := e.createMember(adm, ta, "bob@example.com", "team_admin")
	s := e.firstLogin(bob)
	// someone promotes the synthetic row to admin upstream
	_, err := e.db.Exec(`UPDATE gatex_gateway_users SET role='admin' WHERE id=$1`, bob.NativeUserID)
	require.NoError(t, err)
	// the (still valid) token now reads as an upstream admin: upstream admin routes accept it ...
	require.Equal(t, 200, e.do("GET", "/api/v1/admin/ping", s.jwt, nil).Status)
	// ... but GateX does not treat it as a platform admin. Without a compliance
	// acknowledgement upstream's guard stops it first (423); with one, AdminScope refuses it (403).
	require.Equal(t, 423, e.do("GET", base+"/admin/users", s.jwt, nil).Status)
	_, err = e.db.Exec(`INSERT INTO settings (key, value) VALUES ($1, $2)`, bootstrap.ComplianceKey(bob.NativeUserID),
		`{"version":"`+bootstrap.ComplianceVersion+`","admin_user_id":`+fmt.Sprint(bob.NativeUserID)+`}`)
	require.NoError(t, err)
	for _, p := range []string{"/admin/users", "/admin/pending", "/admin/preflight"} {
		r := e.do("GET", base+p, s.jwt, nil)
		require.Equal(t, 403, r.Status, p+" "+r.raw)
	}
	r := e.do("GET", base+"/team/context", s.jwt, nil)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, 403, e.do("GET", base+"/team/teams", s.jwt, nil).Status)
}

func TestBackendModeAndTOTP(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	s := e.firstLogin(bob)

	e.settings.backend.Store(true)
	r := e.selectTeam(s, bob.MemberID)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_BACKEND_MODE", r.Reason)
	// the platform admin is unaffected
	as := e.loginOK(adminEmail, adminPW)
	require.Equal(t, 200, e.selectTeam(as, adm.memberID).Status)
	e.settings.backend.Store(false)

	// TOTP on the platform admin row
	e.totp.set(adm.native)
	as = e.loginOK(adminEmail, adminPW)
	r = e.selectTeam(as, adm.memberID)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "TOTP_REQUIRED", r.Reason)
	r = e.do("POST", base+"/auth/select-team", as.gxs, gin.H{"member_id": adm.memberID, "totp_code": "000000"})
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "TOTP_INVALID", r.Reason)
	require.Equal(t, 200, e.do("GET", base+"/auth/me", as.gxs, nil).Status, "a wrong code does not end the session")
	r = e.do("POST", base+"/auth/select-team", as.gxs, gin.H{"member_id": adm.memberID, "totp_code": totpCode})
	require.Equal(t, 200, r.Status, r.raw)
}

func TestCredentialSeparation(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	// a request without a gxs credential
	require.Equal(t, 401, e.do("GET", base+"/auth/me", "", nil).Status)
	// an upstream JWT is not a GateX session
	for _, p := range []string{"/auth/me", "/auth/memberships"} {
		require.Equal(t, 401, e.do("GET", base+p, adm.jwt, nil).Status, p)
	}
	require.Equal(t, 401, e.do("POST", base+"/auth/select-team", adm.jwt, gin.H{"member_id": 1}).Status)
	// a gxs token is not accepted on /team or /admin or upstream routes
	require.Equal(t, 401, e.do("GET", base+"/team/context", adm.gxs, nil).Status)
	require.Equal(t, 401, e.do("GET", base+"/admin/pending", adm.gxs, nil).Status)
	require.Equal(t, 401, e.do("GET", "/api/v1/user/whoami", adm.gxs, nil).Status)
	// a malformed / unknown gxs
	require.Equal(t, 401, e.do("GET", base+"/auth/me", "gxs_"+strings.Repeat("0", 64), nil).Status)
}

func TestIdempotentTransferAndMint(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	alice := e.createMember(adm, ta, "alice@example.com", "team_admin")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	as := e.firstLogin(alice)

	// only the platform admin mints
	mint := func(token string) *reply {
		return e.do("POST", fmt.Sprintf("%s/admin/members/%d/mint", base, alice.MemberID), token, gin.H{"amount": 100, "notes": "seed"}, hdr("Idempotency-Key", "mint-1"))
	}
	require.Equal(t, 403, mint(as.jwt).Status)
	require.Equal(t, 200, mint(adm.jwt).Status)
	require.Equal(t, 200, mint(adm.jwt).Status, "replayed mint")
	require.InDelta(t, 100, e.balance(alice.NativeUserID), 1e-9, "one mint")

	xfer := func(h ...opt) *reply {
		return e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
			gin.H{"amount": 10, "direction": "grant", "notes": "n"}, h...)
	}
	r1, r2 := xfer(hdr("Idempotency-Key", "t-1")), xfer(hdr("Idempotency-Key", "t-1"))
	require.Equal(t, 200, r1.Status, r1.raw)
	require.Equal(t, 200, r2.Status, r2.raw)
	require.Equal(t, r1.id(t, "id"), r2.id(t, "id"), "the replay returns the original ledger row")
	require.InDelta(t, 10, e.balance(bob.NativeUserID), 1e-9, "moved once")
	require.InDelta(t, 90, e.balance(alice.NativeUserID), 1e-9)
	// the same key with other parameters is a conflict
	r3 := e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
		gin.H{"amount": 11, "direction": "grant"}, hdr("Idempotency-Key", "t-1"))
	require.Equal(t, 409, r3.Status, r3.raw)
	// body field works as well; header and body must agree
	r4 := e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
		gin.H{"amount": 1, "direction": "grant", "idempotency_key": "b-1"}, hdr("Idempotency-Key", "other"))
	require.Equal(t, 400, r4.Status, r4.raw)
	require.Equal(t, 200, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
		gin.H{"amount": 1, "direction": "grant", "idempotency_key": "b-1"}).Status)
	// overdraft, reclaim
	require.Equal(t, 409, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
		gin.H{"amount": 1000, "direction": "grant"}).Status)
	require.Equal(t, 200, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt,
		gin.H{"amount": 5, "direction": "reclaim"}).Status)
	// ledger
	tr := e.do("GET", fmt.Sprintf("%s/team/members/%d/transfers", base, bob.MemberID), as.jwt, nil)
	require.Equal(t, 200, tr.Status, tr.raw)
	require.EqualValues(t, 3, tr.id(t, "total"))
	// validation
	require.Equal(t, 400, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt, gin.H{"amount": -1, "direction": "grant"}).Status)
	require.Equal(t, 400, e.do("POST", fmt.Sprintf("%s/team/members/%d/balance", base, bob.MemberID), as.jwt, gin.H{"amount": 1, "direction": "sideways"}).Status)
}

func TestTeamDisableProjectsToUpstream(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	child := e.createTeam(adm, ta, "child")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	dan := e.createMember(adm, child, "dan@example.com", "team_member")
	bs, ds := e.firstLogin(bob), e.firstLogin(dan)
	for _, s := range []*session{bs, ds} {
		code, _ := e.whoami(s.jwt)
		require.Equal(t, 200, code)
	}
	r := e.do("PATCH", fmt.Sprintf("%s/team/teams/%d", base, ta), adm.jwt, gin.H{"status": "disabled"})
	require.Contains(t, []int{200, 202}, r.Status, r.raw)
	for _, s := range []*session{bs, ds} {
		code, _ := e.whoami(s.jwt)
		require.Equal(t, 401, code, "the disabled team's members lose upstream access")
	}
}

func TestMemberLifecycleEndpoints(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	alice := e.createMember(adm, ta, "alice@example.com", "team_admin")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	as := e.firstLogin(alice)

	// role / status patch: exactly one field
	require.Equal(t, 400, e.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, bob.MemberID), as.jwt, gin.H{"role": "team_admin", "status": "disabled"}).Status)
	require.Equal(t, 400, e.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, bob.MemberID), as.jwt, gin.H{}).Status)
	r := e.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, bob.MemberID), as.jwt, gin.H{"status": "disabled"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "disabled", r.field(t, "status"))
	// self targets are refused
	require.Equal(t, 403, e.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, alice.MemberID), as.jwt, gin.H{"status": "disabled"}).Status)
	// status filter and paging on the listing
	l := e.do("GET", fmt.Sprintf("%s/team/teams/%d/members?status=disabled&page=1&page_size=500", base, ta), as.jwt, nil)
	require.Equal(t, 200, l.Status, l.raw)
	require.EqualValues(t, 1, l.id(t, "total"))
	require.EqualValues(t, httpapi.MaxPageSize, l.id(t, "page_size"))
	require.Equal(t, 400, e.do("GET", fmt.Sprintf("%s/team/teams/%d/members?status=bogus", base, ta), as.jwt, nil).Status)
	require.Equal(t, 400, e.do("GET", fmt.Sprintf("%s/team/teams/%d/members?page=0", base, ta), as.jwt, nil).Status)
	// strict ids
	for _, id := range []string{"0", "-1", "abc", "99999999999999999999", "1e3"} {
		require.Equal(t, 400, e.do("GET", base+"/team/teams/"+id, as.jwt, nil).Status, id)
	}
	// remove, force-logout, counts, groups
	require.Equal(t, 200, e.do("POST", fmt.Sprintf("%s/team/members/%d/force-logout", base, bob.MemberID), as.jwt, nil).Status)
	cn := e.do("GET", fmt.Sprintf("%s/team/teams/%d/counts?subtree=1", base, ta), as.jwt, nil)
	require.Equal(t, 200, cn.Status, cn.raw)
	require.Equal(t, 200, e.do("GET", fmt.Sprintf("%s/team/teams/%d/groups", base, ta), as.jwt, nil).Status)
	require.Equal(t, 400, e.do("PUT", fmt.Sprintf("%s/team/teams/%d/groups", base, ta), as.jwt, gin.H{"group_ids": []int64{0}}).Status)
	require.Equal(t, 400, e.do("PUT", fmt.Sprintf("%s/team/teams/%d/groups", base, ta), as.jwt, gin.H{}).Status)
	rm := e.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, bob.MemberID), as.jwt, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, true, rm.field(t, "person_disabled"))
	// platform: groups put/get, move, delete
	g := e.do("PUT", fmt.Sprintf("%s/team/teams/%d/groups", base, ta), adm.jwt, gin.H{"group_ids": []int64{}})
	require.Equal(t, 200, g.Status, g.raw)
	other := e.createTeam(adm, adm.teamID, "other")
	require.Equal(t, 200, e.do("POST", fmt.Sprintf("%s/team/teams/%d/move", base, other), adm.jwt, gin.H{"new_parent_id": ta}).Status)
	require.Equal(t, 409, e.do("DELETE", fmt.Sprintf("%s/team/teams/%d", base, ta), adm.jwt, nil).Status, "has children")
}

func TestAdminEndpoints(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")

	us := e.do("GET", base+"/admin/users?search=bob", adm.jwt, nil)
	require.Equal(t, 200, us.Status, us.raw)
	require.EqualValues(t, 1, us.id(t, "total"))

	rp := e.do("POST", fmt.Sprintf("%s/admin/users/%d/reset-password", base, bob.PersonID), adm.jwt, nil)
	require.Equal(t, 200, rp.Status, rp.raw)
	pw, _ := rp.field(t, "temp_password").(string)
	require.NotEmpty(t, pw)
	s := e.loginOK("bob@example.com", pw)
	require.Equal(t, 403, e.selectTeam(s, bob.MemberID).Status)

	pu := e.do("PATCH", fmt.Sprintf("%s/admin/users/%d", base, bob.PersonID), adm.jwt, gin.H{"status": "disabled"})
	require.Equal(t, 200, pu.Status, pu.raw)
	require.Equal(t, 401, e.login("bob@example.com", pw).Status)
	// the platform admin holder cannot be disabled
	admPerson := e.do("GET", base+"/admin/users?search=aistack", adm.jwt, nil)
	var d struct{ Items []struct{ ID int64 } }
	admPerson.into(t, &d)
	require.Len(t, d.Items, 1)
	require.Equal(t, 409, e.do("PATCH", fmt.Sprintf("%s/admin/users/%d", base, d.Items[0].ID), adm.jwt, gin.H{"status": "disabled"}).Status)

	// contain on a normal row, reconcile, pending, drain, preflight
	require.Equal(t, 200, e.do("POST", fmt.Sprintf("%s/admin/members/%d/contain", base, bob.MemberID), adm.jwt, nil).Status)
	rc := e.do("POST", base+"/admin/reconcile", adm.jwt, gin.H{"contain_tampered": false})
	require.Equal(t, 200, rc.Status, rc.raw)
	require.NotNil(t, rc.field(t, "status_fixed"))
	require.Equal(t, 400, e.do("POST", base+"/admin/reconcile", adm.jwt, gin.H{"scope_path": "nonsense"}).Status)
	pe := e.do("GET", base+"/admin/pending", adm.jwt, nil)
	require.Equal(t, 200, pe.Status, pe.raw)
	dr := e.do("POST", base+"/admin/pending/drain", adm.jwt, nil)
	require.Equal(t, 200, dr.Status, dr.raw)
	require.Equal(t, 400, e.do("POST", base+"/admin/pending/drain", adm.jwt, gin.H{"limit": 5000}).Status)
	pf := e.do("GET", base+"/admin/preflight", adm.jwt, nil)
	require.Equal(t, 200, pf.Status, pf.raw)
	require.Contains(t, pf.raw, "message", "the access-token lifetime and registration warnings are listed")
}

func TestLoginBehaviour(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	_ = adm
	// wrong password / unknown email are indistinguishable
	a, b := e.login(adminEmail, "wrong-password-1"), e.login("nobody@example.com", "whatever-1")
	require.Equal(t, 401, a.Status)
	require.Equal(t, 401, b.Status)
	require.Equal(t, a.Reason, b.Reason)
	require.Equal(t, "INVALID_CREDENTIALS", a.Reason)
	// validation and oversize
	require.Equal(t, 400, e.do("POST", base+"/auth/login", "", gin.H{"email": "", "password": "x"}).Status)
	require.Equal(t, 400, e.do("POST", base+"/auth/login", "", "{not json").Status)
	big := e.do("POST", base+"/auth/login", "", fmt.Sprintf(`{"email":"a@b.c","password":"%s"}`, strings.Repeat("x", 100<<10)))
	require.Equal(t, 413, big.Status, big.raw)
	// responses are never cached
	require.Equal(t, "no-store", a.Header.Get("Cache-Control"))
}

func TestChallengeFlow(t *testing.T) {
	e := newEnv(t, envOpts{opt: gatex.Options{Throttle: authsvc.ThrottleConfig{
		Window: time.Minute, PerPair: 100, PerIP: 100, EmailDelayAfter: 1000, EmailDelay: time.Millisecond, ChallengeAfter: 3, MaxInFlight: 8}, LoginCaptcha: gatex.LoginCaptchaChallenge}})
	e.admin()
	e.captcha.provider = "turnstile"

	// Push the email under challenge pressure: more than ChallengeAfter failures.
	for i := 0; i < 5; i++ {
		e.rdbPressure(adminEmail)
	}
	r := e.login(adminEmail, adminPW)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "GATEX_CHALLENGE_REQUIRED", r.Reason)
	require.Equal(t, "true", fmt.Sprint(r.Meta["challenge_required"]))
	require.Equal(t, "turnstile", r.Meta["provider"])
	require.Equal(t, "site-key-1", r.Meta["site_key"])
	require.Zero(t, e.captcha.verified.Load(), "nothing to verify without a proof")

	// A failing proof is rejected by upstream's verifier and never sets ChallengePassed.
	body := gin.H{"email": adminEmail, "password": adminPW, "turnstile_token": "tok"}
	r = e.do("POST", base+"/auth/login", "", body)
	require.Equal(t, 400, r.Status, r.raw)
	require.EqualValues(t, 1, e.captcha.verified.Load())

	// A passing proof lets the login through.
	e.captcha.accept.Store(true)
	r = e.do("POST", base+"/auth/login", "", body)
	require.Equal(t, 200, r.Status, r.raw)

	// Without a provider the proof is ignored and the challenge stays required.
	e.captcha.provider = ""
	r = e.do("POST", base+"/auth/login", "", body)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "none", r.Meta["provider"])
}

func TestUnavailableWithoutAdmin(t *testing.T) {
	e := newEnv(t, envOpts{noAdmin: true})
	require.False(t, e.module.Available())
	for _, c := range []struct{ m, p string }{
		{"POST", "/auth/login"}, {"GET", "/auth/me"}, {"GET", "/team/context"}, {"GET", "/admin/pending"},
	} {
		r := e.do(c.m, base+c.p, "", gin.H{"email": "a@b.c", "password": "x"})
		require.Equal(t, 503, r.Status, c.p)
		require.Equal(t, httpapi.ReasonUnavailable, r.Reason)
	}
	// the rest of the server is not affected
	require.Equal(t, 401, e.do("GET", "/api/v1/user/whoami", "", nil).Status)
}

// L2: when the follow-up step of create-member fails, the temporary password
// must still be delivered (202), the person must exist, and a projection must
// be queued so the upstream row converges.
func TestCreateMemberDeliversPasswordWhenFollowUpFails(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	e.upUsers.created.Store(false)
	e.upUsers.armed.Store(true)
	r := e.do("POST", fmt.Sprintf("%s/team/teams/%d/members", base, ta), adm.jwt, gin.H{"email": "bob@example.com", "role": "team_member"})
	e.upUsers.armed.Store(false)
	require.Equal(t, 202, r.Status, r.raw)
	require.Equal(t, httpapi.ReasonPending, r.Reason)
	require.NotContains(t, r.raw, "10.1.2.3", "no raw error text")
	require.NotContains(t, r.raw, "hunter2")
	pw, _ := r.field(t, "temp_password").(string)
	require.NotEmpty(t, pw, "the one-time password is in the 202 body")
	require.Equal(t, true, r.field(t, "new_person"))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_users WHERE email='bob@example.com'`))
	require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM gatex_projection_pending`), "a queue row exists in the same transaction as the member")
	// the person can log in with the delivered password; draining converges the row.
	require.Equal(t, 200, e.login("bob@example.com", pw).Status)
	require.Eventually(t, func() bool {
		rep := e.do("POST", base+"/admin/pending/drain", adm.jwt, nil)
		return rep.Status == 200 && e.count(`SELECT COUNT(*) FROM gatex_projection_pending`) == 0
	}, 15*time.Second, 200*time.Millisecond, "draining converges the queued row")
}

// L4: a member JWT minted before backend mode is switched on is refused on
// /team/* afterwards; the platform admin keeps working.
func TestBackendModeBlocksIssuedMemberTokensOnTeamRoutes(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	bs := e.firstLogin(bob)
	require.Equal(t, 200, e.do("GET", base+"/team/context", bs.jwt, nil).Status)

	e.settings.backend.Store(true)
	require.Equal(t, 403, e.do("GET", base+"/team/context", bs.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", base+"/team/context", adm.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", base+"/admin/pending", adm.jwt, nil).Status)
	e.settings.backend.Store(false)
	require.Equal(t, 200, e.do("GET", base+"/team/context", bs.jwt, nil).Status)
}

const complianceKeys = `key LIKE 'admin_compliance_acknowledgement%'`

func (e *env) adminNative() int64 {
	e.t.Helper()
	var id int64
	require.NoError(e.t, e.db.QueryRow(`SELECT id FROM gatex_gateway_users WHERE role='admin'`).Scan(&id))
	return id
}

// The acknowledgement recorded by initialization is the one upstream reads.
func TestComplianceAckAtInitialization(t *testing.T) {
	for name, eo := range map[string]envOpts{"backfill creates the root": {}, "setup creates the root": {viaSetup: true}} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, eo)
			require.Equal(t, 1, e.count(`SELECT COUNT(*) FROM settings WHERE `+complianceKeys))
			ok, err := e.settingSvc.IsAdminComplianceAcknowledged(context.Background(), e.adminNative())
			require.NoError(t, err)
			require.True(t, ok, "upstream's own service reads the recorded acknowledgement")
			adm := e.admin()
			for _, p := range []string{"/admin/pending", "/admin/preflight", "/admin/users"} {
				require.Equal(t, 200, e.do("GET", base+p, adm.jwt, nil).Status, p)
			}
		})
	}
}

func TestComplianceGuardOnAdminRoutes(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	// no acknowledgement: 423 with upstream's body on every /gatex/admin route ...
	_, err := e.db.Exec(`DELETE FROM settings WHERE ` + complianceKeys)
	require.NoError(t, err)
	for _, c := range []struct{ m, p string }{{"GET", "/admin/pending"}, {"GET", "/admin/users"}, {"POST", "/admin/reconcile"}, {"POST", "/admin/pending/drain"}} {
		r := e.do(c.m, base+c.p, adm.jwt, nil)
		require.Equal(t, 423, r.Status, c.p)
		require.Contains(t, r.raw, "ADMIN_COMPLIANCE_ACK_REQUIRED")
		require.Contains(t, r.raw, "document_url_en", "upstream's body is passed through unchanged")
	}
	// ... the /team routes (upstream does not guard user routes) are unaffected,
	require.Equal(t, 200, e.do("GET", base+"/team/context", adm.jwt, nil).Status)
	require.Equal(t, 200, e.do("GET", base+"/team/teams", adm.jwt, nil).Status)
	// and a restart does NOT re-acknowledge (the root exists: report-only path).
	e.restart()
	require.Equal(t, 0, e.count(`SELECT COUNT(*) FROM settings WHERE `+complianceKeys))
	require.Equal(t, 423, e.do("GET", base+"/admin/pending", adm.jwt, nil).Status)

	// A later notice version is a real re-consent: an acknowledgement of another version is not enough.
	_, err = e.db.Exec(`INSERT INTO settings (key, value) VALUES ($1, $2)`,
		bootstrap.ComplianceKey(e.adminNative()), `{"version":"v1999.01.01","admin_user_id":1}`)
	require.NoError(t, err)
	require.Equal(t, 423, e.do("GET", base+"/admin/pending", adm.jwt, nil).Status)
	// Accepting through upstream's service (what its endpoint does) lifts the lock.
	_, err = e.settingSvc.AcceptAdminCompliance(context.Background(), service.AdminComplianceAcceptInput{
		AdminUserID: e.adminNative(), Phrase: service.AdminComplianceAckPhraseEN, Language: "en"})
	require.NoError(t, err)
	require.Equal(t, 200, e.do("GET", base+"/admin/pending", adm.jwt, nil).Status)
}

func TestTeamUsageCarriesRequestsAndTokens(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	ta := e.createTeam(adm, adm.teamID, "alpha")
	tb := e.createTeam(adm, adm.teamID, "beta")
	alice := e.createMember(adm, ta, "alice@example.com", "team_admin")
	bob := e.createMember(adm, ta, "bob@example.com", "team_member")
	carol := e.createMember(adm, tb, "carol@example.com", "team_member")
	var acct int64
	require.NoError(t, e.db.QueryRow(`INSERT INTO accounts (name, platform, type) VALUES ('a','anthropic','oauth') RETURNING id`).Scan(&acct))
	seed := func(native int64, in, out, cc, cr int, key string) {
		var kid int64
		require.NoError(t, e.db.QueryRow(`INSERT INTO api_keys (user_id, key, name) VALUES ($1,$2,'k') RETURNING id`, native, key).Scan(&kid))
		_, err := e.db.Exec(`INSERT INTO usage_logs (user_id, api_key_id, account_id, model, input_tokens, output_tokens, cache_creation_tokens, cache_read_tokens, actual_cost, total_cost)
VALUES ($1,$2,$3,'m',$4,$5,$6,$7,1,1)`, native, kid, acct, in, out, cc, cr)
		require.NoError(t, err)
	}
	seed(bob.NativeUserID, 10, 2, 3, 4, "sk-bob-usage")
	seed(bob.NativeUserID, 20, 4, 6, 8, "sk-bob-usage2")
	seed(carol.NativeUserID, 1000, 1000, 1000, 1000, "sk-carol-usage")
	as := e.firstLogin(alice)

	r := e.do("GET", fmt.Sprintf("%s/team/teams/%d/usage?subtree=1", base, ta), as.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var raw map[string]any
	r.into(t, &raw)
	for _, k := range []string{"requests", "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens", "total_tokens", "unlisted_usage", "total_cost"} {
		require.Contains(t, raw, k)
	}
	require.EqualValues(t, 2, raw["requests"])
	require.EqualValues(t, 30, raw["input_tokens"])
	require.EqualValues(t, 6, raw["output_tokens"])
	require.EqualValues(t, 9, raw["cache_creation_tokens"])
	require.EqualValues(t, 12, raw["cache_read_tokens"])
	require.EqualValues(t, 57, raw["total_tokens"], "team B's usage is not included")
}

func TestTooManyAttemptsHasRetryAfter(t *testing.T) {
	e := newEnv(t, envOpts{opt: gatex.Options{Throttle: authsvc.ThrottleConfig{
		Window: 90 * time.Second, PerPair: 2, PerIP: 100, EmailDelayAfter: 1000, EmailDelay: time.Millisecond, ChallengeAfter: 1000, MaxInFlight: 8}}})
	e.admin()
	for i := 0; i < 2; i++ {
		require.Equal(t, 401, e.login(adminEmail, "wrong-password-1").Status)
	}
	r := e.login(adminEmail, adminPW)
	require.Equal(t, 429, r.Status, r.raw)
	require.Equal(t, "GATEX_TOO_MANY_ATTEMPTS", r.Reason)
	secs, err := strconv.Atoi(r.Header.Get("Retry-After"))
	require.NoError(t, err)
	require.True(t, secs >= 1 && secs <= 90, "Retry-After %d within the window", secs)
	require.Equal(t, strconv.Itoa(secs), r.Meta["retry_after_seconds"])
}

// With the switch off (the default) no challenge is demanded and no proof is
// verified, even under pressure and with a provider configured upstream.
func TestChallengeSwitchOff(t *testing.T) {
	e := newEnv(t, envOpts{opt: gatex.Options{Throttle: authsvc.ThrottleConfig{
		Window: time.Minute, PerPair: 100, PerIP: 100, EmailDelayAfter: 1000, EmailDelay: time.Millisecond, ChallengeAfter: 3, MaxInFlight: 8}}})
	e.admin()
	e.captcha.provider = "aliyun"
	for i := 0; i < 5; i++ {
		e.rdbPressure(adminEmail)
	}
	r := e.do("POST", base+"/auth/login", "", gin.H{"email": adminEmail, "password": "wrong-password-1"})
	require.Equal(t, 401, r.Status, r.raw)
	r = e.do("POST", base+"/auth/login", "", gin.H{"email": adminEmail, "password": adminPW, "turnstile_token": "tok"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Zero(t, e.captcha.verified.Load(), "a proof is not verified while the switch is off")
}

// Aliyun's captchaVerifyParam travels in turnstile_token (upstream's contract);
// Tencent's ticket and randstr in their own fields. The challenge body carries
// the provider's public values, including the Tencent region.
func TestCaptchaProofFieldsAndChallengeBody(t *testing.T) {
	e := newEnv(t, envOpts{opt: gatex.Options{Throttle: authsvc.ThrottleConfig{
		Window: time.Minute, PerPair: 100, PerIP: 100, EmailDelayAfter: 1000, EmailDelay: time.Millisecond, ChallengeAfter: 2, MaxInFlight: 8}, LoginCaptcha: gatex.LoginCaptchaChallenge}})
	e.admin()
	e.captcha.provider = "tencent"
	e.captcha.extra = map[string]string{"region": "intl"}
	for i := 0; i < 4; i++ {
		_ = e.login(adminEmail, "wrong-password-1")
	}
	r := e.login(adminEmail, adminPW)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "intl", r.Meta["region"])
	require.Equal(t, "intl", r.field(t, "region"))
	require.Equal(t, "site-key-1", r.Meta["site_key"])

	e.captcha.accept.Store(true)
	r = e.do("POST", base+"/auth/login", "", gin.H{"email": adminEmail, "password": adminPW, "tencent_captcha_ticket": "tk", "tencent_captcha_randstr": "rs"})
	require.Equal(t, 200, r.Status, r.raw)
	p := e.captcha.lastProof.Load()
	require.Equal(t, service.CaptchaProof{TencentTicket: "tk", TencentRandstr: "rs"}, *p)

	e.captcha.provider = "aliyun"
	param := `{"sceneId":"x","certifyId":"y","deviceToken":"` + strings.Repeat("z", 1500) + `"}`
	r = e.do("POST", base+"/auth/login", "", gin.H{"email": adminEmail, "password": adminPW, "turnstile_token": param})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, service.CaptchaProof{TurnstileToken: param}, *e.captcha.lastProof.Load(), "aliyun proof reaches upstream's verifier through turnstile_token")
}
