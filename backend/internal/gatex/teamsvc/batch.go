package teamsvc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

// MaxBatchMembers caps the number of members in one batch request.
const MaxBatchMembers = 50

// Per-member outcomes returned in BatchResult.
const (
	BatchItemOK      = "ok"
	BatchItemPending = "pending"
	BatchItemSkipped = "skipped"
	BatchItemFailed  = "failed"
)

// Role policies for moving members across teams.
const (
	RolePolicyKeep = "keep"
)

// BatchMemberOutcome describes what happened to one member in a batch operation.
type BatchMemberOutcome struct {
	MemberID    int64
	Email       string
	DisplayName string
	Outcome     string
	Code        string
	Before      string
	After       string
	Detail      string
}

// BatchResult groups the per-member outcomes of a batch operation.
type BatchResult struct {
	Succeeded []BatchMemberOutcome
	Skipped   []BatchMemberOutcome
	Failed    []BatchMemberOutcome
}

func newBatchResult() *BatchResult {
	return &BatchResult{
		Succeeded: []BatchMemberOutcome{},
		Skipped:   []BatchMemberOutcome{},
		Failed:    []BatchMemberOutcome{},
	}
}

// GroupBrief is a live group's id and display name.
type GroupBrief struct {
	ID   int64
	Name string
}

// MoveMissingGroup identifies a group absent from the target team and the
// active API keys that depend on it.
type MoveMissingGroup struct {
	GroupID   int64
	GroupName string
	KeyNames  []string
}

// MovePrecheckItem is the preflight result for one member being moved.
type MovePrecheckItem struct {
	MemberID        int64
	Email           string
	DisplayName     string
	CurrentTeamName string
	CurrentTeamCode string
	CurrentRole     string
	NextRole        string
	Status          string
	Balance         float64
	ActiveKeys      []store.ActiveKeyBrief
	OK              bool
	BlockCode       string
	MissingGroups   []MoveMissingGroup
}

// MovePrecheckResult aggregates target-team metadata and per-member checks.
type MovePrecheckResult struct {
	TargetTeam   domain.Team
	TargetGroups []GroupBrief
	Items        []MovePrecheckItem
	PassCount    int
	BlockCount   int
}

// MoveMembersInput requests moving one or more members to TargetTeamID.
type MoveMembersInput struct {
	MemberIDs    []int64
	TargetTeamID int64
	RolePolicy   string // "" | "keep" | "team_member" | "team_admin"
}

// BatchMintInput adds new balance to active members (platform only).
type BatchMintInput struct {
	MemberIDs      []int64
	Amount         float64
	Notes          string
	IdempotencyKey string
}

// BatchTransferInput grants balance from the actor's own row to active members.
type BatchTransferInput struct {
	MemberIDs      []int64
	Amount         float64
	Notes          string
	IdempotencyKey string
}

// BatchLimitsInput updates concurrency and/or RPM on members without touching
// per-platform cost quotas.
type BatchLimitsInput struct {
	MemberIDs   []int64
	Concurrency *int
	RPMLimit    *int
}

// BatchStatusInput sets active/disabled status across members.
type BatchStatusInput struct {
	MemberIDs []int64
	Status    string
}

func dedupeMemberIDs(ids []int64) ([]int64, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w: member_ids must not be empty", ErrInvalidInput)
	}
	if len(ids) > MaxBatchMembers {
		return nil, fmt.Errorf("%w: at most %d members per batch", ErrInvalidInput, MaxBatchMembers)
	}
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, fmt.Errorf("%w: invalid member id %d", ErrInvalidInput, id)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func normalizeRolePolicy(policy string) (string, error) {
	p := strings.TrimSpace(policy)
	if p == "" || p == RolePolicyKeep {
		return RolePolicyKeep, nil
	}
	if !domain.ValidRole(p) {
		return "", fmt.Errorf("%w: invalid role_policy %q", ErrInvalidInput, p)
	}
	return p, nil
}

func resolveNextRole(currentRole, policy string) string {
	if policy == "" || policy == RolePolicyKeep {
		return currentRole
	}
	return policy
}

func validateBatchAmountNotes(amount float64, notes, idemKey string) error {
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 || amount > 1e9 {
		return fmt.Errorf("%w: amount must be between 0 and 1e9", ErrInvalidInput)
	}
	n := strings.TrimSpace(notes)
	if n == "" {
		return fmt.Errorf("%w: notes is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(n) > maxNotesLen || !utf8.ValidString(n) {
		return fmt.Errorf("%w: notes too long", ErrInvalidInput)
	}
	if idemKey != "" {
		if len(idemKey) > 80 || !idemKeyRe.MatchString(idemKey) {
			return fmt.Errorf("%w: invalid idempotency key", ErrInvalidInput)
		}
	}
	return nil
}

func derivedIdemKey(base, prefix string, memberID int64) string {
	if base == "" {
		return ""
	}
	return fmt.Sprintf("%s:%s%d", base, prefix, memberID)
}

func formatMoney(v float64) string {
	return strconv.FormatFloat(v, 'f', 4, 64)
}

func formatLimit(v int) string {
	if v <= 0 {
		return "unlimited"
	}
	return strconv.Itoa(v)
}

func (s *Service) checkTargetTeamForMove(ctx context.Context, targetTeamID int64) (*domain.Team, string, error) {
	if targetTeamID <= 0 {
		return nil, "", fmt.Errorf("%w: target_team_id is required", ErrInvalidInput)
	}
	t, err := s.st.GetTeamByIDRaw(ctx, targetTeamID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, "target_team_not_found", nil
		}
		return nil, "", err
	}
	if t.DeletedAt != nil {
		return t, "target_team_not_found", nil
	}
	if t.Kind == domain.KindRoot {
		return t, "target_team_root", nil
	}
	active, err := s.teamChainActive(ctx, t)
	if err != nil {
		return nil, "", err
	}
	if !active {
		return t, "target_team_disabled", nil
	}
	return t, "", nil
}

func (s *Service) loadTargetGroupSet(ctx context.Context, teamID int64) (map[int64]bool, []GroupBrief, error) {
	ids, err := s.st.TeamEffectiveGroupIDs(ctx, teamID)
	if err != nil {
		return nil, nil, err
	}
	names, err := s.st.GroupNamesByIDs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	set := make(map[int64]bool, len(ids))
	briefs := make([]GroupBrief, 0, len(ids))
	for _, id := range ids {
		set[id] = true
		name := names[id]
		if name == "" {
			name = fmt.Sprintf("#%d", id)
		}
		briefs = append(briefs, GroupBrief{ID: id, Name: name})
	}
	return set, briefs, nil
}

func (s *Service) evaluateOneMove(
	ctx context.Context,
	a Actor,
	md *domain.MemberDetail,
	target *domain.Team,
	targetBlock string,
	targetGroups map[int64]bool,
	activeKeys []store.ActiveKeyBrief,
	rolePolicy string,
) (blockCode string, missing []MoveMissingGroup, synthetic string, err error) {
	if targetBlock != "" {
		return targetBlock, nil, "", nil
	}
	if a.member != nil && md.ID == a.member.ID {
		return "self_target", nil, "", nil
	}
	if md.Team.Kind == domain.KindRoot {
		return "root_member", nil, "", nil
	}
	if md.Status == domain.StatusRemoved || md.DeletedAt != nil {
		return "member_removed", nil, "", nil
	}
	if err := s.protectedAdmin(ctx, md); err != nil {
		if errors.Is(err, ErrPlatformAdminHolder) {
			return "protected_admin", nil, "", nil
		}
		return "", nil, "", err
	}
	if md.TeamID == target.ID {
		return "same_team", nil, "", nil
	}
	existing, gerr := s.st.GetMemberByTeamUserRaw(ctx, target.ID, md.GatexUserID)
	if gerr == nil {
		if existing.Status == domain.StatusRemoved {
			return "removed_record_exists", nil, "", nil
		}
		return "already_member", nil, "", nil
	}
	if !errors.Is(gerr, domain.ErrNotFound) {
		return "", nil, "", gerr
	}
	syn, serr := domain.SyntheticEmail(target.Code, md.User.Email)
	if serr != nil {
		if errors.Is(serr, domain.ErrEmailTooLong) {
			return "email_too_long", nil, "", nil
		}
		return "", nil, "", serr
	}

	// Group coverage check across active API keys (strict blocking).
	var missingOrder []int64
	missingByID := map[int64]*MoveMissingGroup{}
	for _, k := range activeKeys {
		if k.GroupID == nil || *k.GroupID <= 0 {
			continue
		}
		gid := *k.GroupID
		if targetGroups[gid] {
			continue
		}
		entry, ok := missingByID[gid]
		if !ok {
			gname := k.GroupName
			if gname == "" {
				gname = fmt.Sprintf("#%d", gid)
			}
			entry = &MoveMissingGroup{GroupID: gid, GroupName: gname, KeyNames: []string{}}
			missingByID[gid] = entry
			missingOrder = append(missingOrder, gid)
		}
		entry.KeyNames = append(entry.KeyNames, k.Name)
	}
	if len(missingOrder) > 0 {
		out := make([]MoveMissingGroup, 0, len(missingOrder))
		for _, gid := range missingOrder {
			out = append(out, *missingByID[gid])
		}
		return "missing_groups", out, syn, nil
	}
	_ = rolePolicy
	return "", nil, syn, nil
}

// PrecheckMoveMembers inspects every candidate member against target team
// constraints without modifying any row (platform admin only).
func (s *Service) PrecheckMoveMembers(ctx context.Context, a Actor, in MoveMembersInput) (*MovePrecheckResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	policy, err := normalizeRolePolicy(in.RolePolicy)
	if err != nil {
		return nil, err
	}
	target, targetBlock, err := s.checkTargetTeamForMove(ctx, in.TargetTeamID)
	if err != nil {
		return nil, err
	}
	res := &MovePrecheckResult{
		TargetGroups: []GroupBrief{},
		Items:        make([]MovePrecheckItem, 0, len(ids)),
	}
	var targetGroupSet map[int64]bool
	if target != nil {
		res.TargetTeam = *target
		if targetBlock == "" {
			targetGroupSet, res.TargetGroups, err = s.loadTargetGroupSet(ctx, target.ID)
			if err != nil {
				return nil, err
			}
		}
	}

	details := make(map[int64]*domain.MemberDetail, len(ids))
	nativeIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		md, merr := s.st.GetMemberDetail(ctx, id)
		if errors.Is(merr, domain.ErrNotFound) {
			continue
		}
		if merr != nil {
			return nil, merr
		}
		if md.DeletedAt != nil {
			continue
		}
		details[id] = md
		nativeIDs = append(nativeIDs, md.NativeUserID)
	}
	balances, err := s.st.NativeBalances(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}
	keysByNative, err := s.st.ActiveKeysByNativeIDs(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}

	for _, id := range ids {
		md, ok := details[id]
		if !ok {
			res.Items = append(res.Items, MovePrecheckItem{MemberID: id, OK: false, BlockCode: "member_not_found", ActiveKeys: []store.ActiveKeyBrief{}, MissingGroups: []MoveMissingGroup{}})
			res.BlockCount++
			continue
		}
		keys := keysByNative[md.NativeUserID]
		if keys == nil {
			keys = []store.ActiveKeyBrief{}
		}
		nextRole := resolveNextRole(md.Role, policy)
		blockCode, missing, _, eerr := s.evaluateOneMove(ctx, a, md, target, targetBlock, targetGroupSet, keys, policy)
		if eerr != nil {
			return nil, eerr
		}
		if missing == nil {
			missing = []MoveMissingGroup{}
		}
		item := MovePrecheckItem{
			MemberID:        md.ID,
			Email:           md.User.Email,
			DisplayName:     md.User.DisplayName,
			CurrentTeamName: md.Team.Name,
			CurrentTeamCode: md.Team.Code,
			CurrentRole:     md.Role,
			NextRole:        nextRole,
			Status:          md.Status,
			Balance:         balances[md.NativeUserID],
			ActiveKeys:      keys,
			OK:              blockCode == "",
			BlockCode:       blockCode,
			MissingGroups:   missing,
		}
		if item.OK {
			res.PassCount++
		} else {
			res.BlockCount++
		}
		res.Items = append(res.Items, item)
	}
	return res, nil
}

// MoveMember moves a single member to targetTeamID (platform admin only).
// Uses zero explicit row locks (conditional CAS update via store.MoveMember).
// Returns ErrProjectionPending (202) if the move committed but upstream sync is queued.
func (s *Service) MoveMember(ctx context.Context, a Actor, memberID, targetTeamID int64, rolePolicy string) (*MemberView, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	policy, err := normalizeRolePolicy(rolePolicy)
	if err != nil {
		return nil, err
	}
	target, targetBlock, err := s.checkTargetTeamForMove(ctx, targetTeamID)
	if err != nil {
		return nil, err
	}
	switch targetBlock {
	case "target_team_not_found":
		return nil, domain.ErrTeamDeleted
	case "target_team_root":
		return nil, domain.ErrRootImmutable
	case "target_team_disabled":
		return nil, domain.ErrTeamDisabled
	}
	md, err := s.memberTarget(ctx, a, memberID)
	if err != nil {
		return nil, err
	}
	targetGroups, _, err := s.loadTargetGroupSet(ctx, target.ID)
	if err != nil {
		return nil, err
	}
	keysByNative, err := s.st.ActiveKeysByNativeIDs(ctx, []int64{md.NativeUserID})
	if err != nil {
		return nil, err
	}
	blockCode, missing, syn, err := s.evaluateOneMove(ctx, a, md, target, "", targetGroups, keysByNative[md.NativeUserID], policy)
	if err != nil {
		return nil, err
	}
	if blockCode != "" {
		return nil, moveBlockError(blockCode, missing)
	}
	nextRole := resolveNextRole(md.Role, policy)
	if err := s.st.MoveMember(ctx, store.MoveMemberParams{
		MemberID:           md.ID,
		NativeUserID:       md.NativeUserID,
		FromTeamID:         md.TeamID,
		ToTeamID:           target.ID,
		ExpectStatus:       md.Status,
		ExpectRole:         md.Role,
		ExpectUpdatedAt:    md.UpdatedAt,
		NextRole:           nextRole,
		NextSyntheticEmail: syn,
	}); err != nil {
		return nil, mapMoveStoreErr(err)
	}

	pctx, cancel := detach(ctx)
	defer cancel()
	_, perr := s.projectMember(pctx, md.ID, projOpts{platform: true})
	v, gerr := s.GetMember(pctx, a, md.ID)
	if gerr != nil {
		if perr != nil {
			return nil, recorded(perr)
		}
		return nil, gerr
	}
	return v, recorded(perr)
}

func moveBlockError(code string, missing []MoveMissingGroup) error {
	switch code {
	case "self_target":
		return ErrSelfTarget
	case "root_member", "target_team_root":
		return domain.ErrRootImmutable
	case "protected_admin":
		return ErrPlatformAdminHolder
	case "target_team_disabled":
		return domain.ErrTeamDisabled
	case "target_team_not_found":
		return domain.ErrTeamDeleted
	case "email_too_long":
		return domain.ErrEmailTooLong
	case "already_member", "removed_record_exists":
		return fmt.Errorf("%w: %s", domain.ErrConflict, code)
	case "missing_groups":
		names := make([]string, 0, len(missing))
		for _, g := range missing {
			names = append(names, g.GroupName)
		}
		return fmt.Errorf("%w: missing groups: %s", domain.ErrInvalidState, strings.Join(names, ", "))
	default:
		return fmt.Errorf("%w: %s", domain.ErrInvalidState, code)
	}
}

func mapMoveStoreErr(err error) error {
	if errors.Is(err, domain.ErrConflict) {
		c := store.Constraint(err)
		if strings.Contains(strings.ToLower(c), "email") {
			return ErrUpstreamEmailTaken
		}
	}
	return err
}

// BatchMoveMembers moves each eligible member in its own independent short
// transaction (zero FOR UPDATE). A failure on one member never rolls back
// others that succeeded.
func (s *Service) BatchMoveMembers(ctx context.Context, a Actor, in MoveMembersInput) (*BatchResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	policy, err := normalizeRolePolicy(in.RolePolicy)
	if err != nil {
		return nil, err
	}
	target, targetBlock, err := s.checkTargetTeamForMove(ctx, in.TargetTeamID)
	if err != nil {
		return nil, err
	}
	switch targetBlock {
	case "target_team_not_found":
		return nil, domain.ErrTeamDeleted
	case "target_team_root":
		return nil, domain.ErrRootImmutable
	case "target_team_disabled":
		return nil, domain.ErrTeamDisabled
	}
	targetGroups, _, err := s.loadTargetGroupSet(ctx, target.ID)
	if err != nil {
		return nil, err
	}

	out := newBatchResult()
	for _, id := range ids {
		md, merr := s.st.GetMemberDetail(ctx, id)
		if errors.Is(merr, domain.ErrNotFound) || (merr == nil && md.DeletedAt != nil) {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "member_not_found"})
			continue
		}
		if merr != nil {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "error"})
			continue
		}
		base := BatchMemberOutcome{MemberID: md.ID, Email: md.User.Email, DisplayName: md.User.DisplayName, Before: md.Team.Name}
		keysByNative, kerr := s.st.ActiveKeysByNativeIDs(ctx, []int64{md.NativeUserID})
		if kerr != nil {
			base.Outcome, base.Code = BatchItemFailed, "error"
			out.Failed = append(out.Failed, base)
			continue
		}
		blockCode, missing, syn, eerr := s.evaluateOneMove(ctx, a, md, target, "", targetGroups, keysByNative[md.NativeUserID], policy)
		if eerr != nil {
			base.Outcome, base.Code = BatchItemFailed, "error"
			out.Failed = append(out.Failed, base)
			continue
		}
		if blockCode != "" {
			base.Outcome, base.Code = BatchItemFailed, blockCode
			if blockCode == "missing_groups" && len(missing) > 0 {
				names := make([]string, 0, len(missing))
				for _, g := range missing {
					names = append(names, g.GroupName)
				}
				base.Detail = strings.Join(names, ", ")
			}
			out.Failed = append(out.Failed, base)
			continue
		}
		nextRole := resolveNextRole(md.Role, policy)
		if err := s.st.MoveMember(ctx, store.MoveMemberParams{
			MemberID:           md.ID,
			NativeUserID:       md.NativeUserID,
			FromTeamID:         md.TeamID,
			ToTeamID:           target.ID,
			ExpectStatus:       md.Status,
			ExpectRole:         md.Role,
			ExpectUpdatedAt:    md.UpdatedAt,
			NextRole:           nextRole,
			NextSyntheticEmail: syn,
		}); err != nil {
			base.Outcome = BatchItemFailed
			switch {
			case errors.Is(err, domain.ErrConflict):
				c := strings.ToLower(store.Constraint(err))
				if strings.Contains(c, "email") {
					base.Code = "email_conflict"
				} else if c == "gatex_members_team_user_uidx" {
					base.Code = "already_member"
				} else {
					base.Code = "concurrent_change"
				}
			case errors.Is(err, domain.ErrTeamDisabled):
				base.Code = "target_team_disabled"
			case errors.Is(err, domain.ErrTeamDeleted):
				base.Code = "target_team_not_found"
			default:
				base.Code = "error"
			}
			out.Failed = append(out.Failed, base)
			continue
		}

		pctx, cancel := detach(ctx)
		_, perr := s.projectMember(pctx, md.ID, projOpts{platform: true})
		cancel()
		base.After = target.Name
		if perr != nil {
			base.Outcome, base.Code = BatchItemPending, "projection_pending"
		} else {
			base.Outcome, base.Code = BatchItemOK, "moved"
		}
		out.Succeeded = append(out.Succeeded, base)
	}
	return out, nil
}

// BatchMint creates balance on each active member in MemberIDs (platform only).
// Disabled members are skipped automatically.
func (s *Service) BatchMint(ctx context.Context, a Actor, in BatchMintInput) (*BatchResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	notes := strings.TrimSpace(in.Notes)
	if err := validateBatchAmountNotes(in.Amount, notes, in.IdempotencyKey); err != nil {
		return nil, err
	}

	details := make(map[int64]*domain.MemberDetail, len(ids))
	nativeIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		md, merr := s.st.GetMemberDetail(ctx, id)
		if merr == nil && md.DeletedAt == nil {
			details[id] = md
			nativeIDs = append(nativeIDs, md.NativeUserID)
		}
	}
	balances, err := s.st.NativeBalances(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}

	out := newBatchResult()
	for _, id := range ids {
		md, ok := details[id]
		if !ok {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "member_not_found"})
			continue
		}
		base := BatchMemberOutcome{
			MemberID:    md.ID,
			Email:       md.User.Email,
			DisplayName: md.User.DisplayName,
			Before:      formatMoney(balances[md.NativeUserID]),
		}
		if a.member != nil && md.ID == a.member.ID {
			base.Outcome, base.Code = BatchItemFailed, "self_target"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Team.Kind == domain.KindRoot {
			base.Outcome, base.Code = BatchItemFailed, "root_member"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Status == domain.StatusDisabled {
			base.Outcome, base.Code, base.After = BatchItemSkipped, "member_disabled", base.Before
			out.Skipped = append(out.Skipped, base)
			continue
		}
		if md.Status == domain.StatusRemoved {
			base.Outcome, base.Code = BatchItemFailed, "member_removed"
			out.Failed = append(out.Failed, base)
			continue
		}
		if _, err := s.Mint(ctx, a, MintInput{
			MemberID:       md.ID,
			Amount:         in.Amount,
			Notes:          notes,
			IdempotencyKey: derivedIdemKey(in.IdempotencyKey, "m", md.ID),
		}); err != nil {
			base.Outcome, base.Code = BatchItemFailed, mapBatchErrCode(err)
			out.Failed = append(out.Failed, base)
			continue
		}
		base.Outcome, base.Code = BatchItemOK, "minted"
		base.After = formatMoney(balances[md.NativeUserID] + in.Amount)
		out.Succeeded = append(out.Succeeded, base)
	}
	return out, nil
}

// BatchTransferGrant grants the same amount from the actor's own row to every
// active member in scope (grant-only). Pre-checks total balance before writing
// so the batch fails cleanly instead of half-draining the actor's account.
func (s *Service) BatchTransferGrant(ctx context.Context, a Actor, in BatchTransferInput) (*BatchResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	own := a.ownNativeID()
	if own <= 0 {
		return nil, fmt.Errorf("%w: actor has no upstream balance row", domain.ErrInvalidState)
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	notes := strings.TrimSpace(in.Notes)
	if err := validateBatchAmountNotes(in.Amount, notes, in.IdempotencyKey); err != nil {
		return nil, err
	}

	details := make(map[int64]*domain.MemberDetail, len(ids))
	nativeIDs := []int64{own}
	eligibleCount := 0
	for _, id := range ids {
		md, merr := s.memberInScope(ctx, a, id)
		if merr == nil {
			details[id] = md
			nativeIDs = append(nativeIDs, md.NativeUserID)
			if md.Status == domain.StatusActive && (a.member == nil || md.ID != a.member.ID) && md.NativeUserID != own {
				replayed := false
				if in.IdempotencyKey != "" {
					itemKey := derivedIdemKey(in.IdempotencyKey, "t", md.ID)
					if _, rerr := s.st.GetBalanceTransferByKey(ctx, own, itemKey); rerr == nil {
						replayed = true
					}
				}
				if !replayed {
					eligibleCount++
				}
			}
		}
	}
	balances, err := s.st.NativeBalances(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}
	if eligibleCount > 0 {
		required := math.Round(in.Amount*float64(eligibleCount)*1e8) / 1e8
		if balances[own] < required {
			return nil, ErrInsufficientBalance
		}
	}

	out := newBatchResult()
	for _, id := range ids {
		md, ok := details[id]
		if !ok {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "member_not_found"})
			continue
		}
		base := BatchMemberOutcome{
			MemberID:    md.ID,
			Email:       md.User.Email,
			DisplayName: md.User.DisplayName,
			Before:      formatMoney(balances[md.NativeUserID]),
		}
		if (a.member != nil && md.ID == a.member.ID) || md.NativeUserID == own {
			base.Outcome, base.Code = BatchItemFailed, "self_target"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Team.Kind == domain.KindRoot {
			base.Outcome, base.Code = BatchItemFailed, "root_member"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Status == domain.StatusDisabled {
			base.Outcome, base.Code, base.After = BatchItemSkipped, "member_disabled", base.Before
			out.Skipped = append(out.Skipped, base)
			continue
		}
		if md.Status == domain.StatusRemoved {
			base.Outcome, base.Code = BatchItemFailed, "member_removed"
			out.Failed = append(out.Failed, base)
			continue
		}
		if _, err := s.Transfer(ctx, a, TransferInput{
			MemberID:       md.ID,
			Amount:         in.Amount,
			Direction:      DirectionGrant,
			Notes:          notes,
			IdempotencyKey: derivedIdemKey(in.IdempotencyKey, "t", md.ID),
		}); err != nil {
			base.Outcome, base.Code = BatchItemFailed, mapBatchErrCode(err)
			out.Failed = append(out.Failed, base)
			continue
		}
		base.Outcome, base.Code = BatchItemOK, "transferred"
		base.After = formatMoney(balances[md.NativeUserID] + in.Amount)
		out.Succeeded = append(out.Succeeded, base)
	}
	return out, nil
}

// BatchSetLimits sets concurrency and/or RPM across members while leaving all
// per-platform cost quotas untouched.
func (s *Service) BatchSetLimits(ctx context.Context, a Actor, in BatchLimitsInput) (*BatchResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	if in.Concurrency == nil && in.RPMLimit == nil {
		return nil, fmt.Errorf("%w: provide concurrency or rpm_limit", ErrInvalidInput)
	}
	if in.Concurrency != nil && (*in.Concurrency < 1 || *in.Concurrency > MaxLimitValue) {
		return nil, fmt.Errorf("%w: concurrency must be between 1 and %d", ErrInvalidInput, MaxLimitValue)
	}
	if in.RPMLimit != nil && (*in.RPMLimit < 0 || *in.RPMLimit > MaxLimitValue) {
		return nil, fmt.Errorf("%w: rpm_limit must be between 0 and %d", ErrInvalidInput, MaxLimitValue)
	}

	details := make(map[int64]*domain.MemberDetail, len(ids))
	nativeIDs := make([]int64, 0, len(ids))
	for _, id := range ids {
		md, merr := s.memberInScope(ctx, a, id)
		if merr == nil {
			details[id] = md
			nativeIDs = append(nativeIDs, md.NativeUserID)
		}
	}
	limits, err := s.st.NativeLimitsByIDs(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}

	out := newBatchResult()
	for _, id := range ids {
		md, ok := details[id]
		if !ok {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "member_not_found"})
			continue
		}
		cur := limits[md.NativeUserID]
		base := BatchMemberOutcome{
			MemberID:    md.ID,
			Email:       md.User.Email,
			DisplayName: md.User.DisplayName,
			Before:      formatLimit(cur.Concurrency) + " / " + formatLimit(cur.RPMLimit),
		}
		if a.member != nil && md.ID == a.member.ID {
			base.Outcome, base.Code = BatchItemFailed, "self_target"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Status == domain.StatusRemoved {
			base.Outcome, base.Code = BatchItemFailed, "member_removed"
			out.Failed = append(out.Failed, base)
			continue
		}
		sameConc := in.Concurrency == nil || cur.Concurrency == *in.Concurrency
		sameRPM := in.RPMLimit == nil || cur.RPMLimit == *in.RPMLimit
		if sameConc && sameRPM {
			base.Outcome, base.Code, base.After = BatchItemSkipped, "no_change", base.Before
			out.Skipped = append(out.Skipped, base)
			continue
		}
		updated, err := s.SetMemberLimits(ctx, a, md.ID, LimitsInput{Concurrency: in.Concurrency, RPMLimit: in.RPMLimit})
		if err != nil {
			base.Outcome, base.Code = BatchItemFailed, mapBatchErrCode(err)
			out.Failed = append(out.Failed, base)
			continue
		}
		base.Outcome, base.Code = BatchItemOK, "limits_updated"
		base.After = formatLimit(updated.Concurrency) + " / " + formatLimit(updated.RPMLimit)
		out.Succeeded = append(out.Succeeded, base)
	}
	return out, nil
}

// BatchSetStatus toggles members between active and disabled, skipping rows
// already in the target status.
func (s *Service) BatchSetStatus(ctx context.Context, a Actor, in BatchStatusInput) (*BatchResult, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(in.MemberIDs)
	if err != nil {
		return nil, err
	}
	if in.Status != domain.StatusActive && in.Status != domain.StatusDisabled {
		return nil, fmt.Errorf("%w: status must be active or disabled", ErrInvalidInput)
	}

	out := newBatchResult()
	for _, id := range ids {
		md, merr := s.memberInScope(ctx, a, id)
		if merr != nil {
			out.Failed = append(out.Failed, BatchMemberOutcome{MemberID: id, Outcome: BatchItemFailed, Code: "member_not_found"})
			continue
		}
		base := BatchMemberOutcome{
			MemberID:    md.ID,
			Email:       md.User.Email,
			DisplayName: md.User.DisplayName,
			Before:      md.Status,
		}
		if a.member != nil && md.ID == a.member.ID {
			base.Outcome, base.Code = BatchItemFailed, "self_target"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Status == domain.StatusRemoved {
			base.Outcome, base.Code = BatchItemFailed, "member_removed"
			out.Failed = append(out.Failed, base)
			continue
		}
		if md.Status == in.Status {
			base.Outcome, base.Code, base.After = BatchItemSkipped, "already_in_status", md.Status
			out.Skipped = append(out.Skipped, base)
			continue
		}
		err := s.SetMemberStatus(ctx, a, md.ID, in.Status)
		if err != nil {
			if errors.Is(err, ErrProjectionPending) {
				base.Outcome, base.Code, base.After = BatchItemPending, "projection_pending", in.Status
				out.Succeeded = append(out.Succeeded, base)
				continue
			}
			base.Outcome, base.Code = BatchItemFailed, mapBatchErrCode(err)
			out.Failed = append(out.Failed, base)
			continue
		}
		base.Outcome, base.Code, base.After = BatchItemOK, "status_updated", in.Status
		out.Succeeded = append(out.Succeeded, base)
	}
	return out, nil
}

// ActiveKeysForMembers returns active API keys keyed by member_id for members
// inside the actor's scope (used by batch disable blast-radius preview).
func (s *Service) ActiveKeysForMembers(ctx context.Context, a Actor, memberIDs []int64) (map[int64][]store.ActiveKeyBrief, error) {
	if err := a.requireAdmin(); err != nil {
		return nil, err
	}
	ids, err := dedupeMemberIDs(memberIDs)
	if err != nil {
		return nil, err
	}
	nativeToMember := make(map[int64]int64, len(ids))
	nativeIDs := make([]int64, 0, len(ids))
	out := make(map[int64][]store.ActiveKeyBrief, len(ids))
	for _, id := range ids {
		md, merr := s.memberInScope(ctx, a, id)
		if merr != nil {
			continue
		}
		out[md.ID] = []store.ActiveKeyBrief{}
		nativeToMember[md.NativeUserID] = md.ID
		nativeIDs = append(nativeIDs, md.NativeUserID)
	}
	keysByNative, err := s.st.ActiveKeysByNativeIDs(ctx, nativeIDs)
	if err != nil {
		return nil, err
	}
	for nid, ks := range keysByNative {
		if mid, ok := nativeToMember[nid]; ok {
			out[mid] = ks
		}
	}
	return out, nil
}

func mapBatchErrCode(err error) string {
	switch {
	case errors.Is(err, ErrSelfTarget):
		return "self_target"
	case errors.Is(err, ErrPlatformAdminHolder):
		return "protected_admin"
	case errors.Is(err, ErrInsufficientBalance):
		return "insufficient_balance"
	case errors.Is(err, ErrRecipientBalanceNegative):
		return "recipient_balance_negative"
	case errors.Is(err, ErrIdempotencyConflict):
		return "idempotency_conflict"
	case errors.Is(err, ErrPlatformOnly):
		return "platform_only"
	case errors.Is(err, domain.ErrNotFound):
		return "member_not_found"
	case errors.Is(err, domain.ErrInvalidState):
		return "invalid_state"
	case errors.Is(err, domain.ErrConflict):
		return "conflict"
	default:
		return "error"
	}
}
