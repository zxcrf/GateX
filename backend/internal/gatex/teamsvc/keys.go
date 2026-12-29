package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Key statuses. A team admin may only switch a key between KeyStatusActive and
// KeyStatusInactive ("inactive" is what upstream's own key handler stores when
// the owner switches a key off; older rows may say "disabled"). The other two
// are set by upstream itself.
const (
	KeyStatusActive   = service.StatusAPIKeyActive
	KeyStatusInactive = "inactive"
)

func validKeyStatus(s string) bool {
	switch s {
	case KeyStatusActive, KeyStatusInactive, service.StatusAPIKeyDisabled, service.StatusAPIKeyQuotaExhausted, service.StatusAPIKeyExpired:
		return true
	}
	return false
}

// KeyQuery selects the keys of a team or subtree.
type KeyQuery struct {
	Subtree bool
	// Query is a case-insensitive substring of the key name.
	Query string
	// Status, when not empty, is one of the upstream key statuses.
	Status                 string
	MemberID               int64
	GroupID                int64
	ApplyGovernanceFilter  bool
	GovernanceKeyIDs       []int64
	GovernanceGatexUserIDs []int64
	Page                   store.Page
}

func scopedKeyView(r store.ScopedKey) KeyView {
	// Through the same renderer as the per-member listing; the value was
	// masked by the query, so there is nothing to mask here.
	k := service.APIKey{ID: r.ID, Name: r.Name, GroupID: r.GroupID, Status: r.Status,
		IPWhitelist: r.IPWhitelist, IPBlacklist: r.IPBlacklist, LastUsedAt: r.LastUsedAt,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, ExpiresAt: r.ExpiresAt, Quota: r.Quota, QuotaUsed: r.QuotaUsed,
		RateLimit5h: r.RateLimit5h, RateLimit1d: r.RateLimit1d, RateLimit7d: r.RateLimit7d,
		Usage5h: r.Usage5h, Usage1d: r.Usage1d, Usage7d: r.Usage7d,
		Window5hStart: r.Window5hStart, Window1dStart: r.Window1dStart, Window7dStart: r.Window7dStart}
	v := keyView(&k)
	v.MaskedKey, v.GroupName, v.AdminLocked = r.MaskedKey, r.GroupName, r.AdminLocked
	v.NativeUserID, v.GatexUserID = r.NativeUserID, r.GatexUserID
	v.MemberID, v.MemberEmail, v.MemberDisplayName, v.MemberStatus = r.MemberID, r.MemberEmail, r.MemberDisplayName, r.MemberStatus
	v.TeamID, v.TeamCode, v.TeamName = r.TeamID, r.TeamCode, r.TeamName
	return v
}

// ListTeamKeys lists the upstream API keys of the members of a team (or its
// subtree), key values masked, with the membership that owns each key. Members
// of every status are included (a removed member's keys are inert but still
// exist); upstream admin rows are never listed for non-platform actors.
// Filtering and the total happen in SQL, and the key value never leaves the
// database unmasked.
func (s *Service) ListTeamKeys(ctx context.Context, a Actor, teamID int64, q KeyQuery) ([]KeyView, int, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, 0, err
	}
	q.Query = strings.TrimSpace(q.Query)
	if utf8.RuneCountInString(q.Query) > MaxMemberQueryLen || !utf8.ValidString(q.Query) || strings.ContainsRune(q.Query, 0) {
		return nil, 0, fmt.Errorf("%w: invalid search text", ErrInvalidInput)
	}
	if q.Status != "" && !validKeyStatus(q.Status) {
		return nil, 0, fmt.Errorf("%w: unknown key status", ErrInvalidInput)
	}
	t, err := s.teamInScope(ctx, a, teamID)
	if err != nil {
		return nil, 0, err
	}
	f := store.KeyFilter{
		Query:                  q.Query,
		Status:                 q.Status,
		MemberID:               q.MemberID,
		GroupID:                q.GroupID,
		ApplyGovernanceFilter:  q.ApplyGovernanceFilter,
		GovernanceKeyIDs:       q.GovernanceKeyIDs,
		GovernanceGatexUserIDs: q.GovernanceGatexUserIDs,
	}
	var (
		rows  []store.ScopedKey
		total int
	)
	if q.Subtree {
		rows, total, err = s.st.ListKeysByScope(ctx, t.Path, f, q.Page, a.listOpts())
	} else {
		rows, total, err = s.st.ListKeysByTeam(ctx, t.ID, f, q.Page, a.listOpts())
	}
	if err != nil {
		return nil, 0, err
	}
	out := make([]KeyView, len(rows))
	for i, r := range rows {
		out[i] = scopedKeyView(r)
	}
	if err := s.withKeyApps(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// GetKeyForOwner loads one masked key owned by the caller, returning
// domain.ErrNotFound for missing or someone else's key.
func (s *Service) GetKeyForOwner(ctx context.Context, a Actor, keyID int64) (*KeyView, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	own := a.ownNativeID()
	if own <= 0 {
		return nil, domain.ErrNotFound
	}
	r, err := s.st.GetScopedKeyByID(ctx, keyID)
	if err != nil {
		return nil, notFound(err)
	}
	if r.NativeUserID != own {
		return nil, domain.ErrNotFound
	}
	out := []KeyView{scopedKeyView(*r)}
	if err := s.withKeyApps(ctx, out); err != nil {
		return nil, err
	}
	return &out[0], nil
}

// GetKeyForAdmin loads one masked key owned by a member in the admin actor's
// scope, returning domain.ErrNotFound when absent or out of scope.
func (s *Service) GetKeyForAdmin(ctx context.Context, a Actor, keyID int64) (*KeyView, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	r, err := s.st.GetScopedKeyByID(ctx, keyID)
	if err != nil {
		return nil, notFound(err)
	}
	if _, err := s.memberInScope(ctx, a, r.MemberID); err != nil {
		return nil, err
	}
	out := []KeyView{scopedKeyView(*r)}
	if err := s.withKeyApps(ctx, out); err != nil {
		return nil, err
	}
	return &out[0], nil
}

// ListMemberKeysScoped returns all live masked keys of a member in the admin
// actor's scope, newest first.
func (s *Service) ListMemberKeysScoped(ctx context.Context, a Actor, memberID int64) ([]KeyView, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberInScope(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.ListScopedKeysByNativeUserID(ctx, md.NativeUserID)
	if err != nil {
		return nil, err
	}
	out := make([]KeyView, len(rows))
	for i, r := range rows {
		out[i] = scopedKeyView(r)
	}
	if err := s.withKeyApps(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetKeyStatus switches a member's API key on (KeyStatusActive) or off
// (KeyStatusInactive). It is the ONLY change a team admin may make to a key that
// is not their own: no delete, no other field.
//
// The key must belong to a member row the actor may see (memberInScope: inside
// the scope, not soft-deleted, and for non-platform actors not an upstream admin
// row); everything else is domain.ErrNotFound, exactly like a key that does not
// exist.
//
// The write is upstream's own sequence for a status change (APIKeyService.Update):
// load the key, write ONLY the status column through the repository's field
// mask, then invalidate the key's auth-cache entry, so the gateway rejects a
// switched-off key on its next request instead of when the cache entry expires.
//
// Only active <-> inactive is possible, and only on the key of a member that is
// not removed (domain.ErrInvalidState otherwise). A key upstream closed itself
// (quota_exhausted, expired) is not re-opened or relabelled. A stored "disabled"
// (written by an upstream administrator, not by this operation) is closed to
// team admins as well; only the platform admin may re-open it. Repeating the
// current state changes no status.
//
// THE ADMIN LOCK. Without it "inactive" would not stick: the key's owner could
// switch the key on again through upstream's own key update. So switching off a
// key that is not the actor's own records a lock and writes the status in ONE
// transaction (store.LockKeyOff), and switching it on removes the lock and
// writes the status in one transaction (store.UnlockKeyOn). Three things hold
// the lock against the owner:
//   - upstream's key update and key delete ask the guards (NewKeyStatusGuard,
//     NewKeyDeleteGuard) and refuse with KeyAdminLockedReason: no switching on,
//     and no deleting the key to create a new one with the same secret;
//   - the trigger of migration gatex_0005 coerces any 'active' written to a
//     locked key to 'inactive', which is the actual invariant (a guard is only a
//     check before a write and can lose a race);
//   - here: A LOCK IS NEVER LIFTED BY THE KEY'S OWNER, through any path. An admin
//     whose own key was locked by another admin gets ErrKeyAdminLocked.
//
// Any OTHER admin with the key in scope, and the platform admin, may lift a
// lock. There is deliberately no ranking between admins: who locked it does not
// matter, only that it is not the owner who unlocks.
//
// An owner who switches their own key off through upstream creates no lock and
// may switch it on again; so does an admin acting on their own (unlocked) key
// here, whose status is written through the upstream repository as before.
func (s *Service) SetKeyStatus(ctx context.Context, a Actor, keyID int64, status string) (*KeyView, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	if status != KeyStatusActive && status != KeyStatusInactive {
		return nil, fmt.Errorf("%w: status must be active or inactive", ErrInvalidInput)
	}
	key, err := s.d.APIKeys.GetByID(ctx, keyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	owner, err := s.st.GetMemberByNativeUserIDRaw(ctx, key.UserID)
	if err != nil {
		return nil, notFound(err) // not a member row's key: not GateX's to touch
	}
	md, err := s.memberInScope(ctx, a, owner.ID)
	if err != nil {
		return nil, err
	}
	if md.Status == domain.StatusRemoved {
		return nil, fmt.Errorf("%w: the member is removed", domain.ErrInvalidState)
	}
	switch key.Status {
	case KeyStatusActive, KeyStatusInactive:
	case service.StatusAPIKeyDisabled:
		if !a.platform {
			return nil, fmt.Errorf("%w: the key is disabled", domain.ErrInvalidState)
		}
	default:
		return nil, fmt.Errorf("%w: the key is %s", domain.ErrInvalidState, key.Status)
	}
	ownKey := key.UserID == a.ownNativeID()
	lockedNow, err := s.st.LockedKeys(ctx, []int64{key.ID})
	if err != nil {
		return nil, err
	}
	// The cache entry must go whenever the status may have changed, even if the
	// request does not wait for it.
	invalidate := func() {
		cctx, cancel := detach(ctx)
		defer cancel()
		s.d.AuthCache.InvalidateAuthCacheByKey(cctx, key.Key)
	}
	switch {
	case ownKey && status == KeyStatusActive && lockedNow[key.ID]:
		// The owner never lifts a lock, not even as an admin.
		return nil, ErrKeyAdminLocked
	case ownKey:
		// The actor's own, unlocked key: an owner's choice, no lock involved.
		if key.Status != status {
			if err := s.writeKeyStatus(ctx, key, status); err != nil {
				if errors.Is(err, service.ErrAPIKeyNotFound) {
					return nil, domain.ErrNotFound
				}
				return nil, err
			}
			invalidate()
		}
	case status == KeyStatusInactive:
		_, changed, err := s.st.LockKeyOff(ctx, key.ID, a.createdBy(), a.ownNativeID())
		if err != nil {
			return nil, err
		}
		if changed {
			invalidate()
		}
	default:
		changed, err := s.st.UnlockKeyOn(ctx, key.ID, KeyStatusInactive, service.StatusAPIKeyDisabled)
		if err != nil {
			return nil, err
		}
		if changed {
			invalidate()
		}
	}
	// The answer is the key as it is stored now (a concurrent change included).
	fresh, err := s.d.APIKeys.GetByID(ctx, keyID)
	if errors.Is(err, service.ErrAPIKeyNotFound) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	lockedNow, err = s.st.LockedKeys(ctx, []int64{keyID})
	if err != nil {
		return nil, err
	}
	v := keyView(fresh)
	v.setMember(md)
	v.AdminLocked = lockedNow[keyID]
	return &v, nil
}

// ErrKeyAdminLocked: the key carries an administrative lock and the actor is its
// owner; only another administrator can switch it on again.
var ErrKeyAdminLocked = errors.New("teamsvc: this key was disabled by an administrator")

// KeyAdminLockedReason is the reason of the error upstream's key update returns
// when the owner of an admin-locked key tries to switch it on (HTTP 403).
const KeyAdminLockedReason = "GATEX_KEY_ADMIN_LOCKED"

// NewKeyStatusGuard builds the guard for service.SetGatexAPIKeyStatusGuard: the
// owner of a key may set any status except "active" on a key that carries an
// administrative lock. A lookup failure refuses too (fail closed): an outage
// must not be a way around the lock.
func NewKeyStatusGuard(st *store.Store) service.GatexAPIKeyStatusGuard {
	return func(ctx context.Context, keyID int64, newStatus string) error {
		if newStatus != KeyStatusActive {
			return nil
		}
		locked, err := st.LockedKeys(ctx, []int64{keyID})
		if err != nil {
			return infraerrors.ServiceUnavailable("GATEX_KEY_LOCK_UNAVAILABLE", "the key cannot be enabled right now")
		}
		if locked[keyID] {
			return infraerrors.Forbidden(KeyAdminLockedReason, "this key was disabled by an administrator")
		}
		return nil
	}
}

// NewKeyDeleteGuard builds the guard for service.SetGatexAPIKeyDeleteGuard: the
// owner of a key cannot delete it while it carries an administrative lock.
// Otherwise deleting the key (which frees its value) and creating a new key with
// the same value would yield an active, unlocked key with the same secret.
// While the locked key exists, upstream's Create refuses its value (ExistsByKey,
// and the unique index behind it). A lookup failure refuses too (fail closed).
func NewKeyDeleteGuard(st *store.Store) service.GatexAPIKeyDeleteGuard {
	return func(ctx context.Context, keyID int64) error {
		locked, err := st.LockedKeys(ctx, []int64{keyID})
		if err != nil {
			return infraerrors.ServiceUnavailable("GATEX_KEY_LOCK_UNAVAILABLE", "the key cannot be deleted right now")
		}
		if locked[keyID] {
			return infraerrors.Forbidden(KeyAdminLockedReason, "this key was disabled by an administrator")
		}
		return nil
	}
}

// InstallKeyStatusGuard installs both key guards (status and delete) into the
// upstream API key service. The wiring calls it at startup, next to the
// token-issue guard.
func InstallKeyStatusGuard(st *store.Store) {
	if st == nil {
		panic("teamsvc: InstallKeyStatusGuard needs a store")
	}
	service.SetGatexAPIKeyStatusGuard(NewKeyStatusGuard(st))
	service.SetGatexAPIKeyDeleteGuard(NewKeyDeleteGuard(st))
}

// OwnTransfer is a ledger row seen from one of its two sides.
type OwnTransfer struct {
	TransferView
	// Direction is "in" when the caller's row received the amount, "out" when it
	// paid it.
	Direction string
	// Named is set for a masked party that is shown by name and role anyway
	// (see nameAdminCounterparts); nil otherwise.
	ActorNamed, FromNamed, ToNamed *NamedParty
}

// Roles a named counterpart is shown with.
const (
	PartyTeamAdmin     = "team_admin"
	PartyPlatformAdmin = "platform_admin"
)

// NamedParty is a counterpart outside the caller's view that handled the
// caller's money as an administrator.
type NamedParty struct {
	DisplayName string
	Role        string
}

// Transfer directions relative to the caller.
const (
	DirectionIn  = "in"
	DirectionOut = "out"
)

// ListOwnTransfers pages the ledger rows that touch the caller's OWN current
// membership (its upstream row as sender or receiver), newest first. It is open
// to every valid actor, team members included. Counterparts are masked by the
// same rule as every other ledger listing (maskTransfers): whoever lies outside
// the caller's scope, and any upstream admin row for a non-platform caller, has
// no id.
//
// One rule is the caller's own: the note of every row is shown. Each of these
// rows moved the caller's own money, so its note is theirs to read even when the
// other side is masked. (The team and member listings keep dropping the note of
// a row with a masked party; this exception exists only here, where every row
// has the caller's own upstream row on one side.)
func (s *Service) ListOwnTransfers(ctx context.Context, a Actor, f store.TransferFilter, p store.Page) ([]OwnTransfer, int, error) {
	if err := a.valid(); err != nil {
		return nil, 0, err
	}
	if err := validLedgerKind(f.Kind); err != nil {
		return nil, 0, err
	}
	own := a.ownNativeID()
	if own <= 0 {
		return []OwnTransfer{}, 0, nil
	}
	rows, n, err := s.st.ListBalanceTransfersByMember(ctx, own, f, p)
	if err != nil {
		return nil, 0, err
	}
	views, err := s.maskTransfers(ctx, a, rows)
	if err != nil {
		return nil, 0, err
	}
	out := make([]OwnTransfer, len(rows))
	for i, r := range rows {
		out[i] = OwnTransfer{TransferView: views[i], Direction: DirectionOut}
		if r.ToNativeUserID != nil && *r.ToNativeUserID == own {
			out[i].Direction = DirectionIn
		}
		// The store selected the row because `own` is its sender or receiver.
		out[i].Notes = r.Notes
	}
	if err := s.nameAdminCounterparts(ctx, a, rows, out); err != nil {
		return nil, 0, err
	}
	return out, n, nil
}

// nameAdminCounterparts gives the display name and role of a masked party of a
// row of the caller's own ledger when that party is an administrator who could
// have handled the caller's money:
//
//   - platform_admin: the party's upstream row is a genuine platform-admin row
//     (same test as authsvc.IsPlatformAdminRow, on current data);
//   - team_admin: the party is an active team_admin of the caller's team or of
//     one of its ancestors.
//
// Only the display name is given; the party stays without an id and
// *External stays true. Everyone else outside the caller's view stays masked.
//
// The ledger records no role or team at the time of the operation, so this is
// judged on the CURRENT state: a past handler who has since been demoted,
// disabled or removed (or moved out of the caller's ancestry) is masked again.
// Only administrators can move balance, so this errs on the side of showing
// less. Not for platform callers (nothing is masked for them).
func (s *Service) nameAdminCounterparts(ctx context.Context, a Actor, rows []domain.BalanceTransfer, out []OwnTransfer) error {
	if a.platform {
		return nil
	}
	need := map[int64]bool{}
	for i, r := range rows {
		if out[i].FromExternal && r.FromNativeUserID != nil {
			need[*r.FromNativeUserID] = true
		}
		if out[i].ToExternal && r.ToNativeUserID != nil {
			need[*r.ToNativeUserID] = true
		}
		if out[i].ActorExternal && r.ActorNativeUserID != nil {
			need[*r.ActorNativeUserID] = true
		}
	}
	if len(need) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(need))
	for id := range need {
		ids = append(ids, id)
	}
	cps, err := s.st.ResolveCounterparts(ctx, ids)
	if err != nil {
		return err
	}
	named := make(map[int64]*NamedParty, len(cps))
	for _, c := range cps {
		if role := a.adminRoleSeenBy(c); role != "" {
			named[c.NativeUserID] = &NamedParty{DisplayName: c.PersonDisplayName, Role: role}
		}
	}
	pick := func(id *int64, external bool) *NamedParty {
		if id == nil || !external {
			return nil
		}
		return named[*id]
	}
	for i, r := range rows {
		out[i].FromNamed = pick(r.FromNativeUserID, out[i].FromExternal)
		out[i].ToNamed = pick(r.ToNativeUserID, out[i].ToExternal)
		out[i].ActorNamed = pick(r.ActorNativeUserID, out[i].ActorExternal)
	}
	return nil
}

// adminRoleSeenBy classifies a counterpart for a non-platform viewer: the
// role it is named with, or "" when it stays masked.
func (a Actor) adminRoleSeenBy(c store.Counterpart) string {
	// Same liveness as store's effectiveCond: member, person, upstream row,
	// team and every ancestor team active and not deleted.
	live := c.MemberLive && c.MemberStatus == domain.StatusActive &&
		c.PersonLive && c.PersonStatus == domain.StatusActive &&
		c.NativeLive && c.TeamLive && c.TeamStatus == domain.StatusActive && c.ChainActive
	if !live {
		return ""
	}
	if c.NativeRole == service.RoleAdmin {
		// A genuine platform-admin row sits in the root team and carries the
		// person's own email. Any other upstream admin row is a tampered one
		// (ErrTamperedAdminRow): never named.
		if c.TeamKind == domain.KindRoot && domain.NormalizeEmail(c.NativeEmail) == domain.NormalizeEmail(c.PersonEmail) {
			return PartyPlatformAdmin
		}
		return ""
	}
	// The root team's team_admin role is reserved for platform admins
	// (NewMemberActor refuses it), and the root is everyone's ancestor, so a
	// root-team row that is not a platform-admin row is never named.
	if c.TeamKind == domain.KindRoot {
		return ""
	}
	if c.MemberRole == domain.RoleTeamAdmin && domain.InScope(c.TeamPath, a.scope) {
		return PartyTeamAdmin
	}
	return ""
}
