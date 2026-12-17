package middleware

// Tests of the auto router's admission hand-off in GatexModelGrants.

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/autorouter"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestGatexGrantsHandsPureAutoToRouter(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a")
	installGrantSource(t, src)
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})

	key := publicKey(8, 1)
	var seen grantSeen
	engine := grantRouter(key, &seen)

	// "auto" is never in the allowlist; the grants must hand it over.
	w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = doJSON(t, engine, http.MethodPost, "/v1/messages", `{"model":"auto:quality"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// A mixed body is not a pure auto request: the strict check still runs.
	w = doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto","MODEL":"forbidden-model"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
	require.Contains(t, w.Body.String(), "is not available for this group")
}

func TestGatexGrantsKeepsRefusingAutoWithoutRouter(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a")
	installGrantSource(t, src)
	SetGatexAutoRouter(nil)

	key := publicKey(8, 1)
	var seen grantSeen
	w := doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestGatexGrantsDoesNotHandOffWhenRouterOff(t *testing.T) {
	src := &fakeGrantSource{group: 8, known: true, ready: true, users: map[int64][]string{}}
	src.set(1, "pub-a")
	installGrantSource(t, src)
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeOff), autorouter.Deps{})

	key := publicKey(8, 1)
	var seen grantSeen
	w := doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestGatexGrantsOrdinaryGroupUnchanged(t *testing.T) {
	// A non-public group with the allowlist disabled never enters the
	// projection path, auto router or not.
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	group := &service.Group{ID: 3, Name: "team", Platform: service.PlatformOpenAI}
	key := &service.APIKey{ID: 9, UserID: 4, GroupID: &group.ID, Group: group}
	var seen grantSeen
	w := doJSON(t, grantRouter(key, &seen), http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusOK, w.Code)
}

func TestGatexGrantsOrdinaryGroupHandsAutoToRouter(t *testing.T) {
	installTestAutoRouter(t, testAutoRouterConfig(autorouter.ModeActive), autorouter.Deps{})
	group := &service.Group{
		ID: 3, Name: "team", Platform: service.PlatformOpenAI,
		ModelAllowlist: service.GroupModelAllowlist{Enabled: true, Models: []string{"eco-1"}},
	}
	key := &service.APIKey{ID: 9, UserID: 4, GroupID: &group.ID, Group: group}
	var seen grantSeen
	engine := grantRouter(key, &seen)

	w := doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"auto"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// A concrete model still goes through the ordinary allowlist.
	w = doJSON(t, engine, http.MethodPost, "/v1/chat/completions", `{"model":"not-allowed"}`)
	require.Equal(t, http.StatusNotFound, w.Code)
}
