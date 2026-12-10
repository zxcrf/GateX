//go:build integration

package gatex_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
)

// The wire shape of the model grants: gatex-web/src/api/modelGrants.ts and its
// mock (modelGrantsContract.test.ts) are written against these keys.
var (
	grantableModelKeys = []string{"code", "display_name", "holders", "id", "platform", "status"}
	grantHolderKeys    = []string{"created_at", "display_name", "effective", "email", "granted_by_name", "member_id", "member_status", "team_id", "team_name"}
)

// grantsEnv: the keysEnv teams (root > alpha > sub, root > beta; alpha: alice
// (admin), bob; sub: dave; beta: carol (admin), erin) with three published
// models: one open to everyone and two for granted members only.
type grantsEnv struct {
	*keysEnv
	open, x, y int64
}

func newGrantsEnv(t *testing.T) *grantsEnv { return newGrantsEnvOpts(t, envOpts{}) }

// newGrantsEnvOpts is newGrantsEnv with more options (catalogUpstream and the
// grants poll interval are always set).
func newGrantsEnvOpts(t *testing.T, eo envOpts) *grantsEnv {
	eo.catalogUpstream = true
	eo.opt.Grants = grants.Options{PollInterval: 50 * time.Millisecond}
	k := newKeysEnvOpts(t, eo)

	var acct int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO accounts (name, platform, type, credentials, status, schedulable)
VALUES ('grants-openai','openai','apikey','{"api_key":"sk-g","model_mapping":{"pub-model":"gpt-5","secret-x":"gpt-5","secret-y":"gpt-5"}}','active',true) RETURNING id`).Scan(&acct))
	_, err := k.db.Exec(`INSERT INTO gatex_providers (account_id, kind, vendor, vendor_name) VALUES ($1, 'vendor', 'test', 'test')`, acct)
	require.NoError(t, err)
	g := &grantsEnv{keysEnv: k}
	g.open = g.publish(acct, "pub-model", "all")
	g.x = g.publish(acct, "secret-x", "granted")
	g.y = g.publish(acct, "secret-y", "granted")
	return g
}

func (g *grantsEnv) publish(acct int64, code, access string) int64 {
	g.t.Helper()
	r := g.call("POST", "/admin/catalog/models", g.adm, map[string]any{"code": code, "platform": "openai", "display_name": code,
		"billing_mode": "per_request", "prices": map[string]any{"per_request_price": 0.01},
		"sources": []map[string]any{{"account_id": acct, "upstream_model": "gpt-5"}}})
	require.Equal(g.t, 201, r.Status, r.raw)
	var d map[string]any
	r.into(g.t, &d)
	id := int64(d["id"].(float64))
	if access != "all" {
		r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", id), g.adm, map[string]any{"row_version": d["row_version"], "access": access})
		require.Equal(g.t, 200, r.Status, r.raw)
		r.into(g.t, &d)
	}
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/publish", id), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(g.t, 200, r.Status, r.raw)
	return id
}

func (g *grantsEnv) allowed(native int64) []string {
	g.t.Helper()
	codes, ok := g.module.Grants.Allowlist(native)
	require.True(g.t, ok, "the snapshot is loaded")
	return codes
}

// eventually waits for the snapshot to (not) list code for the user. Every
// read of the snapshot after a change goes through it: a change reloads the
// snapshot on the request path only when no reload is running, and otherwise
// leaves it to the loop, which reloads again as soon as the running one ends
// (grants.Service.Changed). So the snapshot catches up a moment after the
// answer, not always before it.
func (g *grantsEnv) eventually(native int64, code string, want bool) {
	g.t.Helper()
	require.Eventually(g.t, func() bool {
		codes, _ := g.module.Grants.Allowlist(native)
		return slices.Contains(codes, code) == want
	}, 5*time.Second, 20*time.Millisecond, "user %d %s: want %v", native, code, want)
}

func (g *grantsEnv) grant(s *session, model int64, members ...int64) *reply {
	g.t.Helper()
	return g.call("POST", fmt.Sprintf("/team/model-grants/%d/members", model), s, map[string]any{"member_ids": members})
}

func (g *grantsEnv) revoke(s *session, model, member int64) *reply {
	g.t.Helper()
	return g.call("DELETE", fmt.Sprintf("/team/model-grants/%d/members/%d", model, member), s, nil)
}

type grantItems struct {
	Items []map[string]any `json:"items"`
}

func (g *grantsEnv) grantable(s *session) map[string]map[string]any {
	g.t.Helper()
	r := g.call("GET", "/team/model-grants", s, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var p grantItems
	r.into(g.t, &p)
	out := map[string]map[string]any{}
	for _, it := range p.Items {
		require.Equal(g.t, grantableModelKeys, jsonKeys(it))
		out[it["code"].(string)] = it
	}
	return out
}

func (g *grantsEnv) holders(s *session, model int64) map[int64]map[string]any {
	g.t.Helper()
	r := g.call("GET", fmt.Sprintf("/team/model-grants/%d/members", model), s, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var p grantItems
	r.into(g.t, &p)
	out := map[int64]map[string]any{}
	for _, it := range p.Items {
		require.Equal(g.t, grantHolderKeys, jsonKeys(it))
		out[int64(it["member_id"].(float64))] = it
	}
	return out
}

func memberIDs(m map[int64]map[string]any) []int64 {
	out := []int64{}
	for id := range m {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func TestModelGrantsScopeAndPassingOn(t *testing.T) {
	g := newGrantsEnv(t)
	gid, _, known := g.module.Grants.PublicGroup()
	require.True(t, known)
	var want int64
	require.NoError(t, g.db.QueryRow(`SELECT group_id FROM gatex_public_gateway WHERE id = 1`).Scan(&want))
	require.Equal(t, want, gid, "the public group id is read from gatex_public_gateway")

	// Open models for every effective member, granted ones for nobody yet.
	require.Equal(t, []string{"pub-model"}, g.allowed(g.bob.NativeUserID))
	require.Equal(t, []string{"pub-model"}, g.allowed(g.alice.NativeUserID))

	// Team admins and the platform admin only.
	require.Equal(t, 403, g.call("GET", "/team/model-grants", g.bs, nil).Status)
	require.Equal(t, 403, g.grant(g.bs, g.x, g.dave.MemberID).Status)

	// The platform admin sees every granted model; an open one is refused.
	require.Equal(t, []string{"secret-x", "secret-y"}, jsonKeys(toAny(g.grantable(g.adm))))
	r := g.grant(g.adm, g.open, g.bob.MemberID)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_GRANT_MODEL_OPEN", r.Reason)
	require.Equal(t, 404, g.grant(g.adm, 999999, g.bob.MemberID).Status)
	for _, bad := range [][]int64{{}, {g.bob.MemberID, g.bob.MemberID}, {0}} {
		r = g.grant(g.adm, g.x, bad...)
		require.Equal(t, 400, r.Status, "%v %s", bad, r.raw)
	}

	// 转授: a team admin passes on only what they hold.
	require.Empty(t, g.grantable(g.as))
	r = g.grant(g.as, g.x, g.bob.MemberID)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_GRANT_MODEL_NOT_FOUND", r.Reason, "a model not held answers like one that does not exist")
	require.Equal(t, 404, g.call("GET", fmt.Sprintf("/team/model-grants/%d/members", g.x), g.as, nil).Status)
	require.Equal(t, 404, g.grant(g.as, g.open, g.bob.MemberID).Status, "an open model: no hint either")
	require.Equal(t, 404, g.grant(g.as, 999999, g.bob.MemberID).Status)

	r = g.grant(g.adm, g.x, g.alice.MemberID)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"added":1}`, string(r.Data))
	g.eventually(g.alice.NativeUserID, "secret-x", true) // applies without a restart
	require.NotContains(t, g.allowed(g.bob.NativeUserID), "secret-x")

	ms := g.grantable(g.as)
	require.Equal(t, []string{"secret-x"}, jsonKeys(toAny(ms)), "only the held model")
	require.Equal(t, float64(1), ms["secret-x"]["holders"])

	// Its own team and the descendants; never another team, never itself.
	r = g.grant(g.as, g.x, g.bob.MemberID, g.dave.MemberID)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"added":2}`, string(r.Data))
	r = g.grant(g.as, g.x, g.bob.MemberID)
	require.JSONEq(t, `{"added":0}`, string(r.Data), "granting again is a no-op")
	r = g.grant(g.as, g.x, g.erin.MemberID)
	require.Equal(t, 404, r.Status, r.raw)
	require.Equal(t, "GATEX_GRANT_MEMBER_NOT_FOUND", r.Reason)
	r = g.grant(g.as, g.x, g.alice.MemberID)
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "GATEX_SELF_TARGET", r.Reason)
	r = g.grant(g.as, g.y, g.bob.MemberID)
	require.Equal(t, "GATEX_GRANT_MODEL_NOT_FOUND", r.Reason)
	for _, u := range []created{g.bob, g.dave} {
		g.eventually(u.NativeUserID, "secret-x", true)
		require.Equal(t, []string{"pub-model", "secret-x"}, g.allowed(u.NativeUserID))
	}
	require.Equal(t, []string{"pub-model"}, g.allowed(g.erin.NativeUserID))

	// The holders in scope, with who granted them.
	hs := g.holders(g.as, g.x)
	require.Equal(t, []int64{g.alice.MemberID, g.bob.MemberID, g.dave.MemberID}, memberIDs(hs))
	require.Equal(t, "alice@example.com", hs[g.bob.MemberID]["granted_by_name"])
	require.Equal(t, grants.UpperAdmin, hs[g.alice.MemberID]["granted_by_name"], "a granter outside the viewer's scope is not named")
	require.Equal(t, true, hs[g.bob.MemberID]["effective"])
	require.Equal(t, g.sub, int64(hs[g.dave.MemberID]["team_id"].(float64)))
	require.Len(t, g.holders(g.adm, g.x), 3)

	// Another team admin holding the model sees only their own scope.
	require.Equal(t, 200, g.grant(g.adm, g.x, g.carol.MemberID).Status)
	require.Equal(t, 200, g.grant(g.cs, g.x, g.erin.MemberID).Status)
	require.Equal(t, []int64{g.carol.MemberID, g.erin.MemberID}, memberIDs(g.holders(g.cs, g.x)))
	r = g.revoke(g.cs, g.x, g.bob.MemberID)
	require.Equal(t, 404, r.Status, "revoking follows the same scope")
	require.Contains(t, g.allowed(g.bob.NativeUserID), "secret-x")

	// Revoke: applies without a restart, idempotent.
	r = g.revoke(g.as, g.x, g.dave.MemberID)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"removed":true}`, string(r.Data))
	g.eventually(g.dave.NativeUserID, "secret-x", false)
	require.Equal(t, []string{"pub-model"}, g.allowed(g.dave.NativeUserID))
	r = g.revoke(g.as, g.x, g.dave.MemberID)
	require.JSONEq(t, `{"removed":false}`, string(r.Data))

	// No cascade: alice loses hers, bob keeps the one she made; she can no
	// longer pass it on or take it back.
	require.Equal(t, 200, g.revoke(g.adm, g.x, g.alice.MemberID).Status)
	g.eventually(g.alice.NativeUserID, "secret-x", false)
	require.Contains(t, g.allowed(g.bob.NativeUserID), "secret-x")
	require.Empty(t, g.grantable(g.as))
	require.Equal(t, "GATEX_GRANT_MODEL_NOT_FOUND", g.revoke(g.as, g.x, g.bob.MemberID).Reason)
	require.Equal(t, "GATEX_GRANT_MODEL_NOT_FOUND", g.grant(g.as, g.x, g.dave.MemberID).Reason)
}

func toAny(m map[string]map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

func TestModelGrantsFollowTheTeamAndTheCatalog(t *testing.T) {
	g := newGrantsEnv(t)
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID, g.dave.MemberID, g.erin.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "secret-x", true)

	// A disabled team (or ancestor) gets nothing, open models included; the
	// grant is kept and shown as not in effect.
	r := g.call("PATCH", fmt.Sprintf("/team/teams/%d", g.alpha), g.adm, map[string]string{"status": "disabled"})
	require.Less(t, r.Status, 300, r.raw)
	g.eventually(g.dave.NativeUserID, "pub-model", false)
	require.Empty(t, g.allowed(g.bob.NativeUserID))
	require.Equal(t, false, g.holders(g.adm, g.x)[g.dave.MemberID]["effective"])
	r = g.call("PATCH", fmt.Sprintf("/team/teams/%d", g.alpha), g.adm, map[string]string{"status": "active"})
	require.Less(t, r.Status, 300, r.raw)
	g.eventually(g.dave.NativeUserID, "secret-x", true)

	// A disabled member likewise.
	r = g.call("PATCH", fmt.Sprintf("/team/members/%d", g.erin.MemberID), g.adm, map[string]string{"status": "disabled"})
	require.Less(t, r.Status, 300, r.raw)
	g.eventually(g.erin.NativeUserID, "secret-x", false)

	// Removing a member deletes their grants.
	r = g.call("DELETE", fmt.Sprintf("/team/members/%d", g.bob.MemberID), g.adm, nil)
	require.Less(t, r.Status, 300, r.raw)
	var n int
	require.NoError(t, g.db.QueryRow(`SELECT count(*) FROM gatex_model_grants WHERE member_id = $1`, g.bob.MemberID).Scan(&n))
	require.Zero(t, n)
	g.eventually(g.bob.NativeUserID, "secret-x", false)
	require.NotContains(t, memberIDs(g.holders(g.adm, g.x)), g.bob.MemberID)
	r = g.grant(g.adm, g.x, g.bob.MemberID)
	require.Equal(t, 404, r.Status, "a removed member cannot be granted")

	// The catalog: opening a model gives it to everyone; making it granted
	// again restores the grants; delisting takes it from its holders.
	d := g.catalogModel(g.x)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", g.x), g.adm, map[string]any{"row_version": d["row_version"], "access": "all"})
	require.Equal(t, 200, r.Status, r.raw)
	g.eventually(g.carol.NativeUserID, "secret-x", true) // the catalog change reloads the snapshot
	d = g.catalogModel(g.x)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/access", g.x), g.adm, map[string]any{"row_version": d["row_version"], "access": "granted"})
	require.Equal(t, 200, r.Status, r.raw)
	g.eventually(g.carol.NativeUserID, "secret-x", false)
	require.Contains(t, g.allowed(g.dave.NativeUserID), "secret-x")
	d = g.catalogModel(g.x)
	r = g.call("POST", fmt.Sprintf("/admin/catalog/models/%d/delist", g.x), g.adm, map[string]any{"row_version": d["row_version"]})
	require.Equal(t, 200, r.Status, r.raw)
	g.eventually(g.dave.NativeUserID, "secret-x", false)
	ms := g.grantable(g.adm)
	require.Equal(t, "delisted", ms["secret-x"]["status"], "still listed for its grants")
}

func (g *grantsEnv) catalogModel(id int64) map[string]any {
	g.t.Helper()
	r := g.call("GET", fmt.Sprintf("/admin/catalog/models/%d", id), g.adm, nil)
	require.Equal(g.t, 200, r.Status, r.raw)
	var d map[string]any
	r.into(g.t, &d)
	return d
}

// Another instance reloads on the shared counter or the team fingerprint; a
// change neither sees (an upstream user disabled behind GateX's back) is
// picked up by the unconditional refresh.
func TestModelGrantsReachOtherInstances(t *testing.T) {
	g := newGrantsEnv(t)
	ctx := context.Background()
	start := func(o grants.Options) *grants.Service {
		s := grants.New(g.svcDB, g.rdb, o)
		s.Start(ctx)
		t.Cleanup(func() { s.Stop(ctx) })
		return s
	}
	other := start(grants.Options{PollInterval: 30 * time.Millisecond, RefreshInterval: time.Hour})
	refresher := start(grants.Options{PollInterval: 30 * time.Millisecond, RefreshInterval: 300 * time.Millisecond})
	has := func(s *grants.Service, native int64, code string) bool {
		codes, _ := s.Allowlist(native)
		return slices.Contains(codes, code)
	}

	require.Equal(t, 200, g.grant(g.adm, g.y, g.erin.MemberID).Status)
	require.Eventually(t, func() bool { return has(other, g.erin.NativeUserID, "secret-y") }, 3*time.Second, 20*time.Millisecond)
	require.Equal(t, 200, g.revoke(g.adm, g.y, g.erin.MemberID).Status)
	require.Eventually(t, func() bool { return !has(other, g.erin.NativeUserID, "secret-y") }, 3*time.Second, 20*time.Millisecond)

	_, err := g.db.Exec(`UPDATE gatex_gateway_users SET status = 'disabled' WHERE id = $1`, g.erin.NativeUserID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return !has(refresher, g.erin.NativeUserID, "pub-model") }, 3*time.Second, 20*time.Millisecond)
	// The change log has a trigger on the upstream users' status: the instance
	// that only polls sees it too, without waiting for a refresh.
	require.Eventually(t, func() bool { return !has(other, g.erin.NativeUserID, "pub-model") }, 3*time.Second, 20*time.Millisecond)
}
