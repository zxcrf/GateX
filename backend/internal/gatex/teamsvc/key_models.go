package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"
)

// Per-key model scope (Key 级模型限定, #58). A key with a scope may call, through
// the public groups, its member's callable models intersected with the scope's
// catalog codes and their aliases (映射); a key without one, everything its
// member may. The scope holds codes, never aliases: an alias follows the code it
// points at. Saving checks every code is a published model the member may call
// now; a later revoke takes the model from the key too (the intersection), and
// the stored scope is left as it is. Keys on other groups are never projected,
// so a scope means nothing there.

// MaxKeyModels bounds one key's scope.
const MaxKeyModels = 500

// ErrKeyModelsNotCallable: a scope names a code that is not a published model
// the key's member may call now. The *KeyModelsError carries the names.
var ErrKeyModelsNotCallable = errors.New("teamsvc: the member cannot call some of these models")

// KeyModelsError names the codes a scope was refused for.
type KeyModelsError struct{ Models []string }

func (e *KeyModelsError) Error() string {
	return fmt.Sprintf("%v: %s", ErrKeyModelsNotCallable, strings.Join(e.Models, ", "))
}

func (e *KeyModelsError) Is(target error) bool { return target == ErrKeyModelsNotCallable }

// cleanKeyModels trims, drops empty entries and repeats, and bounds the list.
// nil stays nil (no scope asked).
func cleanKeyModels(in []string) ([]string, error) {
	if in == nil {
		return nil, nil
	}
	out := make([]string, 0, len(in))
	for _, m := range in {
		m = strings.TrimSpace(m)
		if m == "" {
			continue
		}
		if utf8.RuneCountInString(m) > 200 || !utf8.ValidString(m) || strings.ContainsRune(m, 0) {
			return nil, fmt.Errorf("%w: invalid model code", ErrInvalidInput)
		}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	if len(out) > MaxKeyModels {
		return nil, fmt.Errorf("%w: at most %d models per key", ErrInvalidInput, MaxKeyModels)
	}
	return out, nil
}

// callableModels splits codes into the member's callable catalog codes (as the
// catalog writes them; matched without regard to case) and the rest.
func (s *Service) callableModels(ctx context.Context, nativeUserID int64, codes []string) (kept, outside []string, err error) {
	if len(codes) == 0 {
		return nil, nil, nil
	}
	callable, err := s.st.CallableModelCodes(ctx, nativeUserID)
	if err != nil {
		return nil, nil, err
	}
	byLower := make(map[string]string, len(callable))
	for _, c := range callable {
		byLower[strings.ToLower(c)] = c
	}
	for _, m := range codes {
		if c, ok := byLower[strings.ToLower(m)]; ok {
			if !slices.Contains(kept, c) {
				kept = append(kept, c)
			}
		} else {
			outside = append(outside, m)
		}
	}
	return kept, outside, nil
}

// checkKeyModels is the administrator's rule: every code must be callable by
// the member now, else *KeyModelsError. It answers the catalog's spelling.
func (s *Service) checkKeyModels(ctx context.Context, nativeUserID int64, codes []string) ([]string, error) {
	kept, outside, err := s.callableModels(ctx, nativeUserID, codes)
	if err != nil {
		return nil, err
	}
	if len(outside) > 0 {
		return nil, &KeyModelsError{Models: outside}
	}
	return kept, nil
}

// writeKeyModels stores a key's scope (empty removes it) and tells the
// gateway's grants snapshot, here and on the other instances.
func (s *Service) writeKeyModels(ctx context.Context, keyID int64, codes []string, by int64) error {
	if err := s.st.SetKeyModelScope(ctx, keyID, codes, by); err != nil {
		return err
	}
	s.grantsChanged(ctx)
	return nil
}

func (s *Service) grantsChanged(ctx context.Context) {
	if s.d.GrantsChanged != nil {
		s.d.GrantsChanged(ctx)
	}
}

// withKeyModels fills in the scope of each view (nil: not limited).
func (s *Service) withKeyModels(ctx context.Context, views []KeyView) error {
	if len(views) == 0 {
		return nil
	}
	ids := make([]int64, len(views))
	for i := range views {
		ids[i] = views[i].ID
	}
	scopes, err := s.st.KeyModelScopes(ctx, ids)
	if err != nil {
		return err
	}
	for i := range views {
		if m, ok := scopes[views[i].ID]; ok {
			views[i].Models = m
		}
	}
	return nil
}

// OwnKeyModels answers the scopes of the caller's own keys: key id -> codes,
// for the keys that have one. Any team identity may ask for its own.
func (s *Service) OwnKeyModels(ctx context.Context, a Actor) (map[int64][]string, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	id := a.ownNativeID()
	if id <= 0 {
		return map[int64][]string{}, nil
	}
	return s.st.UserKeyModelScopes(ctx, id)
}

// MemberCallableModels answers the catalog codes a member may call now, the
// choices of a key's model scope (platform administrator only, as the key
// writes). Sorted.
func (s *Service) MemberCallableModels(ctx context.Context, a Actor, memberID int64) ([]string, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberInScope(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	codes, err := s.st.CallableModelCodes(ctx, md.NativeUserID)
	if err != nil {
		return nil, err
	}
	slices.Sort(codes)
	return codes, nil
}

// ScopeImportedKey limits a key carried over from another system to the
// codes it could call there (platform administrator only), keeping the ones its
// member may call here and reporting the others: a carry-over keeps what it
// can instead of failing. Nothing callable leaves the key unlimited (it then
// calls what its member may) and is reported the same way. The key must be a
// member's key in the actor's scope.
func (s *Service) ScopeImportedKey(ctx context.Context, a Actor, keyID int64, codes []string) (kept, dropped []string, err error) {
	codes, err = cleanKeyModels(codes)
	if err != nil {
		return nil, nil, err
	}
	key, _, err := s.memberKey(ctx, a, keyID)
	if err != nil {
		return nil, nil, err
	}
	kept, dropped, err = s.callableModels(ctx, key.UserID, codes)
	if err != nil {
		return nil, nil, err
	}
	if len(kept) == 0 {
		return nil, dropped, nil
	}
	if err := s.writeKeyModels(ctx, key.ID, kept, a.ownNativeID()); err != nil {
		return nil, nil, err
	}
	return kept, dropped, nil
}

// dropKeyModels removes a deleted key's scope; a failure only leaves an inert
// row behind (the snapshot reads live keys only).
func (s *Service) dropKeyModels(ctx context.Context, keyID int64) {
	cctx, cancel := detach(ctx)
	defer cancel()
	if err := s.st.SetKeyModelScope(cctx, keyID, nil, 0); err != nil {
		slog.Warn("gatex: the model scope of a deleted key was not removed (it is inert)", "key_id", keyID, "error", err)
		return
	}
	s.grantsChanged(cctx)
}
