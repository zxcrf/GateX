package teamsvc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"golang.org/x/crypto/bcrypt"

	dbent "github.com/Wei-Shaw/sub2api/ent"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/managedmode"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// UserRepository is the subset of service.UserRepository used. It must be the
// real upstream repository: Create and AdjustBalance join the Ent transaction
// carried by Store.WithTx.
type UserRepository interface {
	Create(ctx context.Context, user *service.User) error
	GetByID(ctx context.Context, id int64) (*service.User, error)
	AdjustBalance(ctx context.Context, id int64, delta float64) (service.BalanceChange, error)
}

// AdminUsers is the subset of service.AdminService used (it invalidates the
// upstream auth cache itself). It is only ever called by the projector and the
// purge code, never inside a GateX transaction.
type AdminUsers interface {
	UpdateUser(ctx context.Context, id int64, input *service.UpdateUserInput) (*service.User, error)
	DeleteUser(ctx context.Context, id int64) error
}

// SessionRevoker is satisfied by *service.AuthService.
type SessionRevoker interface {
	RevokeAllUserSessions(ctx context.Context, userID int64) error
}

// Settings is satisfied by *service.SettingService.
type Settings interface {
	GetDefaultConcurrency(ctx context.Context) int
	IsUngroupedKeySchedulingAllowed(ctx context.Context) bool
	IsRegistrationEnabled(ctx context.Context) bool
	IsBackendModeEnabled(ctx context.Context) bool
}

// AuthCacheInvalidator is satisfied by the upstream API-key auth cache
// (service.APIKeyAuthCacheInvalidator).
type AuthCacheInvalidator interface {
	InvalidateAuthCacheByUserID(ctx context.Context, userID int64)
	// InvalidateAuthCacheByKey drops one key's cached auth entry, so a status
	// change is seen by the gateway at once.
	InvalidateAuthCacheByKey(ctx context.Context, key string)
}

// BalanceCacheInvalidator is satisfied by *service.BillingCacheService.
type BalanceCacheInvalidator interface {
	InvalidateUserBalance(ctx context.Context, userID int64) error
}

// PlatformQuotaStore is the part of service.UserPlatformQuotaRepository that
// upstream's admin handler uses to change a user's per-platform cost quotas.
type PlatformQuotaStore interface {
	UpsertForUser(ctx context.Context, userID int64, records []service.UserPlatformQuotaRecord) error
	ResetExpiredWindow(ctx context.Context, userID int64, platform string, window string, newStart time.Time) error
}

// PlatformQuotaCache is the call upstream's admin handler makes after a quota
// write (satisfied by service.BillingCache, the cache itself).
type PlatformQuotaCache interface {
	DeleteUserPlatformQuotaCache(ctx context.Context, userID int64, platform string) error
}

// APIKeyLister is the part of service.APIKeyRepository used: listing, and the
// two calls upstream's own APIKeyService.Update makes to change a key's status
// (GetByID, then Update with a field mask; the auth cache is invalidated after).
type APIKeyLister interface {
	ListByUserID(ctx context.Context, userID int64, params pagination.PaginationParams, filters service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error)
	GetByID(ctx context.Context, id int64) (*service.APIKey, error)
	Update(ctx context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error
}

// PersonCredentials is satisfied by *authsvc.Service. Contract:
//   - ForceLogout revokes every GateX session of the person AND every upstream
//     token family minted through them, and rotates the unusable password of
//     every non-admin member row (so issued access tokens die at once);
//   - AdminResetPassword stores the new password hash (and syncs upstream admin
//     rows, ruling 7) and then does everything ForceLogout does.
type PersonCredentials interface {
	ForceLogout(ctx context.Context, gatexUserID int64) (authsvc.ForceLogoutResult, error)
	AdminResetPassword(ctx context.Context, gatexUserID int64, newPassword string, mustChange bool) error
}

// RedeemCodeWriter writes upstream's balance-adjustment audit row after a mint
// (satisfied by service.RedeemCodeRepository). Optional.
type RedeemCodeWriter interface {
	Create(ctx context.Context, code *service.RedeemCode) error
}

// Deps are the collaborators of Service. Every field except PasswordCost is required: a nil cache invalidator would let a
// reclaimed balance stay spendable from a stale cache.
type Deps struct {
	Users          UserRepository
	Admin          AdminUsers
	Sessions       SessionRevoker
	Settings       Settings
	APIKeys        APIKeyLister
	AuthCache      AuthCacheInvalidator
	BillingCache   BalanceCacheInvalidator
	PersonSessions PersonCredentials
	// Quotas and QuotaCache are what per-platform quota writes go through. They
	// are set together; without them quota writes answer ErrQuotasUnavailable
	// (the module wiring requires both).
	Quotas     PlatformQuotaStore
	QuotaCache PlatformQuotaCache
	// RedeemCodes is REQUIRED: Mint writes upstream's admin-balance adjustment row
	// (redeem_codes, upstream's balance history) best-effort AFTER the mint
	// committed, and a silently missing history row is worse than a startup error.
	// Set NoBalanceHistory to run without it on purpose.
	RedeemCodes RedeemCodeWriter
	// NoBalanceHistory explicitly opts out of the upstream balance-history row.
	NoBalanceHistory bool
	// KeyImporter creates keys with a given value (ImportKey). Optional: without
	// it ImportKey answers ErrKeyImportUnavailable.
	KeyImporter KeyImporter
	// TrustForwardedIP reports whether the gateway takes the client address of
	// an API key's IP rules from raw forwarding headers
	// (security.trust_forwarded_ip_for_api_key_acl, live). Optional: only
	// Preflight reads it.
	TrustForwardedIP func() bool
	// GrantsChanged tells the gateway's grants snapshot that a key's model
	// scope changed, here and on the other instances (grants.Service.Changed).
	// Optional: without it a scope change waits for the snapshot's next poll.
	GrantsChanged func(context.Context)
	// ManagedMode is 平台托管模式 (#59): while it is on, an administrator who is
	// not the platform administrator cannot switch their own key on or off
	// (SetKeyStatus). Optional: nil is always off.
	ManagedMode *managedmode.Mode
	// PasswordCost is the bcrypt cost for temporary passwords; values below
	// bcrypt.DefaultCost (including 0) are raised to it.
	PasswordCost int
	// testOnlyPasswordCost replaces the cost when non-zero. It is unexported and
	// only settable from this package's tests (export_test.go).
	testOnlyPasswordCost int
}

// Service implements the team and member operations.
type Service struct {
	st      *store.Store
	d       Deps
	projSem chan struct{} // bounds concurrently held per-row projection locks (sized from the pool)
}

// The pool size must be FINAL before New: the projection limit is computed once.
// Shrinking the pool afterwards reintroduces the self-deadlock (Preflight warns).

// ProjectionLimit is the maximum number of per-row projection locks held at once,
// derived from the database pool size at construction (see the projector).
func (s *Service) ProjectionLimit() int { return cap(s.projSem) }

// New builds a Service.
func New(st *store.Store, d Deps) (*Service, error) {
	switch {
	case st == nil:
		return nil, errors.New("teamsvc: nil store")
	case d.Users == nil, d.Admin == nil, d.Sessions == nil, d.Settings == nil, d.APIKeys == nil,
		d.AuthCache == nil, d.BillingCache == nil, d.PersonSessions == nil:
		return nil, errors.New("teamsvc: Users, Admin, Sessions, Settings, APIKeys, AuthCache, BillingCache and PersonSessions are required")
	case (d.Quotas == nil) != (d.QuotaCache == nil):
		return nil, errors.New("teamsvc: Quotas and QuotaCache are set together (a quota write without its cache invalidation takes effect up to an hour late)")
	case d.RedeemCodes == nil && !d.NoBalanceHistory:
		return nil, errors.New("teamsvc: RedeemCodes is required (set NoBalanceHistory to run without upstream balance history)")
	}
	if d.PasswordCost < bcrypt.DefaultCost {
		d.PasswordCost = bcrypt.DefaultCost
	}
	if d.testOnlyPasswordCost != 0 {
		d.PasswordCost = d.testOnlyPasswordCost
	}
	limit, err := poolLimit(st.DB())
	if err != nil {
		return nil, err
	}
	return &Service{st: st, d: d, projSem: make(chan struct{}, limit)}, nil
}

// PersonInfo is a human as shown to team admins (never the password hash).
type PersonInfo struct {
	ID                 int64
	Email              string
	DisplayName        string
	Status             string
	DisabledReason     string
	MustChangePassword bool
	LastLoginAt        *time.Time
}

func personInfo(u domain.User) PersonInfo {
	return PersonInfo{ID: u.ID, Email: u.Email, DisplayName: u.DisplayName, Status: u.Status,
		DisabledReason: u.DisabledReason, MustChangePassword: u.MustChangePassword, LastLoginAt: u.LastLoginAt}
}

// MemberView is a member with its person, team and effective status.
type MemberView struct {
	Member domain.Member
	Person PersonInfo
	Team   domain.Team
	// EffectiveStatus is the status the upstream row must have: "active" iff
	// member, person, team and every ancestor are active.
	EffectiveStatus string
	// Balance is the balance of the member's upstream users row (0 when the
	// row no longer exists).
	Balance float64
}

// ---- scope resolution ------------------------------------------------------

func notFound(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return domain.ErrNotFound
	}
	return err
}

// teamInScope resolves a live team inside the actor's scope; everything else
// is domain.ErrNotFound.
func (s *Service) teamInScope(ctx context.Context, a Actor, id int64) (*domain.Team, error) {
	t, err := s.teamInScopeRaw(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if t.DeletedAt != nil {
		return nil, domain.ErrNotFound
	}
	return t, nil
}

// teamInScopeRaw is teamInScope but also returns soft-deleted teams.
func (s *Service) teamInScopeRaw(ctx context.Context, a Actor, id int64) (*domain.Team, error) {
	t, err := s.st.GetTeamByIDRaw(ctx, id)
	if err != nil {
		return nil, notFound(err)
	}
	if !domain.InScope(a.scope, t.Path) {
		return nil, domain.ErrNotFound
	}
	return t, nil
}

// isAdminRow reports whether an upstream users row has role=admin. A row that
// no longer exists is not an admin row.
func (s *Service) isAdminRow(ctx context.Context, nativeID int64) (bool, error) {
	if dbent.TxFromContext(ctx) != nil {
		// Inside a transaction no second pooled connection may be taken: read the
		// role on the transaction's own connection.
		role, err := s.st.GetNativeRole(ctx, nativeID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return role == service.RoleAdmin, err
	}
	u, err := s.d.Users.GetByID(ctx, nativeID)
	if errors.Is(err, service.ErrUserNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return u.Role == service.RoleAdmin, nil
}

// resolveMember applies the scope rules to a loaded member: it must belong to a
// live team inside the actor's scope and, unless the actor is the platform,
// must not be an upstream admin row (those are invisible to everyone else).
func (s *Service) resolveMember(ctx context.Context, a Actor, md *domain.MemberDetail) error {
	if md.DeletedAt != nil || md.Team.DeletedAt != nil || !domain.InScope(a.scope, md.Team.Path) {
		return domain.ErrNotFound
	}
	if a.platform {
		return nil
	}
	admin, err := s.isAdminRow(ctx, md.NativeUserID)
	if err != nil {
		return err
	}
	if admin {
		return domain.ErrNotFound
	}
	return nil
}

// memberInScope resolves a member the actor may see (see resolveMember).
func (s *Service) memberInScope(ctx context.Context, a Actor, id int64) (*domain.MemberDetail, error) {
	md, err := s.st.GetMemberDetail(ctx, id)
	if err != nil {
		return nil, notFound(err)
	}
	if err := s.resolveMember(ctx, a, md); err != nil {
		return nil, err
	}
	return md, nil
}

// memberTarget is memberInScope plus the "not yourself" rule.
func (s *Service) memberTarget(ctx context.Context, a Actor, id int64) (*domain.MemberDetail, error) {
	md, err := s.memberInScope(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if a.member != nil && md.ID == a.member.ID {
		return nil, ErrSelfTarget
	}
	return md, nil
}

// withMember re-authorises the target and runs fn in one transaction that
// holds the target's user row and then its team row (FOR NO KEY UPDATE), so a concurrent MoveTeam cannot change
// the path the check was made against. Only GateX writes belong in fn.
func (s *Service) withMember(ctx context.Context, a Actor, id int64, notSelf bool, fn func(ctx context.Context, md *domain.MemberDetail) error) error {
	return s.st.WithTxRetry(ctx, retryAttempts, func(ctx context.Context) error {
		md, err := s.st.GetMemberDetailLockTeam(ctx, id)
		if err != nil {
			return notFound(err)
		}
		if err := s.resolveMember(ctx, a, md); err != nil {
			return err
		}
		if notSelf && a.member != nil && md.ID == a.member.ID {
			return ErrSelfTarget
		}
		return fn(ctx, md)
	})
}

const retryAttempts = 3

// ---- effective status ------------------------------------------------------

// teamChainActive reports whether t and all its ancestors are live and active.
func (s *Service) teamChainActive(ctx context.Context, t *domain.Team) (bool, error) {
	if t.DeletedAt != nil || t.Status != domain.StatusActive {
		return false, nil
	}
	anc, err := s.st.ListAncestors(ctx, t.ID)
	if err != nil {
		return false, err
	}
	for _, p := range anc {
		if p.DeletedAt != nil || p.Status != domain.StatusActive {
			return false, nil
		}
	}
	return true, nil
}

func desiredStatus(m domain.Member, u domain.User, chainActive bool) string {
	if chainActive && m.Status == domain.StatusActive && u.Status == domain.StatusActive && u.DeletedAt == nil && m.DeletedAt == nil {
		return domain.StatusActive
	}
	return domain.StatusDisabled
}

// teamIndex holds the teams of a scope plus its ancestors for chain checks.
type teamIndex map[int64]domain.Team

func (s *Service) loadIndex(ctx context.Context, scopePath string, includeDeleted bool) (teamIndex, []domain.Team, error) {
	subtree, err := s.st.ListSubtree(ctx, scopePath, includeDeleted)
	if err != nil {
		return nil, nil, err
	}
	idx := make(teamIndex, len(subtree))
	for _, t := range subtree {
		idx[t.ID] = t
	}
	ids, err := domain.PathIDs(scopePath)
	if err != nil {
		return nil, nil, err
	}
	anc, err := s.st.ListAncestors(ctx, ids[len(ids)-1])
	if err != nil {
		return nil, nil, err
	}
	for _, t := range anc {
		idx[t.ID] = t
	}
	return idx, subtree, nil
}

func (idx teamIndex) chainActive(t domain.Team) bool {
	ids, err := domain.PathIDs(t.Path)
	if err != nil {
		return false
	}
	for _, id := range ids {
		p, ok := idx[id]
		if !ok || p.DeletedAt != nil || p.Status != domain.StatusActive {
			return false
		}
	}
	return true
}

// ---- upstream helpers -------------------------------------------------------

// ---- passwords --------------------------------------------------------------

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// newTempPassword returns a 22-character URL-safe random password.
func newTempPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// unusableHash is a bcrypt hash of 32 random bytes that nobody knows. The
// lowest cost is used on purpose: the secret has 256 bits of entropy and is
// discarded, so the work factor adds nothing.
func unusableHash() (string, error) {
	pw, err := randomHex(32)
	if err != nil {
		return "", err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.MinCost)
	return string(h), err
}

func (s *Service) hashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), s.d.PasswordCost)
	return string(h), err
}

func validateTempPassword(pw string) error {
	if len(pw) < 8 || len(pw) > 72 {
		return fmt.Errorf("%w: password must be 8-72 bytes", ErrInvalidInput)
	}
	return nil
}

// ---- small utilities --------------------------------------------------------

func sortedUnique(ids []int64) []int64 {
	out := append([]int64{}, ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	n := 0
	for i, v := range out {
		if i == 0 || v != out[i-1] {
			out[n] = v
			n++
		}
	}
	return out[:n]
}

func sameSet(a, b []int64) bool {
	x, y := sortedUnique(a), sortedUnique(b)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

func (s *Service) invalidateUser(ctx context.Context, id int64) {
	s.d.AuthCache.InvalidateAuthCacheByUserID(ctx, id)
	_ = s.d.BillingCache.InvalidateUserBalance(ctx, id)
}

// collectMembers returns every non-deleted member of a team in all statuses.
func (s *Service) collectMembers(ctx context.Context, teamID int64) ([]domain.MemberDetail, error) {
	var out []domain.MemberDetail
	for off := 0; ; off += store.MaxPageSize {
		page, _, err := s.st.ListMembersByTeam(ctx, teamID, store.AllStatuses, store.Page{Limit: store.MaxPageSize, Offset: off})
		if err != nil {
			return nil, err
		}
		out = append(out, page...)
		if len(page) < store.MaxPageSize {
			return out, nil
		}
	}
}

// Warning is an operational prerequisite that is not met.
type Warning struct {
	Code    string
	Message string
	// Count is how many things the warning is about, for the warnings that count
	// something (0 otherwise).
	Count int
}

// Preflight reports upstream settings that weaken GateX's guarantees. B6 calls
// it at startup and logs every warning. It never fails and changes nothing.
//   - ungrouped_key_scheduling: with upstream's "allow ungrouped key scheduling"
//     on, keys without a group bypass group-grant gating entirely.
//   - registration_enabled: anyone could register the predictable synthetic
//     addresses (the token guard neutralises login, but registration must be off).
//   - backend_mode: upstream's backend mode blocks every non-admin user, which
//     makes GateX member rows unusable.
func (s *Service) Preflight(ctx context.Context) []Warning {
	var out []Warning
	maxOpen := s.st.DB().Stats().MaxOpenConnections
	switch {
	case maxOpen == 0:
		out = append(out, Warning{Code: "pool_unlimited", Message: "the database pool is unlimited: the projection limit assumed 16 concurrent projections; bound the pool (SetMaxOpenConns) BEFORE teamsvc.New so the limit can be derived from it"})
	case (maxOpen-poolReserve)/2 < s.ProjectionLimit():
		out = append(out, Warning{Code: "pool_shrunk", Message: fmt.Sprintf("the database pool now allows %d connections but the projection limit %d assumes more; the pool must be final before teamsvc.New (a smaller pool can deadlock projections)", maxOpen, s.ProjectionLimit())})
	}
	if n := s.ProjectionLimit(); n < maxProjections {
		out = append(out, Warning{Code: "projection_concurrency", Message: fmt.Sprintf("the database pool limits concurrent upstream projections to %d (default %d); raise the pool size for more throughput", n, maxProjections)})
	}
	if s.d.Settings.IsUngroupedKeySchedulingAllowed(ctx) {
		out = append(out, Warning{Code: "ungrouped_key_scheduling", Message: "ungrouped key scheduling is ON: API keys without a group bypass team group grants; turn it off"})
	}
	if s.d.Settings.IsRegistrationEnabled(ctx) {
		out = append(out, Warning{Code: "registration_enabled", Message: "self-registration is ON: predictable synthetic member addresses can be registered by outsiders; turn it off"})
	}
	if s.d.Settings.IsBackendModeEnabled(ctx) {
		out = append(out, Warning{Code: "backend_mode", Message: "backend mode is ON: it blocks every non-admin user, so team member rows cannot work; turn it off"})
	}
	out = append(out, s.forwardedIPWarning(ctx)...)
	return append(out, s.leftoversWarning(ctx)...)
}

// WarningForwardedIPWithWhitelist: the gateway trusts raw forwarding headers
// for the client address while API keys carry an IP whitelist.
const WarningForwardedIPWithWhitelist = "forwarded_ip_trusted_with_ip_whitelist"

// forwardedIPWarning: with security.trust_forwarded_ip_for_api_key_acl on, the
// gateway takes the client address of a key's IP rules from X-Forwarded-For,
// X-Real-IP or CF-Connecting-IP as sent, so a caller outside a key's whitelist
// passes it by sending one of those headers. Only a problem once a key carries a
// whitelist. A count that cannot be read is no warning (Preflight is advice).
func (s *Service) forwardedIPWarning(ctx context.Context) []Warning {
	if s.d.TrustForwardedIP == nil || !s.d.TrustForwardedIP() {
		return nil
	}
	n, err := s.st.CountKeysWithIPWhitelist(ctx)
	if err != nil || n == 0 {
		return nil
	}
	return []Warning{{Code: WarningForwardedIPWithWhitelist, Count: n, Message: fmt.Sprintf(
		"%d API key(s) carry an IP whitelist while security.trust_forwarded_ip_for_api_key_acl is ON: a caller can pass a whitelist by sending X-Forwarded-For / X-Real-IP / CF-Connecting-IP; set SECURITY_TRUST_FORWARDED_IP_FOR_API_KEY_ACL=false and list the front proxy in SERVER_TRUSTED_PROXIES", n)}}
}

func projectionErr(failed int) error {
	if failed == 0 {
		return nil
	}
	return fmt.Errorf("%w: %d row(s) failed", ErrProjectionIncomplete, failed)
}

// projectionFailures is projectionErr that also names the first failure's reason.
func projectionFailures(failed []RowFailure) error {
	if len(failed) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %d row(s) failed, first: %s", ErrProjectionIncomplete, len(failed), failed[0].Reason)
}
