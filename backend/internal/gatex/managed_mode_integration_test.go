//go:build integration

package gatex_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/managementmcp"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// 平台托管模式 (#59) end to end: the switch on the 系统设置 page, upstream's
// real user routes (RegisterUserRoutes with its GATEX-HOOK line, the real key
// handler over upstream's key service with its three hook lines) and the
// management MCP's dispatch into them.

// upstream is upstream's user routes over the env's services.
type upstream struct {
	t *testing.T
	r *gin.Engine
}

func (k *keysEnv) upstreamUserRoutes() *upstream {
	k.t.Helper()
	keys, ok := k.deps.KeyImporter.(*service.APIKeyService)
	require.True(k.t, ok)
	jwtAuth := servermiddleware.NewJWTAuthMiddleware(k.auth, service.NewUserService(k.users, nil, nil, nil), nil, nil)
	audit := servermiddleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	h := &handler.Handlers{APIKey: handler.NewAPIKeyHandler(keys)}
	r := gin.New()
	routes.RegisterUserRoutes(r.Group("/api/v1"), h, jwtAuth, audit, nil, nil)
	return &upstream{t: k.t, r: r}
}

func (u *upstream) do(method, path string, s *session, body any) *reply {
	u.t.Helper()
	var buf []byte
	if body != nil {
		var err error
		buf, err = json.Marshal(body)
		require.NoError(u.t, err)
	}
	req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewReader(buf))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.jwt)
	w := httptest.NewRecorder()
	u.r.ServeHTTP(w, req)
	out := &reply{Status: w.Code, Header: w.Header(), raw: w.Body.String()}
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return out
}

// setManaged turns the switch on or off through PATCH /admin/settings.
func (k *keysEnv) setManaged(on bool) {
	k.t.Helper()
	r := k.call("PATCH", "/admin/settings", k.adm, map[string]any{"gatex_managed_mode": on})
	require.Equal(k.t, 200, r.Status, r.raw)
	var v struct {
		Values map[string]bool `json:"values"`
	}
	r.into(k.t, &v)
	require.Equal(k.t, on, v.Values["gatex_managed_mode"], r.raw)
}

func (k *keysEnv) managedInContext(s *session) bool {
	k.t.Helper()
	r := k.call("GET", "/team/context", s, nil)
	require.Equal(k.t, 200, r.Status, r.raw)
	on, ok := r.field(k.t, "managed_mode").(bool)
	require.True(k.t, ok, r.raw)
	return on
}

func requireManaged(t *testing.T, r *reply, what string) {
	t.Helper()
	require.Equal(t, 403, r.Status, "%s: %s", what, r.raw)
	require.Equal(t, "GATEX_MANAGED_MODE", r.Reason, "%s: %s", what, r.raw)
}

// keyState is what a refused write must leave as it was.
func (k *keysEnv) keyState(id int64) string {
	k.t.Helper()
	var s string
	require.NoError(k.t, k.db.QueryRow(`SELECT concat_ws('|', name, status, ip_whitelist::text, deleted_at IS NULL) FROM api_keys WHERE id = $1`, id).Scan(&s))
	return s
}

// TestManagedModeOverHTTP: with the switch on, members and team administrators
// can no longer create, change (an IP-only change and a status switch
// included) or delete their own keys, change their display name or use the
// other self-service writes; they still read their keys, change their
// password, and a new member still replaces the temporary password. Team
// administrators keep switching their members' keys (D1). The platform
// administrator is not held. Off again, everything is back.
func TestManagedModeOverHTTP(t *testing.T) {
	k := newKeysEnv(t)
	k.grantGroup()
	up := k.upstreamUserRoutes()
	aliceKey := k.key(k.alice.NativeUserID, "alice own", "active", &k.group)

	// Off (the default): a member manages their own keys.
	require.False(t, k.managedInContext(k.bs))
	r := up.do("POST", "/keys", k.bs, map[string]any{"name": "bob self", "group_id": k.group})
	require.Equal(t, 200, r.Status, r.raw)
	selfKey := r.id(t, "id")

	k.setManaged(true)
	require.True(t, k.managedInContext(k.bs))
	require.True(t, k.managedInContext(k.as))
	require.True(t, k.managedInContext(k.adm))

	before := map[int64]string{k.bobKey: k.keyState(k.bobKey), aliceKey: k.keyState(aliceKey), selfKey: k.keyState(selfKey)}
	var n0 int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys`).Scan(&n0))

	// A member and a team administrator, on their own keys, through upstream's /keys.
	for _, c := range []struct {
		s   *session
		key int64
		who string
	}{{k.bs, k.bobKey, "member"}, {k.as, aliceKey, "team admin"}} {
		requireManaged(t, up.do("POST", "/keys", c.s, map[string]any{"name": "new", "group_id": k.group}), c.who+" create")
		requireManaged(t, up.do("PUT", fmt.Sprintf("/keys/%d", c.key), c.s, map[string]any{"ip_whitelist": []string{"192.0.2.0/24"}}), c.who+" IP-only change")
		requireManaged(t, up.do("PUT", fmt.Sprintf("/keys/%d", c.key), c.s, map[string]any{"name": "renamed"}), c.who+" rename")
		requireManaged(t, up.do("PUT", fmt.Sprintf("/keys/%d", c.key), c.s, map[string]any{"status": "inactive"}), c.who+" switch off")
		requireManaged(t, up.do("DELETE", fmt.Sprintf("/keys/%d", c.key), c.s, nil), c.who+" delete")
		// Use stays: the list of their own keys.
		r = up.do("GET", "/keys", c.s, nil)
		require.Equal(t, 200, r.Status, "%s list: %s", c.who, r.raw)
	}
	requireManaged(t, up.do("DELETE", fmt.Sprintf("/keys/%d", selfKey), k.bs, nil), "a key the member created themselves")
	// The team administrator's own key through GateX's key switch.
	requireManaged(t, k.call("PATCH", fmt.Sprintf("/team/keys/%d", aliceKey), k.as, map[string]any{"status": "inactive"}), "team admin own key switch")
	for id, s := range before {
		require.Equal(t, s, k.keyState(id), "key %d was changed by a refused write", id)
	}
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys`).Scan(&n))
	require.Equal(t, n0, n, "a refused create left a key behind")

	// The other self-service writes, and the display name on both sides.
	for _, c := range []struct{ method, path string }{{"PUT", "/user"}, {"POST", "/redeem"}, {"POST", "/user/aff/transfer"},
		{"POST", "/user/notify-email/send-code"}, {"DELETE", "/user/account-bindings/email"}} {
		requireManaged(t, up.do(c.method, c.path, k.bs, map[string]any{"username": "x", "code": "x", "email": "x@example.com"}), c.method+" "+c.path)
	}
	for _, s := range []*session{k.bs, k.as} {
		requireManaged(t, k.do("PATCH", base+"/auth/me", s.gxs, map[string]any{"display_name": "new name"}), "display name")
	}

	// The team management stays (D1): Alice switches Bob's key off and on.
	r = k.call("PATCH", fmt.Sprintf("/team/keys/%d", k.bobKey), k.as, map[string]any{"status": "inactive"})
	require.Equal(t, 200, r.Status, r.raw)
	r = k.call("PATCH", fmt.Sprintf("/team/keys/%d", k.bobKey), k.as, map[string]any{"status": "active"})
	require.Equal(t, 200, r.Status, r.raw)

	// The platform administrator: the S1 endpoints, their own keys and name.
	r = k.call("POST", fmt.Sprintf("/admin/members/%d/keys", k.bob.MemberID), k.adm, map[string]any{"name": "assigned", "group_id": k.group, "ip_whitelist": []string{"10.1.2.0/24"}})
	require.Equal(t, 201, r.Status, r.raw)
	assigned := r.id(t, "id")
	r = k.call("PATCH", fmt.Sprintf("/admin/keys/%d", assigned), k.adm, map[string]any{"ip_whitelist": []string{"10.1.3.0/24"}})
	require.Equal(t, 200, r.Status, r.raw)
	r = k.call("PATCH", fmt.Sprintf("/team/keys/%d", assigned), k.adm, map[string]any{"status": "inactive"})
	require.Equal(t, 200, r.Status, r.raw)
	r = k.call("DELETE", fmt.Sprintf("/admin/keys/%d", assigned), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("POST", "/keys", k.adm, map[string]any{"name": "platform own"})
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("DELETE", fmt.Sprintf("/keys/%d", r.id(t, "id")), k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r = k.do("PATCH", base+"/auth/me", k.adm.gxs, map[string]any{"display_name": "Platform"})
	require.Equal(t, 200, r.Status, r.raw)

	// Passwords stay: Bob changes his, and a member created now replaces the
	// temporary one on first login (firstLogin asserts every step).
	r = k.do("POST", base+"/auth/change-password", k.bs.gxs, map[string]any{"old": goodPW, "new": goodPW + "-2"})
	require.Equal(t, 200, r.Status, r.raw)
	frank := k.createMember(k.adm, k.alpha, "frank@example.com", "team_member")
	k.firstLogin(frank)

	// Off again: everything is back at once (this instance forgets its cache).
	k.setManaged(false)
	require.False(t, k.managedInContext(k.bs))
	r = up.do("PUT", fmt.Sprintf("/keys/%d", k.bobKey), k.bs, map[string]any{"ip_whitelist": []string{"192.0.2.0/24"}})
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("PUT", fmt.Sprintf("/keys/%d", k.bobKey), k.bs, map[string]any{"status": "inactive"})
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("POST", "/keys", k.bs, map[string]any{"name": "after", "group_id": k.group})
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("DELETE", fmt.Sprintf("/keys/%d", selfKey), k.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	r = k.call("PATCH", fmt.Sprintf("/team/keys/%d", aliceKey), k.as, map[string]any{"status": "inactive"})
	require.Equal(t, 200, r.Status, r.raw)
	r = k.do("PATCH", base+"/auth/me", k.bs.gxs, map[string]any{"display_name": "Bob B."})
	require.Equal(t, 200, r.Status, r.raw)
}

// TestManagedModeSwitchIsAdminOnly: only the platform administrator reads and
// writes the switch (a write is the audited gatex.settings.update).
func TestManagedModeSwitchIsAdminOnly(t *testing.T) {
	k := newKeysEnv(t)
	for _, s := range []*session{k.as, k.bs} {
		r := k.call("PATCH", "/admin/settings", s, map[string]any{"gatex_managed_mode": true})
		require.Contains(t, []int{401, 403}, r.Status, r.raw)
		r = k.call("GET", "/admin/settings", s, nil)
		require.Contains(t, []int{401, 403}, r.Status, r.raw)
	}
	r := k.call("GET", "/admin/settings", k.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Contains(t, r.raw, `"gatex_managed_mode":false`)
	var stored int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM settings WHERE key = 'gatex_managed_mode'`).Scan(&stored))
	require.Zero(t, stored, "a refused write stored nothing")
	require.False(t, k.managedInContext(k.bs))
}

// TestManagedModeFailsClosed: a switch that cannot be read holds every
// self-service key write; the platform administrator's own are not held, and
// the first read that works again opens them.
func TestManagedModeFailsClosed(t *testing.T) {
	k := newKeysEnv(t)
	k.grantGroup()
	up := k.upstreamUserRoutes()
	// The switch lives in upstream's settings table: take it away.
	_, err := k.db.Exec(`ALTER TABLE settings RENAME TO settings_away`)
	require.NoError(t, err)
	restored := false
	restore := func() {
		if !restored {
			_, err := k.db.Exec(`ALTER TABLE settings_away RENAME TO settings`)
			require.NoError(t, err)
			restored = true
		}
	}
	t.Cleanup(restore)

	requireManaged(t, up.do("POST", "/keys", k.bs, map[string]any{"name": "x", "group_id": k.group}), "create while unreadable")
	requireManaged(t, up.do("PUT", fmt.Sprintf("/keys/%d", k.bobKey), k.bs, map[string]any{"ip_whitelist": []string{}}), "update while unreadable")
	requireManaged(t, up.do("DELETE", fmt.Sprintf("/keys/%d", k.bobKey), k.bs, nil), "delete while unreadable")
	requireManaged(t, up.do("PUT", "/user", k.bs, map[string]any{"username": "x"}), "profile while unreadable")
	require.True(t, k.managedInContext(k.bs), "the context reports the switch as on")
	// The platform administrator is not held. (Upstream's /admin routes cannot
	// be used here: their compliance check reads the same table.)
	r := up.do("POST", "/keys", k.adm, map[string]any{"name": "platform own"})
	require.Equal(t, 200, r.Status, r.raw)
	r = up.do("PUT", fmt.Sprintf("/keys/%d", r.id(t, "id")), k.adm, map[string]any{"ip_whitelist": []string{"192.0.2.0/24"}})
	require.Equal(t, 200, r.Status, r.raw)

	restore()
	r = up.do("PUT", fmt.Sprintf("/keys/%d", k.bobKey), k.bs, map[string]any{"ip_whitelist": []string{}})
	require.Equal(t, 200, r.Status, r.raw)
}

type mcpTokens struct{ principal *service.MCPPrincipal }

func (a mcpTokens) Authenticate(context.Context, string) (*service.MCPPrincipal, error) {
	p := *a.principal
	p.Resource = "https://platform.example/api/v1/mcp"
	return &p, nil
}

// TestManagedModeHoldsTheManagementMCP: the management MCP's key tools reach
// upstream's key service through the same user routes, so the managed mode
// holds them too.
func TestManagedModeHoldsTheManagementMCP(t *testing.T) {
	k := newKeysEnv(t)
	k.grantGroup()
	keys, ok := k.deps.KeyImporter.(*service.APIKeyService)
	require.True(t, ok)
	h := &handler.Handlers{
		APIKey:   handler.NewAPIKeyHandler(keys),
		MCPOAuth: handler.NewMCPOAuthHandler(nil, nil, nil, nil, &config.Config{MCP: config.MCPConfig{PublicURL: "https://platform.example/api/v1/mcp"}}),
	}
	inner := gin.New()
	next := func(c *gin.Context) { c.Next() }
	routes.RegisterUserRoutes(inner.Group("/api/v1"), h, servermiddleware.JWTAuthMiddleware(managementmcp.DispatchAuth(false)),
		servermiddleware.AuditLogMiddleware(next), nil, nil)
	outer := gin.New()
	principal := &service.MCPPrincipal{GrantID: "bob", UserID: k.bob.NativeUserID, Role: service.RoleUser, Scope: service.MCPScopeUser}
	outer.POST("/api/v1/mcp", managementmcp.Authenticate(mcpTokens{principal: principal}, nil, h.MCPOAuth.ResourceURL),
		gin.WrapH(managementmcp.NewHandler(inner, nil)))

	tool := func(name string, args map[string]any) (int, string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": name, "arguments": args}})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer test-token")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		w := httptest.NewRecorder()
		outer.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out struct {
			Result struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
		require.Len(t, out.Result.Content, 1, w.Body.String())
		var payload struct {
			HTTPStatus int             `json:"http_status"`
			Result     json.RawMessage `json:"result"`
		}
		require.NoError(t, json.Unmarshal([]byte(out.Result.Content[0].Text), &payload))
		return payload.HTTPStatus, string(payload.Result)
	}

	// Off: the tool creates a key.
	status, res := tool("user_create_api_key", map[string]any{"idempotency_key": "mcp-create-1", "body": map[string]any{"name": "via mcp", "group_id": k.group}})
	require.Equal(t, 200, status, res)

	k.setManaged(true)
	var n0 int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id = $1`, k.bob.NativeUserID).Scan(&n0))
	status, res = tool("user_create_api_key", map[string]any{"idempotency_key": "mcp-create-2", "body": map[string]any{"name": "via mcp 2", "group_id": k.group}})
	require.Equal(t, 403, status, res)
	require.Contains(t, res, "GATEX_MANAGED_MODE")
	status, res = tool("user_update_api_key", map[string]any{"id": k.bobKey, "body": map[string]any{"ip_whitelist": []string{}}})
	require.Equal(t, 403, status, res)
	require.Contains(t, res, "GATEX_MANAGED_MODE")
	status, res = tool("user_delete_api_key", map[string]any{"id": k.bobKey})
	require.Equal(t, 403, status, res)
	require.Contains(t, res, "GATEX_MANAGED_MODE")
	var n int
	require.NoError(t, k.db.QueryRow(`SELECT count(*) FROM api_keys WHERE user_id = $1`, k.bob.NativeUserID).Scan(&n))
	require.Equal(t, n0, n)
	// Reading stays.
	status, res = tool("user_list_api_keys", map[string]any{})
	require.Equal(t, 200, status, res)
}
