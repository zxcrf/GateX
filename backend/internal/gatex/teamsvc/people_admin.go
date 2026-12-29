package teamsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

var (
	// ErrPersonExists: a live person already has this email.
	ErrPersonExists = errors.New("teamsvc: a person with this email already exists")
	// ErrPersonHasMemberships: the person still has a membership that is not
	// removed; remove the memberships first.
	ErrPersonHasMemberships = errors.New("teamsvc: the person still has memberships")
	// ErrQuotasUnavailable: this Service was built without the quota store (as
	// upstream's handler answers when it has no quota repository).
	ErrQuotasUnavailable = errors.New("teamsvc: the platform quota service is not available")
	// ErrQuotaNotFound: the member has no quota configured for that platform, so
	// there is no window to reset.
	ErrQuotaNotFound = errors.New("teamsvc: the member has no quota for this platform")
)

// CreatePerson creates a human in their first team (platform only). It is
// CreateMember for someone new: a live person's email is refused
// (ErrPersonExists) instead of being added to the team. A person always starts
// with a team, because one without is disabled (no_team) and AIStack, which
// reads the same row, can do nothing with them.
func (s *Service) CreatePerson(ctx context.Context, a Actor, in CreateMemberInput) (*CreateMemberResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	switch _, err := s.st.GetUserByEmail(ctx, domain.NormalizeEmail(in.Email)); {
	case err == nil:
		return nil, ErrPersonExists
	case !errors.Is(err, domain.ErrNotFound):
		return nil, err
	}
	return s.CreateMember(ctx, a, in)
}

// DeletePerson soft-deletes a human who has no membership left (platform only).
//
//   - A person who holds a platform-admin row is refused (ErrPlatformAdminHolder).
//   - A membership that is not removed refuses the deletion
//     (ErrPersonHasMemberships): remove the memberships first, which is where
//     access is closed.
//   - A removed membership whose upstream row still holds a non-zero balance
//     refuses it too (*PersonHasBalanceError, matching ErrPersonHasBalance, with
//     the rows and amounts): the purge below would delete that money with the
//     row. Nothing is purged in that case.
//   - Then, independent of the request's cancellation: every GateX session ends;
//     each REMOVED membership is purged exactly as DeleteTeam purges one (its
//     disabled upstream row is deleted, the member row marked deleted), which
//     also frees the generated upstream address so the same email can join that
//     team again as a new person; finally the person is soft-deleted, in a
//     transaction that re-checks the memberships under the person's row lock.
//
// A purge that fails leaves the person in place (ErrPurgeIncomplete with the
// report); the call can simply be repeated. The email is free again afterwards.
func (s *Service) DeletePerson(ctx context.Context, a Actor, userID int64) (*PurgeReport, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	u, err := s.livePerson(ctx, userID)
	if err != nil {
		return nil, err
	}
	holder, err := s.holdsProtectedRow(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if holder {
		return nil, errHolder()
	}
	live, err := s.st.ListMembersByUser(ctx, u.ID, store.NonRemoved)
	if err != nil {
		return nil, err
	}
	if len(live) > 0 {
		return nil, ErrPersonHasMemberships
	}
	// Money first: purging a removed membership deletes its upstream row together
	// with whatever balance it holds, so any balance refuses the deletion before
	// anything is touched.
	held, err := s.heldBalances(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if len(held) > 0 {
		return nil, &BalanceHeldError{Kind: ErrPersonHasBalance, Held: held}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := detach(ctx)
	defer cancel()

	rep := &PurgeReport{}
	if _, err := s.d.PersonSessions.ForceLogout(ctx, u.ID); err != nil {
		return rep, fmt.Errorf("%w: end sessions: %v", ErrPurgeIncomplete, err)
	}
	// Every removed membership whose purge is not finished, in any team: also the
	// ones a previous attempt claimed and then did not get to delete upstream.
	pending, err := s.st.ListPurgePendingByUser(ctx, u.ID)
	if err != nil {
		return rep, err
	}
	for _, m := range pending {
		perr := s.purgeMember(ctx, m)
		// What was checked above may no longer hold: the purge decides again from
		// fresh rows under the person's lock. A membership that came back, or
		// balance that appeared, is the same refusal as if it had been there
		// from the start, and that row is left alone.
		var np *notPurgeableError
		if errors.As(perr, &np) {
			if np.status != domain.StatusRemoved {
				return rep, ErrPersonHasMemberships
			}
			h := HeldBalance{MemberID: m.ID, NativeUserID: m.NativeUserID, TeamID: m.TeamID, Balance: np.funds.Balance, Frozen: np.funds.Frozen}
			if t, terr := s.st.GetTeamByIDRaw(ctx, m.TeamID); terr == nil {
				h.TeamCode = t.Code
			}
			return rep, &BalanceHeldError{Kind: ErrPersonHasBalance, Held: []HeldBalance{h}}
		}
		if perr != nil {
			rep.Failed = append(rep.Failed, RowFailure{MemberID: m.ID, NativeUserID: m.NativeUserID, Reason: perr.Error()})
			continue
		}
		rep.Purged = append(rep.Purged, m.ID)
	}
	if len(rep.Failed) > 0 {
		return rep, fmt.Errorf("%w: %d member(s) failed", ErrPurgeIncomplete, len(rep.Failed))
	}
	err = s.st.WithTx(ctx, func(txCtx context.Context) error {
		// The update locks the person's row, which every membership creation takes
		// first, so the re-checks cannot race with one. The person is not deleted
		// while any membership is live or any purge is unfinished.
		if err := s.st.SoftDeleteUser(txCtx, u.ID); err != nil {
			return err
		}
		now, err := s.st.ListMembersByUser(txCtx, u.ID, store.NonRemoved)
		if err != nil {
			return err
		}
		if len(now) > 0 {
			return ErrPersonHasMemberships
		}
		left, err := s.st.ListPurgePendingByUser(txCtx, u.ID)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			return fmt.Errorf("%w: %d membership(s) still to purge", ErrPurgeIncomplete, len(left))
		}
		return nil
	})
	if err != nil {
		return rep, notFound(err)
	}
	return rep, nil
}

// ErrPersonHasBalance: a removed membership of the person still holds balance
// (see PersonHasBalanceError); reclaim it first.
var ErrPersonHasBalance = errors.New("teamsvc: a membership of the person still holds balance")

// HeldBalance is what is left on the upstream row of one membership: its
// balance and, separately, its frozen balance (an upstream hold for in-flight
// batch work that has not settled yet).
type HeldBalance struct {
	MemberID     int64
	NativeUserID int64
	TeamID       int64
	TeamCode     string
	Balance      float64
	Frozen       float64
}

// ErrMemberHasFrozenBalance: the member's upstream row has a hold that has not
// settled (frozen balance); it cannot be removed or settled until it has.
var ErrMemberHasFrozenBalance = errors.New("teamsvc: the member has a frozen balance that has not settled")

// BalanceHeldError is the refusal of a deletion that would purge upstream rows
// which still hold balance: Held lists every such member row with its amount.
// Nothing was changed. Kind is ErrPersonHasBalance (DeletePerson) or
// ErrTeamHasBalance (DeleteTeam, PurgeTeam), and the error matches it.
type BalanceHeldError struct {
	Kind error
	Held []HeldBalance
}

func (e *BalanceHeldError) Error() string {
	return fmt.Sprintf("%s (%d member row(s))", e.Kind.Error(), len(e.Held))
}
func (e *BalanceHeldError) Is(target error) bool { return target == e.Kind }

// heldBalances lists the person's memberships whose purge is not finished (any
// team, soft-deleted ones included) and whose upstream row holds a non-zero
// balance or frozen balance.
func (s *Service) heldBalances(ctx context.Context, userID int64) ([]HeldBalance, error) {
	ms, err := s.st.ListPurgePendingByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(ms))
	for i, m := range ms {
		ids[i] = m.NativeUserID
	}
	funds, err := s.st.NativeFundsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []HeldBalance
	for _, m := range ms {
		f := funds[m.NativeUserID]
		if f.Zero() {
			continue
		}
		h := HeldBalance{MemberID: m.ID, NativeUserID: m.NativeUserID, TeamID: m.TeamID, Balance: f.Balance, Frozen: f.Frozen}
		if t, terr := s.st.GetTeamByIDRaw(ctx, m.TeamID); terr == nil {
			h.TeamCode = t.Code
		}
		out = append(out, h)
	}
	return out, nil
}

// MemberLimits is a member with the request limits of its upstream row.
type MemberLimits struct {
	MemberView
	// Concurrency is the row's concurrent-request limit and RPMLimit its
	// requests-per-minute limit (0 = unlimited), as upstream stores them.
	Concurrency int
	RPMLimit    int
	// Quotas are the row's per-platform cost quotas as stored (upstream's lazy
	// window reset is applied by the renderer). Platforms without a row have no limit.
	Quotas []service.UserPlatformQuotaRecord
	// Version identifies the LIMITS shown here (see limitsVersion): it changes
	// when the concurrency, the RPM limit or any platform's quota limits change,
	// and not when usage accumulates or a window is reset.
	Version string
}

// limitsVersion derives the version of a set of limits from the values
// themselves, so nothing has to be stored: a short hash of the concurrency, the
// RPM limit and, by platform, the three quota limits (a missing limit differs
// from 0). Equal limits always give the same version; usage is not part of it.
func limitsVersion(concurrency, rpm int, quotas []service.UserPlatformQuotaRecord) string {
	lim := func(v *float64) string {
		if v == nil {
			return "-"
		}
		return strconv.FormatFloat(*v, 'g', -1, 64)
	}
	rows := make([]string, 0, len(quotas))
	for _, q := range quotas {
		if !q.HasAnyLimit() { // as good as no row at all
			continue
		}
		rows = append(rows, q.Platform+"="+lim(q.DailyLimitUSD)+"/"+lim(q.WeeklyLimitUSD)+"/"+lim(q.MonthlyLimitUSD))
	}
	sort.Strings(rows)
	sum := sha256.Sum256([]byte(fmt.Sprintf("v1|%d|%d|%s", concurrency, rpm, strings.Join(rows, ";"))))
	return hex.EncodeToString(sum[:8])
}

func quotaRecordsOf(quotas []store.NativeQuota) map[int64][]service.UserPlatformQuotaRecord {
	by := map[int64][]service.UserPlatformQuotaRecord{}
	for _, q := range quotas {
		by[q.NativeUserID] = append(by[q.NativeUserID], service.UserPlatformQuotaRecord{
			UserID: q.NativeUserID, Platform: q.Platform,
			DailyLimitUSD: q.DailyLimit, WeeklyLimitUSD: q.WeeklyLimit, MonthlyLimitUSD: q.MonthlyLimit,
			DailyUsageUSD: q.DailyUsage, WeeklyUsageUSD: q.WeeklyUsage, MonthlyUsageUSD: q.MonthlyUsage,
			DailyWindowStart: q.DailyWindowStart, WeeklyWindowStart: q.WeeklyWindowStart, MonthlyWindowStart: q.MonthlyWindow})
	}
	return by
}

// ErrLimitsChanged: the limits_version sent with a change is not the member's
// current one; somebody changed the limits in between.
var ErrLimitsChanged = errors.New("teamsvc: the member's limits have changed")

// LimitsChangedError is ErrLimitsChanged with the member's current limits, for
// the caller to show and decide again.
type LimitsChangedError struct{ Current *MemberLimits }

func (e *LimitsChangedError) Error() string { return ErrLimitsChanged.Error() }
func (e *LimitsChangedError) Unwrap() error { return ErrLimitsChanged }

// GetMemberLimits is one item of ListMemberLimits: same scope, the same
// exclusion of upstream admin rows for non-platform actors, and, like the
// list, not for removed members (domain.ErrNotFound in every such case).
func (s *Service) GetMemberLimits(ctx context.Context, a Actor, memberID int64) (*MemberLimits, error) {
	v, err := s.GetMember(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	if v.Member.Status == domain.StatusRemoved {
		return nil, domain.ErrNotFound
	}
	out, err := s.withLimits(ctx, []MemberView{*v})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

// MemberLimitsQuery narrows ListMemberLimitsQuery.
type MemberLimitsQuery struct {
	Subtree       bool
	Query         string
	ApplyIDFilter bool
	NativeUserIDs []int64
	GatexUserIDs  []int64
	Page          store.Page
}

// ListMemberLimits lists the non-removed members of a team (or its subtree) with
// their request limits and per-platform cost quotas. Scope and the exclusion of
// upstream admin rows are those of ListMembers.
func (s *Service) ListMemberLimits(ctx context.Context, a Actor, teamID int64, subtree bool, p store.Page) ([]MemberLimits, int, error) {
	return s.ListMemberLimitsQuery(ctx, a, teamID, MemberLimitsQuery{Subtree: subtree, Page: p})
}

// ListMemberLimitsQuery lists non-removed members matching q with their request
// limits and per-platform cost quotas.
func (s *Service) ListMemberLimitsQuery(ctx context.Context, a Actor, teamID int64, q MemberLimitsQuery) ([]MemberLimits, int, error) {
	views, total, err := s.ListMembers(ctx, a, teamID, MemberQuery{
		Subtree:       q.Subtree,
		Status:        store.NonRemoved,
		Query:         q.Query,
		ApplyIDFilter: q.ApplyIDFilter,
		NativeUserIDs: q.NativeUserIDs,
		GatexUserIDs:  q.GatexUserIDs,
		Page:          q.Page,
	})
	if err != nil {
		return nil, 0, err
	}
	out, err := s.withLimits(ctx, views)
	return out, total, err
}

// GetOwnLimits returns the caller's own active membership limits (open to every
// valid signed-in member).
func (s *Service) GetOwnLimits(ctx context.Context, a Actor) (*MemberLimits, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	own := a.ownNativeID()
	if own <= 0 {
		return nil, domain.ErrNotFound
	}
	md, err := s.st.GetActiveScopeByNativeUserID(ctx, own)
	if err != nil {
		return nil, notFound(err)
	}
	balances, err := s.st.NativeBalances(ctx, []int64{own})
	if err != nil {
		return nil, err
	}
	limits, err := s.st.NativeLimitsByIDs(ctx, []int64{own})
	if err != nil {
		return nil, err
	}
	lim := limits[own]
	mv := MemberView{
		Member:          md.Member,
		Person:          personInfo(md.User),
		Team:            md.Team,
		EffectiveStatus: domain.StatusActive,
		Balance:         balances[own],
		Concurrency:     lim.Concurrency,
		RPMLimit:        lim.RPMLimit,
	}
	out, err := s.withLimits(ctx, []MemberView{mv})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

// ListOwnKeyIDs returns the caller's live API key IDs, newest first.
func (s *Service) ListOwnKeyIDs(ctx context.Context, a Actor) ([]int64, error) {
	if err := a.valid(); err != nil {
		return nil, err
	}
	own := a.ownNativeID()
	if own <= 0 {
		return []int64{}, nil
	}
	m, err := s.st.ListKeyIDsByNativeUserIDs(ctx, []int64{own})
	if err != nil {
		return nil, err
	}
	if ids := m[own]; ids != nil {
		return ids, nil
	}
	return []int64{}, nil
}

// ListKeyIDsByNativeUserIDs returns live API key IDs grouped by upstream user ID.
func (s *Service) ListKeyIDsByNativeUserIDs(ctx context.Context, nativeUserIDs []int64) (map[int64][]int64, error) {
	return s.st.ListKeyIDsByNativeUserIDs(ctx, nativeUserIDs)
}

// NativeLimitsByIDs returns concurrency and RPM limits for the given upstream user IDs.
func (s *Service) NativeLimitsByIDs(ctx context.Context, nativeUserIDs []int64) (map[int64]store.NativeLimits, error) {
	return s.st.NativeLimitsByIDs(ctx, nativeUserIDs)
}

func (s *Service) withLimits(ctx context.Context, views []MemberView) ([]MemberLimits, error) {
	ids := make([]int64, len(views))
	for i, v := range views {
		ids[i] = v.Member.NativeUserID
	}
	limits, err := s.st.NativeLimitsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	quotas, err := s.st.NativeQuotasByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	by := quotaRecordsOf(quotas)
	out := make([]MemberLimits, len(views))
	for i, v := range views {
		l := limits[v.Member.NativeUserID]
		out[i] = MemberLimits{MemberView: v, Concurrency: l.Concurrency, RPMLimit: l.RPMLimit, Quotas: by[v.Member.NativeUserID]}
		if out[i].Quotas == nil {
			out[i].Quotas = []service.UserPlatformQuotaRecord{}
		}
		out[i].Version = limitsVersion(l.Concurrency, l.RPMLimit, out[i].Quotas)
	}
	return out, nil
}

// currentLimitsVersion reads the limits of one upstream row on the held row
// lock's own connection and returns their version.
func (s *Service) currentLimitsVersion(ctx context.Context, lk *rowLock, nativeID int64) (string, error) {
	ids := []int64{nativeID}
	limits, err := s.st.NativeLimitsOn(ctx, lk.ex(), ids)
	if err != nil {
		return "", err
	}
	quotas, err := s.st.NativeQuotasOn(ctx, lk.ex(), ids)
	if err != nil {
		return "", err
	}
	l := limits[nativeID]
	return limitsVersion(l.Concurrency, l.RPMLimit, quotaRecordsOf(quotas)[nativeID]), nil
}

// MaxLimitValue bounds concurrency and RPM (a sanity bound; upstream itself
// only requires them to be non-negative).
const MaxLimitValue = 1_000_000

// PlatformQuotaInput is the cost quota of one platform. A nil limit means "no
// limit for that window", 0 means "nothing allowed" (upstream's semantics).
type PlatformQuotaInput struct {
	Platform        string
	DailyLimitUSD   *float64
	WeeklyLimitUSD  *float64
	MonthlyLimitUSD *float64
}

// LimitsInput changes a member's request limits; nil fields stay as they are.
type LimitsInput struct {
	Concurrency *int
	RPMLimit    *int
	// Quotas, when non-nil, REPLACES all per-platform cost quotas of the member
	// (upstream's semantics): a platform that is not listed, or is listed with no
	// limit at all, ends up without a quota and its accumulated usage is dropped.
	// An empty list removes every quota.
	Quotas *[]PlatformQuotaInput
	// Version, when not empty, must be the member's current limits version
	// (MemberLimits.Version) or nothing is written (LimitsChangedError). Empty:
	// the change is applied whatever the current limits are.
	Version string
}

// quotaRecords applies the validation rules of upstream's admin handler
// (UpdateUserPlatformQuotas) and builds the records it would store.
func quotaRecords(nativeID int64, quotas []PlatformQuotaInput) ([]service.UserPlatformQuotaRecord, error) {
	if len(quotas) > len(service.AllowedQuotaPlatforms) {
		return nil, fmt.Errorf("%w: platform_quotas length must be <= %d", ErrInvalidInput, len(service.AllowedQuotaPlatforms))
	}
	seen := make(map[string]bool, len(quotas))
	records := make([]service.UserPlatformQuotaRecord, 0, len(quotas))
	for _, q := range quotas {
		if !service.IsAllowedQuotaPlatform(q.Platform) {
			return nil, fmt.Errorf("%w: invalid platform: %q", ErrInvalidInput, q.Platform)
		}
		if seen[q.Platform] {
			return nil, fmt.Errorf("%w: duplicate platform: %s", ErrInvalidInput, q.Platform)
		}
		seen[q.Platform] = true
		for _, f := range []struct {
			name string
			val  *float64
		}{{"daily_limit_usd", q.DailyLimitUSD}, {"weekly_limit_usd", q.WeeklyLimitUSD}, {"monthly_limit_usd", q.MonthlyLimitUSD}} {
			if f.val == nil {
				continue
			}
			if *f.val < 0 {
				return nil, fmt.Errorf("%w: %s must be >= 0", ErrInvalidInput, f.name)
			}
			// An infinite limit would never be reached: the quota would silently not apply.
			if math.IsNaN(*f.val) || math.IsInf(*f.val, 0) {
				return nil, fmt.Errorf("%w: %s must be a finite number", ErrInvalidInput, f.name)
			}
		}
		rec := service.UserPlatformQuotaRecord{UserID: nativeID, Platform: q.Platform,
			DailyLimitUSD: q.DailyLimitUSD, WeeklyLimitUSD: q.WeeklyLimitUSD, MonthlyLimitUSD: q.MonthlyLimitUSD}
		if rec.HasAnyLimit() { // a platform with no limit at all is not stored
			records = append(records, rec)
		}
	}
	return records, nil
}

// SetMemberLimits changes the concurrency limit, the RPM limit and/or the
// per-platform cost quotas of a member's upstream row.
//
// Concurrency and RPM go through upstream's own AdminService.UpdateUser, so
// validation, the column mask and the cache invalidation are upstream's.
// Quotas follow the sequence of upstream's admin handler
// (UpdateUserPlatformQuotas), which has no service behind it: the same
// validation rules, UserPlatformQuotaRepository.UpsertForUser, then the quota
// cache of every platform is invalidated.
//
// Everything is validated before anything is written. The two writes are not
// one transaction (they are not upstream either): request limits first, then
// quotas; an error says which one failed by its message and the stored state is
// what a following read shows.
//
// A team admin may change any member in scope except themselves
// (ErrSelfTarget); the platform admin may change anyone. Upstream admin rows are
// invisible to non-platform actors as everywhere else. A removed member's row is
// not changed (domain.ErrInvalidState).
func (s *Service) SetMemberLimits(ctx context.Context, a Actor, memberID int64, in LimitsInput) (*MemberLimits, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberTarget(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	if in.Concurrency == nil && in.RPMLimit == nil && in.Quotas == nil {
		return nil, fmt.Errorf("%w: provide concurrency, rpm_limit or platform_quotas", ErrInvalidInput)
	}
	var records []service.UserPlatformQuotaRecord
	if in.Quotas != nil {
		if s.d.Quotas == nil {
			return nil, ErrQuotasUnavailable
		}
		if records, err = quotaRecords(md.NativeUserID, *in.Quotas); err != nil {
			return nil, err
		}
	}
	// Upstream reads concurrency 0 as "no limit", so the smallest limit is 1
	// (createMembership never writes less either). rpm_limit 0 does mean
	// "unlimited" and is what every new member row starts with.
	if c := in.Concurrency; c != nil && (*c < 1 || *c > MaxLimitValue) {
		return nil, fmt.Errorf("%w: concurrency must be between 1 and %d", ErrInvalidInput, MaxLimitValue)
	}
	if r := in.RPMLimit; r != nil && (*r < 0 || *r > MaxLimitValue) {
		return nil, fmt.Errorf("%w: rpm_limit must be between 0 and %d", ErrInvalidInput, MaxLimitValue)
	}
	if md.Status == domain.StatusRemoved {
		return nil, domain.ErrInvalidState
	}
	var actorAdmin int64
	if a.platform {
		actorAdmin = a.nativeID
	}
	// Every limits change of a row made through GateX runs under that row's lock
	// (the projection lock: a dedicated connection, bounded by the same
	// semaphore, never taken inside a transaction). Under it the version is
	// compared and the writes are made, so of two changes carrying the same
	// version exactly one finds it current.
	changed, err := s.writeLimitsLocked(ctx, a, md, in, records, actorAdmin)
	if err != nil {
		return nil, err
	}
	cur, err := s.limitsAfterWrite(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	if changed {
		return nil, &LimitsChangedError{Current: cur}
	}
	return cur, nil
}

// writeLimitsLocked compares in.Version (when given) and writes under the row
// lock. stale reports a version that is not current: nothing was written.
func (s *Service) writeLimitsLocked(ctx context.Context, a Actor, md *domain.MemberDetail, in LimitsInput,
	records []service.UserPlatformQuotaRecord, actorAdmin int64) (stale bool, err error) {
	lk, err := s.lockRow(ctx, md.NativeUserID)
	if err != nil {
		return false, err
	}
	defer lk.release()
	if in.Version != "" {
		cur, err := s.currentLimitsVersion(ctx, lk, md.NativeUserID)
		if err != nil {
			return false, err
		}
		if cur != in.Version {
			return true, nil
		}
	}
	if in.Concurrency != nil || in.RPMLimit != nil {
		if err := s.writeRowLimits(ctx, md.NativeUserID, in.Concurrency, in.RPMLimit, actorAdmin); err != nil {
			if errors.Is(err, service.ErrUserNotFound) {
				return false, domain.ErrNotFound
			}
			return false, err
		}
	}
	if in.Quotas != nil {
		if err := s.writeRowQuotas(ctx, md.NativeUserID, records); err != nil {
			return false, fmt.Errorf("platform quotas: %w", err)
		}
		slog.Info("gatex.quota_updated", "actor_member_id", actorMemberID(a), "actor_native_user_id", a.ownNativeID(),
			"target_member_id", md.ID, "target_native_user_id", md.NativeUserID,
			"submitted_count", len(*in.Quotas), "platform_count", len(records))
	}
	return false, nil
}

// limitsAfterWrite reads the member back once a limit is stored: the answer no
// longer depends on the request either.
func (s *Service) limitsAfterWrite(ctx context.Context, a Actor, memberID int64) (*MemberLimits, error) {
	ctx, cancel := detach(ctx)
	defer cancel()
	v, err := s.GetMember(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	out, err := s.withLimits(ctx, []MemberView{*v})
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

// actorMemberID is the acting member's id for a log line (0: none recorded).
func actorMemberID(a Actor) int64 {
	if id := a.createdBy(); id != nil {
		return *id
	}
	return 0
}

// Quota windows that can be reset.
const (
	QuotaWindowDaily   = "daily"
	QuotaWindowWeekly  = "weekly"
	QuotaWindowMonthly = "monthly"
)

// ResetMemberQuotaWindow zeroes the usage of one window of one platform quota
// of a member and starts that window anew, as upstream's admin handler does
// (ResetUserPlatformQuotaWindow: UserPlatformQuotaRepository.ResetExpiredWindow,
// then that platform's quota cache is invalidated). Scope and self rules are
// those of SetMemberLimits. ErrQuotaNotFound when the member has no quota for
// the platform.
func (s *Service) ResetMemberQuotaWindow(ctx context.Context, a Actor, memberID int64, platform, window string) (*MemberLimits, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	md, err := s.memberTarget(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	if !service.IsAllowedQuotaPlatform(platform) {
		return nil, fmt.Errorf("%w: invalid platform: %q", ErrInvalidInput, platform)
	}
	switch window {
	case QuotaWindowDaily, QuotaWindowWeekly, QuotaWindowMonthly:
	default:
		return nil, fmt.Errorf("%w: window must be daily, weekly or monthly", ErrInvalidInput)
	}
	if md.Status == domain.StatusRemoved {
		return nil, domain.ErrInvalidState
	}
	if s.d.Quotas == nil {
		return nil, ErrQuotasUnavailable
	}
	if err := s.resetRowQuotaWindow(ctx, md.NativeUserID, platform, window); err != nil {
		if errors.Is(err, service.ErrUserPlatformQuotaNotFound) {
			return nil, ErrQuotaNotFound
		}
		return nil, err
	}
	slog.Info("gatex.quota_window_reset", "actor_member_id", actorMemberID(a), "actor_native_user_id", a.ownNativeID(),
		"target_member_id", md.ID, "target_native_user_id", md.NativeUserID, "platform", platform, "window", window)
	return s.limitsAfterWrite(ctx, a, memberID)
}
