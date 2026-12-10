//go:build integration

package gatex_test

import (
	"context"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
)

// peopleEnv: root > alpha, beta, gamma.
//
//	bob:   alpha (member), beta (member), gamma (removed)
//	alice: alpha (admin)        carol: beta (member)        dave: alpha (removed)
type peopleEnv struct {
	*env
	adm                         *session
	alpha, beta, gamma          int64
	bobA, bobB, bobG            created
	alice, carol, dave          created
	bobAlpha, bobBeta, as, cars *session
}

func newPeopleEnv(t *testing.T) *peopleEnv {
	e := newEnv(t, envOpts{})
	p := &peopleEnv{env: e, adm: e.admin()}
	p.alpha = e.createTeam(p.adm, p.adm.teamID, "alpha")
	p.beta = e.createTeam(p.adm, p.adm.teamID, "beta")
	p.gamma = e.createTeam(p.adm, p.adm.teamID, "gamma")
	p.bobA = e.createMember(p.adm, p.alpha, "bob@example.com", "team_member")
	p.bobB = e.createMember(p.adm, p.beta, "bob@example.com", "team_member")
	p.bobG = e.createMember(p.adm, p.gamma, "bob@example.com", "team_member")
	require.True(t, p.bobA.NewPerson)
	require.False(t, p.bobB.NewPerson)
	require.Equal(t, p.bobA.PersonID, p.bobB.PersonID)
	p.alice = e.createMember(p.adm, p.alpha, "alice@example.com", "team_admin")
	p.carol = e.createMember(p.adm, p.beta, "carol@example.com", "team_member")
	p.dave = e.createMember(p.adm, p.alpha, "dave@example.com", "team_member")
	for _, id := range []int64{p.bobG.MemberID, p.dave.MemberID} {
		r := e.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, id), p.adm.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
	}
	// bob holds two GateX sessions, one upstream token per live membership.
	p.bobAlpha = e.firstLogin(p.bobA)
	p.bobBeta = e.loginOK("bob@example.com", goodPW)
	e.selectOK(p.bobBeta, p.bobB.MemberID)
	p.as, p.cars = e.firstLogin(p.alice), e.firstLogin(p.carol)
	return p
}

func (p *peopleEnv) me(s *session) int {
	return p.do("GET", base+"/auth/me", s.gxs, nil).Status
}

func (p *peopleEnv) upstream(s *session) int {
	code, _ := p.whoami(s.jwt)
	return code
}

func (p *peopleEnv) hash(native int64) string {
	p.t.Helper()
	var h string
	require.NoError(p.t, p.db.QueryRow(`SELECT password_hash FROM gatex_gateway_users WHERE id = $1`, native).Scan(&h))
	return h
}

// refused: a non-platform caller gets exactly what the neighbouring admin route answers.
func (p *peopleEnv) refused(method, path string) {
	p.t.Helper()
	for name, s := range map[string]*session{"team admin": p.as, "member": p.bobAlpha} {
		want := p.do("GET", base+"/admin/users", s.jwt, nil)
		require.Equal(p.t, 403, want.Status, name)
		got := p.do(method, base+path, s.jwt, nil)
		require.Equal(p.t, want.Status, got.Status, "%s %s as %s: %s", method, path, name, got.raw)
		require.Equal(p.t, want.Reason, got.Reason, name)
		require.Equal(p.t, want.Msg, got.Msg, name)
		require.NotContains(p.t, got.raw, "sessions_revoked", name)
		require.NotContains(p.t, got.raw, "team_id", name)
	}
	// A GateX session token is not an admin credential, and neither is nothing.
	require.Equal(p.t, 401, p.do(method, base+path, p.adm.gxs, nil).Status)
	require.Equal(p.t, 401, p.do(method, base+path, "", nil).Status)
}

func TestAdminUserMemberships(t *testing.T) {
	p := newPeopleEnv(t)
	_, err := p.db.Exec(`UPDATE gatex_gateway_users SET balance = 12.5 WHERE id = $1`, p.bobB.NativeUserID)
	require.NoError(t, err)
	path := fmt.Sprintf("/admin/users/%d/memberships", p.bobA.PersonID)

	r := p.do("GET", base+path, p.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var rows []struct {
		ID              int64    `json:"id"`
		TeamID          int64    `json:"team_id"`
		GatexUserID     int64    `json:"gatex_user_id"`
		Role            string   `json:"role"`
		Status          string   `json:"status"`
		EffectiveStatus string   `json:"effective_status"`
		DisplayStatus   string   `json:"display_status"`
		NativeUserID    int64    `json:"native_user_id"`
		Balance         *float64 `json:"balance"`
		Team            struct {
			ID   int64  `json:"id"`
			Code string `json:"code"`
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"team"`
		Person struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
		} `json:"person"`
	}
	r.into(t, &rows)
	require.Len(t, rows, 3)
	type row struct {
		member, native, team int64
		code, role, status   string
		effective            string
		balance              float64
	}
	got, paths := []row{}, []string{}
	for _, x := range rows {
		require.NotNil(t, x.Balance, r.raw)
		require.Equal(t, x.TeamID, x.Team.ID)
		require.Equal(t, x.Team.Code, x.Team.Name)
		require.Equal(t, p.bobA.PersonID, x.GatexUserID)
		require.Equal(t, p.bobA.PersonID, x.Person.ID)
		require.Equal(t, "bob@example.com", x.Person.Email)
		got = append(got, row{x.ID, x.NativeUserID, x.TeamID, x.Team.Code, x.Role, x.Status, x.EffectiveStatus, *x.Balance})
		paths = append(paths, x.Team.Path)
	}
	require.Equal(t, []row{
		{p.bobA.MemberID, p.bobA.NativeUserID, p.alpha, "alpha", "team_member", "active", "active", 0},
		{p.bobB.MemberID, p.bobB.NativeUserID, p.beta, "beta", "team_member", "active", "active", 12.5},
		{p.bobG.MemberID, p.bobG.NativeUserID, p.gamma, "gamma", "team_member", "removed", "disabled", 0},
	}, got)
	// display_status describes the membership: a removed one says so, while its
	// effective status stays what its upstream row must be.
	shown := map[string]string{}
	for _, x := range rows {
		shown[x.Team.Code] = x.DisplayStatus
	}
	require.Equal(t, map[string]string{"alpha": "active", "beta": "active", "gamma": "removed"}, shown)
	require.True(t, sort.StringsAreSorted(paths), "ordered by team path: %v", paths)
	require.NotContains(t, r.raw, "password_hash")
	p.refused("GET", path)

	// A disabled membership and a disabled team: status and effective status differ.
	dis := p.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, p.bobA.MemberID), p.adm.jwt, map[string]string{"status": "disabled"})
	require.Equal(t, 200, dis.Status, dis.raw)
	td := p.do("PATCH", fmt.Sprintf("%s/team/teams/%d", base, p.beta), p.adm.jwt, map[string]string{"status": "disabled"})
	require.Contains(t, []int{200, 202}, td.Status, td.raw)
	r = p.do("GET", base+path, p.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &rows)
	state := map[string][3]string{}
	for _, x := range rows {
		state[x.Team.Code] = [3]string{x.Status, x.EffectiveStatus, x.DisplayStatus}
	}
	require.Equal(t, map[string][3]string{
		"alpha": {"disabled", "disabled", "disabled"},
		"beta":  {"active", "disabled", "disabled"}, // its team is what is off
		"gamma": {"removed", "disabled", "removed"},
	}, state)

	// A person whose only membership was removed still lists it; nobody else's shows.
	dv := p.do("GET", fmt.Sprintf("%s/admin/users/%d/memberships", base, p.dave.PersonID), p.adm.jwt, nil)
	require.Equal(t, 200, dv.Status, dv.raw)
	dv.into(t, &rows)
	require.Len(t, rows, 1)
	require.Equal(t, []any{p.dave.MemberID, "removed", "disabled", "removed"},
		[]any{rows[0].ID, rows[0].Status, rows[0].EffectiveStatus, rows[0].DisplayStatus},
		"the person has no team left: the row is still shown as removed, not as disabled")

	// Unknown person and malformed ids.
	nf := p.do("GET", base+"/admin/users/999999/memberships", p.adm.jwt, nil)
	require.Equal(t, 404, nf.Status, nf.raw)
	require.Equal(t, httpapi.ReasonNotFound, nf.Reason)
	for _, id := range []string{"0", "-1", "abc"} {
		require.Equal(t, 400, p.do("GET", base+"/admin/users/"+id+"/memberships", p.adm.jwt, nil).Status, id)
	}
}

func TestAdminUserForceLogout(t *testing.T) {
	p := newPeopleEnv(t)
	ctx := context.Background()
	path := fmt.Sprintf("/admin/users/%d/force-logout", p.bobA.PersonID)
	bob := []*session{p.bobAlpha, p.bobBeta}
	others := []*session{p.as, p.cars, p.adm}
	natives := []int64{p.bobA.NativeUserID, p.bobB.NativeUserID, p.bobG.NativeUserID}

	// Before: both GateX sessions, both upstream access tokens and a refresh token work.
	for i, s := range append(bob, others...) {
		require.Equal(t, 200, p.me(s), "session %d", i)
		require.Equal(t, 200, p.upstream(s), "session %d", i)
	}
	pair, err := p.auth.RefreshTokenPair(ctx, p.bobBeta.refresh)
	require.NoError(t, err)
	require.Equal(t, 200, p.upstream(&session{jwt: pair.AccessToken}))
	carolPair, err := p.auth.RefreshTokenPair(ctx, p.cars.refresh)
	require.NoError(t, err)

	// Non-platform callers are refused and nothing happens.
	p.refused("POST", path)
	before := map[int64]string{}
	for _, n := range append(natives, p.carol.NativeUserID, p.alice.NativeUserID) {
		before[n] = p.hash(n)
	}
	for _, s := range bob {
		require.Equal(t, 200, p.me(s))
		require.Equal(t, 200, p.upstream(s))
	}

	r := p.do("POST", base+path, p.adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"sessions_revoked":true,"memberships":3,"admin_row_untouched":false,"failed":[]}`, string(r.Data))

	// After: every GateX session and every upstream credential of the person is dead.
	for i, s := range bob {
		me := p.do("GET", base+"/auth/me", s.gxs, nil)
		require.Equal(t, 401, me.Status, "GateX session %d: %s", i, me.raw)
		require.Equal(t, httpapi.ReasonSessionInvalid, me.Reason)
		require.Equal(t, 401, p.selectTeam(s, p.bobA.MemberID).Status, "session %d cannot mint again", i)
		require.Equal(t, 401, p.upstream(s), "upstream access token %d", i)
	}
	require.Equal(t, 401, p.upstream(&session{jwt: pair.AccessToken}), "the refreshed access token")
	_, err = p.auth.RefreshTokenPair(ctx, pair.RefreshToken)
	require.Error(t, err, "the refresh token")
	_, err = p.auth.RefreshTokenPair(ctx, p.bobAlpha.refresh)
	require.Error(t, err)
	// Each row got what the per-membership endpoint gives it: a new password, the removed row included.
	for _, n := range natives {
		require.NotEqual(t, before[n], p.hash(n), "row %d", n)
	}
	// Nothing was disabled or removed.
	require.Equal(t, 2, p.count(`SELECT COUNT(*) FROM gatex_members m JOIN gatex_gateway_users u ON u.id = m.native_user_id
WHERE m.gatex_user_id = $1 AND m.status = 'active' AND u.status = 'active'`, p.bobA.PersonID))
	require.Equal(t, 1, p.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1 AND status = 'active' AND NOT must_change_password`, p.bobA.PersonID))

	// Other people are unaffected.
	for i, s := range others {
		require.Equal(t, 200, p.me(s), "other session %d", i)
		require.Equal(t, 200, p.upstream(s), "other session %d", i)
	}
	for _, n := range []int64{p.carol.NativeUserID, p.alice.NativeUserID} {
		require.Equal(t, before[n], p.hash(n))
	}
	_, err = p.auth.RefreshTokenPair(ctx, carolPair.RefreshToken)
	require.NoError(t, err)

	// Idempotent, and the person can simply log in again.
	again := p.do("POST", base+path, p.adm.jwt, nil)
	require.Equal(t, 200, again.Status, again.raw)
	require.JSONEq(t, string(r.Data), string(again.Data))
	fresh := p.loginOK("bob@example.com", goodPW)
	p.selectOK(fresh, p.bobA.MemberID)
	require.Equal(t, 200, p.upstream(fresh))
	// The earlier tokens stay dead.
	require.Equal(t, 401, p.upstream(p.bobAlpha))

	nf := p.do("POST", base+"/admin/users/999999/force-logout", p.adm.jwt, nil)
	require.Equal(t, 404, nf.Status, nf.raw)
	require.Equal(t, httpapi.ReasonNotFound, nf.Reason)
	require.Equal(t, 400, p.do("POST", base+"/admin/users/abc/force-logout", p.adm.jwt, nil).Status)
}

// The platform admin's own person: not refused (as reset-password is not), the
// GateX sessions and the row's refresh sessions end, the row's password stays.
func TestAdminUserForceLogoutOnPlatformAdmin(t *testing.T) {
	e := newEnv(t, envOpts{})
	adm := e.admin()
	second := e.loginOK(adminEmail, adminPW)
	var person int64
	require.NoError(t, e.db.QueryRow(`SELECT gatex_user_id FROM gatex_members WHERE id = $1`, adm.memberID).Scan(&person))
	var before string
	require.NoError(t, e.db.QueryRow(`SELECT password_hash FROM gatex_gateway_users WHERE id = $1`, adm.native).Scan(&before))

	// The per-membership endpoint refuses this row.
	one := e.do("POST", fmt.Sprintf("%s/team/members/%d/force-logout", base, adm.memberID), adm.jwt, nil)
	require.Equal(t, 409, one.Status, one.raw)

	r := e.do("POST", fmt.Sprintf("%s/admin/users/%d/force-logout", base, person), adm.jwt, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"sessions_revoked":true,"memberships":0,"admin_row_untouched":true,"failed":[]}`, string(r.Data))

	for _, s := range []*session{adm, second} {
		require.Equal(t, 401, e.do("GET", base+"/auth/me", s.gxs, nil).Status)
	}
	_, err := e.auth.RefreshTokenPair(context.Background(), adm.refresh)
	require.Error(t, err, "the admin row's refresh sessions are revoked")
	var after, role, status string
	require.NoError(t, e.db.QueryRow(`SELECT password_hash, role, status FROM gatex_gateway_users WHERE id = $1`, adm.native).Scan(&after, &role, &status))
	require.Equal(t, []string{before, "admin", "active"}, []string{after, role, status})
	// The already issued access token lives until it expires (admin_row_untouched).
	require.Equal(t, 200, e.do("GET", base+"/admin/users", adm.jwt, nil).Status)
	// The admin logs in again with the same password.
	require.Equal(t, 200, e.do("GET", base+"/admin/users", e.admin().jwt, nil).Status)
}

func TestAdminUsersCarryMembershipCount(t *testing.T) {
	p := newPeopleEnv(t)
	counts := func(query string) map[string]int {
		r := p.do("GET", base+"/admin/users"+query, p.adm.jwt, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var d struct {
			Items []struct {
				ID              int64  `json:"id"`
				Email           string `json:"email"`
				Status          string `json:"status"`
				MembershipCount *int   `json:"membership_count"`
			} `json:"items"`
		}
		r.into(t, &d)
		out := map[string]int{}
		for _, it := range d.Items {
			require.NotNil(t, it.MembershipCount, "%s has no membership_count: %s", it.Email, r.raw)
			require.NotZero(t, it.ID)
			require.NotEmpty(t, it.Status)
			out[it.Email] = *it.MembershipCount
		}
		return out
	}
	// Removed memberships are excluded; a person without any shows 0.
	require.Equal(t, map[string]int{adminEmail: 1, "bob@example.com": 2, "alice@example.com": 1,
		"carol@example.com": 1, "dave@example.com": 0}, counts(""))
	require.Contains(t, p.do("GET", base+"/admin/users?search=dave", p.adm.jwt, nil).raw, `"membership_count":0`)

	// Disabled memberships count; a removal lowers it.
	dis := p.do("PATCH", fmt.Sprintf("%s/team/members/%d", base, p.bobA.MemberID), p.adm.jwt, map[string]string{"status": "disabled"})
	require.Equal(t, 200, dis.Status, dis.raw)
	require.Equal(t, 2, counts("?search=bob")["bob@example.com"])
	rm := p.do("DELETE", fmt.Sprintf("%s/team/members/%d", base, p.bobB.MemberID), p.adm.jwt, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, map[string]int{"bob@example.com": 1}, counts("?search=bob"))

	// It follows the page and the filters.
	paged := map[string]int{}
	for page := 1; page <= 3; page++ {
		for k, v := range counts(fmt.Sprintf("?page=%d&page_size=2", page)) {
			paged[k] = v
		}
	}
	require.Equal(t, map[string]int{adminEmail: 1, "bob@example.com": 1, "alice@example.com": 1,
		"carol@example.com": 1, "dave@example.com": 0}, paged)
	require.Equal(t, map[string]int{"dave@example.com": 0}, counts("?status=disabled"))
}
