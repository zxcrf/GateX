//go:build unit

package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func passthroughKeyService(user *service.User, keys map[string]*service.APIKey) *service.APIKeyService {
	repo := &stubApiKeyRepo{
		getByKey: func(ctx context.Context, key string) (*service.APIKey, error) {
			k, ok := keys[key]
			if !ok {
				return nil, service.ErrAPIKeyNotFound
			}
			clone := *k
			userClone := *user
			clone.User = &userClone
			return &clone, nil
		},
	}
	cfg := &config.Config{RunMode: config.RunModeStandard}
	return service.NewAPIKeyService(repo, nil, nil, nil, nil, nil, cfg)
}

// A fixed passthrough path records at zero cost: an empty balance does not
// gate it, while the standard entries keep the balance check and an expired
// key is still refused.
func TestAPIKeyAuthPassthroughIgnoresBalance(t *testing.T) {
	gin.SetMode(gin.TestMode)
	SetGatexFixedPassthroughPaths([]string{"/gc_tele/asr", "/qwen3/v1/embeddings"})
	t.Cleanup(func() { SetGatexFixedPassthroughPaths(nil) })

	user := &service.User{ID: 12, Role: service.RoleUser, Status: service.StatusActive, Balance: 0, Concurrency: 3}
	svc := passthroughKeyService(user, map[string]*service.APIKey{
		"pt-zero-balance": {ID: 120, UserID: user.ID, Key: "pt-zero-balance", Status: service.StatusActive},
		"pt-expired":      {ID: 121, UserID: user.ID, Key: "pt-expired", Status: service.StatusAPIKeyExpired},
	})
	cfg := &config.Config{RunMode: config.RunModeStandard}
	router := gin.New()
	router.Use(gin.HandlerFunc(NewAPIKeyAuthMiddleware(svc, nil, cfg)))
	okHandler := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) }
	router.POST("/gc_tele/asr", okHandler)
	router.POST("/qwen3/v1/embeddings", okHandler)
	router.POST("/v1/messages", okHandler)

	send := func(path, key string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("x-api-key", key)
		router.ServeHTTP(w, req)
		return w
	}
	for _, path := range []string{"/gc_tele/asr", "/qwen3/v1/embeddings"} {
		w := send(path, "pt-zero-balance")
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
	}
	require.Equal(t, http.StatusForbidden, send("/v1/messages", "pt-zero-balance").Code, "standard entries keep the balance check")
	require.Equal(t, http.StatusForbidden, send("/gc_tele/asr", "pt-expired").Code, "other key checks still apply")
}

// fakeKeyStore is an in-memory GatexKeyStore.
type fakeKeyStore struct {
	keys    map[string]*service.APIKey
	users   map[int64]*service.User
	created int
	nextID  int64
}

func (f *fakeKeyStore) GetByKey(_ context.Context, key string) (*service.APIKey, error) {
	k, ok := f.keys[key]
	if !ok {
		return nil, service.ErrAPIKeyNotFound
	}
	cp := *k
	cp.User = f.users[k.UserID]
	return &cp, nil
}

func (f *fakeKeyStore) List(_ context.Context, userID int64, _ pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	var out []service.APIKey
	for _, k := range f.keys {
		if k.UserID == userID && (filters.Status == "" || k.Status == filters.Status) &&
			(filters.GroupID == nil || (k.GroupID != nil && *k.GroupID == *filters.GroupID)) {
			out = append(out, *k)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out))}, nil
}

func (f *fakeKeyStore) Create(_ context.Context, userID int64, req service.CreateAPIKeyRequest) (*service.APIKey, error) {
	f.created++
	f.nextID++
	k := &service.APIKey{ID: 900 + f.nextID, UserID: userID, Key: fmt.Sprintf("sk-system-%d", f.nextID), Name: req.Name, GroupID: req.GroupID, Status: service.StatusAPIKeyActive}
	f.keys[k.Key] = k
	return k, nil
}

type fakeFixedAccount struct {
	userID, groupID int64
	err             error
	calls           int
}

func (a *fakeFixedAccount) Ensure(context.Context) (int64, int64, error) {
	a.calls++
	return a.userID, a.groupID, a.err
}

// A GateX key is kept (and judged as usual); no key, or one GateX does not
// know, is replaced by the system account's key, created on first need and
// replaced when it stops being usable; the call is marked as let through.
func TestGatexFixedPassthroughCaller(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const sysUser, publicGroup = int64(77), int64(5)
	store := &fakeKeyStore{
		keys: map[string]*service.APIKey{
			"sk-gatex-member":  {ID: 130, UserID: 13, Key: "sk-gatex-member", Status: service.StatusActive},
			"sk-gatex-expired": {ID: 131, UserID: 13, Key: "sk-gatex-expired", Status: service.StatusAPIKeyExpired},
		},
		users: map[int64]*service.User{sysUser: {ID: sysUser, AllowedGroups: []int64{publicGroup}}},
	}
	account := &fakeFixedAccount{userID: sysUser, groupID: publicGroup}
	SetGatexFixedPassthroughAccount(account)
	t.Cleanup(func() { SetGatexFixedPassthroughAccount(nil) })

	r := gin.New()
	var got http.Header
	var fallback bool
	r.POST("/gc_tele/asr", GatexFixedPassthroughCaller(store), func(c *gin.Context) {
		got = c.Request.Header.Clone()
		fallback = IsGatexFixedPassthroughFallback(c)
		c.Status(http.StatusNoContent)
	})
	send := func(headers map[string]string) *httptest.ResponseRecorder {
		got, fallback = nil, false
		req := httptest.NewRequest(http.MethodPost, "/gc_tele/asr", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	send(map[string]string{"Authorization": "Bearer sk-gatex-member"})
	require.Equal(t, "Bearer sk-gatex-member", got.Get("Authorization"), "a GateX key is the caller")
	require.False(t, fallback)
	send(map[string]string{"x-api-key": "sk-gatex-expired"})
	require.Equal(t, "sk-gatex-expired", got.Get("x-api-key"), "a GateX key is judged as usual, never swapped")
	require.Empty(t, got.Get("Authorization"))
	require.Zero(t, account.calls, "a GateX caller never touches the system account")

	send(nil)
	require.Equal(t, "Bearer sk-system-1", got.Get("Authorization"), "no key: the system key, created on first need")
	require.True(t, fallback)
	send(map[string]string{"Authorization": "Bearer sk-m-old-gateway-key", "x-api-key": "upstream-key"})
	require.Equal(t, "Bearer sk-system-1", got.Get("Authorization"), "an old gateway key: the same system key")
	require.Empty(t, got.Get("x-api-key"), "the caller's credential is dropped")
	require.Equal(t, 1, store.created)
	require.Equal(t, 1, account.calls, "a usable cached key does not ensure the account again")

	store.keys["sk-system-1"].Status = service.StatusAPIKeyDisabled
	send(nil)
	require.Equal(t, "Bearer sk-system-2", got.Get("Authorization"), "a disabled system key is replaced")
	delete(store.keys, "sk-system-2")
	send(nil)
	require.Equal(t, "Bearer sk-system-3", got.Get("Authorization"), "a deleted system key is replaced")
	require.Equal(t, 3, store.created)

	account.err = errors.New("the public group does not exist yet")
	delete(store.keys, "sk-system-3")
	w := send(nil)
	require.Equal(t, http.StatusServiceUnavailable, w.Code, "no system account yet: 503, never let through without a key")
	require.Nil(t, got)
}
