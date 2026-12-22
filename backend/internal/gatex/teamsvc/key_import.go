package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// KeyImporter is upstream's API key service (*service.APIKeyService): Create is
// the same path a member's own "create key" takes (format check, group check,
// duplicate check, auth-cache invalidation); GetByKey finds a key by its value.
type KeyImporter interface {
	Create(ctx context.Context, userID int64, req service.CreateAPIKeyRequest) (*service.APIKey, error)
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
}

// ErrKeyImportUnavailable: the module was built without a KeyImporter.
var ErrKeyImportUnavailable = errors.New("teamsvc: key import is not available")

// MaxImportKeyLen bounds an imported key value: the longest credential the
// gateway's key authentication accepts, which upstream's custom-key check
// (service.APIKeyService.ValidateCustomKey) enforces as well.
const MaxImportKeyLen = service.MaxAPIKeyCredentialBytes

// ImportKeyInput is one key carried over from another system with its value.
type ImportKeyInput struct {
	MemberID int64
	Name     string
	// Key is the plaintext value the callers already use.
	Key     string
	GroupID int64
	// Quota is the key's spending cap (0 = none), in the gateway's balance unit.
	Quota float64
	// AllowDisabled permits importing a key onto a disabled (non-removed) member
	// or a member of a disabled team chain (platform-only; used by external sync).
	// The upstream gateway row stays disabled so inference remains blocked until
	// the member and team chain are re-enabled.
	AllowDisabled bool
}

// ImportKey creates an API key with a given value for a member (platform
// administrator only). It exists to move keys over from another system without
// the people who use them having to change anything.
//
// The key is created through upstream's own key creation for the member's
// upstream row, so the value must pass upstream's custom-key rules and the
// group must be one the member may bind. A key with the same value that already
// belongs to the same member row is answered as it is (created == false), so an
// import can run again; one that belongs to anybody else is
// service.ErrAPIKeyExists.
func (s *Service) ImportKey(ctx context.Context, a Actor, in ImportKeyInput) (*KeyView, bool, error) {
	// The order of Mint: scope first (a member out of scope reads as not found
	// for every actor), then the platform rule.
	if err := a.requireAdmin(); err != nil {
		return nil, false, err
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > 100 || !utf8.ValidString(in.Name):
		return nil, false, fmt.Errorf("%w: name must be 1 to 100 characters", ErrInvalidInput)
	case in.Key == "" || len(in.Key) > MaxImportKeyLen:
		return nil, false, fmt.Errorf("%w: key must be 1 to %d characters", ErrInvalidInput, MaxImportKeyLen)
	case in.GroupID <= 0:
		return nil, false, fmt.Errorf("%w: group_id is required", ErrInvalidInput)
	case in.Quota < 0:
		return nil, false, fmt.Errorf("%w: quota must not be negative", ErrInvalidInput)
	}
	md, err := s.memberInScope(ctx, a, in.MemberID)
	if err != nil {
		return nil, false, err
	}
	if err := a.requirePlatform(); err != nil {
		return nil, false, err
	}
	if in.AllowDisabled {
		if err := requireNotRemoved(md); err != nil {
			return nil, false, err
		}
	} else if err := requireLive(md); err != nil {
		return nil, false, err
	}
	if s.d.KeyImporter == nil {
		return nil, false, ErrKeyImportUnavailable
	}
	view := func(k *service.APIKey) (*KeyView, error) {
		locked, err := s.st.LockedKeys(ctx, []int64{k.ID})
		if err != nil {
			return nil, err
		}
		v := keyView(k)
		v.setMember(md)
		v.AdminLocked = locked[k.ID]
		return &v, nil
	}
	existing, err := s.d.KeyImporter.GetByKey(ctx, in.Key)
	switch {
	case err == nil && existing.UserID == md.NativeUserID:
		v, err := view(existing)
		return v, false, err
	case err == nil:
		return nil, false, service.ErrAPIKeyExists
	case !errors.Is(err, service.ErrAPIKeyNotFound):
		return nil, false, err
	}
	group := in.GroupID
	value := in.Key
	k, err := s.d.KeyImporter.Create(ctx, md.NativeUserID, service.CreateAPIKeyRequest{
		Name: in.Name, GroupID: &group, CustomKey: &value, Quota: in.Quota})
	if err != nil {
		return nil, false, err
	}
	v, err := view(k)
	return v, true, err
}

// requireNotRemoved rejects key import onto a removed or deleted member, user,
// or team, while allowing disabled (non-removed) members and disabled teams.
func requireNotRemoved(md *domain.MemberDetail) error {
	if (md.Status != domain.StatusActive && md.Status != domain.StatusDisabled) ||
		md.DeletedAt != nil || md.User.DeletedAt != nil || md.Team.DeletedAt != nil {
		return fmt.Errorf("%w: member is removed", domain.ErrInvalidState)
	}
	return nil
}
