package middleware

// Tests of the GateX managed-mode guard on upstream's user routes (GateX-owned
// file).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// managedRouter mounts the guard like routes/user.go does (after the JWT
// middleware, which here sets user 7) with a stub at every held route and at
// some routes that stay open.
func managedRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	v1 := r.Group("/api/v1")
	g := v1.Group("")
	g.Use(func(c *gin.Context) { c.Set(string(ContextKeyUser), AuthSubject{UserID: 7}); c.Next() })
	g.Use(GatexManagedModeGuard(v1.BasePath()))
	ok := func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"code": 0}) }
	for _, rt := range GatexManagedRoutes {
		g.Handle(rt.Method, rt.Path, ok)
	}
	g.GET("/user/profile", ok)
	g.PUT("/user/password", ok)
	g.POST("/user/totp/enable", ok)
	g.POST("/user/passkeys/register/begin", ok)
	g.GET("/user/mcp/authorize", ok)
	g.GET("/redeem/history", ok)
	g.POST("/announcements/:id/read", ok)
	g.POST("/keys", ok) // held in the key service, not here
	return r
}

func managedCall(r *gin.Engine, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	return w
}

// concrete turns a route template into a path that matches it.
func concrete(p string) string {
	p = strings.ReplaceAll(p, ":provider", "email")
	return "/api/v1" + strings.ReplaceAll(p, ":id", "3")
}

func TestGatexManagedModeGuard(t *testing.T) {
	r := managedRouter()
	var asked []int64
	on := true
	SetGatexSelfServiceCheck(func(_ context.Context, userID int64) error {
		asked = append(asked, userID)
		if on {
			return infraerrors.Forbidden("GATEX_MANAGED_MODE", "managed")
		}
		return nil
	})
	t.Cleanup(func() { SetGatexSelfServiceCheck(nil) })

	for _, rt := range GatexManagedRoutes {
		w := managedCall(r, rt.Method, concrete(rt.Path))
		require.Equal(t, http.StatusForbidden, w.Code, "%s %s", rt.Method, rt.Path)
		var body struct {
			Code   int    `json:"code"`
			Reason string `json:"reason"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, "GATEX_MANAGED_MODE", body.Reason, "%s %s", rt.Method, rt.Path)
	}
	require.Len(t, asked, len(GatexManagedRoutes))
	require.Equal(t, int64(7), asked[0], "the caller's own row is asked about")

	// Open while on: reads, password, TOTP, passkeys, MCP consent preview, the
	// redeem history, announcements; and the key routes (the key service holds
	// those).
	asked = nil
	for _, c := range [][2]string{{"GET", "/user/profile"}, {"PUT", "/user/password"}, {"POST", "/user/totp/enable"},
		{"POST", "/user/passkeys/register/begin"}, {"GET", "/user/mcp/authorize"}, {"GET", "/redeem/history"},
		{"POST", "/announcements/3/read"}, {"POST", "/keys"}} {
		require.Equal(t, http.StatusOK, managedCall(r, c[0], "/api/v1"+c[1]).Code, "%s %s", c[0], c[1])
	}
	require.Empty(t, asked, "an open route does not even read the switch")

	// Off: everything passes.
	on = false
	for _, rt := range GatexManagedRoutes {
		require.Equal(t, http.StatusOK, managedCall(r, rt.Method, concrete(rt.Path)).Code, "%s %s", rt.Method, rt.Path)
	}

	// No check installed (a build without GateX): nothing is held.
	SetGatexSelfServiceCheck(nil)
	require.Equal(t, http.StatusOK, managedCall(r, http.MethodPost, "/api/v1/redeem").Code)
}
