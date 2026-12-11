package middleware

// Tests of the GateX member model grants wrapper (GateX-owned file).

import (
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type fakeGrantSource struct {
	mu    sync.Mutex
	group int64
	known bool
	ready bool
	users map[int64][]string
	// keys: key id -> its model scope (the user's codes are narrowed to it).
	keys map[int64][]string
}

func (f *fakeGrantSource) PublicGroup() (int64, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.group, "gatex-public", f.known
}

func (f *fakeGrantSource) Allowlist(userID int64) ([]string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.ready {
		return nil, false
	}
	return f.users[userID], true
}

func (f *fakeGrantSource) KeyAllowlist(userID, keyID int64) ([]string, bool) {
	codes, ready := f.Allowlist(userID)
	f.mu.Lock()
	defer f.mu.Unlock()
	scope, ok := f.keys[keyID]
	if !ready || !ok {
		return codes, ready
	}
	out := []string{}
	for _, c := range codes {
		if slices.Contains(scope, c) {
			out = append(out, c)
		}
	}
	return out, true
}

// PublicNames: user 0's list stands for the names open to everybody.
func (f *fakeGrantSource) PublicNames() ([]string, bool) { return f.Allowlist(0) }

func (f *fakeGrantSource) set(userID int64, codes ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[userID] = codes
}

// scope limits one key to codes (none: the scope is removed).
func (f *fakeGrantSource) scope(keyID int64, codes ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keys == nil {
		f.keys = map[int64][]string{}
	}
	if len(codes) == 0 {
		delete(f.keys, keyID)
		return
	}
	f.keys[keyID] = codes
}

func installGrantSource(t *testing.T, src GatexModelGrantSource) {
	t.Helper()
	SetGatexModelGrantSource(src)
	t.Cleanup(func() { SetGatexModelGrantSource(nil) })
}

type grantSeen struct {
	key      *service.APIKey
	ctxGroup *service.Group
	listed   []string
}

// grantRouter mirrors a gateway chain: auth (gin key + request-context group)
// -> wrapped allowlist -> a handler recording what it sees and listing models
// the way upstream's /v1/models does (FilterForListing over the gin key).
func grantRouter(key *service.APIKey, seen *grantSeen) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), key)
		setGroupContext(c, key.Group)
		c.Next()
	})
	r.Use(GatexModelGrants(GroupModelAllowlist()))
	h := func(c *gin.Context) {
		seen.key, _ = GetAPIKeyFromContext(c)
		seen.ctxGroup, _ = c.Request.Context().Value(ctxkey.Group).(*service.Group)
		if seen.key.Group.ModelAllowlistEnabled() {
			seen.listed = seen.key.Group.ModelAllowlist.FilterForListing([]string{"pub-a", "granted-x", "granted-y"})
		}
		c.Status(http.StatusOK)
	}
	r.POST("/v1/chat/completions", h)
	r.POST("/v1/messages", h)
	r.GET("/v1/models", h)
	return r
}

func publicKey(groupID, userID int64) *service.APIKey {
	return &service.APIKey{ID: 7, UserID: userID, GroupID: &groupID, Group: &service.Group{
		ID: groupID, Name: "gatex-public", Platform: service.PlatformComposite, Status: service.StatusActive, Hydrated: true, RateMultiplier: 1,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"pub-a", "granted-x", "granted-y"}},
	}}
}

func TestGatexGrantsProjectACopyAndNeverMutate(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a", "granted-x")
	src.set(2, "pub-a")
	installGrantSource(t, src)
	key := publicKey(8, 1)
	origGroup := key.Group
	var seen grantSeen
	r := grantRouter(key, &seen)

	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotSame(t, key, seen.key, "the gin key holds a copy")
	require.NotSame(t, origGroup, seen.key.Group)
	require.Equal(t, []string{"pub-a", "granted-x"}, seen.key.Group.ModelAllowlist.Models)
	require.Same(t, origGroup, seen.ctxGroup, "scheduling and pricing keep the original group")
	require.Equal(t, []string{"pub-a", "granted-x", "granted-y"}, key.Group.ModelAllowlist.Models, "the cached group is not written")
	require.Same(t, origGroup, key.Group)

	// Member 2 holds no grant: the same key shape is refused upstream's way.
	key2 := publicKey(8, 2)
	r2 := grantRouter(key2, &seen)
	w = doJSON(t, r2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), `Model \"granted-x\" is not available for this group`)
	w = doJSON(t, r2, http.MethodPost, "/v1/messages", `{"model":"granted-y"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), `"type":"not_found_error"`)

	// The model listing follows the member.
	w = doJSON(t, r, http.MethodGet, "/v1/models", ``)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []string{"pub-a", "granted-x"}, seen.listed)
	w = doJSON(t, r2, http.MethodGet, "/v1/models", ``)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []string{"pub-a"}, seen.listed)

	// A grant (or revoke) applies to the next request.
	src.set(2, "pub-a", "granted-y")
	w = doJSON(t, r2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-y"}`)
	require.Equal(t, http.StatusOK, w.Code)
	src.set(1, "pub-a")
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestGatexGrantsUnknownMemberGetsNothing(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	installGrantSource(t, src)
	var seen grantSeen
	r := grantRouter(publicKey(8, 99), &seen)
	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	w = doJSON(t, r, http.MethodGet, "/v1/models", ``)
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, seen.key.Group.ModelAllowlist.Enabled)
	require.Empty(t, seen.listed)
}

func TestGatexGrantsNotReadyFailsClosed(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: false}
	installGrantSource(t, src)
	var seen grantSeen
	w := doJSON(t, grantRouter(publicKey(8, 1), &seen), http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	require.Nil(t, seen.key, "the handler never ran")

	// The public group id not read yet: a group under the public name is
	// refused, any other passes.
	src2 := &fakeGrantSource{known: false, ready: true, users: map[int64][]string{1: {"pub-a"}}}
	installGrantSource(t, src2)
	seen = grantSeen{}
	w = doJSON(t, grantRouter(publicKey(8, 1), &seen), http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code)
	other := publicKey(3, 1)
	other.Group.Name = "legacy"
	w = doJSON(t, grantRouter(other, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Same(t, other, seen.key)
}

func TestGatexGrantsOtherGroupsPassThrough(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	installGrantSource(t, src)
	key := publicKey(2, 1)
	key.Group.Name = "team-group"
	key.Group.ModelAllowlist = service.GroupModelAllowlist{}
	var seen grantSeen
	w := doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"anything"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Same(t, key, seen.key, "untouched")

	// A stale or missing id (0, or another group's) never unprojects the group
	// under the public name.
	for _, stale := range []int64{0, 99} {
		src.group = stale
		seen = grantSeen{}
		w = doJSON(t, grantRouter(publicKey(8, 1), &seen), http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
		require.Equal(t, http.StatusNotFound, w.Code, "stale id %d", stale)
		require.Nil(t, seen.key)
	}
}

func TestGatexGrantsWithoutSourceRefusesThePublicGroup(t *testing.T) {
	SetGatexModelGrantSource(nil)
	require.False(t, GatexModelGrantSourceInstalled())
	var seen grantSeen
	w := doJSON(t, grantRouter(publicKey(8, 1), &seen), http.MethodPost, "/v1/chat/completions", `{"model":"granted-y"}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "the public group is never passed through")
	require.Nil(t, seen.key)
	// Any other group is not touched.
	other := publicKey(3, 1)
	other.Group.Name = "legacy"
	w = doJSON(t, grantRouter(other, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"granted-y"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.Same(t, other, seen.key)
	// The re-projection of a later WebSocket turn: empty without a source.
	require.False(t, GatexProjectGroup(publicKey(8, 1).Group, 1, 7).ModelAllowlist.Allows("granted-y"))
}

func TestGatexPublicGroupNameMatchesTheCatalog(t *testing.T) {
	require.Equal(t, "gatex-public", GatexPublicGroupName)
	require.Equal(t, "gatex-public-sub", GatexSubscriptionGroupName)
}

// subGrantSource also knows the subscription group's id.
type subGrantSource struct {
	*fakeGrantSource
	sub   int64
	known bool
}

func (s subGrantSource) SubscriptionGroup() (int64, bool) { return s.sub, s.known }

// 订阅: the subscription public group serves the same catalog and is projected
// like the public group, recognised by its id or, while that is not known, by
// its name.
func TestGatexSubscriptionGroupIsProjectedLikeThePublicGroup(t *testing.T) {
	base := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{1: {"pub-a"}}}
	installGrantSource(t, subGrantSource{fakeGrantSource: base, sub: 9, known: true})
	key := publicKey(9, 1)
	key.Group.Name = "renamed"
	var seen grantSeen
	w := doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"granted-y"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "projected by its id: granted-y is not the member's")
	w = doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.NotSame(t, key.Group, seen.key.Group, "a projected copy")
	require.Equal(t, []string{"pub-a"}, seen.key.Group.ModelAllowlist.Models)

	// The id not known yet (or a source without it): the name still projects.
	installGrantSource(t, subGrantSource{fakeGrantSource: base})
	require.False(t, GatexIsPublicGroup(&service.Group{ID: 9, Name: "renamed"}))
	require.True(t, GatexIsPublicGroup(&service.Group{ID: 9, Name: GatexSubscriptionGroupName}))
	installGrantSource(t, base)
	require.True(t, GatexIsPublicGroup(&service.Group{ID: 11, Name: GatexSubscriptionGroupName}))
	require.False(t, GatexIsPublicGroup(&service.Group{ID: 9, Name: "other"}))
}

func TestGatexProjectGroupFollowsTheSnapshot(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{1: {"pub-a", "granted-x"}}}
	installGrantSource(t, src)
	g := publicKey(8, 1).Group
	p := GatexProjectGroup(g, 1, 7)
	require.NotSame(t, g, p)
	require.True(t, p.ModelAllowlist.Allows("granted-x"))
	// Revoked mid-session: the next turn's projection refuses it.
	src.set(1, "pub-a")
	require.False(t, GatexProjectGroup(g, 1, 7).ModelAllowlist.Allows("granted-x"))
	require.Equal(t, []string{"pub-a", "granted-x", "granted-y"}, g.ModelAllowlist.Models, "never written")
	// Not ready: an empty allowlist.
	src.ready = false
	require.False(t, GatexProjectGroup(g, 1, 7).ModelAllowlist.Allows("pub-a"))
	// Another group is returned as it is.
	other := &service.Group{ID: 3, Name: "x"}
	require.Same(t, other, GatexProjectGroup(other, 1, 7))
}

// Key 级模型限定 (#58): two keys of the same member, each limited to one
// model, call and list only their own; the scope narrows, never widens, and a
// change applies to the next request and the next WebSocket turn.
func TestGatexGrantsKeyModelScope(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a", "granted-x")
	installGrantSource(t, src)
	key1, key2 := publicKey(8, 1), publicKey(8, 1)
	key1.ID, key2.ID = 11, 12
	src.scope(11, "pub-a")
	src.scope(12, "granted-x", "granted-y") // granted-y: not the member's, never added
	var seen1, seen2 grantSeen
	r1, r2 := grantRouter(key1, &seen1), grantRouter(key2, &seen2)

	require.Equal(t, http.StatusOK, doJSON(t, r1, http.MethodPost, "/v1/chat/completions", `{"model":"pub-a"}`).Code)
	w := doJSON(t, r1, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "key 1 is limited to pub-a")
	require.Equal(t, http.StatusOK, doJSON(t, r2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`).Code)
	w = doJSON(t, r2, http.MethodPost, "/v1/messages", `{"model":"pub-a"}`)
	require.Equal(t, http.StatusNotFound, w.Code, "key 2 is limited to granted-x")
	require.Equal(t, http.StatusNotFound, doJSON(t, r2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-y"}`).Code,
		"a scope never widens the member's models")

	doJSON(t, r1, http.MethodGet, "/v1/models", ``)
	require.Equal(t, []string{"pub-a"}, seen1.listed)
	doJSON(t, r2, http.MethodGet, "/v1/models", ``)
	require.Equal(t, []string{"granted-x"}, seen2.listed)

	// The member loses granted-x: key 2 is left with nothing, and so is a
	// later WebSocket turn.
	src.set(1, "pub-a")
	require.Equal(t, http.StatusNotFound, doJSON(t, r2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`).Code)
	require.Empty(t, GatexProjectGroup(key2.Group, 1, 12).ModelAllowlist.Models)
	// The scope removed: key 1 calls everything its member may again.
	src.set(1, "pub-a", "granted-x")
	src.scope(11)
	require.Equal(t, http.StatusOK, doJSON(t, r1, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x"}`).Code)
	require.True(t, GatexProjectGroup(key1.Group, 1, 11).ModelAllowlist.Allows("granted-x"))

	// The composite route check follows the key too.
	d := service.CompositeRouteDecision{Matched: true, Source: service.CompositeRouteSourceExplicit, UpstreamModel: "pub-a"}
	require.True(t, GatexResolvedAllowed(key1, d))
	require.False(t, GatexResolvedAllowed(key2, d), "key 2 does not hold pub-a")
}

func TestGatexGrantsStrictCaseSensitiveModelMatch(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "deepseek-v4.1-flash", "minimax-m3.1-flash")
	installGrantSource(t, src)

	var seen grantSeen
	r := grantRouter(publicKey(8, 1), &seen)

	// Exact canonical case passes (including exact-case -thinking variant).
	w := doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	seen = grantSeen{}
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"deepseek-v4.1-flash-thinking"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotNil(t, seen.key)

	// Case mismatch is rejected immediately with 404 (never falls through to cross-model fallback).
	seen = grantSeen{}
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"DeepSeek-V4.1-Flash"}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Nil(t, seen.key, "handler must not run on case mismatch")
	require.Contains(t, w.Body.String(), `Model \"DeepSeek-V4.1-Flash\" is not available for this group`)

	seen = grantSeen{}
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"DeepSeek-V4.1-Flash-thinking"}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Nil(t, seen.key, "handler must not run on wrong-case variant")

	// Anthropic endpoint also rejects case mismatch with native 404 format.
	seen = grantSeen{}
	w = doJSON(t, r, http.MethodPost, "/v1/messages", `{"model":"DeepSeek-V4.1-Flash"}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Nil(t, seen.key)
	require.Contains(t, w.Body.String(), `"type":"not_found_error"`)

	// Unknown model is rejected with 404.
	seen = grantSeen{}
	w = doJSON(t, r, http.MethodPost, "/v1/chat/completions", `{"model":"no-such-model-xyz"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Nil(t, seen.key)
}
