//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/catalog"
	"github.com/Wei-Shaw/sub2api/internal/gatex/ratelimit"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/usage"
)

func TestOwnCatalogRouteRequiresAuthAndHandlesMissingScope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var trail []string
	step := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) { trail = append(trail, name+" "+c.Request.Method+" "+c.FullPath()) }
	}
	pass := func(c *gin.Context) { c.Next() }

	api, err := New(Deps{
		Auth: &authsvc.Service{}, Team: &teamsvc.Service{}, Usage: &usage.Service{}, RateLimits: &ratelimit.Service{},
		PortalMenus: &fakePortalMenus{}, Store: &fakeScopeStore{}, Users: fakeUsers{}, Captcha: noCaptcha{},
		Catalog:   &catalog.Service{},
		Ready:     func() error { return nil },
		Preflight: func(context.Context) []WarningDTO { return nil },
		AdminAuth: pass, LoginLimit: pass, Heavy: pass, AdminCompliance: pass,
		JWTAuth: step("auth"), BackendModeGuard: step("mode"), Global: step("limit"), AuditLog: step("audit"),
	})
	require.NoError(t, err)
	r := gin.New()
	api.Register(r)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, Prefix+"/team/me/catalog", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	key := " GET " + Prefix + "/team/me/catalog"
	require.Equal(t, []string{"auth" + key, "mode" + key, "limit" + key, "audit" + key}, trail)

	// Handler rejects direct invocation when Scope.Detail is nil.
	w2 := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w2)
	c.Request = httptest.NewRequest(http.MethodGet, "/team/me/catalog", nil)
	api.ownCatalogModels(c)
	require.Equal(t, http.StatusUnauthorized, w2.Code)

	// Wire DTO keeps non-nil empty items slice and rate multiplier.
	raw, err := json.Marshal(ownCatalogResponse{Items: []catalog.CallableModel{}, RateMultiplier: 1.5})
	require.NoError(t, err)
	require.JSONEq(t, `{"items":[],"rate_multiplier":1.5}`, string(raw))
}
