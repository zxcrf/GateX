package routes

// GateX member model grants through the real gateway chain (RegisterGatewayRoutes
// with the marked GATEX-HOOK line) and a key on the public group.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const grantsPublicGroupID = int64(31)

type routesGrantSource struct {
	mu    sync.Mutex
	group int64
	ready bool
	users map[int64][]string
}

func (s *routesGrantSource) PublicGroup() (int64, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.group, "gatex-public", true
}

func (s *routesGrantSource) Allowlist(userID int64) ([]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.ready {
		return nil, false
	}
	return s.users[userID], true
}

// KeyAllowlist: no key carries a model scope here (the middleware's own tests
// cover the narrowing).
func (s *routesGrantSource) KeyAllowlist(userID, _ int64) ([]string, bool) {
	return s.Allowlist(userID)
}

func (s *routesGrantSource) PublicNames() ([]string, bool) { return s.Allowlist(0) }

type grantsModelsUpstream struct{ service.HTTPUpstream }

func (u *grantsModelsUpstream) Do(*http.Request, string, int64, int) (*http.Response, error) {
	body := `{"data":[{"id":"pub-a"},{"id":"granted-x"},{"id":"granted-y"}]}`
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

// grantsRouter: the real routes with the real OpenAI handlers over a fake
// upstream that lists three models. The key's user comes from X-Test-User; its
// group is the public group with the fallback allowlist (the open code only,
// as the catalog writes it).
func grantsRouter(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &pinnedModelsRoutesRepository{account: service.Account{
		ID: 7, Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey,
		Status: service.StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "k", "base_url": "https://models.example/v1"},
	}}
	cfg := &config.Config{RunMode: config.RunModeSimple,
		Gateway: config.GatewayConfig{MaxBodySize: 1 << 20, TextMaxBodySize: 1 << 20}}
	s := service.NewOpenAIGatewayService(repo, nil, nil, nil, nil, nil, nil, cfg,
		nil, nil, nil, nil, nil, &grantsModelsUpstream{}, nil, nil, nil, nil, nil, nil, nil, nil)
	h := &handler.Handlers{
		Gateway:       handler.NewGatewayHandler(nil, s, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, cfg, nil),
		OpenAIGateway: handler.NewOpenAIGatewayHandler(s, nil, nil, nil, nil, nil, nil, nil, cfg),
		AsyncImage:    handler.NewAsyncImageHandler(nil, nil),
	}
	r := gin.New()
	r.Use(gin.Recovery())
	RegisterGatewayRoutes(r, h, servermiddleware.APIKeyAuthMiddleware(func(c *gin.Context) {
		uid, _ := strconv.ParseInt(c.GetHeader("X-Test-User"), 10, 64)
		gid := grantsPublicGroupID
		group := &service.Group{ID: gid, Name: "gatex-public", Platform: service.PlatformOpenAI, Status: service.StatusActive, Hydrated: true,
			CodexModelsManifestConfig: service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{7}},
			ModelAllowlist:            service.GroupModelAllowlist{Enabled: true, Models: []string{"pub-a"}}}
		c.Set(string(servermiddleware.ContextKeyAPIKey), &service.APIKey{ID: 5, UserID: uid, GroupID: &gid, Group: group})
		c.Next()
	}), nil, nil, nil, nil, nil, cfg)
	return r
}

func grantsCall(r *gin.Engine, user int64, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("X-Test-User", strconv.FormatInt(user, 10))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	r.ServeHTTP(w, req)
	return w
}

func installRoutesGrants(t *testing.T, s *routesGrantSource) {
	t.Helper()
	servermiddleware.SetGatexModelGrantSource(s)
	t.Cleanup(func() { servermiddleware.SetGatexModelGrantSource(nil) })
}

func TestGatexGrantsThroughTheGatewayChain(t *testing.T) {
	src := &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{
		1: {"pub-a", "granted-x"}, // holder
		2: {"pub-a"},              // not a holder
	}}
	installRoutesGrants(t, src)
	r := grantsRouter(t)
	chat := func(user int64, model string) *httptest.ResponseRecorder {
		return grantsCall(r, user, http.MethodPost, "/v1/chat/completions", `{"model":"`+model+`","messages":[]}`)
	}

	// The holder passes admission, the other member is refused upstream's way.
	require.NotEqual(t, http.StatusNotFound, chat(1, "granted-x").Code)
	w := chat(2, "granted-x")
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `Model \"granted-x\" is not available for this group`)
	require.NotEqual(t, http.StatusNotFound, chat(2, "pub-a").Code)

	// Variants of a granted code (suffixes the allowlist also admits) are
	// refused to a non-holder.
	for _, v := range []string{"granted-x-thinking", "granted-x-high", "granted-x-xhigh", "models/granted-x"} {
		require.Equal(t, http.StatusNotFound, chat(2, v).Code, v)
	}
	require.NotEqual(t, http.StatusNotFound, chat(1, "granted-x-thinking").Code, "the holder's variants follow the code")

	// The root aliases are covered by the same wrapper.
	w = grantsCall(r, 2, http.MethodPost, "/chat/completions", `{"model":"granted-x","messages":[]}`)
	require.Equal(t, http.StatusNotFound, w.Code)

	// A revoke applies to the next request.
	src.mu.Lock()
	src.users[1] = []string{"pub-a"}
	src.mu.Unlock()
	require.Equal(t, http.StatusNotFound, chat(1, "granted-x").Code)
}

func TestGatexGrantsFilterTheRealModelList(t *testing.T) {
	installRoutesGrants(t, &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{
		1: {"pub-a", "granted-x"},
		2: {"pub-a"},
	}})
	r := grantsRouter(t)
	ids := func(user int64) []string {
		w := grantsCall(r, user, http.MethodGet, "/v1/models", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var resp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		out := []string{}
		for _, m := range resp.Data {
			out = append(out, m.ID)
		}
		return out
	}
	require.ElementsMatch(t, []string{"pub-a", "granted-x"}, ids(1))
	require.Equal(t, []string{"pub-a"}, ids(2))
}

func TestGatexGrantsNotReadyIs503(t *testing.T) {
	installRoutesGrants(t, &routesGrantSource{group: grantsPublicGroupID, ready: false})
	r := grantsRouter(t)
	w := grantsCall(r, 1, http.MethodPost, "/v1/chat/completions", `{"model":"pub-a","messages":[]}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}

func TestGatexGrantsStaleGroupIDStillProjects(t *testing.T) {
	// The snapshot knows another id (the group was recreated): the group under
	// the public name is still projected, never passed through.
	installRoutesGrants(t, &routesGrantSource{group: 999, ready: true, users: map[int64][]string{2: {"pub-a"}}})
	r := grantsRouter(t)
	w := grantsCall(r, 2, http.MethodPost, "/v1/chat/completions", `{"model":"granted-x","messages":[]}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
}

func TestGatexPublicGroupRefusesTheAntigravityRoutes(t *testing.T) {
	// The routes forced to one platform skip the composite route check, so the
	// public group is refused there, the holder of a code included. (The
	// /v1beta chains authenticate through the Google key reader this router
	// cannot stand up; middleware's gatex_unserved_endpoints_test covers them
	// on the same wrapped allowlist.)
	installRoutesGrants(t, &routesGrantSource{group: grantsPublicGroupID, ready: true, users: map[int64][]string{1: {"pub-a", "granted-x"}}})
	r := grantsRouter(t)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/antigravity/v1/messages", `{"model":"granted-x","messages":[]}`},
		{http.MethodPost, "/antigravity/v1/messages", `{"model":"pub-a","messages":[]}`},
		{http.MethodPost, "/antigravity/v1/messages/count_tokens", `{"model":"pub-a","messages":[]}`},
		{http.MethodGet, "/antigravity/v1/models", ``},
	} {
		w := grantsCall(r, 1, c.method, c.path, c.body)
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s: %s", c.method, c.path, w.Body.String())
		require.Contains(t, w.Body.String(), "Model is not available for this group")
	}
}

func TestGatexGrantsWithoutASourceTheGatewayRefuses(t *testing.T) {
	servermiddleware.SetGatexModelGrantSource(nil)
	r := grantsRouter(t)
	w := grantsCall(r, 1, http.MethodPost, "/v1/chat/completions", `{"model":"pub-a","messages":[]}`)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
}
