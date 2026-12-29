package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// CreateMemberInput describes a member to add to a team.
type CreateMemberInput struct {
	TeamID      int64
	Email       string // the human's real email
	DisplayName string // used only when the human is new
	Role        string // team_admin | team_member (default team_member)
	// TempPassword optionally fixes the initial password of a NEW human
	// (8-72 bytes); otherwise one is generated.
	TempPassword string
	// AllowDisabledTeam is a platform-only opt-in (used by external sync) to
	// create or reactivate a member inside a disabled, non-deleted team chain.
	// The upstream gateway user row is created disabled and stays disabled until
	// the team chain is re-enabled.
	AllowDisabledTeam bool
}

// CreateMemberResult is the outcome of CreateMember.
type CreateMemberResult struct {
	Member domain.Member
	// Person is complete for a new human. For an existing human it holds only
	// ID and Email unless the actor is the platform or the human already had a
	// live membership inside the actor's scope (no cross-tenant disclosure).
	Person PersonInfo
	// TempPassword is set only when a new human was created. It is returned
	// once and never stored or logged in clear.
	TempPassword string
	NewPerson    bool
	// Reactivated is true when a previously removed member row came back.
	Reactivated bool
}

// CreateMember adds a human to a team: a new human gets a GateX user with a
// temporary password; an existing human only gets a membership (password and
// display name untouched). Everything lands in one transaction together with
// the dedicated upstream user row.
//
// Accepted disclosure: whether the human is new or existing is visible to the
// caller (a temporary password is returned only for a new human); that cannot
// be hidden. Nothing else about an existing human leaks (see CreateMemberResult).
//
// The team, every ancestor and the person are locked inside the transaction
// (store.LockMembershipContext) and the upstream row's status and allowed groups
// are derived from that locked state: a disabled chain refuses the creation
// (domain.ErrTeamDisabled), a disabled person starts disabled, and the grants
// are read after the team lock that ReplaceTeamGroups conflicts with.
//
// A team_admin in the root team is reserved for platform admins.
func (s *Service) CreateMember(ctx context.Context, a Actor, in CreateMemberInput) (*CreateMemberResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	if in.AllowDisabledTeam {
		if err := a.requirePlatform(); err != nil {
			return nil, err
		}
	}
	team, err := s.teamInScope(ctx, a, in.TeamID)
	if err != nil {
		return nil, err
	}
	role := in.Role
	if role == "" {
		role = domain.RoleTeamMember
	}
	if !domain.ValidRole(role) {
		return nil, fmt.Errorf("%w: unknown role %q", ErrInvalidInput, role)
	}
	if err := rootAdminReserved(a, team, role); err != nil {
		return nil, err
	}
	email := domain.NormalizeEmail(in.Email)
	if err := domain.ValidateEmail(email); err != nil {
		return nil, err
	}
	if err := domain.ValidateDisplayName(in.DisplayName); err != nil {
		return nil, err
	}
	synthetic, err := domain.SyntheticEmail(team.Code, email)
	if err != nil {
		return nil, err
	}

	person, err := s.st.GetUserByEmail(ctx, email)
	switch {
	case err == nil:
		visible, err := s.personVisible(ctx, a, person.ID)
		if err != nil {
			return nil, err
		}
		res, err := s.addExisting(ctx, a, team, person, synthetic, role, in.AllowDisabledTeam)
		if err != nil {
			return nil, err
		}
		if !visible {
			res.Person = PersonInfo{ID: res.Person.ID, Email: res.Person.Email}
		}
		return res, nil
	case errors.Is(err, domain.ErrNotFound):
		return s.addNew(ctx, a, team, email, synthetic, role, in)
	default:
		return nil, err
	}
}

// rootAdminReserved: team_admin in the root team belongs to platform admins.
func rootAdminReserved(a Actor, team *domain.Team, role string) error {
	if team.Kind == domain.KindRoot && role == domain.RoleTeamAdmin && !a.platform {
		return ErrPlatformOnly
	}
	return nil
}

// personVisible: the platform sees everyone; others see a human only when it
// already has a live membership inside their scope.
func (s *Service) personVisible(ctx context.Context, a Actor, userID int64) (bool, error) {
	if a.platform {
		return true, nil
	}
	ms, err := s.st.ListMembersByUser(ctx, userID, store.NonRemoved)
	if err != nil {
		return false, err
	}
	for _, m := range ms {
		if domain.InScope(a.scope, m.Team.Path) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) addNew(ctx context.Context, a Actor, team *domain.Team, email, synthetic, role string, in CreateMemberInput) (*CreateMemberResult, error) {
	temp := in.TempPassword
	if temp == "" {
		var err error
		if temp, err = newTempPassword(); err != nil {
			return nil, err
		}
	} else if err := validateTempPassword(temp); err != nil {
		return nil, err
	}
	hash, err := s.hashPassword(temp)
	if err != nil {
		return nil, err
	}
	person := &domain.User{Email: email, PasswordHash: hash, DisplayName: in.DisplayName, MustChangePassword: true}
	m, err := s.createMembership(ctx, a, team, person, synthetic, role, true, in.AllowDisabledTeam)
	if err != nil {
		return nil, err
	}
	res := &CreateMemberResult{Member: *m, Person: personInfo(*person), TempPassword: temp, NewPerson: true}
	return res, s.finishCreate(ctx, a, m.ID)
}

// finishCreate runs the initial projection after the creating transaction
// committed. The member exists even when it fails (the result is returned with
// the error); Reconcile or a retry converges the upstream row.
func (s *Service) finishCreate(ctx context.Context, a Actor, memberID int64) error {
	if _, err := s.projectMember(ctx, memberID, projOpts{platform: a.platform}); err != nil {
		return recorded(fmt.Errorf("member %d was created but its upstream projection failed: %w", memberID, err))
	}
	return nil
}

func (s *Service) addExisting(ctx context.Context, a Actor, team *domain.Team, person *domain.User, synthetic, role string, allowDisabledTeam bool) (*CreateMemberResult, error) {
	existing, err := s.st.GetMemberByTeamUserRaw(ctx, team.ID, person.ID)
	switch {
	case err == nil:
		// An existing membership whose upstream row is an admin row is never
		// reactivated or described: non-platform callers get the same uniform
		// conflict as for any other membership they may not add; the platform
		// only proceeds for a protected platform-admin row (see protectedAdminRow).
		up, uerr := s.d.Users.GetByID(ctx, existing.NativeUserID)
		if uerr != nil && !errors.Is(uerr, service.ErrUserNotFound) {
			return nil, uerr
		}
		if uerr == nil && up.Role == service.RoleAdmin {
			if !a.platform {
				return nil, errCannotAdd()
			}
			md := &domain.MemberDetail{Member: *existing, Team: *team, User: *person}
			if !protectedAdminRow(&truth{md: md}, up) {
				return nil, errTampered()
			}
		}
		if existing.Status != domain.StatusRemoved {
			return nil, errCannotAdd()
		}
		if !allowDisabledTeam {
			if chain, err := s.teamChainActive(ctx, team); err != nil {
				return nil, err
			} else if !chain {
				return nil, domain.ErrTeamDisabled
			}
		}
		return s.reactivate(ctx, a, existing, person, role)
	case !errors.Is(err, domain.ErrNotFound):
		return nil, err
	}
	m, err := s.createMembership(ctx, a, team, person, synthetic, role, false, allowDisabledTeam)
	if err != nil {
		return nil, err
	}
	fresh, err := s.st.GetUserByIDRaw(ctx, person.ID)
	if err != nil {
		return nil, err
	}
	res := &CreateMemberResult{Member: *m, Person: personInfo(*fresh)}
	return res, s.finishCreate(ctx, a, m.ID)
}

// createMembership writes user (when newPerson), upstream row and member in
// one transaction, retried on deadlock/serialization failures. Everything the
// new rows depend on (person status, chain, grants) is read after the locks.
func (s *Service) createMembership(ctx context.Context, a Actor, team *domain.Team, person *domain.User, synthetic, role string, newPerson, allowDisabledTeam bool) (*domain.Member, error) {
	pwHash, err := unusableHash()
	if err != nil {
		return nil, err
	}
	conc := s.d.Settings.GetDefaultConcurrency(ctx)
	if conc <= 0 {
		conc = 1
	}
	var m *domain.Member
	err = s.st.WithTxRetry(ctx, retryAttempts, func(txCtx context.Context) error {
		m = &domain.Member{TeamID: team.ID, Role: role, Status: domain.StatusActive, CreatedByMemberID: a.createdBy()}
		var userID int64
		if !newPerson {
			userID = person.ID
		} else {
			person.ID = 0
		}
		mc, err := s.st.LockMembershipContext(txCtx, team.ID, userID)
		if err != nil {
			return err
		}
		if !allowDisabledTeam && !mc.ChainActive {
			return domain.ErrTeamDisabled
		}
		// A person disabled for lack of a team comes back with this
		// membership; an admin-disabled person stays disabled (ruling 13).
		// When creating inside a disabled team chain (platform opt-in), the
		// upstream gateway row starts disabled atomically so there is no active
		// exposure window.
		upstreamStatus := service.StatusActive
		if !mc.ChainActive || (mc.User != nil && mc.User.Status != domain.StatusActive && mc.User.DisabledReason != domain.DisabledNoTeam) {
			upstreamStatus = service.StatusDisabled
		}
		grants, err := s.st.ListTeamGroups(txCtx, team.ID)
		if err != nil {
			return err
		}
		groupIDs := make([]int64, 0, len(grants))
		for _, g := range grants {
			groupIDs = append(groupIDs, g.GroupID)
		}
		if newPerson {
			if err := s.st.CreateUser(txCtx, person); err != nil {
				return err
			}
		}
		native := &service.User{
			Email:                synthetic,
			PasswordHash:         pwHash,
			Role:                 service.RoleUser,
			Status:               upstreamStatus,
			Concurrency:          conc,
			AllowedGroups:        groupIDs,
			RestrictPublicGroups: true,
		}
		if err := s.d.Users.Create(txCtx, native); err != nil {
			if errors.Is(err, service.ErrEmailExists) {
				return &upstreamEmailTakenError{email: synthetic}
			}
			return err
		}
		m.GatexUserID = person.ID
		m.NativeUserID = native.ID
		var chain bool
		if allowDisabledTeam {
			chain, err = s.st.CreateMemberWithChainAllowDisabled(txCtx, m)
		} else {
			chain, err = s.st.CreateMemberWithChain(txCtx, m)
		}
		if err != nil {
			return err
		}
		if !allowDisabledTeam && !chain {
			return domain.ErrTeamDisabled // the chain changed after the first look
		}
		return s.st.EnqueueProjectionMember(txCtx, m.ID, "member_created")
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// reactivate brings a removed member row (and its upstream row) back: GateX
// first, then the projector writes status and the team's current grants.
func (s *Service) reactivate(ctx context.Context, a Actor, m *domain.Member, person *domain.User, role string) (*CreateMemberResult, error) {
	if err := s.st.WithTx(ctx, func(txCtx context.Context) error {
		if _, err := s.st.ReactivateMemberWithChain(txCtx, m.ID, role); err != nil {
			return err
		}
		return s.st.EnqueueProjectionMember(txCtx, m.ID, "member_reactivated")
	}); err != nil {
		return nil, err
	}
	if _, err := s.projectMember(ctx, m.ID, projOpts{platform: a.platform}); err != nil {
		return nil, recorded(fmt.Errorf("member %d reactivated but its upstream projection failed: %w", m.ID, err))
	}
	fresh, err := s.st.GetMemberByIDRaw(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	p, err := s.st.GetUserByIDRaw(ctx, person.ID)
	if err != nil {
		return nil, err
	}
	return &CreateMemberResult{Member: *fresh, Person: personInfo(*p), Reactivated: true}, nil
}

func (s *Service) views(rows []domain.MemberDetail, idx teamIndex, balances map[int64]float64, limits map[int64]store.NativeLimits) []MemberView {
	out := make([]MemberView, len(rows))
	for i, r := range rows {
		t := r.Team
		if cur, ok := idx[t.ID]; ok {
			t = cur
		}
		lim := limits[r.NativeUserID]
		out[i] = MemberView{
			Member: r.Member, Person: personInfo(r.User), Team: t,
			EffectiveStatus: desiredStatus(r.Member, r.User, idx.chainActive(t)),
			Balance:         balances[r.NativeUserID],
			Concurrency:     lim.Concurrency,
			RPMLimit:        lim.RPMLimit,
		}
	}
	return out
}

// MaxMemberQueryLen caps MemberQuery.Query (in characters).
const MaxMemberQueryLen = 100

// MemberQuery selects the members of a team or subtree.
type MemberQuery struct {
	Subtree bool
	Status  store.StatusFilter
	// Query is a case-insensitive substring of the person's real email or
	// display name; empty matches everyone.
	Query string
	// Role, when not empty, must be a valid member role.
	Role          string
	ApplyIDFilter bool
	NativeUserIDs []int64
	GatexUserIDs  []int64
	Page          store.Page
}

// ListMembers lists members of a team (or its subtree) with effective status
// and upstream balance. Filtering and the total happen in SQL. Upstream admin
// rows are never listed for non-platform actors.
func (s *Service) ListMembers(ctx context.Context, a Actor, teamID int64, q MemberQuery) ([]MemberView, int, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, 0, err
	}
	q.Query = strings.TrimSpace(q.Query)
	if utf8.RuneCountInString(q.Query) > MaxMemberQueryLen || !utf8.ValidString(q.Query) || strings.ContainsRune(q.Query, 0) {
		return nil, 0, fmt.Errorf("%w: invalid search text", ErrInvalidInput)
	}
	if q.Role != "" && !domain.ValidRole(q.Role) {
		return nil, 0, fmt.Errorf("%w: unknown role", ErrInvalidInput)
	}
	t, err := s.teamInScope(ctx, a, teamID)
	if err != nil {
		return nil, 0, err
	}
	var (
		rows  []domain.MemberDetail
		total int
	)
	mf := store.MemberFilter{
		Query:         q.Query,
		Role:          q.Role,
		ApplyIDFilter: q.ApplyIDFilter,
		NativeUserIDs: q.NativeUserIDs,
		GatexUserIDs:  q.GatexUserIDs,
	}
	if q.Subtree {
		rows, total, err = s.st.ListMembersByScopeFiltered(ctx, t.Path, q.Status, mf, q.Page, a.listOpts())
	} else {
		rows, total, err = s.st.ListMembersByTeamFiltered(ctx, t.ID, q.Status, mf, q.Page, a.listOpts())
	}
	if err != nil {
		return nil, 0, err
	}
	idx, _, err := s.loadIndex(ctx, t.Path, false)
	if err != nil {
		return nil, 0, err
	}
	nativeIDs := make([]int64, len(rows))
	for i, r := range rows {
		nativeIDs[i] = r.NativeUserID
	}
	balances, err := s.st.NativeBalances(ctx, nativeIDs)
	if err != nil {
		return nil, 0, err
	}
	limits, err := s.st.NativeLimitsByIDs(ctx, nativeIDs)
	if err != nil {
		return nil, 0, err
	}
	return s.views(rows, idx, balances, limits), total, nil
}

// GetMember returns one member inside scope.
func (s *Service) GetMember(ctx context.Context, a Actor, id int64) (*MemberView, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberInScope(ctx, a, id)
	if err != nil {
		return nil, err
	}
	chain, err := s.teamChainActive(ctx, &md.Team)
	if err != nil {
		return nil, err
	}
	balances, err := s.st.NativeBalances(ctx, []int64{md.NativeUserID})
	if err != nil {
		return nil, err
	}
	limits, err := s.st.NativeLimitsByIDs(ctx, []int64{md.NativeUserID})
	if err != nil {
		return nil, err
	}
	lim := limits[md.NativeUserID]
	return &MemberView{Member: md.Member, Person: personInfo(md.User), Team: md.Team,
		EffectiveStatus: desiredStatus(md.Member, md.User, chain), Balance: balances[md.NativeUserID],
		Concurrency: lim.Concurrency, RPMLimit: lim.RPMLimit}, nil
}

// SetMemberRole changes a member's role (not yourself). There is deliberately
// no last-admin rule: a team may end up without admins; ancestors and the
// platform manage it. team_admin in the root team is platform only. The role of
// a protected platform-admin row cannot be changed (ErrPlatformAdminHolder); the
// platform actor has no member row, so the "not yourself" rule does not cover it.
func (s *Service) SetMemberRole(ctx context.Context, a Actor, id int64, role string) error {
	if err := a.requireAdmin(); err != nil {
		return err
	}
	md, err := s.memberTarget(ctx, a, id)
	if err != nil {
		return err
	}
	if !domain.ValidRole(role) {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidInput, role)
	}
	if role != md.Role {
		// A demoted root-team admin row stops being protected (protectedAdminRow)
		// and the projector would then demote the upstream admin itself.
		if err := s.protectedAdmin(ctx, md); err != nil {
			return err
		}
	}
	return s.withMember(ctx, a, id, true, func(ctx context.Context, md *domain.MemberDetail) error {
		if err := rootAdminReserved(a, &md.Team, role); err != nil {
			return err
		}
		if md.Status == domain.StatusRemoved {
			return domain.ErrInvalidState
		}
		return s.st.SetMemberRole(ctx, md.ID, role)
	})
}

// protectedAdmin refuses to demote, disable or remove a protected platform-admin row
// (protectedAdminRow: a root-team admin row, whatever its email says).
func (s *Service) protectedAdmin(ctx context.Context, md *domain.MemberDetail) error {
	up, err := s.d.Users.GetByID(ctx, md.NativeUserID)
	if errors.Is(err, service.ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if up.Role == service.RoleAdmin && protectedAdminRow(&truth{md: md}, up) {
		return errHolder()
	}
	return nil
}

// SetMemberStatus disables or enables a member (not yourself).
//
// GateX is changed FIRST (in its own transaction) and the projector then writes
// the upstream row from the fresh truth, so a disable never has a window in which
// a concurrent enable can re-open the row ahead of the flip. If the GateX write
// fails nothing was changed. GateX is the source of truth: Reconcile re-enables
// a row an upstream admin disabled by hand. The genuine platform-admin row
// cannot be disabled (ErrPlatformAdminHolder). A tampered upstream admin row is
// skipped for non-platform actors (who cannot even see it) and demoted by the
// projector for the platform actor.
func (s *Service) SetMemberStatus(ctx context.Context, a Actor, id int64, status string) error {
	if err := a.requireAdmin(); err != nil {
		return err
	}
	md, err := s.memberTarget(ctx, a, id)
	if err != nil {
		return err
	}
	if md.Status == domain.StatusRemoved {
		return domain.ErrInvalidState
	}
	if status != domain.StatusDisabled && status != domain.StatusActive {
		return fmt.Errorf("%w: status must be active or disabled", ErrInvalidInput)
	}
	if status == domain.StatusDisabled {
		if err := s.protectedAdmin(ctx, md); err != nil {
			return err
		}
	}
	if err := s.withMember(ctx, a, id, true, func(ctx context.Context, _ *domain.MemberDetail) error {
		if err := s.st.SetMemberStatus(ctx, id, status); err != nil {
			return err
		}
		return s.st.EnqueueProjectionMember(ctx, id, "member_status")
	}); err != nil {
		return err
	}
	// Committed (and queued): the projection no longer depends on the request.
	ctx, cancel := detach(ctx)
	defer cancel()
	_, err = s.projectMember(ctx, md.ID, projOpts{platform: a.platform})
	return recorded(err)
}

// RemoveResult is the outcome of RemoveMember.
type RemoveResult struct {
	// PersonDisabled: this was the human's last live membership; the person is
	// now disabled (no_team) and their sessions ended.
	PersonDisabled bool
	// AdminRowUntouched: ForceLogout could not rotate a genuine platform-admin
	// row's hash (already issued access tokens stay valid until they expire).
	AdminRowUntouched bool
	// Reclaimed is the balance that was on the member's upstream row and moved to
	// the acting admin's own row with the removal (0 when there was none).
	Reclaimed float64
}

// RemovalReclaimNote is the note of the ledger row a removal writes when it
// reclaims the member's remaining balance. It is a fixed marker, not free text:
// user-entered notes cannot be mistaken for it by accident, and a UI translates it.
const RemovalReclaimNote = "gatex:removed_member"

// removeInTx is the unit of work of a removal, inside the caller's transaction
// (which holds the member's person and team row locks): the member becomes
// removed, whatever positive balance its upstream row holds moves to the acting
// admin's own upstream row (the platform admin's root-team row for the platform
// actor) with a ledger row of kind reclaim and note RemovalReclaimNote, and the
// row is queued for projection. Either all of it commits or none: a removal
// never leaves money behind on a row that is about to be closed, and a reclaim
// that cannot be done (the acting admin has no upstream row, or its own negative
// balance would stay negative) fails the removal as a whole.
//
// A negative balance is left where it is and nothing is recorded: there is
// nothing to hand to the admin, and a debt must not disappear silently. Such a
// row later refuses a purge (BalanceHeldError) until it is settled.
//
// A non-zero frozen balance refuses the removal (BalanceHeldError of kind
// ErrMemberHasFrozenBalance).
//
// Both upstream rows are locked FOR UPDATE in ascending id order, the order
// every balance movement uses, BEFORE the balance is read: a deduction or a grant
// that runs concurrently either finished before the lock, and is then part of
// the amount read, or waits for this transaction. So the amount read is exactly
// the amount moved, the member's row ends at zero, and the ledger says what
// happened.
func (s *Service) removeInTx(txCtx context.Context, a Actor, md *domain.MemberDetail) (personDisabled bool, reclaimed float64, err error) {
	if personDisabled, err = s.st.RemoveMember(txCtx, md.ID); err != nil {
		return false, 0, err
	}
	own, from := a.ownNativeID(), md.NativeUserID
	ids := []int64{from}
	if own > 0 && own != from {
		ids = append(ids, own)
	}
	funds, err := s.st.LockNativeFunds(txCtx, ids...)
	if err != nil {
		return false, 0, err
	}
	// An upstream hold (frozen balance) settles later, into or out of the balance:
	// removing the member now would leave that money to land on a closed row.
	// The removal waits until the hold has settled.
	if f := funds[from]; f.Frozen != 0 {
		return false, 0, &BalanceHeldError{Kind: ErrMemberHasFrozenBalance, Held: []HeldBalance{{MemberID: md.ID, NativeUserID: from,
			TeamID: md.Team.ID, TeamCode: md.Team.Code, Balance: f.Balance, Frozen: f.Frozen}}}
	}
	if amount := funds[from].Balance; amount > 0 {
		if len(ids) != 2 {
			return false, 0, fmt.Errorf("teamsvc: member %d holds balance but the acting admin has no upstream row to receive it", md.ID)
		}
		first, second := balanceStep{from, -amount}, balanceStep{own, amount}
		if own < from {
			first, second = second, first
		}
		for _, step := range []balanceStep{first, second} {
			if _, err := s.d.Users.AdjustBalance(txCtx, step.nativeUserID, step.delta); err != nil {
				if errors.Is(err, service.ErrBalanceNegative) {
					return false, 0, ErrRecipientBalanceNegative
				}
				return false, 0, err
			}
		}
		row := &domain.BalanceTransfer{ActorMemberID: a.createdBy(), ActorNativeUserID: &own, FromNativeUserID: &from, ToNativeUserID: &own,
			Amount: amount, Kind: domain.TransferKindReclaim, Notes: RemovalReclaimNote}
		if err := s.st.InsertBalanceTransfer(txCtx, row); err != nil {
			return false, 0, err
		}
		reclaimed = amount
	}
	return personDisabled, reclaimed, s.st.EnqueueProjectionMember(txCtx, md.ID, "member_removed")
}

// balanceStep is one balance adjustment of a two-row move. The rows are adjusted
// in ascending user id order, the order every path takes their locks in.
type balanceStep struct {
	nativeUserID int64
	delta        float64
}

// afterReclaim drops the cached balances of both rows once a removal that moved
// money has committed (independent of the request's cancellation).
func (s *Service) afterReclaim(ctx context.Context, a Actor, memberNativeID int64, reclaimed float64) {
	if reclaimed <= 0 {
		return
	}
	cctx, cancel := detach(ctx)
	defer cancel()
	s.invalidateUser(cctx, memberNativeID)
	s.invalidateUser(cctx, a.ownNativeID())
}

// RemoveMember removes a member (not yourself). GateX is changed first, then the
// projector disables the upstream row and revokes its sessions; keys, balance and
// usage history stay. When this was the human's last live membership the person
// becomes disabled/no_team and their GateX sessions end (ForceLogout). The
// genuine platform-admin row cannot be removed (ErrPlatformAdminHolder).
func (s *Service) RemoveMember(ctx context.Context, a Actor, id int64) (*RemoveResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberTarget(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if md.Status == domain.StatusRemoved {
		return nil, domain.ErrInvalidState
	}
	if err := s.protectedAdmin(ctx, md); err != nil {
		return nil, err
	}
	res := &RemoveResult{}
	if err := s.withMember(ctx, a, id, true, func(ctx context.Context, cur *domain.MemberDetail) error {
		var e error
		res.PersonDisabled, res.Reclaimed, e = s.removeInTx(ctx, a, cur)
		return e
	}); err != nil {
		return nil, err
	}
	s.afterReclaim(ctx, a, md.NativeUserID, res.Reclaimed)
	// Committed (and queued): the projection and, for a person left without a
	// team, the forced logout no longer depend on the request.
	ctx, cancel := detach(ctx)
	defer cancel()
	if _, err := s.projectMember(ctx, md.ID, projOpts{platform: a.platform}); err != nil {
		return res, recorded(err)
	}
	if res.PersonDisabled {
		fl, err := s.d.PersonSessions.ForceLogout(ctx, md.GatexUserID)
		res.AdminRowUntouched = fl.AdminRowUntouched
		if err != nil {
			return res, fmt.Errorf("end person sessions: %w", err)
		}
	}
	return res, nil
}

// ForceLogoutMember kills the credentials of one membership: the upstream row
// gets a new unusable password (access tokens die with the fingerprint change)
// and its refresh sessions are revoked. The synthetic email is never touched.
//
// Authorisation happens in a short transaction that is COMMITTED before the row
// lock is taken (the pool rule: no pooled connection is held while waiting for a
// lock); scope, liveness and the admin-row rule are then re-checked inside the
// lock from fresh reads. For the platform actor a tampered admin row is demoted
// first; a genuine platform-admin row is refused (ErrPlatformAdminHolder) rather
// than silently left alone.
//
// It does NOT affect API keys: a key keeps working while the member stays
// active. To cut a membership off completely use SetMemberStatus(disabled) or
// RemoveMember. An already-open OpenAI WebSocket session is not cut either (see
// the package documentation).
func (s *Service) ForceLogoutMember(ctx context.Context, a Actor, id int64) error {
	if err := a.requireAdmin(); err != nil {
		return err
	}
	if _, err := s.memberTarget(ctx, a, id); err != nil {
		return err
	}
	var nativeID int64
	if err := s.withMember(ctx, a, id, true, func(_ context.Context, md *domain.MemberDetail) error {
		nativeID = md.NativeUserID
		return nil
	}); err != nil {
		return err
	}
	return s.logoutRow(ctx, a, id, nativeID)
}

// logoutRow is the locked part of ForceLogoutMember (also run per membership by
// ForceLogoutPerson): under the row lock it re-checks scope, liveness and the
// admin-row rule from fresh reads and rotates the password; after the lock it
// revokes the row's refresh sessions. The caller has authorised the actor.
func (s *Service) logoutRow(ctx context.Context, a Actor, id, nativeID int64) error {
	err := s.withRowLock(ctx, nativeID, func(lk *rowLock) error {
		tr, err := s.readTruth(ctx, lk, nativeID)
		if err != nil {
			return notFound(err)
		}
		if tr.md.ID != id {
			return domain.ErrNotFound
		}
		if err := s.resolveMember(ctx, a, tr.md); err != nil {
			return err
		}
		up, err := s.d.Users.GetByID(ctx, nativeID)
		if err != nil {
			return err
		}
		if up.Role == service.RoleAdmin {
			if protectedAdminRow(tr, up) {
				return errHolder()
			}
			if !a.platform {
				return domain.ErrNotFound
			}
			if _, perr := s.projectLocked(ctx, lk, nativeID, projOpts{platform: true}); perr != nil {
				return perr
			}
		}
		return s.rotateLocked(ctx, nativeID)
	})
	if err != nil {
		return err
	}
	// The password is rotated: the revocation must follow even if the request is gone.
	rctx, cancel := detach(ctx)
	defer cancel()
	return s.d.Sessions.RevokeAllUserSessions(rctx, nativeID)
}

// ContainTamperedAdminRow closes an upstream row that has role admin but is not a
// genuine platform-admin row (platform only): it demotes it to user, projects it
// from the GateX truth, revokes all its upstream sessions and rotates its
// password to an unusable one, and reports what it did. A row that is not an
// admin row is just projected and rotated. A genuine platform-admin row is
// refused with ErrPlatformAdminHolder.
func (s *Service) ContainTamperedAdminRow(ctx context.Context, a Actor, memberID int64) (*ContainResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	if _, err := s.memberInScope(ctx, a, memberID); err != nil {
		return nil, err
	}
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	// Demote, project, rotate and revoke belong together: once started they run
	// to the end whatever happens to the request.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := detach(ctx)
	defer cancel()
	return s.containTampered(ctx, memberID)
}

func errCannotAdd() error {
	return conflictError{is: "cannot-add", msg: ErrCannotAddPerson.Error()}
}
func errTampered() error { return conflictError{is: "tampered", msg: ErrTamperedAdminRow.Error()} }
func errHolder() error   { return conflictError{is: "holder", msg: ErrPlatformAdminHolder.Error()} }

// KeyView is an API key with its value masked, as its owner sees it upstream
// (handler/dto APIKey) minus the key itself, plus the membership that owns it.
type KeyView struct {
	ID          int64
	Name        string
	MaskedKey   string
	GroupID     *int64
	GroupName   string
	Status      string
	IPWhitelist []string
	IPBlacklist []string
	LastUsedAt  *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ExpiresAt   *time.Time
	Quota       float64
	QuotaUsed   float64
	// AdminLocked: an administrator switched the key off; its owner cannot switch
	// it on again until an administrator does (see SetKeyStatus).
	AdminLocked bool
	// AppName is the application the key belongs to (SetKeyApp), "" when none.
	AppName string

	// Cost limits per rolling window in USD (0 = unlimited). Usage is the
	// EFFECTIVE usage: 0 once the window has expired, as upstream reports it.
	// Reset*At is set only while the window is running.
	RateLimit5h, RateLimit1d, RateLimit7d       float64
	Usage5h, Usage1d, Usage7d                   float64
	Window5hStart, Window1dStart, Window7dStart *time.Time
	Reset5hAt, Reset1dAt, Reset7dAt             *time.Time

	NativeUserID      int64
	GatexUserID       int64
	MemberID          int64
	MemberEmail       string
	MemberDisplayName string
	MemberStatus      string
	TeamID            int64
	TeamCode          string
	TeamName          string
}

// keyView renders an upstream key. The key value goes through MaskKey here and
// nowhere else; windows follow upstream's own DTO mapper (APIKeyFromService).
func keyView(k *service.APIKey) KeyView {
	v := KeyView{ID: k.ID, Name: k.Name, MaskedKey: MaskKey(strings.TrimSpace(k.Key)), GroupID: k.GroupID, Status: k.Status,
		IPWhitelist: orEmpty(k.IPWhitelist), IPBlacklist: orEmpty(k.IPBlacklist),
		LastUsedAt: k.LastUsedAt, CreatedAt: k.CreatedAt, UpdatedAt: k.UpdatedAt, ExpiresAt: k.ExpiresAt,
		Quota: k.Quota, QuotaUsed: k.QuotaUsed,
		RateLimit5h: k.RateLimit5h, RateLimit1d: k.RateLimit1d, RateLimit7d: k.RateLimit7d,
		Usage5h: k.EffectiveUsage5h(), Usage1d: k.EffectiveUsage1d(), Usage7d: k.EffectiveUsage7d(),
		Window5hStart: k.Window5hStart, Window1dStart: k.Window1dStart, Window7dStart: k.Window7dStart}
	if k.Group != nil {
		v.GroupName = k.Group.Name
	}
	reset := func(start *time.Time, d time.Duration) *time.Time {
		if service.IsWindowExpired(start, d) {
			return nil
		}
		t := start.Add(d)
		return &t
	}
	v.Reset5hAt = reset(k.Window5hStart, service.RateLimitWindow5h)
	v.Reset1dAt = reset(k.Window1dStart, service.RateLimitWindow1d)
	v.Reset7dAt = reset(k.Window7dStart, service.RateLimitWindow7d)
	return v
}

func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func (v *KeyView) setMember(md *domain.MemberDetail) {
	v.NativeUserID, v.GatexUserID = md.NativeUserID, md.GatexUserID
	v.MemberID, v.MemberEmail, v.MemberDisplayName, v.MemberStatus = md.ID, md.User.Email, md.User.DisplayName, md.Status
	v.TeamID, v.TeamCode, v.TeamName = md.Team.ID, md.Team.Code, md.Team.Name
}

// MaskKey shows as little of a key as still identifies it, never more than a
// third of it: the first 4 and last 4 characters only for a key of at least 24
// characters, the first 4 only for a key of 12 to 23 characters (so a
// 16-character custom key shows a quarter of itself, not half), and nothing of a
// shorter one. store.MaskedKeyExpr is the same rule in SQL; the two are tested
// against each other.
func MaskKey(k string) string {
	r := []rune(k)
	switch {
	case len(r) >= 24:
		return string(r[:4]) + "****" + string(r[len(r)-4:])
	case len(r) >= 12:
		return string(r[:4]) + "****"
	}
	return "****"
}

// ListMemberKeys pages a member's upstream API keys with the key value masked.
func (s *Service) ListMemberKeys(ctx context.Context, a Actor, memberID int64, page, pageSize int) ([]KeyView, int64, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, 0, err
	}
	md, err := s.memberInScope(ctx, a, memberID)
	if err != nil {
		return nil, 0, err
	}
	keys, res, err := s.d.APIKeys.ListByUserID(ctx, md.NativeUserID,
		pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: "id", SortOrder: pagination.SortOrderAsc},
		service.APIKeyListFilters{})
	if err != nil {
		return nil, 0, err
	}
	out := make([]KeyView, len(keys))
	ids := make([]int64, len(keys))
	for i := range keys {
		ids[i] = keys[i].ID
	}
	locked, err := s.st.LockedKeys(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	for i := range keys {
		out[i] = keyView(&keys[i])
		out[i].setMember(md)
		out[i].AdminLocked = locked[keys[i].ID]
	}
	if err := s.withKeyApps(ctx, out); err != nil {
		return nil, 0, err
	}
	total := int64(len(keys))
	if res != nil {
		total = res.Total
	}
	return out, total, nil
}
