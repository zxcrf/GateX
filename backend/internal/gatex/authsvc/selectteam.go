package authsvc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Wei-Shaw/sub2api/internal/gatex/session"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SelectTeamInput selects one of the caller's memberships.
type SelectTeamInput struct {
	MemberID int64
	// TOTPCode is required when the target upstream row is an admin with TOTP.
	TOTPCode string
	// PreviousRefreshToken, when it belongs to a family minted through THIS
	// session, has that family revoked after the new pair is issued.
	PreviousRefreshToken string
}

// SelectTeamResult is an ordinary upstream token pair for the member's upstream
// row plus the membership it belongs to. Native is the upstream user row; the
// HTTP layer renders it with upstream's own user DTO.
type SelectTeamResult struct {
	Tokens     *service.TokenPair
	Native     *service.User
	Membership MembershipView
}

// SelectTeam mints upstream tokens for one live membership of the session's
// person. A member id that is not the caller's, or not effectively live (member,
// person, team, every ancestor and the upstream row all active), is
// ErrMemberNotFound in both cases. Failures never invalidate the session.
func (s *Service) SelectTeam(ctx context.Context, token string, in SelectTeamInput) (*SelectTeamResult, error) {
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return nil, err
	}
	if p.user.MustChangePassword {
		return nil, ErrPasswordChangeRequired
	}
	mv, native, platform, err := s.ownMember(ctx, p, in.MemberID)
	if err != nil {
		return nil, err
	}
	if s.Shared != nil { // the second factor was asked for at login
		if !platform && s.Settings.IsBackendModeEnabled(ctx) {
			return nil, ErrBackendMode
		}
		return s.sharedTeam(in.MemberID, native, *mv), nil
	}
	if err := s.checkNativeGates(ctx, native, platform, in.TOTPCode); err != nil {
		return nil, err
	}

	familyID, err := randHex(16)
	if err != nil {
		return nil, err
	}
	// Record the family first so a concurrent revocation cannot miss it.
	if err := s.Sessions.AddFamily(ctx, token, familyID); err != nil {
		switch {
		case errors.Is(err, session.ErrNotFound):
			return nil, ErrSessionInvalid
		case errors.Is(err, session.ErrTooManyFamilies):
			return nil, ErrTooManySessions
		}
		return nil, err
	}
	if native.Role == service.RoleAdmin && !platform { // defence in depth, see above
		_ = s.Sessions.RemoveFamily(ctx, token, familyID)
		return nil, ErrMemberNotFound
	}
	pair, err := s.Auth.GenerateTokenPair(ctx, native, familyID)
	if err != nil {
		_ = s.Sessions.RemoveFamily(ctx, token, familyID)
		return nil, fmt.Errorf("authsvc: mint tokens: %w", err)
	}
	cur, err := s.Sessions.Get(ctx, token)
	if err != nil {
		// Revoked while minting: the new family must not outlive the session.
		_ = s.Auth.RevokeSessionFamily(ctx, familyID)
		if errors.Is(err, session.ErrNotFound) {
			return nil, ErrSessionInvalid
		}
		return nil, err
	}
	s.revokePrevious(ctx, token, cur, familyID, in.PreviousRefreshToken)
	return &SelectTeamResult{Tokens: pair, Native: native, Membership: *mv}, nil
}

// ownMember finds one effectively live membership of p and its upstream row
// (ErrMemberNotFound otherwise); platform: the row is the platform admin's.
func (s *Service) ownMember(ctx context.Context, p *Principal, memberID int64) (mv *MembershipView, native *service.User, platform bool, err error) {
	ds, err := s.rawMemberships(ctx, p.Person.ID)
	if err != nil {
		return nil, nil, false, err
	}
	for i := range ds {
		if ds[i].ID == memberID {
			v := membershipView(ds[i])
			mv = &v
			break
		}
	}
	if mv == nil {
		return nil, nil, false, ErrMemberNotFound
	}
	native, err = s.Users.GetByID(ctx, mv.NativeUserID)
	if errors.Is(err, service.ErrUserNotFound) {
		return nil, nil, false, ErrMemberNotFound
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("authsvc: load native row: %w", err)
	}
	if !native.IsActive() {
		return nil, nil, false, ErrMemberNotFound
	}
	platform, err = IsPlatformAdminRow(ctx, s.Store, native)
	if err != nil {
		return nil, nil, false, fmt.Errorf("authsvc: classify native row: %w", err)
	}
	if native.Role == service.RoleAdmin && !platform {
		slog.Error("gatex select-team refused: upstream row has role admin but is not a platform-admin row",
			"member_id", mv.MemberID, "native_user_id", native.ID)
		return nil, nil, false, ErrMemberNotFound
	}
	return mv, native, platform, nil
}

// checkNativeGates applies backend mode and TOTP. Only a genuine platform-admin
// row (platform) is exempt from backend mode. Any row with upstream role admin
// needs its TOTP code when TOTP is enabled, platform row or not.
func (s *Service) checkNativeGates(ctx context.Context, native *service.User, platform bool, code string) error {
	if !platform && s.Settings.IsBackendModeEnabled(ctx) {
		return ErrBackendMode
	}
	if native.Role != service.RoleAdmin {
		return nil
	}
	return s.checkTOTP(ctx, native, code)
}

func (s *Service) checkTOTP(ctx context.Context, native *service.User, code string) error {
	enabled, err := s.Totp.IsTotpEnabledForUser(ctx, native.ID)
	if err != nil {
		return fmt.Errorf("authsvc: totp status: %w", err)
	}
	if !enabled {
		return nil
	}
	if code == "" {
		return ErrTOTPRequired
	}
	switch err := s.Totp.VerifyCode(ctx, native.ID, code); {
	case err == nil:
		return nil
	case errors.Is(err, service.ErrTotpInvalidCode):
		return ErrTOTPInvalid
	default:
		return err
	}
}

// revokePrevious revokes the family of previousRefresh when, and only when, it
// is recorded in the caller's own session. Best effort: the new pair is already
// valid, so problems are logged, not returned.
func (s *Service) revokePrevious(ctx context.Context, token string, cur *session.Session, newFamily, previousRefresh string) {
	if previousRefresh == "" {
		return
	}
	data, err := s.RefreshTokens.GetRefreshToken(ctx, session.HashToken(previousRefresh))
	if err != nil || data == nil || data.FamilyID == "" || data.FamilyID == newFamily {
		return
	}
	owned := false
	for _, f := range cur.Families {
		if f == data.FamilyID {
			owned = true
			break
		}
	}
	if !owned {
		return
	}
	if err := s.Auth.RevokeSessionFamily(ctx, data.FamilyID); err != nil {
		slog.Error("gatex revoke of previous family failed", "session", cur.ID, "error", err)
		return
	}
	_ = s.Sessions.RemoveFamily(ctx, token, data.FamilyID)
}
