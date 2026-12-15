package authsvc

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/sharedsession"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// With Deps.Shared the sign-in is the one AIStack uses too (package
// sharedsession): the browser holds it in HttpOnly cookies, so the tokens GateX
// hands to its pages carry no secret. The session token is SharedSessionToken,
// and the "access token" of a team only names the membership; the cookie says
// who is calling, and every request checks that the membership is theirs.

// SharedSessionToken is the session_token of a shared sign-in. Requests must
// still send it: a header another site cannot add is what keeps the cookie from
// being used by that site.
const SharedSessionToken = "cookie"

// authenticateShared is Authenticate for a shared sign-in's access token.
func (s *Service) authenticateShared(ctx context.Context, access string) (*Principal, error) {
	id, err := s.Shared.Person(ctx, access)
	if errors.Is(err, sharedsession.ErrInvalid) {
		return nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, err
	}
	user, err := s.Store.GetUserByIDRaw(ctx, id)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, ErrSessionInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("authsvc: load person: %w", err)
	}
	if user.DeletedAt != nil || user.Status != domain.StatusActive {
		return nil, ErrSessionInvalid
	}
	return &Principal{Person: personView(user), user: user}, nil
}

// loginTOTP asks for the second factor of a platform administrator who has one.
// A shared sign-in also opens AIStack, so it cannot wait for the team selection.
func (s *Service) loginTOTP(ctx context.Context, personID int64, code string) error {
	rows, err := s.platformAdminRows(ctx, personID)
	if err != nil {
		return err
	}
	for _, u := range rows {
		if err := s.checkTOTP(ctx, u, code); err != nil {
			return err
		}
	}
	return nil
}

// ReissueShared gives the caller a new sign-in, after ChangePassword ended all.
func (s *Service) ReissueShared(ctx context.Context, access string) (*sharedsession.Tokens, error) {
	p, err := s.Authenticate(ctx, access)
	if err != nil {
		return nil, err
	}
	return s.Shared.Issue(ctx, p.Person.ID)
}

// SharedMember returns the upstream row of one of the caller's memberships.
func (s *Service) SharedMember(ctx context.Context, access string, memberID int64) (*service.User, error) {
	p, err := s.Authenticate(ctx, access)
	if err != nil {
		return nil, err
	}
	if p.user.MustChangePassword {
		return nil, ErrPasswordChangeRequired
	}
	_, native, platform, err := s.ownMember(ctx, p, memberID)
	if err != nil {
		return nil, err
	}
	if !platform && s.Settings.IsBackendModeEnabled(ctx) {
		return nil, ErrBackendMode
	}
	return native, nil
}

// sharedTeam is SelectTeam's answer for a shared sign-in.
func (s *Service) sharedTeam(memberID int64, native *service.User, mv MembershipView) *SelectTeamResult {
	return &SelectTeamResult{
		Tokens:     &service.TokenPair{AccessToken: middleware.GatexMemberTokenPrefix + strconv.FormatInt(memberID, 10)},
		Native:     native,
		Membership: mv,
	}
}
