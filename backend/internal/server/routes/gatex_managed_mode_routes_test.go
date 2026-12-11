package routes

// GateX 平台托管模式 on the real user routes (RegisterUserRoutes, with the
// marked GATEX-HOOK line): every held route exists, and the guard is in its
// chain after the JWT middleware.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/handler"
	servermiddleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
)

func TestGatexManagedModeGuardOnTheUserRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	chains := map[string][]string{}
	// The JWT middleware records the chain of the route and stops the request
	// (the handlers here are not built).
	jwtAuth := servermiddleware.JWTAuthMiddleware(func(c *gin.Context) {
		chains[c.Request.Method+" "+c.FullPath()] = c.HandlerNames()
		servermiddleware.AbortWithError(c, http.StatusUnauthorized, "UNAUTHORIZED", "Authorization required")
	})
	auditLog := servermiddleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() })
	h := &handler.Handlers{MCPOAuth: &handler.MCPOAuthHandler{}}
	RegisterUserRoutes(router.Group("/api/v1"), h, jwtAuth, auditLog, nil, nil)

	routes := map[string]bool{}
	for _, r := range router.Routes() {
		routes[r.Method+" "+r.Path] = true
	}
	for _, rt := range servermiddleware.GatexManagedRoutes {
		key := rt.Method + " /api/v1" + rt.Path
		require.True(t, routes[key], "%s is held but is not a user route (renamed upstream?)", key)

		path := strings.ReplaceAll(strings.ReplaceAll("/api/v1"+rt.Path, ":id", "3"), ":provider", "email")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(rt.Method, path, nil))
		require.Equal(t, http.StatusUnauthorized, w.Code, key)
		chain := chains[key]
		jwt, guard := -1, -1
		for i, name := range chain {
			switch {
			case strings.Contains(name, "GatexManagedModeGuard"):
				guard = i
			case strings.Contains(name, "TestGatexManagedModeGuardOnTheUserRoutes"):
				if jwt < 0 {
					jwt = i
				}
			}
		}
		require.GreaterOrEqual(t, guard, 0, "%s: the managed-mode guard is not in the chain", key)
		require.Less(t, jwt, guard, "%s: the guard runs after the JWT middleware", key)
	}
}
