package store

import (
	"context"
	"database/sql"
	"sort"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

const memberCols = `id, gatex_user_id, team_id, role, native_user_id, status, created_by_member_id, created_at, updated_at, deleted_at`

func scanMember(r scanner) (domain.Member, error) {
	var m domain.Member
	err := r.Scan(&m.ID, &m.GatexUserID, &m.TeamID, &m.Role, &m.NativeUserID, &m.Status,
		&m.CreatedByMemberID, &m.CreatedAt, &m.UpdatedAt, &m.DeletedAt)
	return m, err
}

// memberDetailCols selects member (m), team (t) and user (u) columns in the
// order scanMemberDetail expects.
const memberDetailCols = `
m.id, m.gatex_user_id, m.team_id, m.role, m.native_user_id, m.status, m.created_by_member_id, m.created_at, m.updated_at, m.deleted_at,
t.id, t.code, t.name, t.parent_id, t.kind, t.status, t.path, t.depth, t.created_at, t.updated_at, t.deleted_at,
u.id, u.email, COALESCE(u.password_hash, ''), u.display_name, u.status, u.disabled_reason, u.must_change_password, u.last_login_at, u.created_at, u.updated_at, u.deleted_at`

const memberDetailFrom = `
FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id`

// effectiveCond is true when a member can act: the member, its GateX user, its
// team and every ancestor are active and not deleted, and the upstream users
// row is active and not deleted. Disabled teams still hold live memberships (the
// has-team invariant) but fail this condition.
const effectiveCond = `(m.status = 'active' AND m.deleted_at IS NULL
  AND u.status = 'active' AND u.deleted_at IS NULL
  AND t.deleted_at IS NULL AND t.status = 'active'
  AND NOT EXISTS (SELECT 1 FROM gatex_teams a
        WHERE a.id = ANY(string_to_array(trim(both '/' from t.path), '/')::bigint[])
          AND (a.status <> 'active' OR a.deleted_at IS NOT NULL))
  AND EXISTS (SELECT 1 FROM gatex_gateway_users nu WHERE nu.id = m.native_user_id
        AND nu.deleted_at IS NULL AND nu.status = 'active'))`

// EffectiveMemberCond is effectiveCond for other GateX packages: a SQL
// condition over gatex_members m, its gatex_teams t and its gatex_users u.
const EffectiveMemberCond = effectiveCond

func scanMemberDetail(r scanner) (domain.MemberDetail, error) {
	var d domain.MemberDetail
	m, t, u := &d.Member, &d.Team, &d.User
	var reason sql.NullString
	err := r.Scan(
		&m.ID, &m.GatexUserID, &m.TeamID, &m.Role, &m.NativeUserID, &m.Status, &m.CreatedByMemberID, &m.CreatedAt, &m.UpdatedAt, &m.DeletedAt,
		&t.ID, &t.Code, &t.Name, &t.ParentID, &t.Kind, &t.Status, &t.Path, &t.Depth, &t.CreatedAt, &t.UpdatedAt, &t.DeletedAt,
		&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.Status, &reason, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt, &u.DeletedAt)
	u.DisabledReason = reason.String
	return d, err
}

// ScopedMember is a member row with its effective status (see effectiveCond).
type ScopedMember struct {
	domain.MemberDetail
	Effective bool
}

// lockUser takes the GateX user row FOR UPDATE; this serialises every path that
// can change a user's live memberships. Soft-deleted users report ErrNotFound.
func (s *Store) lockUser(ctx context.Context, id int64) (*domain.User, error) {
	u, err := queryOne(ctx, s.ex(ctx), scanUser,
		`SELECT `+userCols+` FROM gatex_users WHERE id = $1 FOR UPDATE`, id)
	if err != nil {
		return nil, err
	}
	if u.DeletedAt != nil {
		return nil, domain.ErrNotFound
	}
	return &u, nil
}

// lockChain locks the strict ancestors of the team FOR SHARE (ascending id, one
// statement) and then the team itself FOR NO KEY UPDATE, and reports the team and
// whether the whole chain is live and active.
//
// Why NO KEY UPDATE for the team itself: inserting or updating a member fires
// gatex_members_team_live, which performs a no-op UPDATE of the team row. Taking
// the lock the trigger needs anyway up front avoids the FOR SHARE -> UPDATE
// upgrade that would deadlock two concurrent creators of the same team. Creators
// of one team therefore serialise (they already did, at the trigger); creators
// below a team share its row. Every writer the lock must conflict with
// (SetTeamStatus FOR UPDATE, MoveTeam, SoftDeleteTeam, ReplaceTeamGroups FOR
// UPDATE) conflicts with both modes, so in-flight creators block them and they
// block later creators.
//
// Transactions here are READ COMMITTED: the team's path is read BEFORE the locks
// are taken, so a MoveTeam that commits in between would leave us holding the OLD
// ancestors. After locking, the path is therefore re-read (the row is locked, so
// it is stable) and the whole acquisition is retried when it changed (bounded).
// Locks of a superseded attempt are harmless (shared) and end with the
// transaction. Lock order is root to leaf in every caller.
func (s *Store) lockChain(ctx context.Context, teamID int64) (*domain.Team, bool, error) {
	for attempt := 0; attempt < 4; attempt++ {
		t, err := s.GetTeamByIDRaw(ctx, teamID)
		if err != nil {
			return nil, false, err
		}
		ids, err := domain.PathIDs(t.Path)
		if err != nil {
			return nil, false, err
		}
		if lockChainHook != nil {
			lockChainHook()
		}
		var rows []domain.Team
		if len(ids) > 1 {
			if rows, err = queryAll(ctx, s.ex(ctx), scanTeam,
				`SELECT `+teamCols+` FROM gatex_teams WHERE id = ANY($1::bigint[]) ORDER BY id FOR SHARE`, pq.Array(ids[:len(ids)-1])); err != nil {
				return nil, false, err
			}
		}
		self, err := queryOne(ctx, s.ex(ctx), scanTeam,
			`SELECT `+teamCols+` FROM gatex_teams WHERE id = $1 FOR NO KEY UPDATE`, teamID)
		if err != nil {
			return nil, false, err
		}
		if self.Path != t.Path {
			continue // moved while we were locking: lock the new chain
		}
		rows = append(rows, self)
		active := len(rows) == len(ids)
		for i := range rows {
			if rows[i].DeletedAt != nil || rows[i].Status != domain.StatusActive {
				active = false
			}
		}
		if self.DeletedAt != nil {
			return nil, false, domain.ErrTeamDeleted
		}
		return &self, active, nil
	}
	return nil, false, domain.ErrRetryable
}

// lockChainHook runs after lockChain read the team's path and before it locks
// (tests only, see export_test.go).
var lockChainHook func()

// MembershipContext is the locked state a new membership must be built from.
type MembershipContext struct {
	Team        domain.Team
	User        *domain.User // nil when no user id was given (a new person)
	ChainActive bool         // team and every ancestor active and live
}

// LockMembershipContext locks (inside the transaction carried by ctx) the
// GateX user FOR UPDATE (when userID > 0) and the team chain FOR SHARE, and
// returns their state. Call it first in a membership-creating transaction: the
// returned state cannot change until that transaction ends, so the upstream
// row can be created with the correct status and grants. Lock order is user,
// then team chain by ascending id.
func (s *Store) LockMembershipContext(ctx context.Context, teamID, userID int64) (*MembershipContext, error) {
	var out MembershipContext
	err := s.WithTx(ctx, func(ctx context.Context) error {
		if userID > 0 {
			u, err := s.lockUser(ctx, userID)
			if err != nil {
				return err
			}
			out.User = u
		}
		t, active, err := s.lockChain(ctx, teamID)
		if err != nil {
			return err
		}
		out.Team, out.ChainActive = *t, active
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *Store) countLiveMemberships(ctx context.Context, userID int64) (int, error) {
	return queryCount(ctx, s.ex(ctx), `
SELECT COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE m.gatex_user_id = $1 AND m.deleted_at IS NULL AND m.status <> 'removed' AND t.deleted_at IS NULL`, userID)
}

// CreateMember inserts m (status active or disabled) and fills ID/timestamps.
// The user and team rows are locked; the team must exist, not be soft-deleted
// (ErrTeamDeleted) and not be disabled (ErrTeamDisabled). A duplicate (team,
// user) or reused native_user_id yields domain.ErrConflict. Adding a membership
// to a user disabled with reason no_team re-enables the user.
func (s *Store) CreateMember(ctx context.Context, m *domain.Member) error {
	_, err := s.CreateMemberWithChain(ctx, m)
	return err
}

// CreateMemberWithChain is CreateMember that also reports whether the team and
// every ancestor were active when the row was inserted (all of them are held
// FOR SHARE until the transaction ends). A disabled ancestor does not reject
// the insert; the caller must then keep the upstream row disabled.
func (s *Store) CreateMemberWithChain(ctx context.Context, m *domain.Member) (chainActive bool, err error) {
	return s.createMemberWithChain(ctx, m, false)
}

// CreateMemberWithChainAllowDisabled is CreateMemberWithChain that also permits
// inserting a member directly into a disabled (non-deleted) team. The caller
// must keep the upstream gateway row disabled until the team chain is active.
func (s *Store) CreateMemberWithChainAllowDisabled(ctx context.Context, m *domain.Member) (chainActive bool, err error) {
	return s.createMemberWithChain(ctx, m, true)
}

func (s *Store) createMemberWithChain(ctx context.Context, m *domain.Member, allowDisabledTeam bool) (chainActive bool, err error) {
	if !domain.ValidRole(m.Role) {
		return false, domain.ErrInvalidState
	}
	if m.Status == "" {
		m.Status = domain.StatusActive
	}
	if m.Status != domain.StatusActive && m.Status != domain.StatusDisabled {
		return false, domain.ErrInvalidState
	}
	err = s.WithTx(ctx, func(ctx context.Context) error {
		if _, err := s.lockUser(ctx, m.GatexUserID); err != nil {
			return err
		}
		team, active, err := s.lockChain(ctx, m.TeamID)
		if err != nil {
			return err
		}
		chainActive = active
		if !allowDisabledTeam && team.Status != domain.StatusActive {
			return domain.ErrTeamDisabled
		}
		got, err := queryOne(ctx, s.ex(ctx), scanMember, `
INSERT INTO gatex_members (gatex_user_id, team_id, role, native_user_id, status, created_by_member_id)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING `+memberCols, m.GatexUserID, m.TeamID, m.Role, m.NativeUserID, m.Status, m.CreatedByMemberID)
		if err != nil {
			return err
		}
		*m = got
		return s.reenableNoTeamUser(ctx, m.GatexUserID)
	})
	return chainActive, err
}

// reenableNoTeamUser flips a user back to active only when it was disabled
// because it lost its last team; an admin-disabled user stays disabled.
func (s *Store) reenableNoTeamUser(ctx context.Context, userID int64) error {
	_, err := s.ex(ctx).ExecContext(ctx, `UPDATE gatex_users SET status = 'active', disabled_reason = NULL, updated_at = NOW()
WHERE id = $1 AND status = 'disabled' AND disabled_reason = 'no_team'`, userID)
	return mapErr(err)
}

// GetMemberByIDRaw returns the row regardless of status, soft deletion or the
// liveness of its user/team. Not for authentication decisions: use
// GetActiveScopeByNativeUserID.
func (s *Store) GetMemberByIDRaw(ctx context.Context, id int64) (*domain.Member, error) {
	return s.getMember(ctx, `id = $1`, id)
}

// GetMemberByNativeUserIDRaw returns the member owning an upstream user row,
// with no liveness checks. Not for authentication decisions.
func (s *Store) GetMemberByNativeUserIDRaw(ctx context.Context, nativeUserID int64) (*domain.Member, error) {
	return s.getMember(ctx, `native_user_id = $1`, nativeUserID)
}

// GetMemberByTeamUserRaw returns the membership of a human in a team, with no
// liveness checks.
func (s *Store) GetMemberByTeamUserRaw(ctx context.Context, teamID, gatexUserID int64) (*domain.Member, error) {
	return s.getMember(ctx, `team_id = $1 AND gatex_user_id = $2`, teamID, gatexUserID)
}

func (s *Store) getMember(ctx context.Context, where string, args ...any) (*domain.Member, error) {
	m, err := queryOne(ctx, s.ex(ctx), scanMember, `SELECT `+memberCols+` FROM gatex_members WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// GetMemberDetail returns a member with its team and user, regardless of liveness.
func (s *Store) GetMemberDetail(ctx context.Context, id int64) (*domain.MemberDetail, error) {
	d, err := queryOne(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// GetActiveScopeByNativeUserID resolves an upstream user id to its member, user
// and team ONLY when everything is live: member active and not deleted, GateX
// user active and not deleted, team and every ancestor active and not deleted,
// upstream users row active and not deleted. Otherwise ErrNotFound.
func (s *Store) GetActiveScopeByNativeUserID(ctx context.Context, nativeUserID int64) (*domain.MemberDetail, error) {
	d, err := queryOne(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.native_user_id = $1 AND `+effectiveCond, nativeUserID)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListLiveMembershipsByUser lists the memberships a human can log into, under
// the same liveness rules as GetActiveScopeByNativeUserID, in team id order.
func (s *Store) ListLiveMembershipsByUser(ctx context.Context, gatexUserID int64) ([]domain.MemberDetail, error) {
	return queryAll(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.gatex_user_id = $1 AND `+effectiveCond+` ORDER BY m.team_id`, gatexUserID)
}

// ListMembersByUser lists a human's non-deleted memberships (teams not
// soft-deleted) with team and user, in team id order.
func (s *Store) ListMembersByUser(ctx context.Context, gatexUserID int64, f StatusFilter) ([]domain.MemberDetail, error) {
	return queryAll(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+`
WHERE m.gatex_user_id = $1 AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND `+f.pred("m.status", 2)+`
ORDER BY m.team_id`, append([]any{gatexUserID}, f.args()...)...)
}

// ListMembersByTeam pages non-deleted members of one team.
func (s *Store) ListMembersByTeam(ctx context.Context, teamID int64, f StatusFilter, p Page) ([]domain.MemberDetail, int, error) {
	return s.listMembers(ctx, `m.team_id = $1`, teamID, f, MemberFilter{}, p, ListOpts{})
}

// ListOpts narrows listings beyond the status filter.
type ListOpts struct {
	// ExcludeUpstreamAdmins hides members whose upstream users row has
	// role = 'admin' (platform administrators), counts included.
	ExcludeUpstreamAdmins bool
}

func (o ListOpts) cond() string {
	if !o.ExcludeUpstreamAdmins {
		return ""
	}
	return ` AND NOT EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')`
}

// MemberFilter narrows a member listing by person and role. The zero value
// matches everything.
type MemberFilter struct {
	// Query is a case-insensitive substring of the person's real email or
	// display name (gatex_users, never the synthetic upstream address). LIKE
	// wildcards in it are literal.
	Query string
	// Role, when not empty, matches exactly that member role.
	Role string
	// ApplyIDFilter restricts rows to members matching NativeUserIDs or
	// GatexUserIDs. When true and both slices are empty, listMembers returns
	// an empty result immediately.
	ApplyIDFilter bool
	NativeUserIDs []int64
	GatexUserIDs  []int64
}

// ListMembersByTeamOpts is ListMembersByTeam with ListOpts.
func (s *Store) ListMembersByTeamOpts(ctx context.Context, teamID int64, f StatusFilter, p Page, o ListOpts) ([]domain.MemberDetail, int, error) {
	return s.listMembers(ctx, `m.team_id = $1`, teamID, f, MemberFilter{}, p, o)
}

// ListMembersByTeamFiltered is ListMembersByTeamOpts with a MemberFilter.
func (s *Store) ListMembersByTeamFiltered(ctx context.Context, teamID int64, f StatusFilter, mf MemberFilter, p Page, o ListOpts) ([]domain.MemberDetail, int, error) {
	return s.listMembers(ctx, `m.team_id = $1`, teamID, f, mf, p, o)
}

// ListMembersByScopeOpts is ListMembersByScope with ListOpts.
func (s *Store) ListMembersByScopeOpts(ctx context.Context, scopePath string, f StatusFilter, p Page, o ListOpts) ([]domain.MemberDetail, int, error) {
	return s.ListMembersByScopeFiltered(ctx, scopePath, f, MemberFilter{}, p, o)
}

// ListMembersByScopeFiltered is ListMembersByScopeOpts with a MemberFilter.
func (s *Store) ListMembersByScopeFiltered(ctx context.Context, scopePath string, f StatusFilter, mf MemberFilter, p Page, o ListOpts) ([]domain.MemberDetail, int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, 0, err
	}
	return s.listMembers(ctx, `t.path LIKE $1 || '%'`, scopePath, f, mf, p, o)
}

// ListMembersByScope pages non-deleted members of every non-deleted team under
// scopePath (inclusive).
func (s *Store) ListMembersByScope(ctx context.Context, scopePath string, f StatusFilter, p Page) ([]domain.MemberDetail, int, error) {
	return s.ListMembersByScopeFiltered(ctx, scopePath, f, MemberFilter{}, p, ListOpts{})
}

// listMembers counts and pages in SQL with the same WHERE clause, so the total
// always describes the filtered set.
func (s *Store) listMembers(ctx context.Context, cond string, arg any, f StatusFilter, mf MemberFilter, p Page, o ListOpts) ([]domain.MemberDetail, int, error) {
	where := ` WHERE ` + cond + ` AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND ` + f.pred("m.status", 2) + o.cond()
	args := append([]any{arg}, f.args()...)
	if mf.Query != "" {
		args = append(args, "%"+escapeLike(mf.Query)+"%")
		n := itoa(len(args))
		where += ` AND (u.email ILIKE $` + n + ` ESCAPE '\' OR u.display_name ILIKE $` + n + ` ESCAPE '\')`
	}
	if mf.Role != "" {
		args = append(args, mf.Role)
		where += ` AND m.role = $` + itoa(len(args))
	}
	if mf.ApplyIDFilter {
		hasNative := len(mf.NativeUserIDs) > 0
		hasGatex := len(mf.GatexUserIDs) > 0
		switch {
		case !hasNative && !hasGatex:
			return []domain.MemberDetail{}, 0, nil
		case hasNative && !hasGatex:
			args = append(args, pq.Array(mf.NativeUserIDs))
			where += ` AND m.native_user_id = ANY($` + itoa(len(args)) + `::bigint[])`
		case !hasNative && hasGatex:
			args = append(args, pq.Array(mf.GatexUserIDs))
			where += ` AND m.gatex_user_id = ANY($` + itoa(len(args)) + `::bigint[])`
		default:
			args = append(args, pq.Array(mf.NativeUserIDs), pq.Array(mf.GatexUserIDs))
			where += ` AND (m.native_user_id = ANY($` + itoa(len(args)-1) + `::bigint[]) OR m.gatex_user_id = ANY($` + itoa(len(args)) + `::bigint[]))`
		}
	}
	total, err := queryCount(ctx, s.ex(ctx), `SELECT COUNT(*)`+memberDetailFrom+where, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.norm()
	args = append(args, limit, offset)
	rows, err := queryAll(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+where+` ORDER BY t.depth, m.team_id, m.id LIMIT $`+
			itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	return rows, total, err
}

// ListMembersByScopeEffective is ListMembersByScope plus each member's
// effective status: member AND user AND team AND all ancestors AND upstream row active.
func (s *Store) ListMembersByScopeEffective(ctx context.Context, scopePath string, f StatusFilter, p Page) ([]ScopedMember, int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, 0, err
	}
	where := ` WHERE t.path LIKE $1 || '%' AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND ` + f.pred("m.status", 2)
	args := append([]any{scopePath}, f.args()...)
	total, err := queryCount(ctx, s.ex(ctx), `SELECT COUNT(*)`+memberDetailFrom+where, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.norm()
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (ScopedMember, error) {
		var sm ScopedMember
		d := &sm.MemberDetail
		m, t, u := &d.Member, &d.Team, &d.User
		var reason sql.NullString
		err := r.Scan(
			&m.ID, &m.GatexUserID, &m.TeamID, &m.Role, &m.NativeUserID, &m.Status, &m.CreatedByMemberID, &m.CreatedAt, &m.UpdatedAt, &m.DeletedAt,
			&t.ID, &t.Code, &t.Name, &t.ParentID, &t.Kind, &t.Status, &t.Path, &t.Depth, &t.CreatedAt, &t.UpdatedAt, &t.DeletedAt,
			&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.Status, &reason, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt, &u.DeletedAt,
			&sm.Effective)
		u.DisabledReason = reason.String
		return sm, err
	}, `SELECT `+memberDetailCols+`, `+effectiveCond+memberDetailFrom+where+
		` ORDER BY t.depth, m.team_id, m.id LIMIT $4 OFFSET $5`, append(args, limit, offset)...)
	return rows, total, err
}

// IterLiveMembersByTeam feeds fn every live member (non-deleted, not removed)
// of a team in id order, in batches of at most batchSize (default 200), using
// keyset pagination so it is safe for large teams. fn may return an error to stop.
func (s *Store) IterLiveMembersByTeam(ctx context.Context, teamID int64, batchSize int, fn func([]domain.Member) error) error {
	if batchSize <= 0 {
		batchSize = 200
	}
	var after int64
	for {
		batch, err := queryAll(ctx, s.ex(ctx), scanMember, `SELECT `+memberCols+` FROM gatex_members
WHERE team_id = $1 AND id > $2 AND deleted_at IS NULL AND status <> 'removed' ORDER BY id LIMIT $3`,
			teamID, after, batchSize)
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			return nil
		}
		if err := fn(batch); err != nil {
			return err
		}
		after = batch[len(batch)-1].ID
		if len(batch) < batchSize {
			return nil
		}
	}
}

// CountMembersByStatus counts a team's non-deleted members per status.
func (s *Store) CountMembersByStatus(ctx context.Context, teamID int64) (map[string]int, error) {
	return s.countByStatus(ctx, `m.team_id = $1`, teamID, ListOpts{})
}

// CountMembersByStatusOpts is CountMembersByStatus with ListOpts.
func (s *Store) CountMembersByStatusOpts(ctx context.Context, teamID int64, o ListOpts) (map[string]int, error) {
	return s.countByStatus(ctx, `m.team_id = $1`, teamID, o)
}

// CountMembersByStatusInScopeOpts is CountMembersByStatusInScope with ListOpts.
func (s *Store) CountMembersByStatusInScopeOpts(ctx context.Context, scopePath string, o ListOpts) (map[string]int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, err
	}
	return s.countByStatus(ctx, `t.path LIKE $1 || '%'`, scopePath, o)
}

// CountMembersByStatusInScope counts non-deleted members per status over the
// non-deleted teams under scopePath.
func (s *Store) CountMembersByStatusInScope(ctx context.Context, scopePath string) (map[string]int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, err
	}
	return s.countByStatus(ctx, `t.path LIKE $1 || '%'`, scopePath, ListOpts{})
}

func (s *Store) countByStatus(ctx context.Context, cond string, arg any, o ListOpts) (map[string]int, error) {
	type row struct {
		status string
		n      int
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.status, &x.n)
	}, `SELECT m.status, COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE `+cond+` AND m.deleted_at IS NULL AND t.deleted_at IS NULL`+o.cond()+` GROUP BY m.status`, arg)
	if err != nil {
		return nil, err
	}
	out := map[string]int{domain.StatusActive: 0, domain.StatusDisabled: 0, domain.StatusRemoved: 0}
	for _, x := range rows {
		out[x.status] = x.n
	}
	return out, nil
}

// ListNativeUserIDsByScope returns the upstream user ids of every member row
// under scopePath, including disabled, removed and soft-deleted members and
// soft-deleted teams, so usage attribution stays complete.
func (s *Store) ListNativeUserIDsByScope(ctx context.Context, scopePath string) ([]int64, error) {
	return s.ListNativeUserIDsByScopeOpts(ctx, scopePath, ListOpts{})
}

// ListNativeUserIDsByScopeOpts is ListNativeUserIDsByScope with ListOpts.
func (s *Store) ListNativeUserIDsByScopeOpts(ctx context.Context, scopePath string, o ListOpts) ([]int64, error) {
	if err := validScope(scopePath); err != nil {
		return nil, err
	}
	return queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT m.native_user_id FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE t.path LIKE $1 || '%'`+o.cond()+` ORDER BY m.native_user_id`, scopePath)
}

// GetMemberDetailLockTeam is GetMemberDetail that, inside the transaction
// carried by ctx, also locks the member's user row and then its team row (FOR NO
// KEY UPDATE, see lockChain) until commit. A concurrent MoveTeam (which updates
// that row) then cannot change the path the caller just authorised against.
func (s *Store) GetMemberDetailLockTeam(ctx context.Context, id int64) (*domain.MemberDetail, error) {
	// Lock order user, then team: the same order as creators and withMemberLocked.
	m, err := s.GetMemberByIDRaw(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.lockUser(ctx, m.GatexUserID); err != nil {
		return nil, err
	}
	d, err := queryOne(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.id = $1 FOR NO KEY UPDATE OF t`, id)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// ListNativeUserIDsByTeam returns the upstream user ids of every member row of
// exactly this team (not its descendants), including disabled, removed and
// soft-deleted members.
func (s *Store) ListNativeUserIDsByTeam(ctx context.Context, teamID int64) ([]int64, error) {
	return queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT native_user_id FROM gatex_members WHERE team_id = $1 ORDER BY native_user_id`, teamID)
}

// ListNativeUserIDsByTeamOpts is ListNativeUserIDsByTeam with ListOpts.
func (s *Store) ListNativeUserIDsByTeamOpts(ctx context.Context, teamID int64, o ListOpts) ([]int64, error) {
	return queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT m.native_user_id FROM gatex_members m WHERE m.team_id = $1`+o.cond()+` ORDER BY m.native_user_id`, teamID)
}

// CountNonRemovedMembers counts live members of a team whose status is not removed.
func (s *Store) CountNonRemovedMembers(ctx context.Context, teamID int64) (int, error) {
	return queryCount(ctx, s.ex(ctx),
		`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1 AND deleted_at IS NULL AND status <> 'removed'`, teamID)
}

// CountLiveMembersByTeamInScope counts, per team, the non-removed members that
// belong directly to each live team under scopePath (one grouped query). Teams
// without such members are absent from the map.
func (s *Store) CountLiveMembersByTeamInScope(ctx context.Context, scopePath string, o ListOpts) (map[int64]int, error) {
	if err := validScope(scopePath); err != nil {
		return nil, err
	}
	type row struct {
		team int64
		n    int
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.team, &x.n)
	}, `SELECT m.team_id, COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE t.path LIKE $1 || '%' AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND m.status <> 'removed'`+o.cond()+`
GROUP BY m.team_id`, scopePath)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]int, len(rows))
	for _, x := range rows {
		out[x.team] = x.n
	}
	return out, nil
}

// ListMembersByNativeUserIDsRaw returns the member rows that own the given
// upstream users rows, with team and person, REGARDLESS of soft deletion and
// status (check DeletedAt/Status; usage history outlives a membership). Upstream
// ids without a member row are absent. Not for authentication decisions.
func (s *Store) ListMembersByNativeUserIDsRaw(ctx context.Context, nativeUserIDs []int64, o ListOpts) ([]domain.MemberDetail, error) {
	if len(nativeUserIDs) == 0 {
		return nil, nil
	}
	return queryAll(ctx, s.ex(ctx), scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.native_user_id = ANY($1::bigint[])`+o.cond()+` ORDER BY m.id`,
		pq.Array(nativeUserIDs))
}

// CountMembershipsByUsers counts, per person, the non-removed memberships in
// live teams (the set ListMembersByUser returns for NonRemoved) with one grouped
// query. People without such a membership are absent from the map.
func (s *Store) CountMembershipsByUsers(ctx context.Context, gatexUserIDs []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(gatexUserIDs))
	if len(gatexUserIDs) == 0 {
		return out, nil
	}
	type row struct {
		user int64
		n    int
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.user, &x.n)
	}, `SELECT m.gatex_user_id, COUNT(*) FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE m.gatex_user_id = ANY($1::bigint[]) AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND m.status <> 'removed'
GROUP BY m.gatex_user_id`, pq.Array(gatexUserIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.user] = x.n
	}
	return out, nil
}

// LiveBalancesByUsers sums, per GateX user, the upstream balance of its
// non-removed memberships in live teams (the platform user listing's 余额), in
// one grouped query. Users without such a membership are absent from the map.
func (s *Store) LiveBalancesByUsers(ctx context.Context, gatexUserIDs []int64) (map[int64]float64, error) {
	out := make(map[int64]float64, len(gatexUserIDs))
	if len(gatexUserIDs) == 0 {
		return out, nil
	}
	type row struct {
		user int64
		bal  float64
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.user, &x.bal)
	}, `SELECT m.gatex_user_id, COALESCE(SUM(u.balance), 0) FROM gatex_members m
JOIN gatex_teams t ON t.id = m.team_id JOIN gatex_gateway_users u ON u.id = m.native_user_id
WHERE m.gatex_user_id = ANY($1::bigint[]) AND m.deleted_at IS NULL AND t.deleted_at IS NULL AND m.status <> 'removed'
GROUP BY m.gatex_user_id`, pq.Array(gatexUserIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.user] = x.bal
	}
	return out, nil
}

// NativeBalances returns the balance of the given upstream users rows in one
// query. Ids without a row are absent from the map.
func (s *Store) NativeBalances(ctx context.Context, nativeUserIDs []int64) (map[int64]float64, error) {
	out := make(map[int64]float64, len(nativeUserIDs))
	if len(nativeUserIDs) == 0 {
		return out, nil
	}
	type row struct {
		id  int64
		bal float64
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.bal)
	}, `SELECT id, balance FROM gatex_gateway_users WHERE id = ANY($1::bigint[])`, pq.Array(nativeUserIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.bal
	}
	return out, nil
}

// SetMemberRole changes the role of a non-deleted member.
func (s *Store) SetMemberRole(ctx context.Context, id int64, role string) error {
	if !domain.ValidRole(role) {
		return domain.ErrInvalidState
	}
	return execOne(ctx, s.ex(ctx),
		`UPDATE gatex_members SET role = $2, updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`, id, role)
}

// withMemberLocked runs fn with the member loaded and its user row locked.
func (s *Store) withMemberLocked(ctx context.Context, id int64, fn func(ctx context.Context, m *domain.Member, u *domain.User) error) error {
	return s.WithTx(ctx, func(ctx context.Context) error {
		m, err := s.GetMemberByIDRaw(ctx, id)
		if err != nil {
			return err
		}
		u, err := s.lockUser(ctx, m.GatexUserID)
		if err != nil {
			return err
		}
		// Re-read under the lock: the row may have changed while we waited.
		if m, err = s.GetMemberByIDRaw(ctx, id); err != nil {
			return err
		}
		if m.DeletedAt != nil {
			return domain.ErrNotFound
		}
		return fn(ctx, m, u)
	})
}

// SetMemberStatus toggles a member between active and disabled. Removal goes
// through RemoveMember and reactivation through ReactivateMember, so a removed
// member is rejected here (ErrInvalidState).
func (s *Store) SetMemberStatus(ctx context.Context, id int64, status string) error {
	if status != domain.StatusActive && status != domain.StatusDisabled {
		return domain.ErrInvalidState
	}
	return s.withMemberLocked(ctx, id, func(ctx context.Context, m *domain.Member, _ *domain.User) error {
		if m.Status == domain.StatusRemoved {
			return domain.ErrInvalidState
		}
		return execOne(ctx, s.ex(ctx),
			`UPDATE gatex_members SET status = $2, updated_at = NOW() WHERE id = $1`, id, status)
	})
}

// RemoveMember marks the member removed. If that was the human's last live
// membership the GateX user is set to disabled with reason no_team in the same
// transaction (so the invariant holds at commit) and userDisabled is true. Removing an already
// removed member is ErrInvalidState.
func (s *Store) RemoveMember(ctx context.Context, id int64) (userDisabled bool, err error) {
	err = s.withMemberLocked(ctx, id, func(ctx context.Context, m *domain.Member, u *domain.User) error {
		if m.Status == domain.StatusRemoved {
			return domain.ErrInvalidState
		}
		if err := execOne(ctx, s.ex(ctx),
			`UPDATE gatex_members SET status = 'removed', updated_at = NOW() WHERE id = $1`, id); err != nil {
			return err
		}
		n, err := s.countLiveMemberships(ctx, u.ID)
		if err != nil {
			return err
		}
		if n == 0 && u.Status == domain.StatusActive {
			if err := execOne(ctx, s.ex(ctx),
				`UPDATE gatex_users SET status = 'disabled', disabled_reason = 'no_team', updated_at = NOW() WHERE id = $1`, u.ID); err != nil {
				return err
			}
			userDisabled = true
		}
		return nil
	})
	return userDisabled, err
}

// ReactivateMember brings a removed member row back to active with role and
// sets the GateX user back to active when it was disabled with reason no_team
// (an admin-disabled user stays disabled). The same row (and so its upstream user,
// keys and history) is reused. The team must exist and not be soft-deleted;
// disabled teams are allowed (login is blocked by the effective-status check).
func (s *Store) ReactivateMember(ctx context.Context, id int64, role string) error {
	_, err := s.ReactivateMemberWithChain(ctx, id, role)
	return err
}

// ReactivateMemberWithChain is ReactivateMember that also locks the team and
// all its ancestors FOR SHARE (see lockChain) and reports whether the whole
// chain was active, so the caller can project the right upstream status.
func (s *Store) ReactivateMemberWithChain(ctx context.Context, id int64, role string) (chainActive bool, err error) {
	if !domain.ValidRole(role) {
		return false, domain.ErrInvalidState
	}
	err = s.withMemberLocked(ctx, id, func(ctx context.Context, m *domain.Member, u *domain.User) error {
		if m.Status != domain.StatusRemoved {
			return domain.ErrInvalidState
		}
		_, active, err := s.lockChain(ctx, m.TeamID)
		if err != nil {
			return err
		}
		chainActive = active
		if err := execOne(ctx, s.ex(ctx),
			`UPDATE gatex_members SET status = 'active', role = $2, updated_at = NOW() WHERE id = $1`, id, role); err != nil {
			return err
		}
		return s.reenableNoTeamUser(ctx, u.ID)
	})
	return chainActive, err
}

// MarkMemberDeleted sets deleted_at on a removed member (team purge). The row
// is kept for history. Live members are rejected (ErrInvalidState).
func (s *Store) MarkMemberDeleted(ctx context.Context, id int64) error {
	return s.withMemberLocked(ctx, id, func(ctx context.Context, m *domain.Member, _ *domain.User) error {
		if m.Status != domain.StatusRemoved {
			return domain.ErrInvalidState
		}
		return execOne(ctx, s.ex(ctx),
			`UPDATE gatex_members SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, id)
	})
}

// ClaimMemberForPurge is the decision point of a purge: under the person's row
// lock (the lock every reactivation and removal of the member takes) it requires
// the member to be removed and its upstream row to hold exactly zero balance, and
// then sets deleted_at. From that commit on the row can no longer be reactivated,
// so the caller may delete the upstream row without racing a re-add.
//
// "Zero balance" includes the frozen balance (upstream's holds): a hold that has
// not settled is money that may still come back to the row.
//
// It reports claimed=false, leaving everything as it was, with the member's
// current status and funds when either condition fails. A member that is
// already marked deleted is claimed again (the purge is being repeated) under
// the same conditions.
func (s *Store) ClaimMemberForPurge(ctx context.Context, id int64) (claimed bool, status string, funds NativeFunds, err error) {
	err = s.WithTx(ctx, func(ctx context.Context) error {
		m, err := s.LockMemberRaw(ctx, id)
		if err != nil {
			return err
		}
		status = m.Status
		locked, err := s.LockNativeFunds(ctx, m.NativeUserID)
		if err != nil {
			return err
		}
		funds = locked[m.NativeUserID]
		if m.Status != domain.StatusRemoved || !funds.Zero() {
			return nil
		}
		claimed = true
		if m.DeletedAt != nil {
			return nil
		}
		return execOne(ctx, s.ex(ctx), `UPDATE gatex_members SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, id)
	})
	return claimed, status, funds, err
}

// LockMemberRaw takes the member's person row FOR UPDATE inside the transaction
// carried by ctx (the lock every removal, reactivation and purge claim of the
// member takes, whether or not the person or the member is soft-deleted) and
// returns the member as it is under that lock.
func (s *Store) LockMemberRaw(ctx context.Context, id int64) (*domain.Member, error) {
	m, err := s.GetMemberByIDRaw(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := queryOne(ctx, s.ex(ctx), scanUser,
		`SELECT `+userCols+` FROM gatex_users WHERE id = $1 FOR UPDATE`, m.GatexUserID); err != nil {
		return nil, err
	}
	return s.GetMemberByIDRaw(ctx, id) // re-read under the lock
}

// purgePendingCond selects the removed member rows whose purge is not finished:
// not yet claimed (deleted_at unset), or claimed but with the upstream row still
// present (a purge that stopped between its claim and the upstream delete).
const purgePendingCond = ` AND m.status = 'removed' AND (m.deleted_at IS NULL
  OR EXISTS (SELECT 1 FROM gatex_gateway_users nu WHERE nu.id = m.native_user_id AND nu.deleted_at IS NULL))`

func (s *Store) purgePending(ctx context.Context, where string, arg int64) ([]domain.Member, error) {
	return queryAll(ctx, s.ex(ctx), scanMember, `SELECT m.id, m.gatex_user_id, m.team_id, m.role, m.native_user_id, m.status, m.created_by_member_id, m.created_at, m.updated_at, m.deleted_at
FROM gatex_members m WHERE `+where+purgePendingCond+` ORDER BY m.id`, arg)
}

// ListPurgePendingByTeam lists the removed members of a team whose purge is not
// finished (see purgePendingCond), whether or not the team is soft-deleted.
func (s *Store) ListPurgePendingByTeam(ctx context.Context, teamID int64) ([]domain.Member, error) {
	return s.purgePending(ctx, `m.team_id = $1`, teamID)
}

// ListPurgePendingByUser is ListPurgePendingByTeam for all memberships of one
// person, in any team (soft-deleted teams included).
func (s *Store) ListPurgePendingByUser(ctx context.Context, gatexUserID int64) ([]domain.Member, error) {
	return s.purgePending(ctx, `m.gatex_user_id = $1`, gatexUserID)
}

// ReleaseMemberClaim undoes ClaimMemberForPurge for a member whose upstream row
// could not be deleted, so the next purge finds it again. Only removed members
// are touched.
func (s *Store) ReleaseMemberClaim(ctx context.Context, id int64) error {
	_, err := s.ex(ctx).ExecContext(ctx,
		`UPDATE gatex_members SET deleted_at = NULL, updated_at = NOW() WHERE id = $1 AND status = 'removed'`, id)
	return mapErr(err)
}

// ReplaceTeamGroups makes the team's granted groups exactly groupIDs: missing
// rows are inserted, extra rows deleted, unchanged rows keep their metadata.
// The team row is locked FOR UPDATE and must not be soft-deleted. Every id must
// be an existing, non-deleted group, else a *domain.GroupsError names the bad ids.
func (s *Store) ReplaceTeamGroups(ctx context.Context, teamID int64, groupIDs []int64, grantedByMemberID *int64) error {
	want := dedupe(groupIDs)
	return s.WithTx(ctx, func(ctx context.Context) error {
		t, err := queryOne(ctx, s.ex(ctx), scanTeam,
			`SELECT `+teamCols+` FROM gatex_teams WHERE id = $1 FOR UPDATE`, teamID)
		if err != nil {
			return err
		}
		if t.DeletedAt != nil {
			return domain.ErrTeamDeleted
		}
		ok, err := queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
			var id int64
			return id, r.Scan(&id)
		}, `SELECT id FROM groups WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL ORDER BY id FOR SHARE`, pq.Array(want))
		if err != nil {
			return err
		}
		if len(ok) != len(want) {
			have := make(map[int64]bool, len(ok))
			for _, id := range ok {
				have[id] = true
			}
			var bad []int64
			for _, id := range want {
				if !have[id] {
					bad = append(bad, id)
				}
			}
			return &domain.GroupsError{IDs: bad}
		}
		ex := s.ex(ctx)
		if _, err := ex.ExecContext(ctx,
			`DELETE FROM gatex_team_groups WHERE team_id = $1 AND group_id <> ALL($2::bigint[])`,
			teamID, pq.Array(want)); err != nil {
			return mapErr(err)
		}
		if _, err := ex.ExecContext(ctx, `
INSERT INTO gatex_team_groups (team_id, group_id, granted_by_member_id)
SELECT $1, g, $3 FROM unnest($2::bigint[]) AS g
ON CONFLICT (team_id, group_id) DO NOTHING`, teamID, pq.Array(want), grantedByMemberID); err != nil {
			return mapErr(err)
		}
		return nil
	})
}

func dedupe(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ListTeamGroups lists the non-deleted groups granted to a team ordered by group id.
func (s *Store) ListTeamGroups(ctx context.Context, teamID int64) ([]domain.TeamGroup, error) {
	return queryAll(ctx, s.ex(ctx), func(r scanner) (domain.TeamGroup, error) {
		var g domain.TeamGroup
		return g, r.Scan(&g.TeamID, &g.GroupID, &g.GrantedByMemberID, &g.CreatedAt)
	}, `SELECT tg.team_id, tg.group_id, tg.granted_by_member_id, tg.created_at
FROM gatex_team_groups tg JOIN groups g ON g.id = tg.group_id AND g.deleted_at IS NULL
WHERE tg.team_id = $1 ORDER BY tg.group_id`, teamID)
}

// MemberTruth is the GateX side of one member row, read in one go.
type MemberTruth struct {
	Detail domain.MemberDetail
	// ChainActive: the team and every ancestor are live and active.
	ChainActive bool
	// Grants are the groups the row may use: the team's current group grants
	// (non-deleted groups) plus the public gateway group once it exists (models
	// design §4 M0: every member can bind keys to it; which of its models a
	// member may call is the member-grant hook's business, slice S3).
	Grants []int64
	// PublicGroup is the non-deleted public gateway group id (0 until published).
	PublicGroup int64
}

// ReadMemberTruth reads the member that owns an upstream user row, its person,
// team chain and the team's current grants, with every statement executed on ex.
// Pass a dedicated *sql.Conn to keep a whole projection on one connection (see
// teamsvc's projector); ex == nil uses the pool. Not transactional: each
// statement sees the latest committed data. domain.ErrNotFound when no member
// owns the row.
func (s *Store) ReadMemberTruth(ctx context.Context, ex Executor, nativeUserID int64) (*MemberTruth, error) {
	if ex == nil {
		ex = s.db
	}
	d, err := queryOne(ctx, ex, scanMemberDetail,
		`SELECT `+memberDetailCols+memberDetailFrom+` WHERE m.native_user_id = $1`, nativeUserID)
	if err != nil {
		return nil, err
	}
	out := &MemberTruth{Detail: d}
	if d.Team.DeletedAt == nil && d.Team.Status == domain.StatusActive {
		ids, err := domain.PathIDs(d.Team.Path)
		if err != nil {
			return nil, err
		}
		rows, err := queryAll(ctx, ex, scanTeam,
			`SELECT `+teamCols+` FROM gatex_teams WHERE id = ANY($1::bigint[])`, pq.Array(ids))
		if err != nil {
			return nil, err
		}
		out.ChainActive = len(rows) == len(ids)
		for i := range rows {
			if rows[i].DeletedAt != nil || rows[i].Status != domain.StatusActive {
				out.ChainActive = false
			}
		}
	}
	out.Grants, err = queryAll(ctx, ex, func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT tg.group_id FROM gatex_team_groups tg JOIN groups g ON g.id = tg.group_id AND g.deleted_at IS NULL
WHERE tg.team_id = $1
UNION
SELECT pg.group_id FROM gatex_public_gateway pg JOIN groups g ON g.id = pg.group_id AND g.deleted_at IS NULL
ORDER BY 1`, d.Team.ID)
	if err != nil {
		return nil, err
	}
	if out.Grants == nil {
		out.Grants = []int64{}
	}
	pub, err := queryAll(ctx, ex, func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT pg.group_id FROM gatex_public_gateway pg JOIN groups g ON g.id = pg.group_id AND g.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	if len(pub) > 0 {
		out.PublicGroup = pub[0]
	}
	return out, nil
}

// GetNativeRole returns the role of a non-deleted upstream users row using the
// executor of ctx (the transaction connection when one is carried), so callers
// that hold a transaction need no second pooled connection to check it.
// domain.ErrNotFound when the row is missing or deleted.
func (s *Store) GetNativeRole(ctx context.Context, nativeUserID int64) (string, error) {
	return queryOne(ctx, s.ex(ctx), func(r scanner) (string, error) {
		var role string
		return role, r.Scan(&role)
	}, `SELECT role FROM gatex_gateway_users WHERE id = $1 AND deleted_at IS NULL`, nativeUserID)
}
