//go:build integration

package gatex_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex"
)

// stageHigressKey puts a key into the staging table the way an extraction
// would (the Higress database itself is covered in the higressimport package).
func (g *grantsEnv) stageHigressKey(value, status, email, name string, issues, models []string) int64 {
	g.t.Helper()
	if issues == nil {
		issues = []string{}
	}
	var id int64
	require.NoError(g.t, g.db.QueryRow(`INSERT INTO gatex_higress_import_keys (api_key, status, issues, key_name, email, display_name, models)
VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, value, status, pq.Array(issues), "key of "+name, email, name, pq.Array(models)).Scan(&id))
	return id
}

// TestHigressImportOverHTTP: the settings never show the password, a sync
// carries the ready keys over through the real team, key and grant services
// (one member per email, the keys under it with their values, a grant per
// model that needs one), says what failed and why, and can be repeated.
func TestHigressImportOverHTTP(t *testing.T) {
	g := newGrantsEnvOpts(t, envOpts{opt: gatex.Options{HigressImport: true}})
	const base = "/admin/higress-import"
	r := g.call("PUT", fmt.Sprintf("/team/teams/%d/groups", g.alpha), g.adm, map[string]any{"group_ids": []int64{g.group}})
	require.Equal(t, 200, r.Status, r.raw)

	// Switched on: the team context tells the platform administrator's console
	// to show the menu, and nobody else's.
	r = g.call("GET", "/team/context", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "higress_import"))
	r = g.call("GET", "/team/context", g.as, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, false, r.field(t, "higress_import"))

	// Platform administrators only.
	r = g.call("GET", base, g.as, nil)
	require.Contains(t, []int{401, 403}, r.Status, r.raw)

	// Nothing saved yet: defaults, and neither an extraction nor a sync runs.
	r = g.call("GET", base, g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var view struct {
		Config  map[string]any `json:"config"`
		Summary struct {
			Total    int            `json:"total"`
			ByStatus map[string]int `json:"by_status"`
			ByIssue  map[string]int `json:"by_issue"`
		} `json:"summary"`
	}
	r.into(t, &view)
	require.Equal(t, false, view.Config["configured"])
	require.Equal(t, float64(3306), view.Config["port"])
	require.Contains(t, view.Config["query"], "higress_plugin_key_auth")
	r = g.call("POST", base+"/extract", g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)
	require.Equal(t, "GATEX_HIGRESS_IMPORT_NOT_CONFIGURED", r.Reason)
	r = g.call("POST", base+"/sync", g.adm, nil)
	require.Equal(t, 409, r.Status, r.raw)

	config := map[string]any{"host": "127.0.0.1", "port": 1, "username": "reader", "password": "s3cret-pw", "database": "higress",
		"team_id": g.alpha, "group_id": g.group, "model_map": map[string]string{"Old-X": "secret-x", "retired": ""}}
	bad := map[string]any{"host": "127.0.0.1", "port": 1, "username": "reader", "password": "x", "database": "higress",
		"team_id": g.alpha, "group_id": g.group, "query": "DELETE FROM higress_route_tbl"}
	r = g.call("PUT", base, g.adm, bad)
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_HIGRESS_IMPORT_INVALID", r.Reason)
	r = g.call("PUT", base, g.adm, config)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, "s3cret-pw")
	var saved map[string]any
	r.into(t, &saved)
	require.Equal(t, true, saved["has_password"])
	require.Equal(t, true, saved["configured"])
	require.Equal(t, "139.com", saved["email_domain"])
	r = g.call("GET", base, g.adm, nil)
	require.NotContains(t, r.raw, "s3cret-pw")

	// Nothing listens on that port: the extraction says so, as a source error.
	r = g.call("POST", base+"/extract", g.adm, nil)
	require.Equal(t, 502, r.Status, r.raw)
	require.Equal(t, "GATEX_HIGRESS_IMPORT_SOURCE", r.Reason)
	require.NotContains(t, r.raw, "s3cret-pw")
	r = g.call("POST", base+"/test", g.adm, config)
	require.Equal(t, 502, r.Status, r.raw)

	const (
		k1 = "sk-higress-AAAAAAAAAAAAAAAA0001"
		k2 = "sk-higress-BBBBBBBBBBBBBBBB0002"
		k3 = "sk-higress-CCCCCCCCCCCCCCCC0003"
		k4 = "sk-higress-DDDDDDDDDDDDDDDD0004"
	)
	// k3 is already somebody else's key in GateX.
	r = g.call("POST", fmt.Sprintf("/admin/members/%d/keys", g.bob.MemberID), g.adm, map[string]any{"name": "bob's", "key": k3, "group_id": g.group})
	require.Equal(t, 201, r.Status, r.raw)

	id1 := g.stageHigressKey(k1, "ready", "13800000001@139.com", "张三", nil, []string{"old-x", "pub-model", "retired"})
	id2 := g.stageHigressKey(k2, "ready", "13800000001@139.com", "张三", nil, []string{"secret-y"})
	id3 := g.stageHigressKey(k3, "ready", "13800000003@139.com", "王五", nil, []string{"secret-x"})
	id4 := g.stageHigressKey(k4, "hold", "", "", []string{"no_user"}, []string{"secret-x"})

	r = g.call("GET", base+"/keys?status=hold", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, k4, "a key value never reaches the page")
	require.Contains(t, r.raw, `"key_masked":"sk-h…0004"`)
	require.Contains(t, r.raw, `"total":1`)

	type syncResult struct {
		People         int `json:"people"`
		MembersCreated int `json:"members_created"`
		KeysCreated    int `json:"keys_created"`
		KeysExisting   int `json:"keys_existing"`
		KeysFailed     int `json:"keys_failed"`
		Grants         int `json:"grants"`
		Remaining      int `json:"remaining"`
		Passwords      []struct {
			Email        string `json:"email"`
			DisplayName  string `json:"display_name"`
			TempPassword string `json:"temp_password"`
		} `json:"passwords"`
	}
	sync := func() syncResult {
		t.Helper()
		r := g.call("POST", base+"/sync", g.adm, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var out syncResult
		r.into(t, &out)
		return out
	}
	res := sync()
	require.Equal(t, 2, res.People)
	require.Equal(t, 2, res.MembersCreated)
	require.Equal(t, 2, res.KeysCreated)
	require.Equal(t, 1, res.KeysFailed)
	require.Equal(t, 2, res.Grants, "secret-x (through the model map) and secret-y for 张三")
	require.Zero(t, res.Remaining)
	require.Len(t, res.Passwords, 2)
	require.Equal(t, "13800000001@139.com", res.Passwords[0].Email)
	require.Equal(t, "张三", res.Passwords[0].DisplayName)
	require.GreaterOrEqual(t, len(res.Passwords[0].TempPassword), 8)

	// The two keys are one upstream user's, with their values, in the chosen group.
	var owner1, owner2, group1 int64
	var name1 string
	require.NoError(t, g.db.QueryRow(`SELECT user_id, group_id, name FROM api_keys WHERE key = $1`, k1).Scan(&owner1, &group1, &name1))
	require.NoError(t, g.db.QueryRow(`SELECT user_id FROM api_keys WHERE key = $1`, k2).Scan(&owner2))
	require.Equal(t, owner1, owner2)
	require.Equal(t, g.group, group1)
	require.Equal(t, "key of 张三", name1)
	require.NotEqual(t, g.bob.NativeUserID, owner1)

	// The staging rows say what happened.
	var status, errText, warning string
	var member, key *int64
	row := func(id int64) {
		t.Helper()
		require.NoError(t, g.db.QueryRow(`SELECT status, error, warning, member_id, key_id FROM gatex_higress_import_keys WHERE id = $1`, id).
			Scan(&status, &errText, &warning, &member, &key))
	}
	row(id1)
	require.Equal(t, "done", status)
	require.NotNil(t, member)
	require.NotNil(t, key)
	// pub-model is open to everyone: no grant is made and the row says so; "retired" is left out by the model map.
	require.Equal(t, "no grant made for: pub-model", warning)
	zhang := *member
	row(id2)
	require.Equal(t, "done", status)
	require.Equal(t, zhang, *member)
	require.Empty(t, warning)
	row(id3)
	require.Equal(t, "failed", status)
	require.True(t, strings.Contains(strings.ToLower(errText), "exist"), errText)
	var bobs int64
	require.NoError(t, g.db.QueryRow(`SELECT user_id FROM api_keys WHERE key = $1`, k3).Scan(&bobs))
	require.Equal(t, g.bob.NativeUserID, bobs, "the key stays with its owner")
	row(id4)
	require.Equal(t, "hold", status, "a key on hold is not touched")

	// The member really holds the grants: the gateway's own allowlist says so.
	g.eventually(owner1, "secret-x", true)
	g.eventually(owner1, "secret-y", true)
	r = g.call("GET", fmt.Sprintf("/team/model-grants/%d/members", g.x), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, "13800000001@139.com")

	// Deciding about the key on hold: an owner is required, then it joins 张三.
	path := fmt.Sprintf("%s/keys/%d", base, id4)
	r = g.call("PATCH", path, g.adm, map[string]any{"status": "ready", "key_name": "old system", "display_name": "张三"})
	require.Equal(t, 400, r.Status, r.raw)
	require.Equal(t, "GATEX_HIGRESS_IMPORT_INVALID", r.Reason)
	require.Contains(t, r.raw, `"field":"email"`)
	r = g.call("PATCH", path, g.adm, map[string]any{"status": "ready", "key_name": "old system", "email": "13800000001@139.com",
		"display_name": "张三", "models": []string{"secret-x"}, "decision": "客户确认"})
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, k4)

	res = sync()
	require.Equal(t, 1, res.People)
	require.Zero(t, res.MembersCreated, "张三 exists")
	require.Empty(t, res.Passwords)
	require.Equal(t, 1, res.KeysCreated)
	row(id4)
	require.Equal(t, "done", status)
	require.Equal(t, zhang, *member)
	var owner4 int64
	require.NoError(t, g.db.QueryRow(`SELECT user_id FROM api_keys WHERE key = $1`, k4).Scan(&owner4))
	require.Equal(t, owner1, owner4)

	// A carried-over key is closed; the failed one is retried only when asked.
	r = g.call("PATCH", fmt.Sprintf("%s/keys/%d", base, id1), g.adm, map[string]any{"status": "skip"})
	require.Equal(t, 400, r.Status, r.raw)
	res = sync()
	require.Zero(t, res.People)
	r = g.call("POST", base+"/retry", g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, `"retried":1`)
	res = sync()
	require.Equal(t, 1, res.KeysFailed, "still somebody else's key")
	require.Zero(t, res.MembersCreated, "王五 was created by the first round")
	require.Empty(t, res.Passwords)

	r = g.call("GET", base, g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r.into(t, &view)
	require.Equal(t, 4, view.Summary.Total)
	require.Equal(t, 3, view.Summary.ByStatus["done"])
	require.Equal(t, 1, view.Summary.ByStatus["failed"])
	require.Empty(t, view.Summary.ByIssue)
}

// TestHigressImportOffByDefault: without gatex.higress_import.enabled the
// routes are not mounted and the team context hides the menu, also from the
// platform administrator.
func TestHigressImportOffByDefault(t *testing.T) {
	k := newKeysEnv(t)
	r := k.call("GET", "/team/context", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "platform"))
	require.Equal(t, false, r.field(t, "higress_import"))
	for _, c := range []struct{ method, path string }{
		{"GET", "/admin/higress-import"},
		{"PUT", "/admin/higress-import"},
		{"POST", "/admin/higress-import/extract"},
		{"GET", "/admin/higress-import/keys"},
		{"POST", "/admin/higress-import/sync"},
	} {
		r = k.call(c.method, c.path, k.adm, map[string]any{})
		require.Equal(t, 404, r.Status, "%s %s: %s", c.method, c.path, r.raw)
	}
}
