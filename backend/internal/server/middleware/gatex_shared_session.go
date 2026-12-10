package middleware

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// GatexMemberTokenPrefix starts the "access token" of a team under the sign-in
// shared with AIStack (gatex/authsvc/shared.go): the prefix and a membership id.
// It is no secret; the sign-in itself is in an HttpOnly cookie.
const GatexMemberTokenPrefix = "gxm_"

// ErrGatexMemberRefused: the request's cookie is missing or over, or the
// membership is not that person's.
var ErrGatexMemberRefused = errors.New("gatex: not signed in as this member")

// GatexMemberResolver finds the upstream user of a membership for the person
// the request's cookie signs in. Any refusal is ErrGatexMemberRefused.
type GatexMemberResolver func(c *gin.Context, memberID int64) (*service.User, error)

var gatexMemberResolver atomic.Pointer[GatexMemberResolver]

// SetGatexMemberResolver turns the shared sign-in on (nil: off). While it is on
// it is the only one: upstream's own access tokens are refused, or signing out
// would leave them working.
func SetGatexMemberResolver(r GatexMemberResolver) {
	if r == nil {
		gatexMemberResolver.Store(nil)
		return
	}
	gatexMemberResolver.Store(&r)
}

// gatexValidateToken is authService.ValidateToken, or under the shared sign-in
// its replacement. shared: the claims carry no password fingerprint to compare.
// ok is false when the answer was already written.
func gatexValidateToken(c *gin.Context, authService *service.AuthService, token string) (claims *service.JWTClaims, shared, ok bool, err error) {
	r := gatexMemberResolver.Load()
	if r == nil {
		claims, err = authService.ValidateToken(token)
		return claims, false, true, err
	}
	raw, found := strings.CutPrefix(token, GatexMemberTokenPrefix)
	id, perr := strconv.ParseInt(raw, 10, 64)
	if !found || perr != nil || id <= 0 {
		return nil, true, true, service.ErrInvalidToken
	}
	user, err := (*r)(c, id)
	if errors.Is(err, ErrGatexMemberRefused) {
		return nil, true, true, service.ErrInvalidToken
	}
	if err != nil {
		slog.Error("gatex shared sign-in lookup failed", "error", err)
		AbortWithError(c, 500, "INTERNAL_ERROR", "Failed to load user")
		return nil, true, false, nil
	}
	return &service.JWTClaims{UserID: user.ID, Email: user.Email, Role: user.Role, SessionID: token}, true, true, nil
}
