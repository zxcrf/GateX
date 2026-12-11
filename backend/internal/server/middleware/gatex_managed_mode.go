package middleware

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
)

// GateX 平台托管模式 (#59, internal/gatex/managedmode) on upstream's user
// routes. While the switch is on, the self-service writes below are refused
// for everybody but the platform administrator; everything else on these
// routes stays open (profile, keys and usage reads, password change, TOTP,
// passkeys, announcements read). The API key writes (/keys) are held in
// upstream's key service instead (service.GatexAPIKeyWriteGuard), which the
// management MCP reaches as well.

// GatexSelfServiceCheck decides whether the upstream user userID may make a
// self-service write now. A non-nil error refuses the request and is rendered
// as it is (403 GATEX_MANAGED_MODE).
type GatexSelfServiceCheck func(ctx context.Context, userID int64) error

var gatexSelfServiceCheck atomic.Pointer[GatexSelfServiceCheck]

// SetGatexSelfServiceCheck installs the check (nil removes it). It is read on
// every request, so it may be set after the routes are built.
func SetGatexSelfServiceCheck(f GatexSelfServiceCheck) {
	if f == nil {
		gatexSelfServiceCheck.Store(nil)
		return
	}
	gatexSelfServiceCheck.Store(&f)
}

// GatexManagedRoute is one held route, relative to the user routes' base
// (/api/v1): its method and gin route template.
type GatexManagedRoute struct{ Method, Path string }

// GatexManagedRoutes are the self-service writes of upstream's user routes
// that managed mode holds (routes/user.go).
var GatexManagedRoutes = []GatexManagedRoute{
	// The display name (and the profile's other fields: avatar, balance notice).
	{http.MethodPut, "/user"},
	// Email binding and unbinding, and every other account binding.
	{http.MethodPost, "/user/account-bindings/email/send-code"},
	{http.MethodPost, "/user/account-bindings/email"},
	{http.MethodDelete, "/user/account-bindings/:provider"},
	{http.MethodPost, "/user/auth-identities/bind/start"},
	// The notify email.
	{http.MethodPost, "/user/notify-email/send-code"},
	{http.MethodPost, "/user/notify-email/verify"},
	{http.MethodPut, "/user/notify-email/toggle"},
	{http.MethodDelete, "/user/notify-email"},
	// Invite quota moved out.
	{http.MethodPost, "/user/aff/transfer"},
	// MCP access granted and revoked.
	{http.MethodPost, "/user/mcp/authorize"},
	{http.MethodDelete, "/user/mcp/grants/:id"},
	// Redeem codes.
	{http.MethodPost, "/redeem"},
}

// GatexManagedModeGuard holds the routes of GatexManagedRoutes under base (the
// user routes' group path, /api/v1). It runs after the JWT middleware; with no
// check installed, or no authenticated caller, it lets the request through to
// what follows (which refuses an unauthenticated one).
func GatexManagedModeGuard(base string) gin.HandlerFunc {
	held := make(map[string]map[string]bool, 4)
	for _, r := range GatexManagedRoutes {
		if held[r.Method] == nil {
			held[r.Method] = map[string]bool{}
		}
		held[r.Method][base+r.Path] = true
	}
	return func(c *gin.Context) {
		if !held[c.Request.Method][c.FullPath()] {
			c.Next()
			return
		}
		f := gatexSelfServiceCheck.Load()
		sub, ok := GetAuthSubjectFromContext(c)
		if f == nil || !ok {
			c.Next()
			return
		}
		if err := (*f)(c.Request.Context(), sub.UserID); err != nil {
			response.ErrorFrom(c, err)
			c.Abort()
			return
		}
		c.Next()
	}
}
