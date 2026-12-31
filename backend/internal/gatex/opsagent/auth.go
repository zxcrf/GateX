package opsagent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/SummerTea/agentkit"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	// RoleAdmin identifies an upstream admin actor inside AgentKit.
	RoleAdmin = "admin"
	// RolePlatformAdmin strictly authorizes GateX platform-admin tools and overrides.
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

// PlatformChecker verifies genuine GateX platform administrators (authsvc.Service).
type PlatformChecker interface {
	IsPlatformAdminRow(ctx context.Context, native *service.User) (bool, error)
}

// ScopeLookup checks active GateX membership and team metadata (*store.Store).
type ScopeLookup interface {
	GetActiveScopeByNativeUserID(ctx context.Context, nativeUserID int64) (*domain.MemberDetail, error)
}

// AuthDeps bundles the collaborators required to enforce platform-admin-only access.
type AuthDeps struct {
	Tokens   TokenValidator
	Users    UserLoader
	Platform PlatformChecker
	Scope    ScopeLookup
}

// NewActorResolver builds a fail-closed ActorResolver that admits ONLY active GateX
// platform administrators authenticating with a valid, unrevoked upstream JWT.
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
			return agentkit.Actor{}, fmt.Errorf("opsagent: load user: %w", err)
		}
		if user == nil || !user.IsActive() || claims.TokenVersion != user.TokenVersion {
			return agentkit.Actor{}, agentkit.ErrUnauthenticated
		}

		if user.Role != service.RoleAdmin {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}
		genuine, err := deps.Platform.IsPlatformAdminRow(ctx, user)
		if err != nil {
			return agentkit.Actor{}, fmt.Errorf("opsagent: verify platform admin: %w", err)
		}
		if !genuine {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}

		detail, err := deps.Scope.GetActiveScopeByNativeUserID(ctx, user.ID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return agentkit.Actor{}, agentkit.ErrForbidden
			}
			return agentkit.Actor{}, fmt.Errorf("opsagent: load scope: %w", err)
		}
		if detail == nil || detail.Status != domain.StatusActive || detail.User.Status != domain.StatusActive {
			return agentkit.Actor{}, agentkit.ErrForbidden
		}

		return agentkit.Actor{
			ID:    fmt.Sprintf("gatex:user:%d", user.ID),
			Name:  actorDisplayName(detail, user),
			Roles: []string{RoleAdmin, RolePlatformAdmin},
			Meta: map[string]string{
				"email":          user.Email,
				"native_user_id": strconv.FormatInt(user.ID, 10),
				"gatex_user_id":  strconv.FormatInt(detail.GatexUserID, 10),
				"member_id":      strconv.FormatInt(detail.ID, 10),
				"team_code":      detail.Team.Code,
			},
		}, nil
	}
}

func actorDisplayName(detail *domain.MemberDetail, user *service.User) string {
	for _, candidate := range []string{detail.User.DisplayName, user.Username, detail.User.Email, user.Email} {
		if trimmed := strings.TrimSpace(candidate); trimmed != "" {
			return trimmed
		}
	}
	return fmt.Sprintf("admin-%d", user.ID)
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

func actorMetaInt64(actor agentkit.Actor, key string) (int64, bool) {
	raw := strings.TrimSpace(actor.Meta[key])
	if raw == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}
