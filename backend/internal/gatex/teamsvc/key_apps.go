package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// MaxKeyAppNameLen is the longest application name of a key, in characters.
const MaxKeyAppNameLen = 64

// NormalizeKeyAppName trims an application name and checks it: at most
// MaxKeyAppNameLen characters, no control characters. "" (after trimming)
// means no name.
func NormalizeKeyAppName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxKeyAppNameLen {
		return "", fmt.Errorf("%w: the application name is longer than %d characters", ErrInvalidInput, MaxKeyAppNameLen)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", fmt.Errorf("%w: the application name has control characters", ErrInvalidInput)
	}
	return name, nil
}

// SetKeyApp names the application a key belongs to (Key 应用名); "" removes
// the name. The key's owner may name their own key; an administrator may name
// the keys of the members in their scope (memberInScope, as SetKeyStatus), the
// platform administrator any member's key. Anyone else, or a key that is not a
// member's, is domain.ErrNotFound, like a key that does not exist.
//
// Once the store write succeeds the registered onKeyAppChanged callback runs:
// the application name labels cached dashboard answers, and every walk to this
// method (the key page and external sync alike) must drop them.
func (s *Service) SetKeyApp(ctx context.Context, a Actor, keyID int64, name string) (string, error) {
	if err := a.valid(); err != nil {
		return "", err
	}
	name, err := NormalizeKeyAppName(name)
	if err != nil {
		return "", err
	}
	key, err := s.d.APIKeys.GetByID(ctx, keyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if own := a.ownNativeID(); own == 0 || key.UserID != own {
		if err := a.requireAdmin(); err != nil {
			return "", domain.ErrNotFound
		}
		owner, err := s.st.GetMemberByNativeUserIDRaw(ctx, key.UserID)
		if err != nil {
			return "", notFound(err)
		}
		if _, err := s.memberInScope(ctx, a, owner.ID); err != nil {
			return "", err
		}
	}
	var by int64
	if a.member != nil {
		by = a.member.ID
	}
	if err := s.st.SetKeyApp(ctx, keyID, name, by); err != nil {
		return "", err
	}
	s.notifyKeyAppChanged()
	return name, nil
}

// SetOnKeyAppChanged installs a callback run after SetKeyApp writes a key's
// application name (both setting and clearing one). The composition root wires
// it to the dashboard cache invalidation; without it every write is a no-op.
func (s *Service) SetOnKeyAppChanged(fn func()) {
	if s == nil {
		return
	}
	s.keyAppMu.Lock()
	defer s.keyAppMu.Unlock()
	s.onKeyAppChanged = fn
}

// notifyKeyAppChanged runs the callback, if any, outside the lock: it reads a
// cache and must not be able to block a later SetOnKeyAppChanged.
func (s *Service) notifyKeyAppChanged() {
	if s == nil {
		return
	}
	s.keyAppMu.RLock()
	fn := s.onKeyAppChanged
	s.keyAppMu.RUnlock()
	if fn != nil {
		fn()
	}
}

// OwnKeyApps answers the application names of the actor's own keys.
func (s *Service) OwnKeyApps(ctx context.Context, a Actor) (map[int64]string, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	own := a.ownNativeID()
	if own == 0 {
		return map[int64]string{}, nil
	}
	return s.st.OwnKeyApps(ctx, own)
}

// withKeyApps fills the application names of listed keys.
func (s *Service) withKeyApps(ctx context.Context, keys []KeyView) error {
	ids := make([]int64, len(keys))
	for i := range keys {
		ids[i] = keys[i].ID
	}
	apps, err := s.st.KeyApps(ctx, ids)
	if err != nil {
		return err
	}
	for i := range keys {
		keys[i].AppName = apps[keys[i].ID]
	}
	return nil
}
