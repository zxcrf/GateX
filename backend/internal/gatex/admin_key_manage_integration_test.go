//go:build integration

package gatex_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// gatewayProbe is the gateway's own API key authentication (the middleware in
// front of every /v1 route) on an engine that trusts only 127.0.0.1 as a
// proxy (server.trusted_proxies = the front nginx) and does not take the
// client address from raw forwarding headers
// (security.trust_forwarded_ip_for_api_key_acl = false), as the k8s template
// deploys it.
type gatewayProbe struct {
	t  *testing.T
	gw *gin.Engine
}

func newGatewayProbe(t *testing.T, keys *service.APIKeyService) *gatewayProbe {
	t.Helper()
	gw := gin.New()
	require.NoError(t, gw.SetTrustedProxies([]string{"127.0.0.1"}))
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Security.TrustForwardedIPForAPIKeyACL = false
	gw.GET("/v1/ping", gin.HandlerFunc(servermiddleware.NewAPIKeyAuthMiddleware(keys, nil, cfg)), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	return &gatewayProbe{t: t, gw: gw}
}

type gatewayAnswer struct {
	Status int
	Code   string
}

// call sends one request with key from the peer address remote; xff, when not
// empty, is sent as X-Forwarded-For.
func (p *gatewayProbe) call(key, remote, xff string) gatewayAnswer {
	p.t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/ping", nil)
	req.RemoteAddr = remote + ":40000"
	req.Header.Set("Authorization", "Bearer "+key)
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	p.gw.ServeHTTP(w, req)
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return gatewayAnswer{Status: w.Code, Code: body.Code}
}

// grantGroup lets both test teams bind k.group (upstream's group rule).
func (k *keysEnv) grantGroup() {
	k.t.Helper()
	for _, team := range []int64{k.alpha, k.beta} {
		r := k.call("PUT", fmt.Sprintf("/team/teams/%d/groups", team), k.adm, map[string]any{"group_ids": []int64{k.group}})
		require.Equal(k.t, 200, r.Status, r.raw)
	}
}

// TestAdminKeyIPWhitelistAtTheGateway: the platform administrator creates a
// key for a member with an IP whitelist and a generated value; the gateway
// lets in a caller inside the whitelist and refuses one outside it with 403
// ACCESS_DENIED, also when that caller forges X-Forwarded-For. Changing the
// whitelist takes effect on the very next request although the gateway's auth
// cache still holds the key.
func TestAdminKeyIPWhitelistAtTheGateway(t *testing.T) {
	k := newKeysEnvOpts(t, envOpts{keyAuthCache: true})
	k.grantGroup()
	keys, ok := k.deps.KeyImporter.(*service.APIKeyService)
	require.True(t, ok)
	gw := newGatewayProbe(t, keys)

	expires := time.Now().Add(72 * time.Hour).UTC().Truncate(time.Second)
	r := k.call("POST", fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID), k.adm, map[string]any{
		"name": "bob prod", "group_id": k.group, "ip_whitelist": []string{"10.1.2.0/24"},
		"ip_blacklist": []string{"10.1.2.66"}, "expires_at": expires.Format(time.RFC3339),
		"rate_limit_1d": 3.5, "quota": 9})
	require.Equal(t, 201, r.Status, r.raw)
	id := r.id(t, "id")
	value, _ := r.field(t, "key").(string)
	require.True(t, strings.HasPrefix(value, "sk-"), "the generated value is answered once: %s", r.raw)
	require.Equal(t, []any{"10.1.2.0/24"}, r.field(t, "ip_whitelist"))
	require.Equal(t, []any{"10.1.2.66"}, r.field(t, "ip_blacklist"))
	require.Equal(t, 3.5, r.field(t, "rate_limit_1d"))

	var owner int64
	var stored string
	var storedExpiry time.Time
	require.NoError(t, k.db.QueryRow(`SELECT user_id, key, expires_at FROM api_keys WHERE id = $1`, id).Scan(&owner, &stored, &storedExpiry))
	require.Equal(t, k.bob.NativeUserID, owner)
	require.Equal(t, value, stored)
	require.WithinDuration(t, expires, storedExpiry, time.Second)

	// Inside the whitelist, through the trusted front proxy or directly.
	require.Equal(t, gatewayAnswer{200, ""}, gw.call(value, "10.1.2.5", ""))
	require.Equal(t, gatewayAnswer{200, ""}, gw.call(value, "127.0.0.1", "10.1.2.5"))
	// Outside it, the blacklisted address inside it, and a forged header from outside.
	require.Equal(t, gatewayAnswer{403, "ACCESS_DENIED"}, gw.call(value, "10.1.3.5", ""))
	require.Equal(t, gatewayAnswer{403, "ACCESS_DENIED"}, gw.call(value, "10.1.2.66", ""))
	require.Equal(t, gatewayAnswer{403, "ACCESS_DENIED"}, gw.call(value, "10.1.3.5", "10.1.2.5"))
	require.Equal(t, gatewayAnswer{403, "ACCESS_DENIED"}, gw.call(value, "127.0.0.1", "10.1.3.5"))

	// The gateway serves this key from its auth cache: a change written behind
	// the key service's back is not seen.
	time.Sleep(50 * time.Millisecond) // the cache admits entries asynchronously
	_, err := k.db.Exec(`UPDATE api_keys SET ip_whitelist = '["192.0.2.0/24"]' WHERE id = $1`, id)
	require.NoError(t, err)
	require.Equal(t, gatewayAnswer{200, ""}, gw.call(value, "10.1.2.5", ""), "the auth cache holds the key")

	// The administrator's change is seen at once.
	r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", id), k.adm, map[string]any{"ip_whitelist": []string{"10.1.3.0/24"}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, []any{"10.1.3.0/24"}, r.field(t, "ip_whitelist"))
	require.Equal(t, []any{"10.1.2.66"}, r.field(t, "ip_blacklist"), "a field not sent is left as it is")
	require.Nil(t, r.field(t, "key"), "the value is never answered again")
	require.Equal(t, gatewayAnswer{403, "ACCESS_DENIED"}, gw.call(value, "10.1.2.5", ""))
	require.Equal(t, gatewayAnswer{200, ""}, gw.call(value, "10.1.3.5", ""))

	// Clearing the whitelist opens the key to every address again.
	r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", id), k.adm, map[string]any{"ip_whitelist": []string{}, "ip_blacklist": []string{}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, gatewayAnswer{200, ""}, gw.call(value, "10.1.2.66", ""))

	// Deleting the key stops it at once.
	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", id), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, 401, gw.call(value, "10.1.2.5", "").Status)
}

// TestAdminKeyUpdateFields: PATCH /admin/keys/:id changes only what it is
// sent, with upstream's validation, and never answers the value.
func TestAdminKeyUpdateFields(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	k.grantGroup()
	path := fmt.Sprintf("/admin/keys/%d", k.bobKey)

	at := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	r := k.call("PATCH", path, k.adm, map[string]any{"name": "  renamed  ", "quota": 70, "rate_limit_5h": 1.5,
		"rate_limit_7d": 0, "expires_at": at.Format(time.RFC3339), "ip_blacklist": []string{"192.0.2.7", "2001:db8::/32"}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, "renamed", r.field(t, "name"))
	require.Equal(t, 70.0, r.field(t, "quota"))
	require.Equal(t, 1.5, r.field(t, "rate_limit_5h"))
	require.Equal(t, []any{"10.0.0.0/8"}, r.field(t, "ip_whitelist"), "not sent: unchanged")
	require.Equal(t, []any{"192.0.2.7", "2001:db8::/32"}, r.field(t, "ip_blacklist"))
	require.Equal(t, "active", r.field(t, "status"))
	require.Equal(t, float64(k.bob.MemberID), r.field(t, "member_id"))

	var name string
	var quota, used, rl5h float64
	var exp *time.Time
	require.NoError(t, k.db.QueryRow(`SELECT name, quota, quota_used, rate_limit_5h, expires_at FROM api_keys WHERE id = $1`, k.bobKey).
		Scan(&name, &quota, &used, &rl5h, &exp))
	require.Equal(t, "renamed", name)
	require.Equal(t, 70.0, quota)
	require.Equal(t, 12.5, used, "usage is not written back from a snapshot")
	require.Equal(t, 1.5, rl5h)
	require.NotNil(t, exp)
	require.WithinDuration(t, at, *exp, time.Second)

	// "" removes the expiry.
	r = k.call("PATCH", path, k.adm, map[string]any{"expires_at": ""})
	require.Equal(t, 200, r.Status, r.raw)
	require.Nil(t, r.field(t, "expires_at"))

	// Refusals: nothing to change, a bad IP pattern, a negative limit, a bad time, an unknown group.
	for _, tc := range []struct {
		body   map[string]any
		status int
		reason string
	}{
		{map[string]any{}, 400, "GATEX_INVALID_INPUT"},
		{map[string]any{"ip_whitelist": []string{"10.0.0.0/33"}}, 400, "INVALID_IP_PATTERN"},
		{map[string]any{"ip_blacklist": []string{"not-an-ip"}}, 400, "INVALID_IP_PATTERN"},
		{map[string]any{"quota": -1}, 400, ""},
		{map[string]any{"expires_at": "tomorrow"}, 400, ""},
		{map[string]any{"name": "   "}, 400, "GATEX_INVALID_INPUT"},
		{map[string]any{"group_id": 999999}, 404, ""},
	} {
		r = k.call("PATCH", path, k.adm, tc.body)
		require.Equal(t, tc.status, r.Status, "%v: %s", tc.body, r.raw)
		if tc.reason != "" {
			require.Equal(t, tc.reason, r.Reason, "%v", tc.body)
		}
	}
	var wl string
	require.NoError(t, k.db.QueryRow(`SELECT ip_whitelist::text FROM api_keys WHERE id = $1`, k.bobKey).Scan(&wl))
	require.JSONEq(t, `["10.0.0.0/8"]`, wl, "a refused change writes nothing")

	// A group the member's team was not granted is refused by upstream's rule.
	var other int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO groups (name, is_exclusive) VALUES ('g-other', true) RETURNING id`).Scan(&other))
	r = k.call("PATCH", path, k.adm, map[string]any{"group_id": other})
	require.Equal(t, 403, r.Status, r.raw)
	require.Equal(t, "GROUP_NOT_ALLOWED", r.Reason)
}

// TestAdminKeyWritesArePlatformOnly: team admins (with the key in their scope
// or not), members and anonymous callers cannot create, change or delete
// members' keys through the admin endpoints; a key that is not a member row's,
// or does not exist, is 404.
func TestAdminKeyWritesArePlatformOnly(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	k.grantGroup()
	create := map[string]any{"name": "x", "group_id": k.group}
	patch := map[string]any{"ip_whitelist": []string{"192.0.2.0/24"}}
	for _, s := range []*session{k.as, k.bs, k.cs, nil} {
		r := k.call("POST", fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID), s, create)
		require.Contains(t, []int{401, 403, 404}, r.Status, r.raw)
		r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", k.bobKey), s, patch)
		require.Contains(t, []int{401, 403, 404}, r.Status, r.raw)
		r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", k.bobKey), s, nil)
		require.Contains(t, []int{401, 403, 404}, r.Status, r.raw)
	}
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id = $1 AND deleted_at IS NULL`, k.bob.NativeUserID).Scan(&n))
	require.Equal(t, 2, n, "nothing was created or deleted")
	var wl string
	require.NoError(t, k.db.QueryRow(`SELECT ip_whitelist::text FROM api_keys WHERE id = $1`, k.bobKey).Scan(&wl))
	require.JSONEq(t, `["10.0.0.0/8"]`, wl, "nothing was changed")

	// Unknown keys, and a key of an upstream row that is no member row.
	r := k.call("PATCH", "/admin/keys/999999", k.adm, patch)
	require.Equal(t, 404, r.Status, r.raw)
	r = k.call("DELETE", "/admin/keys/999999", k.adm, nil)
	require.Equal(t, 404, r.Status, r.raw)
	var outsider int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO users (email, password_hash, role) VALUES ('outsider@example.com', 'x', 'user') RETURNING id`).Scan(&outsider))
	stray := k.key(outsider, "not a member's", "active", nil)
	r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", stray), k.adm, patch)
	require.Equal(t, 404, r.Status, r.raw)
	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", stray), k.adm, nil)
	require.Equal(t, 404, r.Status, r.raw)
}

// TestAdminKeyDelete: the platform administrator deletes a member's key, also
// one an administrator locked off (the lock holds the owner only); the member
// can no longer see it, and a repeat is 404.
func TestAdminKeyDelete(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	// Alice (team admin) switches Bob's key off: an administrative lock.
	r := k.call("PATCH", fmt.Sprintf("/team/keys/%d", k.bobKey), k.as, map[string]any{"status": "inactive"})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, true, r.field(t, "admin_locked"))

	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", k.bobKey), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, float64(k.bobKey), r.field(t, "id"))
	var deleted bool
	require.NoError(t, k.db.QueryRow(`SELECT deleted_at IS NOT NULL FROM api_keys WHERE id = $1`, k.bobKey).Scan(&deleted))
	require.True(t, deleted)

	r = k.call("GET", fmt.Sprintf("/team/members/%d/keys", k.bob.MemberID), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.NotContains(t, r.raw, fmt.Sprintf(`"id":%d,`, k.bobKey))

	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", k.bobKey), k.adm, nil)
	require.Equal(t, 404, r.Status, r.raw)
}

// TestPreflightWarnsForwardedIPWithWhitelist: GET /admin/preflight warns when
// the gateway takes client addresses from raw forwarding headers while keys
// carry an IP whitelist, and only then.
func TestPreflightWarnsForwardedIPWithWhitelist(t *testing.T) {
	k := newKeysEnv(t)
	warning := func() (float64, bool) {
		t.Helper()
		r := k.call("GET", "/admin/preflight", k.adm, nil)
		require.Equal(t, 200, r.Status, r.raw)
		var ws []map[string]any
		require.NoError(t, json.Unmarshal(r.Data, &ws))
		for _, w := range ws {
			if w["code"] == "forwarded_ip_trusted_with_ip_whitelist" {
				require.Equal(t, "teamsvc", w["source"])
				require.Contains(t, w["message"], "SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL=false")
				n, _ := w["count"].(float64)
				return n, true
			}
		}
		return 0, false
	}
	// The env's keys carry a whitelist (10.0.0.0/8); the headers are not trusted.
	_, found := warning()
	require.False(t, found)

	k.deps.Config.Security.TrustForwardedIPForAPIKeyACL = true
	n, found := warning()
	require.True(t, found)
	require.Equal(t, 4.0, n, "the four live keys of the env carry a whitelist")

	// Deleted keys and keys without a whitelist do not count; without any, no warning.
	_, err := k.db.Exec(`UPDATE api_keys SET ip_whitelist = '[]' WHERE id = ANY($1::bigint[])`, "{"+fmt.Sprint(k.bobKey)+","+fmt.Sprint(k.bobOff)+"}")
	require.NoError(t, err)
	_, err = k.db.Exec(`UPDATE api_keys SET deleted_at = NOW() WHERE id = $1`, k.daveKey)
	require.NoError(t, err)
	n, found = warning()
	require.True(t, found)
	require.Equal(t, 1.0, n)
	_, err = k.db.Exec(`UPDATE api_keys SET ip_whitelist = NULL WHERE id = $1`, k.erinKey)
	require.NoError(t, err)
	_, found = warning()
	require.False(t, found)
}

// TestAdminKeyCreateValidation: the create endpoint keeps its import semantics
// for a given value and checks the new optional fields.
func TestAdminKeyCreateValidation(t *testing.T) {
	k := newKeysEnv(t)
	defer k.noRawKeys()
	k.grantGroup()
	path := fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID)
	for _, body := range []map[string]any{
		{"name": "x", "group_id": k.group, "ip_whitelist": []string{"10.0.0.300"}},
		{"name": "x", "group_id": k.group, "expires_at": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)},
		{"name": "x", "group_id": k.group, "rate_limit_5h": -1},
		{"name": "x"},
	} {
		r := k.call("POST", path, k.adm, body)
		require.Equal(t, 400, r.Status, "%v: %s", body, r.raw)
	}
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id = $1`, k.bob.NativeUserID).Scan(&n))
	require.Equal(t, 2, n, "a refused create leaves no key behind")

	// Two generated keys are two different values.
	r1 := k.call("POST", path, k.adm, map[string]any{"name": "a", "group_id": k.group})
	r2 := k.call("POST", path, k.adm, map[string]any{"name": "b", "group_id": k.group})
	require.Equal(t, 201, r1.Status, r1.raw)
	require.Equal(t, 201, r2.Status, r2.raw)
	v1, _ := r1.field(t, "key").(string)
	v2, _ := r2.field(t, "key").(string)
	require.NotEmpty(t, v1)
	require.NotEqual(t, v1, v2)
}

// TestAdminKeyAuditLines: every administrator write leaves an audit line with
// its action, the member and key, the fields changed and the IP lists before
// and after; no line carries a key value, generated or carried over.
func TestAdminKeyAuditLines(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(prev)

	k := newKeysEnv(t)
	k.grantGroup()
	path := fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID)
	r := k.call("POST", path, k.adm, map[string]any{"name": "generated", "group_id": k.group, "ip_whitelist": []string{"10.1.2.0/24"}})
	require.Equal(t, 201, r.Status, r.raw)
	generated, _ := r.field(t, "key").(string)
	require.NotEmpty(t, generated)
	id := r.id(t, "id")

	carried := "sk-audit-carried-" + fmt.Sprint(time.Now().UnixNano())
	r = k.call("POST", path, k.adm, map[string]any{"name": "carried", "key": carried, "group_id": k.group})
	require.Equal(t, 201, r.Status, r.raw)

	r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", id), k.adm, map[string]any{"name": "renamed", "ip_whitelist": []string{"10.9.0.0/16"}})
	require.Equal(t, 200, r.Status, r.raw)
	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", id), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)

	lines := map[string][]string{}
	for _, l := range strings.Split(buf.String(), "\n") {
		for _, action := range []string{"gatex.key.create", "gatex.key.update", "gatex.key.delete"} {
			if strings.Contains(l, "action="+action+" ") {
				lines[action] = append(lines[action], l)
			}
		}
	}
	require.Len(t, lines["gatex.key.create"], 2, buf.String())
	require.Contains(t, lines["gatex.key.create"][0], "generated=true")
	require.Contains(t, lines["gatex.key.create"][0], "ip_whitelist=[10.1.2.0/24]")
	require.Contains(t, lines["gatex.key.create"][1], "generated=false")
	require.Len(t, lines["gatex.key.update"], 1, buf.String())
	update := lines["gatex.key.update"][0]
	for _, want := range []string{fmt.Sprintf("key_id=%d", id), fmt.Sprintf("member_id=%d", k.bob.MemberID),
		"fields=\"[name ip_whitelist]\"", "ip_whitelist_before=[10.1.2.0/24]", "ip_whitelist_after=[10.9.0.0/16]"} {
		require.Contains(t, update, want)
	}
	require.Len(t, lines["gatex.key.delete"], 1, buf.String())
	require.Contains(t, lines["gatex.key.delete"][0], "ip_whitelist_before=[10.9.0.0/16]")

	out := buf.String()
	require.NotContains(t, out, generated, "a generated key value reached the log")
	require.NotContains(t, out, carried, "a carried-over key value reached the log")
}
