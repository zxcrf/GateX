//go:build integration

package gatex_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/grants"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Key 级模型限定 (#58): a key limited to some models calls, lists and is
// routed to those only, within what its member may call; the limit follows the
// member's grants and the aliases of its codes, and reaches every instance.

// scopeProbe is the gateway's model admission for a key on the public group:
// upstream's group allowlist wrapped by GatexModelGrants (the marked line of
// routes/gateway.go), with the module's grants snapshot as its source. Its
// /v1/models lists the projected allowlist the way upstream's listing does.
type scopeProbe struct {
	t     *testing.T
	pub   int64
	names []string // every name the public group serves
}

func newScopeProbe(g *grantsEnv, names ...string) *scopeProbe {
	g.t.Helper()
	pub, _, known := g.module.Grants.PublicGroup()
	require.True(g.t, known)
	servermiddleware.SetGatexModelGrantSource(g.module.Grants)
	return &scopeProbe{t: g.t, pub: pub, names: names}
}

// key is a key of native on the public group, as the auth middleware puts it
// into the request.
func (p *scopeProbe) key(native, keyID int64) *service.APIKey {
	return &service.APIKey{ID: keyID, UserID: native, GroupID: &p.pub, Group: &service.Group{
		ID: p.pub, Name: servermiddleware.GatexPublicGroupName, Platform: service.PlatformComposite,
		Status: service.StatusActive, Hydrated: true, RateMultiplier: 1,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: slices.Clone(p.names)}}}
}

func (p *scopeProbe) engine(key *service.APIKey, listed *[]string) *gin.Engine {
	gw := gin.New()
	gw.Use(func(c *gin.Context) {
		c.Set(string(servermiddleware.ContextKeyAPIKey), key)
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), ctxkey.Group, key.Group))
		c.Next()
	})
	gw.Use(servermiddleware.GatexModelGrants(servermiddleware.GroupModelAllowlist()))
	gw.POST("/v1/chat/completions", func(c *gin.Context) { c.Status(http.StatusOK) })
	gw.GET("/v1/models", func(c *gin.Context) {
		k, _ := servermiddleware.GetAPIKeyFromContext(c)
		*listed = k.Group.ModelAllowlist.FilterForListing(p.names)
		c.Status(http.StatusOK)
	})
	return gw
}

// call sends a chat completion for model with the key keyID of native.
func (p *scopeProbe) call(native, keyID int64, model string) int {
	p.t.Helper()
	var listed []string
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"`+model+`"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	p.engine(p.key(native, keyID), &listed).ServeHTTP(w, req)
	return w.Code
}

// models lists what the key keyID of native sees on /v1/models.
func (p *scopeProbe) models(native, keyID int64) []string {
	p.t.Helper()
	var listed []string
	w := httptest.NewRecorder()
	p.engine(p.key(native, keyID), &listed).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	require.Equal(p.t, http.StatusOK, w.Code)
	if listed == nil {
		listed = []string{}
	}
	return listed
}

// routed: whether a composite route to code may serve the key (the check the
// composite route middlewares and the WebSocket turns make).
func (p *scopeProbe) routed(native, keyID int64, code string) bool {
	return servermiddleware.GatexResolvedAllowed(p.key(native, keyID), service.CompositeRouteDecision{
		Matched: true, Source: service.CompositeRouteSourceExplicit, UpstreamModel: code})
}

func (p *scopeProbe) eventually(native, keyID int64, model string, want int) {
	p.t.Helper()
	require.Eventually(p.t, func() bool { return p.call(native, keyID, model) == want }, 5*time.Second, 20*time.Millisecond,
		"key %d calling %s: want %d", keyID, model, want)
}

// storedScope reads a key's model scope as stored (nil: none).
func (g *grantsEnv) storedScope(keyID int64) []string {
	g.t.Helper()
	var models []string
	err := g.db.QueryRow(`SELECT models FROM gatex_key_model_scopes WHERE key_id = $1`, keyID).Scan(pq.Array(&models))
	if err != nil {
		require.ErrorContains(g.t, err, "no rows")
		return nil
	}
	return models
}

// TestKeyModelScopeAtTheGateway: the plan's acceptance for #58 (two keys of one
// member limited to A and B each, a revoke, an alias), plus the API around it.
func TestKeyModelScopeAtTheGateway(t *testing.T) {
	g := newGrantsEnv(t)
	defer g.noRawKeys()
	g.grantGroup()
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	g.eventually(g.bob.NativeUserID, "secret-x", true)
	p := newScopeProbe(g, "pub-model", "secret-x", "secret-y")
	bob := g.bob.NativeUserID

	// The choices of a key's scope: what the member may call now.
	r := g.call("GET", fmt.Sprintf("/admin/members/%d/models", g.bob.MemberID), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, `{"models":["pub-model","secret-x"]}`, string(r.Data))
	require.Contains(t, []int{401, 403, 404}, g.call("GET", fmt.Sprintf("/admin/members/%d/models", g.bob.MemberID), g.as, nil).Status)

	// Two keys of bob: key A limited to pub-model, key B to secret-x (written
	// in another case: the catalog's spelling is stored).
	create := func(name string, models []string) int64 {
		t.Helper()
		r := g.call("POST", fmt.Sprintf("/admin/members/%d/keys", g.bob.MemberID), g.adm, map[string]any{
			"name": name, "group_id": g.group, "models": models})
		require.Equal(t, 201, r.Status, r.raw)
		return r.id(t, "id")
	}
	keyA := create("bob A", []string{"pub-model"})
	keyB := create("bob B", []string{"SECRET-X", "secret-x"})
	require.Equal(t, []string{"pub-model"}, g.storedScope(keyA))
	require.Equal(t, []string{"secret-x"}, g.storedScope(keyB))

	p.eventually(bob, keyA, "pub-model", 200)
	require.Equal(t, 404, p.call(bob, keyA, "secret-x"), "key A calling B")
	p.eventually(bob, keyB, "secret-x", 200)
	require.Equal(t, 404, p.call(bob, keyB, "pub-model"), "key B calling A")
	require.Equal(t, []string{"pub-model"}, p.models(bob, keyA))
	require.Equal(t, []string{"secret-x"}, p.models(bob, keyB))
	require.True(t, p.routed(bob, keyB, "secret-x"))
	require.False(t, p.routed(bob, keyB, "pub-model"), "a composite route to another code is refused too")
	// A key without a scope calls everything its member may.
	require.Equal(t, []string{"pub-model", "secret-x"}, p.models(bob, g.bobKey))

	// What the listings and the key's owner see.
	r = g.call("GET", fmt.Sprintf("/team/members/%d/keys", g.bob.MemberID), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	var page keyPage
	r.into(t, &page)
	scopes := map[int64]any{}
	for _, it := range page.Items {
		scopes[int64(it["id"].(float64))] = it["models"]
	}
	require.Equal(t, []any{"pub-model"}, scopes[keyA])
	require.Equal(t, []any{"secret-x"}, scopes[keyB])
	require.Nil(t, scopes[g.bobKey], "null: not limited")
	require.Contains(t, g.keys(g.as, g.alpha, "").Items[0], "models", "the team's key list carries it too")
	r = g.call("GET", "/team/me/key-models", g.bs, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.JSONEq(t, fmt.Sprintf(`{"keys":{"%d":["pub-model"],"%d":["secret-x"]}}`, keyA, keyB), string(r.Data))
	r = g.call("GET", "/team/me/key-models", g.cs, nil)
	require.JSONEq(t, `{"keys":{}}`, string(r.Data), "nobody sees another's scopes")

	// Only what the member may call now, codes only: a model not granted to
	// bob, one that does not exist, an alias; the refusal names them.
	r, _ = g.aliases(g.x, "Secret-X-Legacy")
	require.Equal(t, 201, r.Status, r.raw)
	for _, bad := range [][]string{{"secret-y"}, {"no-such-model", "pub-model"}, {"Secret-X-Legacy"}} {
		r = g.call("POST", fmt.Sprintf("/admin/members/%d/keys", g.bob.MemberID), g.adm, map[string]any{
			"name": "bad", "group_id": g.group, "models": bad})
		require.Equal(t, 400, r.Status, "%v %s", bad, r.raw)
		require.Equal(t, "GATEX_KEY_MODELS_INVALID", r.Reason)
		require.Contains(t, r.raw, bad[0])
		r = g.call("PATCH", fmt.Sprintf("/admin/keys/%d", keyA), g.adm, map[string]any{"models": bad, "name": "renamed?"})
		require.Equal(t, 400, r.Status, "%v %s", bad, r.raw)
	}
	require.Equal(t, []string{"pub-model"}, g.storedScope(keyA), "a refused change changes nothing")
	var name string
	require.NoError(t, g.db.QueryRow(`SELECT name FROM api_keys WHERE id = $1`, keyA).Scan(&name))
	require.Equal(t, "bob A", name)
	require.Contains(t, []int{401, 403}, g.call("PATCH", fmt.Sprintf("/admin/keys/%d", keyA), g.as, map[string]any{"models": []string{}}).Status,
		"platform administrators only")
	require.Equal(t, []string{"pub-model"}, g.storedScope(keyA))

	// An alias follows its code: key B (secret-x) calls it, key A does not.
	p.eventually(bob, keyB, "Secret-X-Legacy", 200)
	require.Equal(t, 404, p.call(bob, keyA, "Secret-X-Legacy"))
	require.Equal(t, []string{"secret-x"}, p.models(bob, keyB), "the probe lists codes only")

	// The member loses secret-x: key B is left with nothing, alias included;
	// its scope is kept, and the model comes back with the grant.
	require.Equal(t, 200, g.revoke(g.adm, g.x, g.bob.MemberID).Status)
	p.eventually(bob, keyB, "secret-x", 404)
	require.Equal(t, 404, p.call(bob, keyB, "Secret-X-Legacy"))
	require.Empty(t, p.models(bob, keyB))
	require.False(t, p.routed(bob, keyB, "secret-x"))
	require.Equal(t, 200, p.call(bob, keyA, "pub-model"), "key A is not touched")
	require.Equal(t, []string{"secret-x"}, g.storedScope(keyB))
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	p.eventually(bob, keyB, "secret-x", 200)

	// Changing and removing a scope applies to the next request.
	r = g.call("PATCH", fmt.Sprintf("/admin/keys/%d", keyA), g.adm, map[string]any{"models": []string{"secret-x"}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, []any{"secret-x"}, r.field(t, "models"))
	p.eventually(bob, keyA, "pub-model", 404)
	r = g.call("PATCH", fmt.Sprintf("/admin/keys/%d", keyA), g.adm, map[string]any{"models": []string{}})
	require.Equal(t, 200, r.Status, r.raw)
	require.Nil(t, r.field(t, "models"))
	require.Nil(t, g.storedScope(keyA))
	p.eventually(bob, keyA, "pub-model", 200)
	require.Equal(t, 200, p.call(bob, keyA, "secret-x"))

	// Deleting a key takes its scope along.
	r = g.call("DELETE", fmt.Sprintf("/admin/keys/%d", keyB), g.adm, nil)
	require.Equal(t, 200, r.Status, r.raw)
	require.Equal(t, []any{"secret-x"}, r.field(t, "models"), "the key as it was")
	require.Nil(t, g.storedScope(keyB))
}

// TestKeyModelScopeReachesOtherInstances: a scope written on one instance
// reaches another one polling at the default 2 s within one poll period plus
// its reload (the window allows 500 ms for the reload on a slow machine). The
// change is timed right after a poll, the worst case.
func TestKeyModelScopeReachesOtherInstances(t *testing.T) {
	g := newGrantsEnv(t)
	g.grantGroup()
	ctx := context.Background()
	other := grants.New(g.svcDB, g.rdb, grants.Options{RefreshInterval: time.Hour})
	other.Start(ctx)
	t.Cleanup(func() { other.Stop(ctx) })
	bob := g.bob.NativeUserID
	sees := func(want []string) func() bool {
		return func() bool {
			codes, ok := other.KeyAllowlist(bob, g.bobKey)
			return ok && slices.Equal(codes, want)
		}
	}
	require.True(t, sees([]string{"pub-model"})())
	// Let the other instance's poll settle before the change is timed.
	time.Sleep(100 * time.Millisecond)

	measure := func(body map[string]any, want []string) time.Duration {
		t.Helper()
		began := time.Now()
		r := g.call("PATCH", fmt.Sprintf("/admin/keys/%d", g.bobKey), g.adm, body)
		require.Equal(t, 200, r.Status, r.raw)
		require.Eventually(t, sees(want), 2500*time.Millisecond, 10*time.Millisecond)
		return time.Since(began)
	}
	require.Equal(t, 200, g.grant(g.adm, g.x, g.bob.MemberID).Status)
	require.Eventually(t, sees([]string{"pub-model", "secret-x"}), 2500*time.Millisecond, 10*time.Millisecond)
	limited := measure(map[string]any{"models": []string{"secret-x"}}, []string{"secret-x"})
	cleared := measure(map[string]any{"models": []string{}}, []string{"pub-model", "secret-x"})
	t.Logf("another instance saw the scope after %v, its removal after %v (poll 2s)", limited, cleared)
}
