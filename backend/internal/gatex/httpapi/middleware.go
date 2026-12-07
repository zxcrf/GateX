package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type ctxKey string

const (
	keyScope        ctxKey = "gatex_scope"
	keySessionToken ctxKey = "gatex_session_token"
)

// Gate answers 503 GATEX_UNAVAILABLE on every GateX route while ready returns
// an error (e.g. the backfill found no usable admin). The rest of the server is
// unaffected.
func Gate(ready func() error) gin.HandlerFunc {
	return func(c *gin.Context) {
		if ready != nil {
			if err := ready(); err != nil {
				failReason(c, http.StatusServiceUnavailable, ReasonUnavailable, "the team system is not available")
				return
			}
		}
		c.Next()
	}
}

// NoStore keeps tokens and temporary passwords out of caches.
func NoStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("Pragma", "no-cache")
		c.Next()
	}
}

// BodyLimit caps the request body; reads past the cap fail with
// *http.MaxBytesError, which bindJSON answers with 413.
func BodyLimit(max int64) gin.HandlerFunc {
	return BodyLimitWithOverrides(max, nil)
}

// BodyLimitWithOverrides is BodyLimit with per-route caps. The key is the
// route pattern gin reports in c.FullPath() (the full path, prefix included).
// A route not in overrides keeps defaultMax.
func BodyLimitWithOverrides(defaultMax int64, overrides map[string]int64) gin.HandlerFunc {
	if defaultMax <= 0 {
		defaultMax = DefaultBodyLimit
	}
	return func(c *gin.Context) {
		max := defaultMax
		if v, ok := overrides[c.FullPath()]; ok && v > 0 {
			max = v
		}
		if c.Request.ContentLength > max {
			failReason(c, http.StatusRequestEntityTooLarge, ReasonBodyTooLarge, "request body too large")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		c.Next()
	}
}

// SessionAuth extracts the GateX session credential ("Authorization: Bearer
// gxs_..."). Anything else, in particular an upstream JWT, is a 401. The
// credential itself is validated by the service call of each handler.
func SessionAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok || !strings.HasPrefix(token, session.TokenPrefix) || len(token) > 256 {
			failReason(c, http.StatusUnauthorized, ReasonSessionInvalid, "session is invalid or expired")
			return
		}
		c.Set(string(keySessionToken), token)
		c.Next()
	}
}

func bearerToken(h string) (string, bool) {
	parts := strings.SplitN(h, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	t := strings.TrimSpace(parts[1])
	return t, t != "" && !strings.ContainsAny(t, " \t\r\n")
}

func sessionToken(c *gin.Context) string { return c.GetString(string(keySessionToken)) }

// Scope is the resolved caller of a /team or /admin request.
type Scope struct {
	Actor    teamsvc.Actor
	Platform bool
	// Detail is the caller's own live membership. For a platform admin it is
	// the root-team admin row.
	Detail *domain.MemberDetail
}

func scopeOf(c *gin.Context) Scope {
	v, _ := c.Get(string(keyScope))
	s, _ := v.(Scope)
	return s
}

// ScopeStore is the part of store.Store the scope middleware needs.
type ScopeStore interface {
	GetActiveScopeByNativeUserID(ctx context.Context, nativeUserID int64) (*domain.MemberDetail, error)
	GetTeamByCode(ctx context.Context, code string) (*domain.Team, error)
}

// GuardKeyLookup is the read-only API-key view the guard audit pages need.
// *store.Store satisfies it.
type GuardKeyLookup interface {
	KeySummariesByIDs(ctx context.Context, ids []int64) (map[int64]store.KeySummary, error)
	SearchKeys(ctx context.Context, f store.KeySearchFilter, limit int) ([]store.KeySummary, error)
}

// GuardPeople resolves the people behind the guard audit rows: the upstream user
// ids of one person (the person_id filter) and the names of a page of upstream
// user ids (the display columns). *teamsvc.Service satisfies it; the interface
// exists so the handler tests can run without a database.
type GuardPeople interface {
	// NativeUserIDsByPerson returns every upstream user id ever attached to the
	// person, purged members and deleted teams included, so the filter sees the
	// same rows the display columns resolve names for.
	NativeUserIDsByPerson(ctx context.Context, a teamsvc.Actor, gatexUserID int64) ([]int64, error)
	ResolveNativeUsers(ctx context.Context, a teamsvc.Actor, ids []int64) (*teamsvc.ResolvedNativeUsers, error)
}

// NativeUsers loads upstream user rows.
type NativeUsers interface {
	GetByID(ctx context.Context, id int64) (*service.User, error)
}

// PlatformCheck is authsvc.Service.IsPlatformAdminRow.
type PlatformCheck interface {
	IsPlatformAdminRow(ctx context.Context, native *service.User) (bool, error)
}

// ScopeResolver builds the actor of every request from the upstream identity.
// It holds no per-user cache: a demotion or disable takes effect on the next
// request.
type ScopeResolver struct {
	Store    ScopeStore
	Users    NativeUsers
	Platform PlatformCheck

	rootPath atomic.Pointer[string]
}

func (r *ScopeResolver) root(ctx context.Context) (string, error) {
	if p := r.rootPath.Load(); p != nil {
		return *p, nil
	}
	t, err := r.Store.GetTeamByCode(ctx, domain.RootCode)
	if err != nil {
		return "", err
	}
	if t.Kind != domain.KindRoot || t.Path == "" {
		return "", errors.New("gatex: root team is malformed")
	}
	p := t.Path
	r.rootPath.Store(&p)
	return p, nil
}

// resolve turns the identity left in the gin context by the upstream
// authentication middleware into a Scope. Every failure is a refusal.
func (r *ScopeResolver) resolve(c *gin.Context) (Scope, bool) {
	sub, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || sub.UserID <= 0 {
		failReason(c, http.StatusUnauthorized, "UNAUTHORIZED", "authorization required")
		return Scope{}, false
	}
	role, _ := middleware.GetUserRoleFromContext(c)
	ctx := c.Request.Context()

	if role == service.RoleAdmin {
		native, err := r.Users.GetByID(ctx, sub.UserID)
		if err != nil {
			if errors.Is(err, service.ErrUserNotFound) {
				failReason(c, http.StatusUnauthorized, "USER_NOT_FOUND", "user not found")
				return Scope{}, false
			}
			fail(c, err, nil)
			return Scope{}, false
		}
		genuine, err := r.Platform.IsPlatformAdminRow(ctx, native)
		if err != nil {
			fail(c, err, nil)
			return Scope{}, false
		}
		if !genuine {
			failReason(c, http.StatusForbidden, ReasonForbidden, "not a platform administrator")
			return Scope{}, false
		}
		rootPath, err := r.root(ctx)
		if err != nil {
			fail(c, err, nil)
			return Scope{}, false
		}
		detail, err := r.Store.GetActiveScopeByNativeUserID(ctx, native.ID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				failReason(c, http.StatusForbidden, ReasonForbidden, "not a platform administrator")
				return Scope{}, false
			}
			fail(c, err, nil)
			return Scope{}, false
		}
		return Scope{Actor: teamsvc.PlatformActor(rootPath, native.ID), Platform: true, Detail: detail}, true
	}

	detail, err := r.Store.GetActiveScopeByNativeUserID(ctx, sub.UserID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			failReason(c, http.StatusForbidden, ReasonNotMember, "no active team membership")
			return Scope{}, false
		}
		fail(c, err, nil)
		return Scope{}, false
	}
	actor, err := teamsvc.NewMemberActor(detail, role)
	if err != nil {
		fail(c, err, nil)
		return Scope{}, false
	}
	return Scope{Actor: actor, Detail: detail}, true
}

// TeamScope is the /team middleware (after the upstream JWT middleware).
func (r *ScopeResolver) TeamScope() gin.HandlerFunc {
	return func(c *gin.Context) {
		s, ok := r.resolve(c)
		if !ok {
			return
		}
		c.Set(string(keyScope), s)
		c.Next()
	}
}

// AdminScope is the /admin middleware (after the upstream admin middleware).
// Only a genuine platform admin authenticated with a JWT passes; admin API
// keys, scoped admin keys and promoted-but-unmapped admin rows are refused.
func (r *ScopeResolver) AdminScope() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetString("auth_method") != "jwt" {
			failReason(c, http.StatusForbidden, ReasonJWTRequired, "a platform administrator session is required")
			return
		}
		s, ok := r.resolve(c)
		if !ok {
			return
		}
		if !s.Platform {
			failReason(c, http.StatusForbidden, ReasonForbidden, "platform administrator only")
			return
		}
		c.Set(string(keyScope), s)
		c.Next()
	}
}

// RequireTeamAdmin lets only team admins and the platform admin through. Team
// members may use nothing but GET /team/context. The services enforce the same
// rule; this keeps endpoints that do not go through requireAdmin (usage) closed.
func RequireTeamAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		s := scopeOf(c)
		if s.Detail == nil || (!s.Platform && s.Detail.Role != domain.RoleTeamAdmin) {
			failReason(c, http.StatusForbidden, "GATEX_NOT_TEAM_ADMIN", "team administrator required")
			return
		}
		c.Next()
	}
}
