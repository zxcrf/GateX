package sandbox

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/SummerTea/agentkit"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Roles carried by an authenticated platform administrator.
const (
	RoleAdmin         = "admin"
	RolePlatformAdmin = "platform_admin"
)

// TokenValidator validates an upstream Bearer JWT (*service.AuthService).
type TokenValidator interface {
	ValidateToken(tokenString string) (*service.JWTClaims, error)
}

// UserLoader loads the native upstream user row (service.UserRepository).
type UserLoader interface {
	GetByID(ctx context.Context, id int64) (*service.User, error)
}

// PlatformChecker verifies genuine GateX platform administrators.
type PlatformChecker interface {
	IsPlatformAdminRow(ctx context.Context, native *service.User) (bool, error)
}

// ScopeLookup checks active GateX membership (*store.Store).
type ScopeLookup interface {
	GetActiveScopeByNativeUserID(ctx context.Context, nativeUserID int64) (*domain.MemberDetail, error)
}

// AuthDeps are the collaborators of the fail-closed resolver.
type AuthDeps struct {
	Tokens   TokenValidator
	Users    UserLoader
	Platform PlatformChecker
	Scope    ScopeLookup
}

// NewActorResolver builds the fail-closed ActorResolver of the sandbox agent:
// only an active GateX platform administrator presenting a valid, unrevoked
// upstream JWT is admitted. Every other outcome is ErrUnauthenticated (401) or
// ErrForbidden (403).
func NewActorResolver(deps AuthDeps) agentkit.ActorResolver {
	return func(ctx context.Context, r *http.Request) (agentkit.Actor, error) {
		if r == nil || deps.Tokens == nil || deps.Users == nil || deps.Platform == nil || deps.Scope == nil {
			return agentkit.Actor{}, agentkit.ErrUnauthenticated
		}
		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok || strings.HasPrefix(token, session.TokenPrefix) || len(token) > 4096 {
			return agentkit.Actor{}, agentkit.ErrUnauthenticated
		}
		claims, err := deps.Tokens.ValidateToken(token)
		if err != nil || claims == nil || claims.UserID <= 0 {
			return agentkit.Actor{}, agentkit.ErrUnauthenticated
		}
		user, err := deps.Users.GetByID(ctx, claims.UserID)
		if err != nil {
			if errors.Is(err, service.ErrUserNotFound) {
				return agentkit.Actor{}, agentkit.ErrUnauthenticated
			}
			return agentkit.Actor{}, err
		}
		if user == nil || !user.IsActive() || claims.TokenVersion != user.TokenVersion {
			return agentkit.Actor{}, agentkit.ErrUnauthenticated
		}
		if user.Role != service.RoleAdmin {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}
		genuine, err := deps.Platform.IsPlatformAdminRow(ctx, user)
		if err != nil {
			return agentkit.Actor{}, err
		}
		if !genuine {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}
		detail, err := deps.Scope.GetActiveScopeByNativeUserID(ctx, user.ID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return agentkit.Actor{}, agentkit.ErrForbidden
			}
			return agentkit.Actor{}, err
		}
		if detail == nil || detail.Status != domain.StatusActive || detail.User.Status != domain.StatusActive {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}
		return agentkit.Actor{
			ID:    actorID(user.ID),
			Name:  actorDisplayName(detail, user),
			Roles: []string{RoleAdmin, RolePlatformAdmin},
			Meta: map[string]string{
				"email":          user.Email,
				"native_user_id": strconv.FormatInt(user.ID, 10),
				"gatex_user_id":  strconv.FormatInt(detail.GatexUserID, 10),
			},
		}, nil
	}
}

func actorID(nativeUserID int64) string {
	return "gatex:user:" + strconv.FormatInt(nativeUserID, 10)
}

func actorDisplayName(detail *domain.MemberDetail, user *service.User) string {
	for _, candidate := range []string{detail.User.DisplayName, user.Username, detail.User.Email, user.Email} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return "admin-" + strconv.FormatInt(user.ID, 10)
}

func bearerToken(header string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

func actorHasRole(actor agentkit.Actor, role string) bool {
	for _, r := range actor.Roles {
		if r == role {
			return true
		}
	}
	return false
}
