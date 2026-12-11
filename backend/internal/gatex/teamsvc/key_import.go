package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// KeyImporter is upstream's API key service (*service.APIKeyService), the one
// path every write to a member's key goes through, the platform
// administrator's included:
//   - Create is the path a member's own "create key" takes (format check, group
//     check, duplicate check, auth-cache invalidation);
//   - GetByKey finds a key by its value;
//   - Update and Delete are the member's own key update and delete, called with
//     the owner's upstream row (same validation, field mask, auth-cache
//     invalidation and soft delete).
type KeyImporter interface {
	Create(ctx context.Context, userID int64, req service.CreateAPIKeyRequest) (*service.APIKey, error)
	GetByKey(ctx context.Context, key string) (*service.APIKey, error)
	Update(ctx context.Context, id int64, userID int64, req service.UpdateAPIKeyRequest) (*service.APIKey, error)
	Delete(ctx context.Context, id int64, userID int64) error
}

// ErrKeyImportUnavailable: the module was built without a KeyImporter.
var ErrKeyImportUnavailable = errors.New("teamsvc: key import is not available")

// platformKeyWriteKey marks a context as a write the platform administrator
// makes to a member's key through GateX's own admin endpoints (CreateMemberKey,
// UpdateMemberKey, DeleteMemberKey). The GateX guards installed into upstream's
// key service (NewKeyDeleteGuard here, and the managed-mode write guard) let
// such a write through: they exist to hold the key's OWNER, not the platform
// administrator. Only this package sets it, and only after requirePlatform.
type platformKeyWriteKey struct{}

func withPlatformKeyWrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, platformKeyWriteKey{}, true)
}

// IsPlatformKeyWrite reports whether ctx carries a platform administrator's
// key write made through GateX's admin endpoints (see withPlatformKeyWrite).
func IsPlatformKeyWrite(ctx context.Context) bool {
	v, _ := ctx.Value(platformKeyWriteKey{}).(bool)
	return v
}

// MaxImportKeyLen bounds an imported key value: the longest credential the
// gateway's key authentication accepts, which upstream's custom-key check
// (service.APIKeyService.ValidateCustomKey) enforces as well.
const MaxImportKeyLen = service.MaxAPIKeyCredentialBytes

// ImportKeyInput is one key the platform administrator creates for a member:
// carried over from another system with its value, or with a value the server
// generates.
type ImportKeyInput struct {
	MemberID int64
	Name     string
	// Key is the plaintext value the callers already use. Empty: the server
	// generates one (CreateMemberKey answers it once; ImportKey requires it).
	Key     string
	GroupID int64
	// Quota is the key's spending cap (0 = none), in the gateway's balance unit.
	Quota float64

	// The optional settings below are applied only when the key is created; a
	// repeated import of a key the member already holds changes nothing.

	// ExpiresAt is when the key stops working (nil = never). Must lie ahead.
	ExpiresAt *time.Time
	// IPWhitelist and IPBlacklist are single addresses or CIDRs (upstream's
	// rules, ip.ValidateIPPatterns).
	IPWhitelist []string
	IPBlacklist []string
	// Cost limits per rolling window (0 = none).
	RateLimit5h, RateLimit1d, RateLimit7d float64
	// Models limits the key to these catalog codes (and their aliases) within
	// what its member may call (key_models.go). Empty: not limited. Every code
	// must be a published model the member may call now.
	Models []string
}

// CreatedKey is the answer of CreateMemberKey.
type CreatedKey struct {
	View *KeyView
	// Created is false when the member already held the given value.
	Created bool
	// Value is the plaintext the server generated, set only when it did (the
	// input carried no Key). It is shown once, to the administrator who asked,
	// and never stored anywhere else by GateX.
	Value string
}

// ImportKey creates an API key with a given value for a member (platform
// administrator only). It exists to move keys over from another system without
// the people who use them having to change anything. It is CreateMemberKey
// with the value required.
func (s *Service) ImportKey(ctx context.Context, a Actor, in ImportKeyInput) (*KeyView, bool, error) {
	if in.Key == "" {
		return nil, false, fmt.Errorf("%w: key must be 1 to %d characters", ErrInvalidInput, MaxImportKeyLen)
	}
	r, err := s.CreateMemberKey(ctx, a, in)
	if err != nil {
		return nil, false, err
	}
	return r.View, r.Created, nil
}

// CreateMemberKey creates an API key for a member (platform administrator
// only), with a given value or one the server generates.
//
// The key is created through upstream's own key creation for the member's
// upstream row, so a given value must pass upstream's custom-key rules, the IP
// lists upstream's pattern rules, and the group must be one the member may
// bind. A key with the same given value that already belongs to the same member
// row is answered as it is (Created == false, nothing changed), so an import
// can run again; one that belongs to anybody else is service.ErrAPIKeyExists.
//
// Upstream's creation takes a lifetime in days, not a moment; an ExpiresAt is
// written right after the creation through upstream's own key update, and a
// key whose expiry could not be written is deleted again (a key must never
// outlive what the administrator asked for).
func (s *Service) CreateMemberKey(ctx context.Context, a Actor, in ImportKeyInput) (*CreatedKey, error) {
	// The order of Mint: scope first (a member out of scope reads as not found
	// for every actor), then the platform rule.
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > 100 || !utf8.ValidString(in.Name):
		return nil, fmt.Errorf("%w: name must be 1 to 100 characters", ErrInvalidInput)
	case len(in.Key) > MaxImportKeyLen:
		return nil, fmt.Errorf("%w: key must be 1 to %d characters", ErrInvalidInput, MaxImportKeyLen)
	case in.GroupID <= 0:
		return nil, fmt.Errorf("%w: group_id is required", ErrInvalidInput)
	case !validKeyLimit(in.Quota):
		return nil, fmt.Errorf("%w: quota must not be negative", ErrInvalidInput)
	case !validKeyLimit(in.RateLimit5h) || !validKeyLimit(in.RateLimit1d) || !validKeyLimit(in.RateLimit7d):
		return nil, fmt.Errorf("%w: rate limits must not be negative", ErrInvalidInput)
	case in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()):
		return nil, fmt.Errorf("%w: expires_at must lie in the future", ErrInvalidInput)
	}
	models, err := cleanKeyModels(in.Models)
	if err != nil {
		return nil, err
	}
	md, err := s.memberInScope(ctx, a, in.MemberID)
	if err != nil {
		return nil, err
	}
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	if err := requireLive(md); err != nil {
		return nil, err
	}
	if s.d.KeyImporter == nil {
		return nil, ErrKeyImportUnavailable
	}
	if models, err = s.checkKeyModels(ctx, md.NativeUserID, models); err != nil {
		return nil, err
	}
	ctx = withPlatformKeyWrite(ctx)
	view := func(k *service.APIKey) (*KeyView, error) {
		locked, err := s.st.LockedKeys(ctx, []int64{k.ID})
		if err != nil {
			return nil, err
		}
		v := keyView(k)
		v.setMember(md)
		v.AdminLocked = locked[k.ID]
		views := []KeyView{v}
		if err := s.withKeyModels(ctx, views); err != nil {
			return nil, err
		}
		return &views[0], nil
	}
	// undo removes a key just created whose settings could not all be written
	// (a key must never outlive, or reach beyond, what the administrator asked).
	undo := func(k *service.APIKey, err error) error {
		dctx, cancel := detach(ctx)
		defer cancel()
		if derr := s.d.KeyImporter.Delete(dctx, k.ID, md.NativeUserID); derr != nil {
			return fmt.Errorf("finish the new key: %w (and removing the key again failed: %v)", err, derr)
		}
		return err
	}
	if in.Key != "" {
		existing, err := s.d.KeyImporter.GetByKey(ctx, in.Key)
		switch {
		case err == nil && existing.UserID == md.NativeUserID:
			v, err := view(existing)
			if err != nil {
				return nil, err
			}
			return &CreatedKey{View: v}, nil
		case err == nil:
			return nil, service.ErrAPIKeyExists
		case !errors.Is(err, service.ErrAPIKeyNotFound):
			return nil, err
		}
	}
	group := in.GroupID
	req := service.CreateAPIKeyRequest{Name: in.Name, GroupID: &group, Quota: in.Quota,
		IPWhitelist: in.IPWhitelist, IPBlacklist: in.IPBlacklist,
		RateLimit5h: in.RateLimit5h, RateLimit1d: in.RateLimit1d, RateLimit7d: in.RateLimit7d}
	if in.Key != "" {
		value := in.Key
		req.CustomKey = &value
	}
	k, err := s.d.KeyImporter.Create(ctx, md.NativeUserID, req)
	if err != nil {
		return nil, err
	}
	if in.ExpiresAt != nil {
		at := *in.ExpiresAt
		updated, err := s.d.KeyImporter.Update(ctx, k.ID, md.NativeUserID, service.UpdateAPIKeyRequest{ExpiresAt: &at})
		if err != nil {
			return nil, undo(k, err)
		}
		k = updated
	}
	if len(models) > 0 {
		if err := s.writeKeyModels(ctx, k.ID, models, a.ownNativeID()); err != nil {
			return nil, undo(k, err)
		}
	}
	v, err := view(k)
	if err != nil {
		return nil, err
	}
	out := &CreatedKey{View: v, Created: true}
	if in.Key == "" {
		out.Value = k.Key
	}
	return out, nil
}

// validKeyLimit is upstream's rule for a key's numeric limits: finite and not
// negative (service.validateAPIKeyLimit).
func validKeyLimit(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }
