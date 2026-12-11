package teamsvc

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/managedmode"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// 平台托管模式 (#59, package managedmode): while the switch is on, nobody but
// the platform administrator creates, changes or deletes an API key, their own
// included. Three places hold it:
//   - upstream's key service (APIKeyService.Create, Update, Delete), through
//     the write guard installed here (InstallManagedModeGuards). It covers the
//     user-facing /api/v1/keys endpoints and every tool of the management MCP
//     that reaches them. The platform administrator's writes to a member's key
//     through GateX's own admin endpoints carry withPlatformKeyWrite and pass.
//   - SetKeyStatus: a team administrator may still switch a member's key off
//     and on (the team management stays, plan D1), but not their own.
//   - the other self-service writes of upstream's user routes, through the
//     middleware the module installs (server/middleware/gatex_managed_mode.go),
//     and GateX's own display-name change (authsvc.UpdateMe).

// PlatformUser reports whether the upstream user row nativeUserID is the
// platform administrator's (authsvc.IsPlatformAdminRow). An unknown row is not.
func PlatformUser(st *store.Store, users UserRepository) managedmode.PlatformUser {
	return func(ctx context.Context, nativeUserID int64) (bool, error) {
		u, err := users.GetByID(ctx, nativeUserID)
		if errors.Is(err, service.ErrUserNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return authsvc.IsPlatformAdminRow(ctx, st, u)
	}
}

// NewKeyWriteGuard builds the guard for service.SetGatexAPIKeyWriteGuard: while
// managed mode is on, a key write through upstream's key service is refused
// (403 GATEX_MANAGED_MODE) unless it is the platform administrator's, made
// through GateX's admin endpoints (IsPlatformKeyWrite) or on their own keys.
func NewKeyWriteGuard(g managedmode.Guard) service.GatexAPIKeyWriteGuard {
	return func(ctx context.Context, userID int64) error {
		if IsPlatformKeyWrite(ctx) {
			return nil
		}
		return g.Check(ctx, userID)
	}
}

// InstallManagedModeGuards installs the key write guard into upstream's key
// service. The wiring calls it at startup, next to the other key guards.
func InstallManagedModeGuards(g managedmode.Guard) {
	service.SetGatexAPIKeyWriteGuard(NewKeyWriteGuard(g))
}

// ownKeyHeld reports whether managed mode holds the actor's own key: on, and
// the actor is not the platform administrator.
func (s *Service) ownKeyHeld(ctx context.Context, a Actor) bool {
	return !a.platform && s.d.ManagedMode.On(ctx)
}
