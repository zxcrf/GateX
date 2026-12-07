package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Person-level operations are platform only and have no target scope, so a
// team admin gets ErrPlatformOnly rather than ErrNotFound.

// cleanupTimeout bounds the follow-up work of a committed change.
const cleanupTimeout = 30 * time.Second

// detach returns a context for the steps that must still run once a change is
// committed (ending sessions, projecting rows): it ignores the caller's
// cancellation, so a client that disconnects cannot leave the change half
// applied, and is bounded by cleanupTimeout instead.
func detach(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
}

// PersonSummary is a human in the platform listing.
type PersonSummary struct {
	PersonInfo
	// MembershipCount counts the person's non-removed memberships in live teams.
	MembershipCount int
	// Balance sums the upstream balance of those memberships.
	Balance float64
}

// ListPeople pages all humans, each with its membership count (one grouped
// query for the page).
func (s *Service) ListPeople(ctx context.Context, a Actor, f store.ListUsersFilter, p store.Page) ([]PersonSummary, int, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, 0, err
	}
	rows, total, err := s.st.ListUsers(ctx, f, p)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]int64, len(rows))
	for i, u := range rows {
		ids[i] = u.ID
	}
	counts, err := s.st.CountMembershipsByUsers(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	balances, err := s.st.LiveBalancesByUsers(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]PersonSummary, len(rows))
	for i, u := range rows {
		out[i] = PersonSummary{PersonInfo: personInfo(u), MembershipCount: counts[u.ID], Balance: balances[u.ID]}
	}
	return out, total, nil
}

// NativeUserIDsByPerson returns every upstream user id ever attached to one
// human, purged members and deleted teams included. The guard audit filter needs
// the full history: the audit display resolves names for those rows, so a filter
// that skipped them would report "never happened" for an event it still shows.
// An unknown person is an empty set, not an error.
func (s *Service) NativeUserIDsByPerson(ctx context.Context, a Actor, gatexUserID int64) ([]int64, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	return s.st.NativeUserIDsByPerson(ctx, gatexUserID)
}

// ListPersonMemberships lists every membership of one human in live teams, in
// every status (removed included), ordered by team path. Each row carries the
// effective status and the upstream balance, like ListMembers.
func (s *Service) ListPersonMemberships(ctx context.Context, a Actor, userID int64) ([]MemberView, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	u, err := s.livePerson(ctx, userID)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.ListMembersByUser(ctx, u.ID, store.AllStatuses)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Team.Path != rows[j].Team.Path {
			return rows[i].Team.Path < rows[j].Team.Path
		}
		return rows[i].ID < rows[j].ID
	})
	nativeIDs := make([]int64, len(rows))
	for i, r := range rows {
		nativeIDs[i] = r.NativeUserID
	}
	balances, err := s.st.NativeBalances(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}
	out := make([]MemberView, len(rows))
	for i, r := range rows {
		chain, err := s.teamChainActive(ctx, &rows[i].Team)
		if err != nil {
			return nil, err
		}
		out[i] = MemberView{Member: r.Member, Person: personInfo(r.User), Team: r.Team,
			EffectiveStatus: desiredStatus(r.Member, r.User, chain), Balance: balances[r.NativeUserID]}
	}
	return out, nil
}

// PersonLogoutResult is the outcome of ForceLogoutPerson.
type PersonLogoutResult struct {
	// SessionsRevoked: PersonCredentials.ForceLogout reported no error, so every
	// GateX session of the person and the upstream token families minted through
	// them are gone. False is conservative: it also covers a failure on one row.
	SessionsRevoked bool
	// Memberships counts the rows whose upstream credentials were revoked here.
	Memberships int
	// AdminRowUntouched: the person holds a platform-admin row. Its password is
	// never rotated, so access tokens already issued for it stay valid until they
	// expire; its refresh sessions are revoked.
	AdminRowUntouched bool
	// Failed lists the memberships whose upstream credentials could not be revoked.
	Failed []RowFailure
}

// ErrLogoutIncomplete: a forced logout could not end everything; the result says
// what is left and the call can simply be repeated.
var ErrLogoutIncomplete = errors.New("teamsvc: forced logout incomplete")

// ForceLogoutPerson ends everything a human has (platform only):
// PersonCredentials.ForceLogout revokes all GateX sessions and the upstream token
// families minted through them, and then every membership (any status) gets what
// ForceLogoutMember does to one row: a new unusable upstream password under the
// row lock (issued access tokens die with the fingerprint change), a tampered
// admin row demoted first, and its refresh sessions revoked.
//
// Nothing is disabled: the person can log in again at once, and API keys keep
// working (see ForceLogoutMember). The call is idempotent.
//
// A platform-admin row is handled like ResetPersonPassword handles it, not
// refused like ForceLogoutMember does: the person's GateX sessions and the row's
// refresh sessions end, the row's password stays, and AdminRowUntouched reports
// it. That includes the calling platform admin's own person.
//
// Failures never stop the pass: each failed row is listed in Failed and the
// error matches ErrLogoutIncomplete.
func (s *Service) ForceLogoutPerson(ctx context.Context, a Actor, userID int64) (*PersonLogoutResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	u, err := s.livePerson(ctx, userID)
	if err != nil {
		return nil, err
	}
	// Once started, a forced logout runs to the end whatever happens to the request.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := detach(ctx)
	defer cancel()
	out := &PersonLogoutResult{}
	fl, ferr := s.d.PersonSessions.ForceLogout(ctx, u.ID)
	out.SessionsRevoked, out.AdminRowUntouched = ferr == nil, fl.AdminRowUntouched
	ms, err := s.st.ListMembersByUser(ctx, u.ID, store.AllStatuses)
	if err != nil {
		return out, fmt.Errorf("%w: list memberships: %v", ErrLogoutIncomplete, err)
	}
	for i := range ms {
		m := &ms[i]
		err := s.logoutRow(ctx, a, m.ID, m.NativeUserID)
		switch {
		case errors.Is(err, ErrPlatformAdminHolder):
			out.AdminRowUntouched = true
			if rerr := s.d.Sessions.RevokeAllUserSessions(ctx, m.NativeUserID); rerr != nil {
				out.Failed = append(out.Failed, RowFailure{MemberID: m.ID, NativeUserID: m.NativeUserID, Reason: rerr.Error()})
			}
		case errors.Is(err, service.ErrUserNotFound):
			// no upstream row, nothing to revoke
		case err != nil:
			out.Failed = append(out.Failed, RowFailure{MemberID: m.ID, NativeUserID: m.NativeUserID, Reason: err.Error()})
		default:
			out.Memberships++
		}
	}
	switch {
	case ferr != nil:
		return out, fmt.Errorf("%w: %d row(s) failed, person sessions: %v", ErrLogoutIncomplete, len(out.Failed), ferr)
	case len(out.Failed) > 0:
		return out, fmt.Errorf("%w: %d row(s) failed, first: %s", ErrLogoutIncomplete, len(out.Failed), out.Failed[0].Reason)
	}
	return out, nil
}

func (s *Service) livePerson(ctx context.Context, id int64) (*domain.User, error) {
	u, err := s.st.GetUserByIDRaw(ctx, id)
	if err != nil {
		return nil, notFound(err)
	}
	if u.DeletedAt != nil {
		return nil, domain.ErrNotFound
	}
	return u, nil
}

// PersonStatusResult is the outcome of SetPersonStatus.
type PersonStatusResult struct {
	// AdminRowUntouched is ForceLogout's report: a genuine platform-admin row
	// kept its hash, so access tokens already issued for it stay valid.
	AdminRowUntouched bool
	// SkippedProtected counts upstream admin rows the projector never writes.
	SkippedProtected int
}

// SetPersonStatus disables (reason admin) or enables a human and projects the
// change onto all of their upstream rows across teams.
//
// Disabling first refuses (ErrPlatformAdminHolder, nothing changed) a person who
// holds a genuine platform-admin row. Then: (1) the person is flipped in GateX
// (bounded retries; on failure nothing was changed); (2) the memberships are
// projected until a pass changes nothing, which also catches rows created
// concurrently; (3) PersonCredentials.ForceLogout ends all GateX sessions and upstream token
// families and rotates every non-admin row's password. Enabling flips first and
// then projects each row from the truth. A person disabled by hand upstream is
// re-enabled by Reconcile (GateX is the source of truth).
func (s *Service) SetPersonStatus(ctx context.Context, a Actor, userID int64, status string) (*PersonStatusResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	u, err := s.livePerson(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &PersonStatusResult{}
	skipped := map[int64]struct{}{}
	pass := func() (changed int, ferr error) {
		ms, err := s.st.ListMembersByUser(ctx, u.ID, store.NonRemoved)
		if err != nil {
			return 0, err
		}
		failed := 0
		for _, m := range ms {
			p, perr := s.projectRow(ctx, m.NativeUserID, projOpts{platform: true})
			if p.Skipped && p.SkipReason == skipAdminRow {
				skipped[m.ID] = struct{}{}
			}
			if p.changed() {
				changed++
			}
			if perr != nil {
				failed++
			}
		}
		return changed, projectionErr(failed)
	}
	switch status {
	case domain.StatusDisabled:
		holder, err := s.holdsProtectedRow(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		if holder {
			return nil, errHolder()
		}
		if err := s.flipPerson(ctx, u.ID, status); err != nil {
			return nil, err
		}
		// Committed: the projection and the forced logout no longer depend on the request.
		var cancel context.CancelFunc
		ctx, cancel = detach(ctx)
		defer cancel()
		for i := 0; ; i++ {
			n, err := pass()
			if err != nil {
				out.SkippedProtected = len(skipped)
				return out, recorded(err)
			}
			if n == 0 {
				break
			}
			if i >= 4 {
				break // churn from concurrent operations, each of which projects itself
			}
		}
		out.SkippedProtected = len(skipped)
		fl, err := s.d.PersonSessions.ForceLogout(ctx, u.ID)
		out.AdminRowUntouched = fl.AdminRowUntouched
		return out, err
	case domain.StatusActive:
		if err := s.flipPerson(ctx, u.ID, status); err != nil {
			return nil, err
		}
		var cancel context.CancelFunc
		ctx, cancel = detach(ctx)
		defer cancel()
		for i := 0; i < 4; i++ {
			n, err := pass()
			if err != nil {
				out.SkippedProtected = len(skipped)
				return out, recorded(err)
			}
			if n == 0 {
				break
			}
		}
		out.SkippedProtected = len(skipped)
		return out, nil
	default:
		return nil, fmt.Errorf("%w: status must be active or disabled", ErrInvalidInput)
	}
}

// ResetPersonPassword sets a new temporary password (must change on next
// login) through PersonCredentials.AdminResetPassword, which stores the hash,
// syncs upstream admin rows and ends every session and upstream token family of
// the person; every row's upstream refresh sessions are revoked as well. The
// password is returned once.
//
// Storing the password is the only irreversible step and nothing can be undone
// after it, so a failure that follows it never loses the password: the call
// returns the temporary password TOGETHER with a *PasswordResetIncompleteError
// (matching ErrPasswordResetIncomplete) that lists the rows whose upstream
// sessions could not be ended. The new password works and the old one is gone;
// ForceLogoutPerson finishes the job. An error with an empty password means
// nothing changed.
func (s *Service) ResetPersonPassword(ctx context.Context, a Actor, userID int64, tempPassword string) (string, error) {
	if err := a.requirePlatform(); err != nil {
		return "", err
	}
	u, err := s.livePerson(ctx, userID)
	if err != nil {
		return "", err
	}
	if tempPassword == "" {
		if tempPassword, err = newTempPassword(); err != nil {
			return "", err
		}
	} else if err := validateTempPassword(tempPassword); err != nil {
		return "", err
	}
	var incomplete *PasswordResetIncompleteError
	if err := s.d.PersonSessions.AdminResetPassword(ctx, u.ID, tempPassword, true); err != nil {
		var changed *authsvc.PasswordChangedError
		if !errors.As(err, &changed) {
			return "", err // nothing changed
		}
		incomplete = &PasswordResetIncompleteError{Err: err}
	}
	// The password is stored. From here on every step runs, whatever happens to
	// the request, and nothing returns without the password.
	ctx, cancel := detach(ctx)
	defer cancel()
	ms, err := s.st.ListMembersByUser(ctx, u.ID, store.AllStatuses)
	if err != nil {
		if incomplete == nil {
			incomplete = &PasswordResetIncompleteError{Err: fmt.Errorf("list memberships: %w", err)}
		}
		return tempPassword, incomplete
	}
	for _, m := range ms {
		if rerr := s.d.Sessions.RevokeAllUserSessions(ctx, m.NativeUserID); rerr != nil {
			if incomplete == nil {
				incomplete = &PasswordResetIncompleteError{Err: rerr}
			}
			incomplete.Failed = append(incomplete.Failed, RowFailure{MemberID: m.ID, NativeUserID: m.NativeUserID, Reason: rerr.Error()})
		}
	}
	if incomplete != nil {
		return tempPassword, incomplete
	}
	return tempPassword, nil
}

// ErrPasswordResetIncomplete: the new password is stored and returned, but some
// of the person's sessions could not be ended (see PasswordResetIncompleteError).
var ErrPasswordResetIncomplete = errors.New("teamsvc: password reset incomplete")

// PasswordResetIncompleteError is ResetPersonPassword's partial failure. Failed
// lists the rows whose upstream sessions were not revoked here; it is empty when
// only the person-level step (PersonCredentials) reported the failure.
type PasswordResetIncompleteError struct {
	Failed []RowFailure
	Err    error
}

func (e *PasswordResetIncompleteError) Error() string {
	return fmt.Sprintf("teamsvc: the password WAS changed but ending the sessions was incomplete (%d row(s)): %v", len(e.Failed), e.Err)
}
func (e *PasswordResetIncompleteError) Is(target error) bool {
	return target == ErrPasswordResetIncomplete
}

// flipPerson changes the person's status and enqueues their member rows for
// projection in ONE transaction (with bounded retries; on failure nothing changed).
func (s *Service) flipPerson(ctx context.Context, userID int64, status string) error {
	return s.retryWrite(ctx, func(ctx context.Context) error {
		return s.st.WithTx(ctx, func(txCtx context.Context) error {
			if err := s.st.SetUserStatus(txCtx, userID, status); err != nil {
				return err
			}
			return s.st.EnqueueProjectionUser(txCtx, userID, "person_status")
		})
	})
}

// holdsProtectedRow reports whether the person has a protected platform-admin
// upstream row (see protectedAdminRow); such a person cannot be disabled. It uses
// the same definition as every other admin-row decision in this package.
func (s *Service) holdsProtectedRow(ctx context.Context, userID int64) (bool, error) {
	ms, err := s.st.ListMembersByUser(ctx, userID, store.AllStatuses)
	if err != nil {
		return false, err
	}
	for i := range ms {
		up, err := s.d.Users.GetByID(ctx, ms[i].NativeUserID)
		if errors.Is(err, service.ErrUserNotFound) {
			continue
		}
		if err != nil {
			return false, err
		}
		if up.Role == service.RoleAdmin && protectedAdminRow(&truth{md: &ms[i]}, up) {
			return true, nil
		}
	}
	return false, nil
}
