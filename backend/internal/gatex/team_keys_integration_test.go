//go:build integration

package gatex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/httpapi"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// keysEnv: root > alpha > sub, root > beta.
//
//	alpha: alice (admin), bob    sub: dave    beta: carol (admin), erin
//
// Every response body that passes through call is kept, so a test can assert at
// the end that no raw key value was ever sent.
type keysEnv struct {
	*env
	adm, as, bs, cs                  *session
	alpha, sub, beta                 int64
	alice, bob, dave, carol, erin    created
	group                            int64
	raw                              map[int64]string
	bodies                           []string
	bobKey, bobOff, daveKey, erinKey int64
}

func newKeysEnv(t *testing.T) *keysEnv { return newKeysEnvOpts(t, envOpts{}) }

func newKeysEnvOpts(t *testing.T, eo envOpts) *keysEnv {
	e := newEnv(t, eo)
	k := &keysEnv{env: e, adm: e.admin(), raw: map[int64]string{}}
	k.alpha = e.createTeam(k.adm, k.adm.teamID, "alpha")
	k.sub = e.createTeam(k.adm, k.alpha, "sub")
	k.beta = e.createTeam(k.adm, k.adm.teamID, "beta")
	k.alice = e.createMember(k.adm, k.alpha, "alice@example.com", "team_admin")
	k.bob = e.createMember(k.adm, k.alpha, "bob@example.com", "team_member")
	k.dave = e.createMember(k.adm, k.sub, "dave@example.com", "team_member")
	k.carol = e.createMember(k.adm, k.beta, "carol@example.com", "team_admin")
	k.erin = e.createMember(k.adm, k.beta, "erin@example.com", "team_member")
	k.as, k.bs, k.cs = e.firstLogin(k.alice), e.firstLogin(k.bob), e.firstLogin(k.carol)
	require.NoError(t, e.db.QueryRow(`INSERT INTO groups (name) VALUES ('g-main') RETURNING id`).Scan(&k.group))
	k.bobKey = k.key(k.bob.NativeUserID, "bob laptop", "active", &k.group)
	k.bobOff = k.key(k.bob.NativeUserID, "bob ci", "inactive", nil)
	k.daveKey = k.key(k.dave.NativeUserID, "dave", "active", nil)
	k.erinKey = k.key(k.erin.NativeUserID, "erin", "active", &k.group)
	return k
}

func (k *keysEnv) key(native int64, name, status string, group *int64) int64 {
	k.t.Helper()
	raw := fmt.Sprintf("sk-HTTPRAWSECRET%dx0123456789abcdefTAIL", len(k.raw))
	var id int64
	require.NoError(k.t, k.db.QueryRow(`
INSERT INTO api_keys (user_id, key, name, status, group_id, quota, quota_used, ip_whitelist, rate_limit_5h, usage_5h, window_5h_start)
VALUES ($1, $2, $3, $4, $5, 50, 12.5, '["10.0.0.0/8"]', 5, 1.25, NOW() - interval '1 hour') RETURNING id`,
		native, raw, name, status, group).Scan(&id))
	k.raw[id] = raw
	return id
}

func (k *keysEnv) call(method, path string, s *session, body any) *reply {
	k.t.Helper()
	token := ""
	if s != nil {
		token = s.jwt
	}
	r := k.do(method, base+path, token, body)
	k.bodies = append(k.bodies, r.raw) // the response only: a request may name the marker itself
	return r
}

// noRawKeys: no response of the test carried a key value, whole or in part.
func (k *keysEnv) noRawKeys() {
	k.t.Helper()
	require.NotEmpty(k.t, k.bodies)
	for _, b := range k.bodies {
		require.NotContains(k.t, b, "HTTPRAWSECRET", b)
		for _, raw := range k.raw {
			require.NotContains(k.t, b, raw[6:len(raw)-6])
		}
	}
}

type keyPage struct {
	Items []map[string]any `json:"items"`
	Total int              `json:"total"`
}

func (p keyPage) ids() []int64 {
	out := []int64{}
	for _, it := range p.Items {
		out = append(out, int64(it["id"].(float64)))
	}
	return out
}

func (k *keysEnv) keys(s *session, team int64, query string) keyPage {
	k.t.Helper()
	r := k.call("GET", fmt.Sprintf("/team/teams/%d/keys?%s", team, query), s, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	var p keyPage
	r.into(k.t, &p)
	return p
}

func jsonKeys(m map[string]any) []string {
	out := []string{}
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func TestTeamKeysOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()

	// The team admin: its team, newest first; the subtree on request; never beta.
	p := k.keys(k.as, k.alpha, "")
	require.Equal(t, []int64{k.bobOff, k.bobKey}, p.ids())
	require.Equal(t, 2, p.Total)
	require.Equal(t, []int64{k.daveKey, k.bobOff, k.bobKey}, k.keys(k.as, k.alpha, "subtree=1").ids())
	require.Equal(t, []int64{k.erinKey}, k.keys(k.cs, k.beta, "subtree=1").ids())
	require.Equal(t, []int64{k.erinKey, k.daveKey, k.bobOff, k.bobKey}, k.keys(k.adm, k.adm.teamID, "subtree=1").ids())

	// The documented fields, and only those.
	item := p.Items[1]
	require.Equal(t, []string{
		"admin_locked", "created_at", "expires_at", "group_id", "group_name", "id", "ip_blacklist", "ip_whitelist", "last_used_at", "masked_key",
		"member_display_name", "member_email", "member_id", "member_status", "name", "quota", "quota_used",
		"rate_limit_1d", "rate_limit_5h", "rate_limit_7d", "reset_1d_at", "reset_5h_at", "reset_7d_at", "status",
		"team_code", "team_id", "team_name", "updated_at", "usage_1d", "usage_5h", "usage_7d",
		"window_1d_start", "window_5h_start", "window_7d_start",
	}, jsonKeys(item))
	raw := k.raw[k.bobKey]
	require.Equal(t, []any{"bob laptop", raw[:4] + "****" + raw[len(raw)-4:], "g-main", "active", 50.0, 12.5, 5.0, 1.25,
		[]any{"10.0.0.0/8"}, []any{}, "bob@example.com", float64(k.bob.MemberID), "active", "alpha"},
		[]any{item["name"], item["masked_key"], item["group_name"], item["status"], item["quota"], item["quota_used"], item["rate_limit_5h"], item["usage_5h"],
			item["ip_whitelist"], item["ip_blacklist"], item["member_email"], item["member_id"], item["member_status"], item["team_code"]})
	require.NotNil(t, item["reset_5h_at"])
	require.Nil(t, item["reset_1d_at"])

	// The per-member listing returns the same object.
	one := k.call("GET", fmt.Sprintf("/team/members/%d/keys", k.bob.MemberID), k.as, nil)
	require.Equal(t, 200, one.Status, one.raw)
	var mp keyPage
	one.into(t, &mp)
	require.Equal(t, 2, mp.Total)
	for _, it := range mp.Items {
		require.Equal(t, jsonKeys(item), jsonKeys(it))
		if int64(it["id"].(float64)) == k.bobKey {
			for _, f := range []string{"masked_key", "group_name", "status", "quota_used", "usage_5h", "member_email", "team_code", "ip_whitelist"} {
				require.Equal(t, item[f], it[f], f)
			}
		}
	}

	// Filters and totals.
	filtered := func(query string, want ...int64) {
		t.Helper()
		got := k.keys(k.as, k.alpha, query)
		require.Equal(t, append([]int64{}, want...), got.ids(), query)
		if !strings.Contains(query, "page=") {
			require.Equal(t, len(want), got.Total, query)
		} else {
			require.Equal(t, 3, got.Total, query)
		}
	}
	filtered("subtree=1&q=LAPTOP", k.bobKey)
	filtered("subtree=1&q=HTTPRAWSECRET")
	filtered("subtree=1&q=%25")
	filtered("subtree=1&status=inactive", k.bobOff)
	filtered("subtree=1&status=active", k.daveKey, k.bobKey)
	filtered(fmt.Sprintf("subtree=1&member_id=%d", k.dave.MemberID), k.daveKey)
	filtered(fmt.Sprintf("member_id=%d", k.dave.MemberID))
	filtered(fmt.Sprintf("subtree=1&member_id=%d", k.erin.MemberID))
	filtered(fmt.Sprintf("subtree=1&group_id=%d", k.group), k.bobKey)
	filtered(fmt.Sprintf("subtree=1&group_id=%d&status=inactive", k.group))
	filtered("subtree=1&page=2&page_size=2", k.bobKey)
	for _, bad := range []string{"status=deleted", "member_id=abc", "group_id=0", "subtree=maybe", "page=0", "q=" + strings.Repeat("x", 101)} {
		r := k.call("GET", fmt.Sprintf("/team/teams/%d/keys?%s", k.alpha, bad), k.as, nil)
		require.Equal(t, 400, r.Status, "%s: %s", bad, r.raw)
		require.Equal(t, httpapi.ReasonInvalidRequest, r.Reason, bad)
	}
	// Scope and role.
	for _, team := range []int64{k.beta, k.adm.teamID, 999999} {
		r := k.call("GET", fmt.Sprintf("/team/teams/%d/keys?subtree=1", team), k.as, nil)
		require.Equal(t, 404, r.Status, r.raw)
	}
	member := k.call("GET", fmt.Sprintf("/team/teams/%d/keys", k.alpha), k.bs, nil)
	require.Equal(t, []any{403, "GATEX_NOT_TEAM_ADMIN"}, []any{member.Status, member.Reason})
	require.Equal(t, 401, k.call("GET", fmt.Sprintf("/team/teams/%d/keys", k.alpha), nil, nil).Status)

	// Switching a key off and on.
	status := func(id int64) (s string) {
		require.NoError(t, k.db.QueryRow(`SELECT status FROM api_keys WHERE id = $1`, id).Scan(&s))
		return
	}
	patch := func(s *session, id int64, body any) *reply {
		return k.call("PATCH", fmt.Sprintf("/team/keys/%d", id), s, body)
	}
	off := patch(k.as, k.bobKey, gin.H{"status": "inactive"})
	require.Equal(t, 200, off.Status, off.raw)
	var view map[string]any
	off.into(t, &view)
	require.Equal(t, jsonKeys(item), jsonKeys(view))
	require.Equal(t, []any{"inactive", float64(k.bobKey), "bob@example.com", true}, []any{view["status"], view["id"], view["member_email"], view["admin_locked"]})
	require.Equal(t, "inactive", status(k.bobKey))
	require.Equal(t, false, item["admin_locked"], "it was not locked before")

	// The admin's "off" holds against the key's owner: upstream's own key update
	// (what PUT /api/v1/keys/:id calls), with the guard the module installed at
	// startup, refuses to switch it on, and leaves everything else to the owner.
	ent := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, k.svcDB)))
	owner := service.NewAPIKeyService(repository.NewAPIKeyRepository(ent, k.svcDB), k.users, nil, nil, nil, nil, &config.Config{})
	active, renamed2 := "active", "bob laptop"
	_, uerr := owner.Update(context.Background(), k.bobKey, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Status: &active})
	var ae *infraerrors.ApplicationError
	require.ErrorAs(t, uerr, &ae)
	require.Equal(t, []any{int32(403), "GATEX_KEY_ADMIN_LOCKED"}, []any{ae.Code, ae.Reason})
	require.Equal(t, "inactive", status(k.bobKey))
	_, uerr = owner.Update(context.Background(), k.bobKey, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Name: &renamed2})
	require.NoError(t, uerr)
	// The owner's own "off" (bob's second key is inactive by his own doing) is not locked.
	_, uerr = owner.Update(context.Background(), k.bobOff, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Status: &active})
	require.NoError(t, uerr)
	off2 := "inactive"
	_, uerr = owner.Update(context.Background(), k.bobOff, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Status: &off2})
	require.NoError(t, uerr)
	locked := map[int64]any{}
	for _, it := range k.keys(k.as, k.alpha, "").Items {
		locked[int64(it["id"].(float64))] = it["admin_locked"]
	}
	require.Equal(t, map[int64]any{k.bobKey: true, k.bobOff: false}, locked)
	require.Equal(t, []int64{k.bobOff, k.bobKey}, k.keys(k.as, k.alpha, "status=inactive").ids())
	require.Equal(t, 200, patch(k.as, k.bobKey, gin.H{"status": "inactive"}).Status, "repeating is not an error")
	on := patch(k.as, k.bobKey, gin.H{"status": "active"})
	require.Equal(t, 200, on.Status, on.raw)
	require.Equal(t, "active", status(k.bobKey))
	require.Equal(t, false, on.field(t, "admin_locked"))
	_, uerr = owner.Update(context.Background(), k.bobKey, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Status: &off2})
	require.NoError(t, uerr)
	_, uerr = owner.Update(context.Background(), k.bobKey, k.bob.NativeUserID, service.UpdateAPIKeyRequest{Status: &active})
	require.NoError(t, uerr, "unlocked again: the owner toggles freely")
	require.Equal(t, 200, patch(k.as, k.daveKey, gin.H{"status": "inactive"}).Status, "the subtree is in scope")

	// Nothing but the status, and only these two values.
	for _, body := range []any{gin.H{"status": "disabled"}, gin.H{"status": "expired"}, gin.H{}, gin.H{"name": "renamed"}, "not json"} {
		r := patch(k.as, k.bobKey, body)
		require.Equal(t, 400, r.Status, "%v: %s", body, r.raw)
	}
	renamed := patch(k.as, k.bobKey, gin.H{"status": "active", "name": "renamed", "quota": 0, "group_id": nil})
	require.Equal(t, 200, renamed.Status)
	require.Equal(t, "bob laptop", renamed.field(t, "name"), "other fields are ignored")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE id = $1 AND name = 'bob laptop' AND quota = 50`, k.bobKey))
	_, err := k.db.Exec(`UPDATE api_keys SET status = 'expired' WHERE id = $1`, k.bobOff)
	require.NoError(t, err)
	closed := patch(k.as, k.bobOff, gin.H{"status": "active"})
	require.Equal(t, []any{409, "GATEX_INVALID_STATE"}, []any{closed.Status, closed.Reason})

	// Out of scope is exactly "missing"; a member is refused outright.
	missing := patch(k.as, 999999, gin.H{"status": "inactive"})
	require.Equal(t, []any{404, httpapi.ReasonNotFound}, []any{missing.Status, missing.Reason})
	for name, c := range map[string]struct {
		s  *session
		id int64
	}{"another team's key": {k.as, k.erinKey}, "sibling admin": {k.cs, k.bobKey}, "sibling admin, sub": {k.cs, k.daveKey}} {
		r := patch(c.s, c.id, gin.H{"status": "inactive"})
		require.Equal(t, missing.raw, r.raw, name)
		require.Equal(t, 404, r.Status, name)
	}
	require.Equal(t, "active", status(k.erinKey))
	require.Equal(t, "active", status(k.bobKey))
	refused := patch(k.bs, k.bobKey, gin.H{"status": "inactive"})
	require.Equal(t, []any{403, "GATEX_NOT_TEAM_ADMIN"}, []any{refused.Status, refused.Reason}, "a member, even for its own key")
	require.Equal(t, 401, patch(nil, k.bobKey, gin.H{"status": "inactive"}).Status)
	require.Equal(t, 400, k.call("PATCH", "/team/keys/abc", k.as, gin.H{"status": "inactive"}).Status)
	// The platform admin reaches any member's key.
	require.Equal(t, 200, patch(k.adm, k.erinKey, gin.H{"status": "inactive"}).Status)
	require.Equal(t, "inactive", status(k.erinKey))

	// Removing a member hands its balance to the acting admin, says how much, and
	// closes its keys to further changes.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 2.5 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	rm := k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.as, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, 2.5, rm.field(t, "reclaimed_amount"))
	require.Equal(t, 2.5, k.balance(k.alice.NativeUserID))
	require.Zero(t, k.balance(k.dave.NativeUserID))
	for _, to := range []string{"active", "inactive"} {
		gone := patch(k.as, k.daveKey, gin.H{"status": to})
		require.Equal(t, []any{409, "GATEX_INVALID_STATE"}, []any{gone.Status, gone.Reason}, to)
	}
	ledger := k.call("GET", "/team/me/transfers", k.as, nil)
	require.Contains(t, ledger.raw, `"notes":"gatex:removed_member"`)
	require.Contains(t, ledger.raw, `"direction":"in"`)
}

func TestTeamDeleteRefusesWhileBalanceIsHeld(t *testing.T) {
	k := newKeysEnv(t)
	// A removed member with a leftover on its row.
	rm := k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.adm, nil)
	require.Equal(t, 200, rm.Status, rm.raw)
	require.Equal(t, 0.0, rm.field(t, "reclaimed_amount"))
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = 4 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)

	del := k.call("DELETE", fmt.Sprintf("/team/teams/%d", k.sub), k.adm, nil)
	require.Equal(t, []any{409, "GATEX_TEAM_HAS_BALANCE"}, []any{del.Status, del.Reason}, del.raw)
	require.JSONEq(t, fmt.Sprintf(`{"held":[{"member_id":%d,"native_user_id":%d,"team_id":%d,"team_code":"sub","balance":4,"frozen":0}]}`,
		k.dave.MemberID, k.dave.NativeUserID, k.sub), string(del.Data))
	require.Equal(t, 200, k.call("GET", fmt.Sprintf("/team/teams/%d", k.sub), k.adm, nil).Status, "the team is still there")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NULL AND balance = 4`, k.dave.NativeUserID))

	// Reclaiming from the removed member settles it (a grant stays refused) ...
	bal := func(s *session, dir string, amount float64) *reply {
		return k.call("POST", fmt.Sprintf("/team/members/%d/balance", k.dave.MemberID), s, gin.H{"amount": amount, "direction": dir})
	}
	refused := bal(k.as, "grant", 1)
	require.Equal(t, []any{409, "GATEX_INVALID_STATE"}, []any{refused.Status, refused.Reason})
	require.Equal(t, 404, bal(k.cs, "reclaim", 1).Status, "not for another team's admin")
	require.Equal(t, 200, bal(k.as, "reclaim", 4).Status)
	require.Equal(t, 4.0, k.balance(k.alice.NativeUserID))
	// ... and the deletion goes through.
	ok := k.call("DELETE", fmt.Sprintf("/team/teams/%d", k.sub), k.adm, nil)
	require.Equal(t, 200, ok.Status, ok.raw)
	require.JSONEq(t, fmt.Sprintf(`{"purged":[%d],"failed":[]}`, k.dave.MemberID), string(ok.Data))
}

// Round 2 over HTTP: the owner never lifts a lock (also as an admin), a frozen
// balance refuses a removal with a typed 409, and the platform-only settle
// operation zeroes a removed member's row.
func TestKeyLockOwnerRuleFrozenAndSettleOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	patch := func(s *session, id int64, status string) *reply {
		return k.call("PATCH", fmt.Sprintf("/team/keys/%d", id), s, gin.H{"status": status})
	}
	// The platform admin locks the team admin's own key; alice cannot lift it.
	aliceKey := k.key(k.alice.NativeUserID, "alice", "active", nil)
	off := patch(k.adm, aliceKey, "inactive")
	require.Equal(t, 200, off.Status, off.raw)
	require.Equal(t, true, off.field(t, "admin_locked"))
	self := patch(k.as, aliceKey, "active")
	require.Equal(t, []any{403, "GATEX_KEY_ADMIN_LOCKED"}, []any{self.Status, self.Reason}, self.raw)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys a JOIN gatex_key_locks l ON l.api_key_id = a.id WHERE a.id = $1 AND a.status = 'inactive'`, aliceKey))
	on := patch(k.adm, aliceKey, "active")
	require.Equal(t, 200, on.Status, on.raw)
	require.Equal(t, false, on.field(t, "admin_locked"))

	// A frozen balance: the removal is refused and says what is held.
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = 2, frozen_balance = 1.5 WHERE id = $1`, k.bob.NativeUserID)
	require.NoError(t, err)
	rm := k.call("DELETE", fmt.Sprintf("/team/members/%d", k.bob.MemberID), k.as, nil)
	require.Equal(t, []any{409, "GATEX_MEMBER_HAS_FROZEN_BALANCE"}, []any{rm.Status, rm.Reason}, rm.raw)
	require.JSONEq(t, fmt.Sprintf(`{"held":[{"member_id":%d,"native_user_id":%d,"team_id":%d,"team_code":"alpha","balance":2,"frozen":1.5}]}`,
		k.bob.MemberID, k.bob.NativeUserID, k.alpha), string(rm.Data))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND status = 'active'`, k.bob.MemberID))

	// Settle: platform only, removed members only.
	settle := func(s *session, member int64) *reply {
		return k.call("POST", fmt.Sprintf("/admin/members/%d/settle", member), s, nil)
	}
	require.Equal(t, 403, settle(k.as, k.dave.MemberID).Status)
	require.Equal(t, 403, settle(k.bs, k.dave.MemberID).Status)
	require.Equal(t, 401, settle(nil, k.dave.MemberID).Status)
	require.Equal(t, 404, settle(k.adm, 999999).Status)
	require.Equal(t, 400, k.call("POST", "/admin/members/abc/settle", k.adm, nil).Status)
	live := settle(k.adm, k.dave.MemberID)
	require.Equal(t, []any{409, "GATEX_INVALID_STATE"}, []any{live.Status, live.Reason}, live.raw)

	require.Equal(t, 200, k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.adm, nil).Status)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 4, frozen_balance = 1 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	held := settle(k.adm, k.dave.MemberID)
	require.Equal(t, []any{409, "GATEX_MEMBER_HAS_FROZEN_BALANCE"}, []any{held.Status, held.Reason}, held.raw)
	require.Contains(t, string(held.Data), `"frozen":1`)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET frozen_balance = 0 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	before := k.balance(k.adm.native)
	done := settle(k.adm, k.dave.MemberID)
	require.Equal(t, 200, done.Status, done.raw)
	require.JSONEq(t, `{"direction":"reclaimed","amount":4}`, string(done.Data))
	require.Equal(t, before+4, k.balance(k.adm.native))
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -1.25 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	require.JSONEq(t, `{"direction":"covered","amount":1.25}`, string(settle(k.adm, k.dave.MemberID).Data))
	require.JSONEq(t, `{"direction":"none","amount":0}`, string(settle(k.adm, k.dave.MemberID).Data))
	require.Equal(t, 2, k.count(`SELECT COUNT(*) FROM gatex_balance_transfers WHERE notes = 'gatex:settle'`))
	k.noRawKeys()
}

func TestOwnTransfersOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	mint := k.call("POST", fmt.Sprintf("/admin/members/%d/mint", k.alice.MemberID), k.adm, gin.H{"amount": 100, "notes": "seed"})
	require.Equal(t, 200, mint.Status, mint.raw)
	grant := k.call("POST", fmt.Sprintf("/team/members/%d/balance", k.bob.MemberID), k.as, gin.H{"amount": 10, "direction": "grant", "notes": "welcome"})
	require.Equal(t, 200, grant.Status, grant.raw)
	back := k.call("POST", fmt.Sprintf("/team/members/%d/balance", k.bob.MemberID), k.as, gin.H{"amount": 4, "direction": "reclaim", "notes": "too much"})
	require.Equal(t, 200, back.Status, back.raw)

	type page struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	list := func(s *session, query string) page {
		t.Helper()
		r := k.call("GET", "/team/me/transfers?"+query, s, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p page
		r.into(t, &p)
		return p
	}
	// A member reads its own ledger: newest first, direction relative to itself.
	bob := list(k.bs, "")
	require.Equal(t, 2, bob.Total)
	require.Equal(t, []string{"actor_external", "actor_member_id", "actor_name", "actor_role", "amount", "created_at", "direction", "from", "from_external",
		"from_name", "from_role", "id", "kind", "notes", "to", "to_external", "to_name", "to_role"}, jsonKeys(bob.Items[0]))
	require.Equal(t, []any{"out", "reclaim", 4.0, "too much"}, []any{bob.Items[0]["direction"], bob.Items[0]["kind"], bob.Items[0]["amount"], bob.Items[0]["notes"]})
	require.Equal(t, []any{"in", "transfer", 10.0, "welcome", float64(k.alice.NativeUserID), float64(k.bob.NativeUserID), false},
		[]any{bob.Items[1]["direction"], bob.Items[1]["kind"], bob.Items[1]["amount"], bob.Items[1]["notes"],
			bob.Items[1]["from"], bob.Items[1]["to"], bob.Items[1]["from_external"]})
	// The team admin: the mint came from outside its scope, so who did it stays
	// masked, but the note on its own money is shown.
	alice := list(k.as, "")
	require.Equal(t, 3, alice.Total)
	require.Equal(t, []any{"in", "out", "in"}, []any{alice.Items[0]["direction"], alice.Items[1]["direction"], alice.Items[2]["direction"]})
	require.Equal(t, []any{"mint", "seed", true, nil}, []any{alice.Items[2]["kind"], alice.Items[2]["notes"], alice.Items[2]["actor_external"], alice.Items[2]["actor_member_id"]})
	require.Equal(t, "platform_admin", alice.Items[2]["actor_role"], "the platform admin is named by role (see TestOwnTransfersNameAdminCounterparts)")
	// Only here: the team listings still drop the note of a row with a masked party.
	for _, path := range []string{fmt.Sprintf("/team/teams/%d/transfers", k.alpha), fmt.Sprintf("/team/members/%d/transfers", k.alice.MemberID)} {
		r := k.call("GET", path, k.as, nil)
		require.Equal(t, 200, r.Status, r.raw)
		require.NotContains(t, r.raw, `"seed"`, path)
		require.Contains(t, r.raw, `"mint"`, path)
	}
	require.NotContains(t, fmt.Sprint(bob.Items), "seed", "and a member never sees another row's note")
	// Nobody else's rows: another team, another member of the same team.
	require.Zero(t, list(k.cs, "").Total)
	dave := k.firstLogin(k.dave)
	require.Zero(t, list(dave, "").Total)
	require.Empty(t, list(dave, "").Items)
	// Paging and the range.
	second := list(k.bs, "page=2&page_size=1")
	require.Equal(t, 2, second.Total)
	require.Equal(t, "in", second.Items[0]["direction"])
	require.Zero(t, list(k.bs, "start=2001-01-01&end=2001-12-31").Total)
	require.Equal(t, 2, list(k.bs, "start=2001-01-01").Total)
	for _, bad := range []string{"start=yesterday", "end=nope", "page=0"} {
		r := k.call("GET", "/team/me/transfers?"+bad, k.bs, nil)
		require.Equal(t, 400, r.Status, bad)
	}
	// The old range names are refused, not ignored (which would list every row).
	for _, old := range []string{"from=2001-01-01", "to=2001-12-31", "from=2001-01-01&to=2001-12-31", "from=", "to="} {
		r := k.call("GET", "/team/me/transfers?"+old, k.bs, nil)
		require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{r.Status, r.Reason}, "%s: %s", old, r.raw)
	}
	require.Equal(t, 401, k.call("GET", "/team/me/transfers", nil, nil).Status)
	require.Equal(t, 401, k.do("GET", base+"/team/me/transfers", k.bs.gxs, nil).Status, "a GateX session token is not a team credential")
}

func TestAdminCreateAndDeleteUser(t *testing.T) {
	k := newKeysEnv(t)
	create := func(s *session, body any) *reply { return k.call("POST", "/admin/users", s, body) }

	r := create(k.adm, gin.H{"email": " Frank@Example.com ", "display_name": "Frank"})
	require.Equal(t, 201, r.Status, r.raw)
	var d struct {
		Person struct {
			ID                 int64  `json:"id"`
			Email              string `json:"email"`
			DisplayName        string `json:"display_name"`
			Status             string `json:"status"`
			DisabledReason     string `json:"disabled_reason"`
			MustChangePassword bool   `json:"must_change_password"`
		} `json:"person"`
		TempPassword string `json:"temp_password"`
	}
	r.into(t, &d)
	require.Equal(t, []any{"frank@example.com", "Frank", "disabled", "no_team", true}, []any{d.Person.Email, d.Person.DisplayName, d.Person.Status, d.Person.DisabledReason, d.Person.MustChangePassword})
	require.Len(t, d.TempPassword, 22)
	require.NotContains(t, r.raw, "password_hash")

	// Without a team the person cannot log in yet, and shows with no memberships.
	require.Equal(t, 401, k.login("frank@example.com", d.TempPassword).Status)
	listed := k.call("GET", "/admin/users?search=frank", k.adm, nil)
	require.Contains(t, listed.raw, `"membership_count":0`)
	require.Contains(t, listed.raw, `"disabled_reason":"no_team"`)

	for name, c := range map[string]struct {
		s      *session
		body   any
		status int
		reason string
	}{
		"taken":          {k.adm, gin.H{"email": "FRANK@example.com"}, 409, "GATEX_PERSON_EXISTS"},
		"a member's":     {k.adm, gin.H{"email": "bob@example.com"}, 409, "GATEX_PERSON_EXISTS"},
		"bad email":      {k.adm, gin.H{"email": "nope"}, 400, "GATEX_INVALID_EMAIL"},
		"no email":       {k.adm, gin.H{"display_name": "x"}, 400, httpapi.ReasonInvalidRequest},
		"short password": {k.adm, gin.H{"email": "g@example.com", "temp_password": "short"}, 400, "GATEX_INVALID_INPUT"},
		"team admin":     {k.as, gin.H{"email": "g@example.com"}, 403, ""}, // refused by upstream's admin middleware
		"member":         {k.bs, gin.H{"email": "g@example.com"}, 403, ""},
	} {
		got := create(c.s, c.body)
		require.Equal(t, c.status, got.Status, "%s: %s", name, got.raw)
		if c.reason != "" {
			require.Equal(t, c.reason, got.Reason, name)
		}
	}
	require.Zero(t, k.count(`SELECT COUNT(*) FROM gatex_users WHERE email = 'g@example.com'`))

	// The first membership activates the person with the same temporary password.
	add := k.call("POST", fmt.Sprintf("/team/teams/%d/members", k.alpha), k.as, gin.H{"email": "frank@example.com"})
	require.Equal(t, 201, add.Status, add.raw)
	require.Equal(t, false, add.field(t, "new_person"))
	var am struct {
		Member struct {
			ID           int64 `json:"id"`
			NativeUserID int64 `json:"native_user_id"`
		} `json:"member"`
	}
	add.into(t, &am)
	frank := k.loginOK("frank@example.com", d.TempPassword)
	sel := k.selectTeam(frank, am.Member.ID)
	require.Equal(t, []any{403, "PASSWORD_CHANGE_REQUIRED"}, []any{sel.Status, sel.Reason})

	// Delete.
	del := func(s *session, id int64) *reply { return k.call("DELETE", fmt.Sprintf("/admin/users/%d", id), s, nil) }
	busy := del(k.adm, d.Person.ID)
	require.Equal(t, []any{409, "GATEX_PERSON_HAS_MEMBERSHIPS"}, []any{busy.Status, busy.Reason})
	var own int64
	require.NoError(t, k.db.QueryRow(`SELECT gatex_user_id FROM gatex_members WHERE id = $1`, k.adm.memberID).Scan(&own))
	self := del(k.adm, own)
	require.Equal(t, []any{409, "GATEX_PLATFORM_ADMIN_HOLDER"}, []any{self.Status, self.Reason})
	require.Equal(t, 403, del(k.as, d.Person.ID).Status)
	require.Equal(t, 403, del(k.bs, d.Person.ID).Status)
	require.Equal(t, 404, del(k.adm, 999999).Status)
	require.Equal(t, 400, k.call("DELETE", "/admin/users/abc", k.adm, nil).Status)
	require.Equal(t, 200, k.do("GET", base+"/auth/me", frank.gxs, nil).Status, "nothing happened yet")

	rm := k.call("DELETE", fmt.Sprintf("/team/members/%d", am.Member.ID), k.as, nil)
	require.Equal(t, 200, rm.Status, rm.raw)

	// A removed membership that still holds balance refuses the deletion; the
	// answer names the row and the amount, and nothing is purged.
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = 3.5 WHERE id = $1`, am.Member.NativeUserID)
	require.NoError(t, err)
	rich := del(k.adm, d.Person.ID)
	require.Equal(t, []any{409, "GATEX_PERSON_HAS_BALANCE"}, []any{rich.Status, rich.Reason}, rich.raw)
	require.JSONEq(t, fmt.Sprintf(`{"held":[{"member_id":%d,"native_user_id":%d,"team_id":%d,"team_code":"alpha","balance":3.5,"frozen":0}]}`,
		am.Member.ID, am.Member.NativeUserID, k.alpha), string(rich.Data))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1 AND deleted_at IS NULL`, d.Person.ID))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NULL AND balance = 3.5`, am.Member.NativeUserID))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NULL`, am.Member.ID))
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 0 WHERE id = $1`, am.Member.NativeUserID)
	require.NoError(t, err)

	gone := del(k.adm, d.Person.ID)
	require.Equal(t, 200, gone.Status, gone.raw)
	require.JSONEq(t, fmt.Sprintf(`{"purged":[%d],"failed":[]}`, am.Member.ID), string(gone.Data))
	require.Equal(t, 401, k.do("GET", base+"/auth/me", frank.gxs, nil).Status)
	require.Equal(t, 401, k.login("frank@example.com", d.TempPassword).Status)
	require.NotContains(t, k.call("GET", "/admin/users?search=frank", k.adm, nil).raw, "frank@example.com")
	require.Equal(t, 404, k.call("GET", fmt.Sprintf("/admin/users/%d/memberships", d.Person.ID), k.adm, nil).Status)
	require.Equal(t, 404, del(k.adm, d.Person.ID).Status)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NOT NULL`, am.Member.NativeUserID),
		"the removed membership's upstream row is purged")

	// The email is free again: as a bare person and in the very same team.
	again := create(k.adm, gin.H{"email": "frank@example.com", "temp_password": "chosen-temp-pass-1"})
	require.Equal(t, 201, again.Status, again.raw)
	require.Equal(t, "chosen-temp-pass-1", again.field(t, "temp_password"))
	readd := k.call("POST", fmt.Sprintf("/team/teams/%d/members", k.alpha), k.as, gin.H{"email": "frank@example.com"})
	require.Equal(t, 201, readd.Status, readd.raw)
	fresh := k.loginOK("frank@example.com", "chosen-temp-pass-1")
	require.NotEmpty(t, fresh.gxs)
}

func TestMemberLimitsOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	_, err := k.db.Exec(`INSERT INTO user_platform_quotas (user_id, platform, daily_limit_usd, daily_usage_usd, daily_window_start, monthly_limit_usd, monthly_usage_usd, monthly_window_start)
VALUES ($1, 'anthropic', 10, 4, NOW(), 200, 50, NOW() - interval '100 days')`, k.bob.NativeUserID)
	require.NoError(t, err)

	type item struct {
		ID             int64            `json:"id"`
		Concurrency    *int             `json:"concurrency"`
		RPMLimit       *int             `json:"rpm_limit"`
		PlatformQuotas []map[string]any `json:"platform_quotas"`
		Person         struct {
			Email string `json:"email"`
		} `json:"person"`
		Team struct {
			Code string `json:"code"`
		} `json:"team"`
	}
	list := func(s *session, team int64, query string) (map[string]item, int) {
		t.Helper()
		r := k.call("GET", fmt.Sprintf("/team/teams/%d/limits?%s", team, query), s, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var p struct {
			Items []item `json:"items"`
			Total int    `json:"total"`
		}
		r.into(t, &p)
		out := map[string]item{}
		for _, it := range p.Items {
			require.NotNil(t, it.Concurrency, r.raw)
			require.NotNil(t, it.RPMLimit, r.raw)
			require.NotNil(t, it.PlatformQuotas, r.raw)
			out[it.Person.Email] = it
		}
		return out, p.Total
	}
	got, total := list(k.as, k.alpha, "")
	require.Equal(t, 2, total)
	require.Equal(t, []int{3, 0}, []int{*got["bob@example.com"].Concurrency, *got["bob@example.com"].RPMLimit})
	require.Empty(t, got["alice@example.com"].PlatformQuotas)
	q := got["bob@example.com"].PlatformQuotas
	require.Len(t, q, 1)
	require.Equal(t, []string{"daily_limit_usd", "daily_usage_usd", "daily_window_resets_at", "monthly_limit_usd", "monthly_usage_usd",
		"monthly_window_resets_at", "platform", "weekly_limit_usd", "weekly_usage_usd", "weekly_window_resets_at"}, jsonKeys(q[0]))
	require.Equal(t, []any{"anthropic", 10.0, 4.0, 200.0, 0.0, nil}, []any{q[0]["platform"], q[0]["daily_limit_usd"], q[0]["daily_usage_usd"],
		q[0]["monthly_limit_usd"], q[0]["monthly_usage_usd"], q[0]["weekly_limit_usd"]}, "an expired monthly window reads as zero, as upstream shows it")
	got, total = list(k.as, k.alpha, "subtree=1")
	require.Equal(t, 3, total)
	require.Equal(t, "sub", got["dave@example.com"].Team.Code)
	_, total = list(k.as, k.alpha, "subtree=1&page=2&page_size=2")
	require.Equal(t, 3, total)
	all, _ := list(k.adm, k.adm.teamID, "subtree=1&page_size=100")
	require.Contains(t, all, adminEmail)
	require.Contains(t, all, "erin@example.com")
	for _, team := range []int64{k.beta, 999999} {
		require.Equal(t, 404, k.call("GET", fmt.Sprintf("/team/teams/%d/limits", team), k.as, nil).Status)
	}
	require.Equal(t, 403, k.call("GET", fmt.Sprintf("/team/teams/%d/limits", k.alpha), k.bs, nil).Status)
	require.Equal(t, 400, k.call("GET", fmt.Sprintf("/team/teams/%d/limits?subtree=x", k.alpha), k.as, nil).Status)

	patch := func(s *session, member int64, body any) *reply {
		return k.call("PATCH", fmt.Sprintf("/team/members/%d/limits", member), s, body)
	}
	stored := func(native int64) (c, r int) {
		require.NoError(t, k.db.QueryRow(`SELECT concurrency, rpm_limit FROM gatex_gateway_users WHERE id = $1`, native).Scan(&c, &r))
		return
	}
	ok := patch(k.as, k.bob.MemberID, gin.H{"concurrency": 9, "rpm_limit": 30})
	require.Equal(t, 200, ok.Status, ok.raw)
	var one item
	ok.into(t, &one)
	require.Equal(t, []any{k.bob.MemberID, 9, 30, "bob@example.com", 1}, []any{one.ID, *one.Concurrency, *one.RPMLimit, one.Person.Email, len(one.PlatformQuotas)})
	c, r := stored(k.bob.NativeUserID)
	require.Equal(t, []int{9, 30}, []int{c, r})
	require.Equal(t, 200, patch(k.as, k.dave.MemberID, gin.H{"rpm_limit": 0}).Status, "one field; the subtree is in scope")
	c, _ = stored(k.dave.NativeUserID)
	require.Equal(t, 3, c, "the field that was not sent is untouched")

	for name, tc := range map[string]struct {
		s      *session
		member int64
		body   any
		status int
		reason string
	}{
		"own limits":      {k.as, k.alice.MemberID, gin.H{"concurrency": 99}, 403, "GATEX_SELF_TARGET"},
		"sibling admin":   {k.cs, k.bob.MemberID, gin.H{"concurrency": 99}, 404, httpapi.ReasonNotFound},
		"another team":    {k.as, k.erin.MemberID, gin.H{"concurrency": 99}, 404, httpapi.ReasonNotFound},
		"missing":         {k.as, 999999, gin.H{"concurrency": 99}, 404, httpapi.ReasonNotFound},
		"member":          {k.bs, k.bob.MemberID, gin.H{"concurrency": 99}, 403, "GATEX_NOT_TEAM_ADMIN"},
		"nothing":         {k.as, k.bob.MemberID, gin.H{}, 400, "GATEX_INVALID_INPUT"},
		"negative":        {k.as, k.bob.MemberID, gin.H{"concurrency": -1}, 400, httpapi.ReasonInvalidRequest},
		"zero":            {k.as, k.bob.MemberID, gin.H{"concurrency": 0}, 400, httpapi.ReasonInvalidRequest},
		"zero, platform":  {k.adm, k.bob.MemberID, gin.H{"concurrency": 0, "rpm_limit": 5}, 400, httpapi.ReasonInvalidRequest},
		"not a number":    {k.as, k.bob.MemberID, gin.H{"rpm_limit": "fast"}, 400, httpapi.ReasonInvalidRequest},
		"absurd":          {k.as, k.bob.MemberID, gin.H{"rpm_limit": 5000000}, 400, "GATEX_INVALID_INPUT"},
		"quota platform":  {k.as, k.bob.MemberID, gin.H{"concurrency": 5, "platform_quotas": []gin.H{{"platform": "nope", "daily_limit_usd": 1}}}, 400, "GATEX_INVALID_INPUT"},
		"quota negative":  {k.as, k.bob.MemberID, gin.H{"platform_quotas": []gin.H{{"platform": "anthropic", "daily_limit_usd": -1}}}, 400, "GATEX_INVALID_INPUT"},
		"quota duplicate": {k.as, k.bob.MemberID, gin.H{"platform_quotas": []gin.H{{"platform": "openai", "daily_limit_usd": 1}, {"platform": "openai"}}}, 400, "GATEX_INVALID_INPUT"},
		"quota overflow":  {k.as, k.bob.MemberID, json.RawMessage(`{"platform_quotas":[{"platform":"openai","daily_limit_usd":1e999}]}`), 400, httpapi.ReasonInvalidRequest},
		"quota a string":  {k.as, k.bob.MemberID, gin.H{"platform_quotas": "all"}, 400, httpapi.ReasonInvalidRequest},
		"own quotas":      {k.as, k.alice.MemberID, gin.H{"platform_quotas": []gin.H{}}, 403, "GATEX_SELF_TARGET"},
		"quotas, sibling": {k.cs, k.bob.MemberID, gin.H{"platform_quotas": []gin.H{}}, 404, httpapi.ReasonNotFound},
		"quotas, member":  {k.bs, k.bob.MemberID, gin.H{"platform_quotas": []gin.H{}}, 403, "GATEX_NOT_TEAM_ADMIN"},
	} {
		got := patch(tc.s, tc.member, tc.body)
		require.Equal(t, []any{tc.status, tc.reason}, []any{got.Status, got.Reason}, "%s: %s", name, got.raw)
	}
	c, r = stored(k.bob.NativeUserID)
	require.Equal(t, []int{9, 30}, []int{c, r}, "refusals change nothing")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND daily_limit_usd = 10`, k.bob.NativeUserID))
	c, _ = stored(k.alice.NativeUserID)
	require.Equal(t, 3, c)
	// A null quota list is "not given".
	require.Equal(t, 200, patch(k.as, k.bob.MemberID, json.RawMessage(`{"concurrency":4,"platform_quotas":null}`)).Status)
	// The platform admin may change anyone, the team admin included.
	require.Equal(t, 200, patch(k.adm, k.alice.MemberID, gin.H{"concurrency": 20}).Status)
	c, _ = stored(k.alice.NativeUserID)
	require.Equal(t, 20, c)

	// Quotas: a replacement of the whole set; the answer is the updated item.
	quotaRows := func(native int64) int {
		return k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND deleted_at IS NULL`, native)
	}
	set := patch(k.as, k.bob.MemberID, gin.H{"rpm_limit": 45, "platform_quotas": []gin.H{
		{"platform": "anthropic", "daily_limit_usd": 25, "weekly_limit_usd": nil},
		{"platform": "openai", "monthly_limit_usd": 0}}})
	require.Equal(t, 200, set.Status, set.raw)
	set.into(t, &one)
	require.Equal(t, 45, *one.RPMLimit)
	require.Len(t, one.PlatformQuotas, 2)
	require.Equal(t, []any{"anthropic", 25.0, 4.0, nil, nil}, []any{one.PlatformQuotas[0]["platform"], one.PlatformQuotas[0]["daily_limit_usd"],
		one.PlatformQuotas[0]["daily_usage_usd"], one.PlatformQuotas[0]["weekly_limit_usd"], one.PlatformQuotas[0]["monthly_limit_usd"]},
		"usage is kept; a limit that was not sent is removed (the set is replaced, as in the upstream console)")
	require.Equal(t, []any{"openai", 0.0}, []any{one.PlatformQuotas[1]["platform"], one.PlatformQuotas[1]["monthly_limit_usd"]})
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND platform = 'anthropic' AND deleted_at IS NULL
  AND daily_limit_usd = 25 AND weekly_limit_usd IS NULL AND monthly_limit_usd IS NULL AND daily_usage_usd = 4`, k.bob.NativeUserID))
	_, r = stored(k.bob.NativeUserID)
	require.Equal(t, 45, r)

	// Reset one window's usage.
	reset := func(s *session, member int64, body any) *reply {
		return k.call("POST", fmt.Sprintf("/team/members/%d/limits/reset-quota", member), s, body)
	}
	done := reset(k.as, k.bob.MemberID, gin.H{"platform": "anthropic", "window": "daily"})
	require.Equal(t, 200, done.Status, done.raw)
	done.into(t, &one)
	require.Equal(t, []any{"anthropic", 0.0, 25.0}, []any{one.PlatformQuotas[0]["platform"], one.PlatformQuotas[0]["daily_usage_usd"], one.PlatformQuotas[0]["daily_limit_usd"]})
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND platform = 'anthropic' AND daily_usage_usd = 0`, k.bob.NativeUserID))
	for name, tc := range map[string]struct {
		s      *session
		member int64
		body   any
		status int
		reason string
	}{
		"no quota":       {k.as, k.bob.MemberID, gin.H{"platform": "gemini", "window": "daily"}, 404, "GATEX_PLATFORM_QUOTA_NOT_FOUND"},
		"bad platform":   {k.as, k.bob.MemberID, gin.H{"platform": "nope", "window": "daily"}, 400, "GATEX_INVALID_INPUT"},
		"bad window":     {k.as, k.bob.MemberID, gin.H{"platform": "anthropic", "window": "hourly"}, 400, "GATEX_INVALID_INPUT"},
		"missing fields": {k.as, k.bob.MemberID, gin.H{"platform": "anthropic"}, 400, httpapi.ReasonInvalidRequest},
		"own":            {k.as, k.alice.MemberID, gin.H{"platform": "anthropic", "window": "daily"}, 403, "GATEX_SELF_TARGET"},
		"sibling admin":  {k.cs, k.bob.MemberID, gin.H{"platform": "anthropic", "window": "daily"}, 404, httpapi.ReasonNotFound},
		"member":         {k.bs, k.bob.MemberID, gin.H{"platform": "anthropic", "window": "daily"}, 403, "GATEX_NOT_TEAM_ADMIN"},
	} {
		got := reset(tc.s, tc.member, tc.body)
		require.Equal(t, []any{tc.status, tc.reason}, []any{got.Status, got.Reason}, "%s: %s", name, got.raw)
	}
	require.Equal(t, 401, reset(nil, k.bob.MemberID, gin.H{"platform": "anthropic", "window": "daily"}).Status)

	// An empty list removes every quota.
	cleared := patch(k.adm, k.bob.MemberID, gin.H{"platform_quotas": []gin.H{}})
	require.Equal(t, 200, cleared.Status, cleared.raw)
	cleared.into(t, &one)
	require.Empty(t, one.PlatformQuotas)
	require.Zero(t, quotaRows(k.bob.NativeUserID))
}

func TestBalancesAndGlobalLedgerOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	set := func(native int64, balance, frozen float64) {
		_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = $2, frozen_balance = $3 WHERE id = $1`, native, balance, frozen)
		require.NoError(t, err)
	}
	set(k.alice.NativeUserID, 20, 0)
	set(k.bob.NativeUserID, -1.5, 2)
	set(k.dave.NativeUserID, 4, 0)
	set(k.erin.NativeUserID, 9, 0)
	balances := func(s *session, team int64, query string) *reply {
		return k.call("GET", fmt.Sprintf("/team/teams/%d/balances%s", team, query), s, nil)
	}

	r := balances(k.as, k.alpha, "")
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, fmt.Sprintf(`{"items":[{"team":{"id":%d,"code":"alpha","name":"alpha","path":%q,"depth":1,"status":"active"},
  "member_count":2,"balance_total":18.5,"frozen_total":2,"negative_count":1,"removed_with_balance":0}],
  "total":1,"page":1,"page_size":20,"pages":1,
  "totals":{"balance":18.5,"frozen":2,"members":2,"negative":1,"removed_with_balance":0}}`, k.alpha, fmt.Sprintf("/%d/%d/", k.adm.teamID, k.alpha)), string(r.Data))

	// A removed member with a leftover is reported apart from the totals.
	require.Equal(t, 200, k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.adm, nil).Status)
	set(k.dave.NativeUserID, 3, 0)
	r = balances(k.as, k.alpha, "?subtree=1&page_size=1&page=2")
	require.Equal(t, 200, r.Status, r.raw)
	var page struct {
		Items []struct {
			Team struct {
				Code string `json:"code"`
			} `json:"team"`
			MemberCount        int     `json:"member_count"`
			BalanceTotal       float64 `json:"balance_total"`
			RemovedWithBalance int     `json:"removed_with_balance"`
		} `json:"items"`
		Total, Page, Pages int
		Totals             map[string]float64 `json:"totals"`
	}
	r.into(t, &page)
	require.Equal(t, []int{2, 2, 2}, []int{page.Total, page.Page, page.Pages})
	require.Len(t, page.Items, 1)
	require.Equal(t, []any{"sub", 0, 0.0, 1}, []any{page.Items[0].Team.Code, page.Items[0].MemberCount, page.Items[0].BalanceTotal, page.Items[0].RemovedWithBalance})
	require.Equal(t, map[string]float64{"balance": 18.5, "frozen": 2, "members": 2, "negative": 1, "removed_with_balance": 1}, page.Totals,
		"the totals are those of the scope, not of the page")

	// The platform admin anywhere; a team admin only in scope; members never.
	root := balances(k.adm, k.adm.teamID, "?subtree=true&page_size=100")
	require.Equal(t, 200, root.Status, root.raw)
	require.Equal(t, 4.0, root.field(t, "total"))
	require.Equal(t, 404, balances(k.as, k.beta, "").Status)
	require.Equal(t, 404, balances(k.cs, k.sub, "?subtree=1").Status)
	require.Equal(t, 404, balances(k.as, k.adm.teamID, "").Status)
	require.Equal(t, 404, balances(k.as, 999999, "").Status)
	require.Equal(t, 403, balances(k.bs, k.alpha, "").Status)
	require.Equal(t, 401, balances(nil, k.alpha, "").Status)
	require.Equal(t, 400, balances(k.as, k.alpha, "?subtree=x").Status)
	require.Equal(t, 400, k.call("GET", "/team/teams/abc/balances", k.as, nil).Status)

	// The global ledger.
	grant := func(s *session, member int64, amount float64, note string) {
		got := k.call("POST", fmt.Sprintf("/team/members/%d/balance", member), s, gin.H{"amount": amount, "direction": "grant", "notes": note})
		require.Equal(t, 200, got.Status, got.raw)
	}
	set(k.carol.NativeUserID, 30, 0)
	set(k.bob.NativeUserID, 0, 0)
	grant(k.as, k.bob.MemberID, 2, "to bob")
	grant(k.cs, k.erin.MemberID, 5, "to erin")
	ledger := func(s *session, query string) *reply { return k.call("GET", "/admin/transfers"+query, s, nil) }
	type row struct {
		Kind          string  `json:"kind"`
		Amount        float64 `json:"amount"`
		Notes         string  `json:"notes"`
		From          *int64  `json:"from"`
		To            *int64  `json:"to"`
		ActorMemberID *int64  `json:"actor_member_id"`
		FromExternal  bool    `json:"from_external"`
		ToExternal    bool    `json:"to_external"`
		ActorExternal bool    `json:"actor_external"`
	}
	read := func(query string) ([]row, int) {
		t.Helper()
		got := ledger(k.adm, query)
		require.Equal(t, 200, got.Status, got.raw)
		var p struct {
			Items []row `json:"items"`
			Total int   `json:"total"`
		}
		got.into(t, &p)
		return p.Items, p.Total
	}
	all, total := read("")
	require.Equal(t, 3, total)
	require.Equal(t, []any{"to erin", "to bob", "gatex:removed_member"}, []any{all[0].Notes, all[1].Notes, all[2].Notes},
		"newest first; the removal above reclaimed dave's 4 to the platform admin")
	require.Equal(t, []any{"transfer", 5.0, k.carol.NativeUserID, k.erin.NativeUserID, k.carol.MemberID, false, false, false},
		[]any{all[0].Kind, all[0].Amount, *all[0].From, *all[0].To, *all[0].ActorMemberID, all[0].FromExternal, all[0].ToExternal, all[0].ActorExternal},
		"both teams, nothing masked")
	one, total := read(fmt.Sprintf("?team_id=%d", k.beta))
	require.Equal(t, []any{1, "to erin"}, []any{total, one[0].Notes})
	_, total = read("?kind=reclaim")
	require.Equal(t, 1, total)
	_, total = read("?kind=mint")
	require.Zero(t, total)
	_, total = read("?kind=transfer&page_size=1")
	require.Equal(t, 2, total)
	_, total = read("?start=2020-01-01&end=2020-12-31")
	require.Zero(t, total)
	for query, want := range map[string][]any{
		"?kind=gift":      {400, "GATEX_INVALID_INPUT"},
		"?team_id=abc":    {400, httpapi.ReasonInvalidRequest},
		"?team_id=999999": {404, httpapi.ReasonNotFound},
		"?start=tomorrow": {400, httpapi.ReasonInvalidRequest},
	} {
		got := ledger(k.adm, query)
		require.Equal(t, want, []any{got.Status, got.Reason}, "%s: %s", query, got.raw)
	}
	require.Equal(t, 403, ledger(k.as, "").Status)
	require.Equal(t, 403, ledger(k.as, fmt.Sprintf("?team_id=%d", k.alpha)).Status)
	require.Equal(t, 403, ledger(k.bs, "").Status)
	require.Equal(t, 401, ledger(nil, "").Status)
}

func TestLeftoversAndLedgerKindOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	leftoverWarning := func() (float64, bool) {
		r := k.call("GET", "/admin/preflight", k.adm, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var ws []map[string]any
		require.NoError(t, json.Unmarshal(r.Data, &ws))
		for _, w := range ws {
			if w["code"] == "leftovers_pending" {
				require.Equal(t, "teamsvc", w["source"])
				n, _ := w["count"].(float64)
				return n, true
			}
			require.NotContains(t, w, "count", "only counting warnings carry a count")
		}
		return 0, false
	}
	empty := k.call("GET", "/admin/leftovers", k.adm, nil)
	require.Equal(t, 200, empty.Status, empty.raw)
	require.Equal(t, 0.0, empty.field(t, "total"))
	_, found := leftoverWarning()
	require.False(t, found)

	// A removed member that got money afterwards.
	require.Equal(t, 200, k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.adm, nil).Status)
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = 6, frozen_balance = 1 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	r := k.call("GET", "/admin/leftovers?page_size=5", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var page struct {
		Items []json.RawMessage `json:"items"`
		Total int               `json:"total"`
	}
	r.into(t, &page)
	require.Equal(t, []int{1, 1}, []int{page.Total, len(page.Items)})
	require.JSONEq(t, fmt.Sprintf(`{"member_id":%d,"native_user_id":%d,
  "person":{"id":%d,"email":"dave@example.com","display_name":"dave@example.com","deleted":false},
  "team":{"id":%d,"code":"sub","name":"sub","deleted":false},
  "member_status":"removed","claimed":false,"balance":6,"frozen":1}`,
		k.dave.MemberID, k.dave.NativeUserID, k.dave.PersonID, k.sub), string(page.Items[0]))
	n, found := leftoverWarning()
	require.Equal(t, []any{1.0, true}, []any{n, found})
	require.Equal(t, 403, k.call("GET", "/admin/leftovers", k.as, nil).Status)
	require.Equal(t, 403, k.call("GET", "/admin/leftovers", k.bs, nil).Status)
	require.Equal(t, 401, k.call("GET", "/admin/leftovers", nil, nil).Status)
	// With nothing left on the row it is off the list.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 0, frozen_balance = 0 WHERE id = $1`, k.dave.NativeUserID)
	require.NoError(t, err)
	require.Equal(t, 0.0, k.call("GET", "/admin/leftovers", k.adm, nil).field(t, "total"))
	_, found = leftoverWarning()
	require.False(t, found)

	// kind on the team, member and own ledgers.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 50 WHERE id = $1`, k.alice.NativeUserID)
	require.NoError(t, err)
	move := func(dir string, amount float64) {
		got := k.call("POST", fmt.Sprintf("/team/members/%d/balance", k.bob.MemberID), k.as, gin.H{"amount": amount, "direction": dir})
		require.Equal(t, 200, got.Status, got.raw)
	}
	move("grant", 5)
	move("grant", 2)
	move("reclaim", 1)
	routes := map[string]*session{
		fmt.Sprintf("/team/teams/%d/transfers", k.alpha):          k.as,
		fmt.Sprintf("/team/members/%d/transfers", k.bob.MemberID): k.as,
		"/team/me/transfers": k.bs,
	}
	for route, s := range routes {
		for kind, want := range map[string]float64{"": 3, "transfer": 2, "reclaim": 1, "mint": 0} {
			got := k.call("GET", route+"?kind="+kind, s, nil)
			require.Equal(t, 200, got.Status, "%s kind=%s: %s", route, kind, got.raw)
			require.Equal(t, want, got.field(t, "total"), "%s kind=%s", route, kind)
			if kind != "" && want > 0 {
				require.NotContains(t, strings.ReplaceAll(got.raw, `"kind":"`+kind+`"`, ""), `"kind":`, "%s: only %s rows", route, kind)
			}
		}
		bad := k.call("GET", route+"?kind=gift", s, nil)
		require.Equal(t, []any{400, "GATEX_INVALID_INPUT"}, []any{bad.Status, bad.Reason}, "%s: %s", route, bad.raw)
	}
}

func TestLimitsVersionOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	one := func(s *session, member int64) *reply {
		return k.call("GET", fmt.Sprintf("/team/members/%d/limits", member), s, nil)
	}
	patch := func(s *session, member int64, body any) *reply {
		return k.call("PATCH", fmt.Sprintf("/team/members/%d/limits", member), s, body)
	}
	version := func(r *reply) string {
		t.Helper()
		require.Equal(t, 200, r.Status, r.raw)
		v, _ := r.field(t, "limits_version").(string)
		require.Regexp(t, `^[0-9a-f]{16}$`, v, r.raw)
		return v
	}

	// The single read is one item of the list, version included.
	got := one(k.as, k.bob.MemberID)
	v0 := version(got)
	list := k.call("GET", fmt.Sprintf("/team/teams/%d/limits", k.alpha), k.as, nil)
	require.Equal(t, 200, list.Status, list.raw)
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	list.into(t, &page)
	found := false
	for _, it := range page.Items {
		var m struct {
			ID int64 `json:"id"`
		}
		require.NoError(t, json.Unmarshal(it, &m))
		if m.ID == k.bob.MemberID {
			require.JSONEq(t, string(it), string(got.Data))
			found = true
		}
	}
	require.True(t, found)
	require.Equal(t, v0, version(one(k.adm, k.bob.MemberID)))
	// Isolation of the single read.
	require.Equal(t, 200, one(k.as, k.dave.MemberID).Status, "the subtree is in scope")
	require.Equal(t, 200, one(k.as, k.alice.MemberID).Status, "one's own limits can be read")
	require.Equal(t, 404, one(k.cs, k.bob.MemberID).Status)
	require.Equal(t, 404, one(k.as, k.erin.MemberID).Status)
	require.Equal(t, 404, one(k.as, 999999).Status)
	require.Equal(t, 403, one(k.bs, k.bob.MemberID).Status)
	require.Equal(t, 401, one(nil, k.bob.MemberID).Status)
	require.Equal(t, 400, k.call("GET", "/team/members/abc/limits", k.as, nil).Status)

	// A change with the current version: 200 and the next version.
	ok := patch(k.as, k.bob.MemberID, gin.H{"concurrency": 8, "platform_quotas": []gin.H{{"platform": "anthropic", "daily_limit_usd": 5}}, "limits_version": v0})
	v1 := version(ok)
	require.NotEqual(t, v0, v1)
	require.Equal(t, v1, version(one(k.as, k.bob.MemberID)))
	// A reset changes usage, not the version.
	reset := k.call("POST", fmt.Sprintf("/team/members/%d/limits/reset-quota", k.bob.MemberID), k.as, gin.H{"platform": "anthropic", "window": "daily"})
	require.Equal(t, v1, version(reset))

	// The stale version: 409 with the current item, nothing written.
	stale := patch(k.adm, k.bob.MemberID, gin.H{"concurrency": 1, "platform_quotas": []gin.H{}, "limits_version": v0})
	require.Equal(t, []any{409, "GATEX_LIMITS_CHANGED"}, []any{stale.Status, stale.Reason}, stale.raw)
	require.JSONEq(t, string(one(k.adm, k.bob.MemberID).Data), string(stale.Data), "data is the current item")
	var cur struct {
		Concurrency    int              `json:"concurrency"`
		LimitsVersion  string           `json:"limits_version"`
		PlatformQuotas []map[string]any `json:"platform_quotas"`
	}
	require.NoError(t, json.Unmarshal(stale.Data, &cur))
	require.Equal(t, []any{8, v1, 1}, []any{cur.Concurrency, cur.LimitsVersion, len(cur.PlatformQuotas)})
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_gateway_users WHERE id = $1 AND concurrency = 8`, k.bob.NativeUserID))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM user_platform_quotas WHERE user_id = $1 AND deleted_at IS NULL AND daily_limit_usd = 5`, k.bob.NativeUserID))
	// Retrying with the version from the refusal works.
	require.Equal(t, 200, patch(k.adm, k.bob.MemberID, gin.H{"concurrency": 2, "limits_version": cur.LimitsVersion}).Status)
	// Without a version the change is applied as before; an empty one is "absent".
	require.Equal(t, 200, patch(k.as, k.bob.MemberID, gin.H{"concurrency": 6}).Status)
	require.Equal(t, 200, patch(k.as, k.bob.MemberID, gin.H{"concurrency": 7, "limits_version": ""}).Status)
	require.Equal(t, 400, patch(k.as, k.bob.MemberID, gin.H{"concurrency": 7, "limits_version": strings.Repeat("a", 65)}).Status)
	require.Equal(t, 400, patch(k.as, k.bob.MemberID, gin.H{"concurrency": 7, "limits_version": 5}).Status)
	// The other refusals are not turned into a conflict.
	self := patch(k.as, k.alice.MemberID, gin.H{"concurrency": 9, "limits_version": v0})
	require.Equal(t, []any{403, "GATEX_SELF_TARGET"}, []any{self.Status, self.Reason})
	require.Equal(t, 404, patch(k.cs, k.bob.MemberID, gin.H{"concurrency": 9, "limits_version": v0}).Status)
}

func TestResolveNativeUsersOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	resolve := func(s *session, query string) *reply {
		return k.call("GET", "/admin/native-users/resolve"+query, s, nil)
	}
	csv := func(ids ...int64) string {
		parts := make([]string, len(ids))
		for i, id := range ids {
			parts[i] = strconv.FormatInt(id, 10)
		}
		return "?ids=" + strings.Join(parts, ",")
	}
	require.Equal(t, 200, k.call("DELETE", fmt.Sprintf("/team/members/%d", k.dave.MemberID), k.adm, nil).Status)
	var stranger int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('stranger@upstream.test', 'x', 'user') RETURNING id`).Scan(&stranger))

	r := resolve(k.adm, csv(k.bob.NativeUserID, stranger, k.dave.NativeUserID, k.bob.NativeUserID, k.adm.native))
	require.Equal(t, 200, r.Status, r.raw)
	var out struct {
		Resolved []map[string]any `json:"resolved"`
		Unknown  []int64          `json:"unknown"`
	}
	r.into(t, &out)
	require.Equal(t, []int64{stranger}, out.Unknown)
	require.Len(t, out.Resolved, 3)
	by := map[int64]map[string]any{}
	for _, it := range out.Resolved {
		require.Equal(t, []string{"member_id", "member_purged", "member_status", "native_user_id", "person", "team"}, jsonKeys(it))
		by[int64(it["native_user_id"].(float64))] = it
	}
	bob := by[k.bob.NativeUserID]
	require.Equal(t, []any{float64(k.bob.MemberID), "active", false}, []any{bob["member_id"], bob["member_status"], bob["member_purged"]})
	person, team := bob["person"].(map[string]any), bob["team"].(map[string]any)
	require.Equal(t, []string{"deleted", "display_name", "email", "id"}, jsonKeys(person))
	require.Equal(t, []string{"code", "deleted", "id", "name", "path"}, jsonKeys(team))
	require.Equal(t, []any{"bob@example.com", false}, []any{person["email"], person["deleted"]})
	require.Equal(t, []any{float64(k.alpha), "alpha", false}, []any{team["id"], team["code"], team["deleted"]})
	require.Equal(t, "removed", by[k.dave.NativeUserID]["member_status"])
	require.Equal(t, adminEmail, by[k.adm.native]["person"].(map[string]any)["email"])

	spaced := resolve(k.adm, fmt.Sprintf("?ids=%d,%%20%d", k.bob.NativeUserID, stranger))
	require.Equal(t, 200, spaced.Status, "spaces around an id are tolerated: %s", spaced.raw)
	empty := resolve(k.adm, "?ids=")
	require.Equal(t, 200, empty.Status, empty.raw)
	require.JSONEq(t, `{"resolved":[],"unknown":[]}`, string(empty.Data))
	many := make([]int64, 201)
	over := resolve(k.adm, csv(many...))
	require.Equal(t, []any{400, "GATEX_INVALID_INPUT"}, []any{over.Status, over.Reason}, over.raw)
	require.Equal(t, 200, resolve(k.adm, csv(many[:200]...)).Status)
	for _, bad := range []string{"", "?other=1", "?ids=x", "?ids=1,,2", "?ids=1;2", "?ids=1.5", "?ids=99999999999999999999"} {
		got := resolve(k.adm, bad)
		require.Equal(t, []any{400, httpapi.ReasonInvalidRequest}, []any{got.Status, got.Reason}, "%q: %s", bad, got.raw)
	}
	require.Equal(t, 403, resolve(k.as, csv(k.bob.NativeUserID)).Status)
	require.Equal(t, 403, resolve(k.bs, csv(k.bob.NativeUserID)).Status)
	require.Equal(t, 401, resolve(nil, csv(k.bob.NativeUserID)).Status)
	// It is a read: the POST is gone.
	post := k.call("POST", "/admin/native-users/resolve", k.adm, gin.H{"ids": []int64{k.bob.NativeUserID}})
	require.Contains(t, []int{404, 405}, post.Status, post.raw)
}

func TestSearchNativeUsersOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	search := func(s *session, q string) *reply {
		return k.call("GET", "/admin/native-users/search?q="+url.QueryEscape(q), s, nil)
	}
	_, err := k.db.Exec(`UPDATE gatex_users SET display_name = '鲍勃' WHERE email = 'bob@example.com'`)
	require.NoError(t, err)
	var stranger int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('stranger@upstream.test', 'x', 'user') RETURNING id`).Scan(&stranger))

	r := search(k.adm, "鲍勃")
	require.Equal(t, 200, r.Status, r.raw)
	var out []map[string]any
	r.into(t, &out)
	require.Len(t, out, 1)
	require.Equal(t, []string{"deleted", "email", "native_user_id", "resolved"}, jsonKeys(out[0]))
	require.Equal(t, []any{float64(k.bob.NativeUserID), "alpha-bob@example.com", false}, []any{out[0]["native_user_id"], out[0]["email"], out[0]["deleted"]})
	res := out[0]["resolved"].(map[string]any)
	require.Equal(t, []string{"member_id", "member_purged", "member_status", "native_user_id", "person", "team"}, jsonKeys(res))
	require.Equal(t, []any{"bob@example.com", "鲍勃"}, []any{res["person"].(map[string]any)["email"], res["person"].(map[string]any)["display_name"]})
	require.Equal(t, "alpha", res["team"].(map[string]any)["code"])

	// An upstream user GateX does not manage has no person behind it.
	r = search(k.adm, "stranger@upstream")
	require.Equal(t, 200, r.Status, r.raw)
	out = nil
	r.into(t, &out)
	require.Len(t, out, 1)
	require.Equal(t, []any{float64(stranger), "stranger@upstream.test", nil}, []any{out[0]["native_user_id"], out[0]["email"], out[0]["resolved"]})

	empty := search(k.adm, "")
	require.Equal(t, 200, empty.Status, empty.raw)
	require.JSONEq(t, `[]`, string(empty.Data))
	long := search(k.adm, strings.Repeat("x", teamsvc.MaxNativeUserQuery+1))
	require.Equal(t, []any{400, "GATEX_INVALID_INPUT"}, []any{long.Status, long.Reason}, long.raw)
	require.Equal(t, 403, search(k.as, "bob").Status, "a team administrator may not")
	require.Equal(t, 403, search(k.bs, "bob").Status)
	require.Equal(t, 401, search(nil, "bob").Status)
}
