//go:build unit

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type noCaptcha struct{}

func (noCaptcha) Info(context.Context) CaptchaInfo                           { return CaptchaInfo{} }
func (noCaptcha) Verify(context.Context, service.CaptchaProof, string) error { return nil }

// The person routes sit behind the same chain as their neighbours, in the same
// order: admin auth, limiter, audit, compliance, scope. The compliance stand-in
// stops every request, so no handler (and no service) runs.
func TestAdminPeopleRoutesShareTheAdminChain(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var trail []string
	step := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) { trail = append(trail, name+" "+c.Request.Method+" "+c.FullPath()) }
	}
	pass := func(c *gin.Context) { c.Next() }
	api, err := New(Deps{
		Auth: &authsvc.Service{}, Team: &teamsvc.Service{}, Usage: &usage.Service{}, RateLimits: &ratelimit.Service{},
		PortalMenus: &fakePortalMenus{}, Store: &fakeScopeStore{}, Users: fakeUsers{}, Captcha: noCaptcha{}, Catalog: &catalog.Service{},
		Ready:     func() error { return nil },
		Preflight: func(context.Context) []WarningDTO { return nil },
		JWTAuth:   pass, LoginLimit: pass, Heavy: pass, BackendModeGuard: pass,
		AdminAuth: step("auth"), Global: step("limit"), AuditLog: step("audit"),
		AdminCompliance: func(c *gin.Context) {
			trail = append(trail, "compliance")
			c.AbortWithStatus(http.StatusLocked)
		},
	})
	require.NoError(t, err)
	r := gin.New()
	api.Register(r)

	for _, rt := range []struct{ method, path, full string }{
		{"GET", "/admin/portal-menus", "/admin/portal-menus"},
		{"POST", "/admin/portal-menus", "/admin/portal-menus"},
		{"PUT", "/admin/portal-menus/7", "/admin/portal-menus/:id"},
		{"DELETE", "/admin/portal-menus/7", "/admin/portal-menus/:id"},
		{"POST", "/admin/users/7/reset-password", "/admin/users/:id/reset-password"},
		{"POST", "/admin/users/7/force-logout", "/admin/users/:id/force-logout"},
		{"GET", "/admin/users/7/memberships", "/admin/users/:id/memberships"},
		{"GET", "/admin/users", "/admin/users"},
		{"POST", "/admin/users", "/admin/users"},
		{"DELETE", "/admin/users/7", "/admin/users/:id"},
		{"GET", "/admin/rate-policies", "/admin/rate-policies"},
		{"POST", "/admin/rate-policies", "/admin/rate-policies"},
		{"PUT", "/admin/rate-policies/7", "/admin/rate-policies/:id"},
		{"DELETE", "/admin/rate-policies/7", "/admin/rate-policies/:id"},
		{"PUT", "/admin/rate-bindings", "/admin/rate-bindings"},
		{"DELETE", "/admin/rate-bindings/7", "/admin/rate-bindings/:id"},
		{"GET", "/admin/rate-limits/effective", "/admin/rate-limits/effective"},
		// Publication (catalog S2): every write is audited like the rest.
		{"POST", "/admin/catalog/models/7/publish", "/admin/catalog/models/:id/publish"},
		{"POST", "/admin/catalog/models/7/delist", "/admin/catalog/models/:id/delist"},
		{"POST", "/admin/catalog/reconcile", "/admin/catalog/reconcile"},
		{"GET", "/admin/catalog/gateway", "/admin/catalog/gateway"},
	} {
		trail = nil
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(rt.method, Prefix+rt.path, nil))
		require.Equal(t, http.StatusLocked, w.Code, rt.path)
		key := " " + rt.method + " " + Prefix + rt.full
		require.Equal(t, []string{"auth" + key, "limit" + key, "audit" + key, "compliance"}, trail, rt.path)
	}
}

// The mutating /team routes run the audit middleware before anything of GateX:
// JWT auth, backend-mode guard, limiter, audit, then the scope (which refuses
// here, as nothing authenticated the request).
func TestTeamMutationsAreAudited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var trail []string
	step := func(name string) gin.HandlerFunc {
		return func(c *gin.Context) { trail = append(trail, name+" "+c.Request.Method+" "+c.FullPath()) }
	}
	pass := func(c *gin.Context) { c.Next() }
	api, err := New(Deps{
		Auth: &authsvc.Service{}, Team: &teamsvc.Service{}, Usage: &usage.Service{}, RateLimits: &ratelimit.Service{},
		PortalMenus: &fakePortalMenus{}, Store: &fakeScopeStore{}, Users: fakeUsers{}, Captcha: noCaptcha{},
		Ready:     func() error { return nil },
		Preflight: func(context.Context) []WarningDTO { return nil },
		AdminAuth: pass, LoginLimit: pass, Heavy: pass, AdminCompliance: pass,
		JWTAuth: step("auth"), BackendModeGuard: step("mode"), Global: step("limit"), AuditLog: step("audit"),
	})
	require.NoError(t, err)
	r := gin.New()
	api.Register(r)
	for _, rt := range []struct{ method, path, full string }{
		{"PATCH", "/team/keys/7", "/team/keys/:id"},
		{"PATCH", "/team/members/7/limits", "/team/members/:id/limits"},
		{"PATCH", "/team/members/7", "/team/members/:id"},
	} {
		trail = nil
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(rt.method, Prefix+rt.path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, rt.path)
		key := " " + rt.method + " " + Prefix + rt.full
		require.Equal(t, []string{"auth" + key, "mode" + key, "limit" + key, "audit" + key}, trail, rt.path)
	}
}

// A forced logout that could not finish answers 500 with the report; the report
// names the rows by a fixed code and never carries the service's error text.
func TestPersonLogoutReportNeverCarriesRawText(t *testing.T) {
	res := &teamsvc.PersonLogoutResult{Memberships: 1, AdminRowUntouched: true, Failed: []teamsvc.RowFailure{
		{MemberID: 4, NativeUserID: 44, Reason: pgText},
	}}
	w := runFail(fmt.Errorf("%w: 1 row(s) failed, first: %s", teamsvc.ErrLogoutIncomplete, pgText), toPersonLogout(res))
	require.Equal(t, 500, w.Code)
	okBody, err := json.Marshal(toPersonLogout(res))
	require.NoError(t, err)
	for name, body := range map[string]string{"500": w.Body.String(), "200": string(okBody)} {
		require.NotContains(t, body, "duplicate key", name)
		require.NotContains(t, body, "hunter2", name)
		require.NotContains(t, body, "10.0.0.5", name)
		require.Contains(t, body, `"member_id":4`, name)
		require.Contains(t, body, `"reason":"`+FailureLogout+`"`, name)
		require.Contains(t, body, `"admin_row_untouched":true`, name)
		require.Contains(t, body, `"sessions_revoked":false`, name)
	}
	require.Contains(t, w.Body.String(), ReasonLogoutIncomplete)

	// No failures: an empty list, not null.
	clean, err := json.Marshal(toPersonLogout(&teamsvc.PersonLogoutResult{SessionsRevoked: true, Memberships: 2}))
	require.NoError(t, err)
	require.JSONEq(t, `{"sessions_revoked":true,"memberships":2,"admin_row_untouched":false,"failed":[]}`, string(clean))
}
