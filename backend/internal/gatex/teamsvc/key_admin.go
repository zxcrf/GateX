package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// KeyUpdate is what the platform administrator changes on a member's key. A
// nil field is left as it is; an empty IP list clears that list.
type KeyUpdate struct {
	Name    *string
	GroupID *int64
	Quota   *float64
	// ExpiresAt sets the expiry; ClearExpiration removes it (never expires).
	// They are exclusive.
	ExpiresAt       *time.Time
	ClearExpiration bool
	IPWhitelist     *[]string
	IPBlacklist     *[]string
	RateLimit5h     *float64
	RateLimit1d     *float64
	RateLimit7d     *float64
}

// KeyChange describes a write to a key for the audit log: which fields the
// request set, and the IP lists before and after. It never carries the key's
// value.
type KeyChange struct {
	KeyID    int64
	MemberID int64
	// Fields lists the fields the request set, in a fixed order.
	Fields                              []string
	IPWhitelistBefore, IPWhitelistAfter []string
	IPBlacklistBefore, IPBlacklistAfter []string
}

// Field names of KeyChange.Fields (the JSON names of the admin endpoint).
const (
	KeyFieldName        = "name"
	KeyFieldGroup       = "group_id"
	KeyFieldQuota       = "quota"
	KeyFieldExpiresAt   = "expires_at"
	KeyFieldIPWhitelist = "ip_whitelist"
	KeyFieldIPBlacklist = "ip_blacklist"
	KeyFieldRateLimit5h = "rate_limit_5h"
	KeyFieldRateLimit1d = "rate_limit_1d"
	KeyFieldRateLimit7d = "rate_limit_7d"
)

func (u KeyUpdate) fields() []string {
	var out []string
	add := func(set bool, name string) {
		if set {
			out = append(out, name)
		}
	}
	add(u.Name != nil, KeyFieldName)
	add(u.GroupID != nil, KeyFieldGroup)
	add(u.Quota != nil, KeyFieldQuota)
	add(u.ExpiresAt != nil || u.ClearExpiration, KeyFieldExpiresAt)
	add(u.IPWhitelist != nil, KeyFieldIPWhitelist)
	add(u.IPBlacklist != nil, KeyFieldIPBlacklist)
	add(u.RateLimit5h != nil, KeyFieldRateLimit5h)
	add(u.RateLimit1d != nil, KeyFieldRateLimit1d)
	add(u.RateLimit7d != nil, KeyFieldRateLimit7d)
	return out
}

// memberKey resolves a key to the member row that owns it, for the platform
// administrator's key writes. Scope first, then the platform rule, as in
// CreateMemberKey: a key that does not exist, that belongs to no member row,
// or whose member is outside the actor's scope is domain.ErrNotFound for every
// actor; a team admin with the key in scope gets ErrPlatformOnly.
func (s *Service) memberKey(ctx context.Context, a Actor, keyID int64) (*service.APIKey, *domain.MemberDetail, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, nil, err
	}
	key, err := s.d.APIKeys.GetByID(ctx, keyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return nil, nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	owner, err := s.st.GetMemberByNativeUserIDRaw(ctx, key.UserID)
	if err != nil {
		return nil, nil, notFound(err) // not a member row's key: not GateX's to touch
	}
	md, err := s.memberInScope(ctx, a, owner.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := a.requirePlatform(); err != nil {
		return nil, nil, err
	}
	if s.d.KeyImporter == nil {
		return nil, nil, ErrKeyImportUnavailable
	}
	return key, md, nil
}

// UpdateMemberKey changes a member's key (platform administrator only): name,
// group, quota, expiry, IP whitelist and blacklist, and the three rate limits.
// Never the status (SetKeyStatus) and never the value.
//
// The write is upstream's own key update (APIKeyService.Update) on behalf of
// the key's owner row: the same validation (IP patterns, numeric limits, the
// group rule judged for the OWNER), the same field mask, the same re-activation
// of an exhausted or expired key that gets room again, and the same auth-cache
// invalidation. The auth cache entry is dropped once more here: the IP lists
// live in the gateway's auth snapshot, and a change must hold on the next
// request, not when the entry expires.
//
// The key of a removed member is not changed (domain.ErrInvalidState).
func (s *Service) UpdateMemberKey(ctx context.Context, a Actor, keyID int64, in KeyUpdate) (*KeyView, *KeyChange, error) {
	fields := in.fields()
	if len(fields) == 0 {
		return nil, nil, fmt.Errorf("%w: nothing to change", ErrInvalidInput)
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || utf8.RuneCountInString(name) > 100 || !utf8.ValidString(name) {
			return nil, nil, fmt.Errorf("%w: name must be 1 to 100 characters", ErrInvalidInput)
		}
		in.Name = &name
	}
	if in.GroupID != nil && *in.GroupID <= 0 {
		return nil, nil, fmt.Errorf("%w: group_id must be a group", ErrInvalidInput)
	}
	if in.ExpiresAt != nil && in.ClearExpiration {
		return nil, nil, fmt.Errorf("%w: expires_at is either set or cleared", ErrInvalidInput)
	}
	for _, v := range []*float64{in.Quota, in.RateLimit5h, in.RateLimit1d, in.RateLimit7d} {
		if v != nil && !validKeyLimit(*v) {
			return nil, nil, fmt.Errorf("%w: limits must be finite and not negative", ErrInvalidInput)
		}
	}
	key, md, err := s.memberKey(ctx, a, keyID)
	if err != nil {
		return nil, nil, err
	}
	if md.Status == domain.StatusRemoved {
		return nil, nil, fmt.Errorf("%w: the member is removed", domain.ErrInvalidState)
	}
	change := &KeyChange{KeyID: key.ID, MemberID: md.ID, Fields: fields,
		IPWhitelistBefore: orEmpty(key.IPWhitelist), IPBlacklistBefore: orEmpty(key.IPBlacklist)}
	req := service.UpdateAPIKeyRequest{Name: in.Name, GroupID: in.GroupID, Quota: in.Quota,
		ExpiresAt: in.ExpiresAt, ClearExpiration: in.ClearExpiration,
		IPWhitelist: in.IPWhitelist, IPBlacklist: in.IPBlacklist,
		RateLimit5h: in.RateLimit5h, RateLimit1d: in.RateLimit1d, RateLimit7d: in.RateLimit7d}
	if _, err := s.d.KeyImporter.Update(withPlatformKeyWrite(ctx), key.ID, key.UserID, req); err != nil {
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			return nil, nil, domain.ErrNotFound
		}
		return nil, nil, err
	}
	s.invalidateKey(ctx, key.Key)
	v, err := s.freshKeyView(ctx, keyID, md)
	if err != nil {
		return nil, nil, err
	}
	change.IPWhitelistAfter, change.IPBlacklistAfter = slices.Clone(v.IPWhitelist), slices.Clone(v.IPBlacklist)
	return v, change, nil
}

// DeleteMemberKey deletes a member's key (platform administrator only), through
// upstream's own key delete on behalf of the owner row (soft delete with a
// tombstone value, deletion audit row, auth-cache invalidation). An
// administrative lock does not stop it: the lock holds the key's owner, not the
// platform administrator; its row stays behind as an inert orphan (gatex_0004).
// The answer is the key as it was before the delete.
func (s *Service) DeleteMemberKey(ctx context.Context, a Actor, keyID int64) (*KeyView, error) {
	key, md, err := s.memberKey(ctx, a, keyID)
	if err != nil {
		return nil, err
	}
	locked, err := s.st.LockedKeys(ctx, []int64{key.ID})
	if err != nil {
		return nil, err
	}
	v := keyView(key)
	v.setMember(md)
	v.AdminLocked = locked[key.ID]
	if err := s.d.KeyImporter.Delete(withPlatformKeyWrite(ctx), key.ID, key.UserID); err != nil {
		if errors.Is(err, service.ErrAPIKeyNotFound) {
			return nil, domain.ErrNotFound
		}
		return nil, err
	}
	s.invalidateKey(ctx, key.Key)
	return &v, nil
}

// invalidateKey drops a key's auth-cache entry even if the request is gone.
func (s *Service) invalidateKey(ctx context.Context, value string) {
	cctx, cancel := detach(ctx)
	defer cancel()
	s.d.AuthCache.InvalidateAuthCacheByKey(cctx, value)
}

// freshKeyView reads a key back as it is stored now.
func (s *Service) freshKeyView(ctx context.Context, keyID int64, md *domain.MemberDetail) (*KeyView, error) {
	fresh, err := s.d.APIKeys.GetByID(ctx, keyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	locked, err := s.st.LockedKeys(ctx, []int64{keyID})
	if err != nil {
		return nil, err
	}
	v := keyView(fresh)
	v.setMember(md)
	v.AdminLocked = locked[keyID]
	return &v, nil
}
