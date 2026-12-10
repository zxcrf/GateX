package grants

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

var (
	// ErrModelNotFound: no such model, or a team admin does not hold it. A
	// team admin may grant or revoke only models they hold a grant for
	// themselves (转授); the two cases are not told apart, so the answer does
	// not reveal which models exist.
	ErrModelNotFound = errors.New("gatex grants: model not found")
	// ErrNotGrantable: the model's access is 'all'; grants mean nothing on it.
	ErrNotGrantable = errors.New("gatex grants: the model is open to every member; set its access to granted first")
	// ErrMemberNotFound: no such member in the actor's scope (removed members
	// included).
	ErrMemberNotFound = errors.New("gatex grants: member not found")
	// ErrInvalidInput: malformed member ids.
	ErrInvalidInput = errors.New("gatex grants: invalid input")
)

// MemberError names the member a grant or revoke stopped at.
type MemberError struct {
	MemberID int64
	Err      error
}

func (e *MemberError) Error() string { return fmt.Sprintf("member %d: %v", e.MemberID, e.Err) }
func (e *MemberError) Unwrap() error { return e.Err }

// UpperAdmin is shown for a granter outside the viewer's scope.
const UpperAdmin = "上级管理员"

// MaxMembersPerGrant bounds one grant request.
const MaxMembersPerGrant = 100

// GrantableModel is a model the actor may grant, with the holders in scope.
type GrantableModel struct {
	ID          int64
	Code        string
	DisplayName string
	Platform    string
	Status      string
	Holders     int
}

// Holder is one member holding a grant, as the actor may see it.
type Holder struct {
	MemberID      int64
	Email         string
	DisplayName   string
	TeamID        int64
	TeamName      string
	MemberStatus  string
	Effective     bool
	GrantedByName string
	CreatedAt     time.Time
}

// scopeLike is the LIKE pattern of the actor's scope (a team path ends in '/').
func scopeLike(a teamsvc.Actor) string { return a.Scope() + "%" }

// GrantableModels lists the models with access 'granted' the actor may pass
// on: every one for the platform admin, the ones they hold for a team admin.
func (s *Service) GrantableModels(ctx context.Context, a teamsvc.Actor) ([]GrantableModel, error) {
	if err := a.RequireAdmin(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT gm.id, gm.code, COALESCE(NULLIF(pv.display_name, ''), dv.display_name, ''), gm.platform, gm.status,
  (SELECT count(*) FROM gatex_model_grants g JOIN gatex_members m ON m.id = g.member_id
     JOIN gatex_teams t ON t.id = m.team_id WHERE g.model_id = gm.id AND t.path LIKE $1)
FROM gatex_models gm
LEFT JOIN gatex_model_versions pv ON pv.id = gm.published_version_id
LEFT JOIN gatex_model_versions dv ON dv.id = gm.draft_version_id
WHERE gm.access = 'granted' AND ($2 OR EXISTS (SELECT 1 FROM gatex_model_grants h WHERE h.model_id = gm.id AND h.member_id = $3))
ORDER BY gm.code`, scopeLike(a), a.IsPlatform(), a.MemberID())
	if err != nil {
		return nil, fmt.Errorf("gatex grants: list models: %w", err)
	}
	out := []GrantableModel{}
	for rows.Next() {
		var m GrantableModel
		if err := rows.Scan(&m.ID, &m.Code, &m.DisplayName, &m.Platform, &m.Status, &m.Holders); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, m)
	}
	return out, closeRows(rows)
}

// Holders lists the members in the actor's scope holding a grant for the model.
func (s *Service) Holders(ctx context.Context, a teamsvc.Actor, modelID int64) ([]Holder, error) {
	if err := s.checkModel(ctx, s.db, a, modelID, false); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT g.member_id, u.email, u.display_name, t.id, t.name, m.status, `+store.EffectiveMemberCond+`,
  CASE WHEN bm.id IS NULL THEN '' WHEN bt.path LIKE $2 THEN COALESCE(NULLIF(bu.display_name, ''), bu.email, '') ELSE $3::text END, g.created_at
FROM gatex_model_grants g
JOIN gatex_members m ON m.id = g.member_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_members bm ON bm.id = g.granted_by_member_id
LEFT JOIN gatex_teams bt ON bt.id = bm.team_id
LEFT JOIN gatex_users bu ON bu.id = bm.gatex_user_id
WHERE g.model_id = $1 AND t.path LIKE $2
ORDER BY t.path, u.email`, modelID, scopeLike(a), UpperAdmin)
	if err != nil {
		return nil, fmt.Errorf("gatex grants: list holders: %w", err)
	}
	out := []Holder{}
	for rows.Next() {
		var h Holder
		if err := rows.Scan(&h.MemberID, &h.Email, &h.DisplayName, &h.TeamID, &h.TeamName, &h.MemberStatus, &h.Effective, &h.GrantedByName, &h.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, h)
	}
	return out, closeRows(rows)
}

// Grant grants the model to the members (already holding ones are left as
// they are) and returns how many grants were added. actorMemberID is the
// actor's own member row (the platform admin's too), recorded as the granter.
func (s *Service) Grant(ctx context.Context, a teamsvc.Actor, actorMemberID, modelID int64, memberIDs []int64) (int, error) {
	if len(memberIDs) == 0 || len(memberIDs) > MaxMembersPerGrant {
		return 0, fmt.Errorf("%w: between 1 and %d members", ErrInvalidInput, MaxMembersPerGrant)
	}
	seen := map[int64]bool{}
	for _, id := range memberIDs {
		if id <= 0 || seen[id] {
			return 0, fmt.Errorf("%w: member ids must be positive and distinct", ErrInvalidInput)
		}
		seen[id] = true
	}
	// Ascending order: two requests granting overlapping members lock them in
	// the same order and cannot deadlock.
	ordered := slices.Clone(memberIDs)
	slices.Sort(ordered)
	added := 0
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := s.checkModel(ctx, tx, a, modelID, true); err != nil {
			return err
		}
		for _, id := range ordered {
			if err := lockTarget(ctx, tx, a, id); err != nil {
				return &MemberError{MemberID: id, Err: err}
			}
			res, err := tx.ExecContext(ctx, `INSERT INTO gatex_model_grants (model_id, member_id, granted_by_member_id)
VALUES ($1, $2, $3) ON CONFLICT (model_id, member_id) DO NOTHING`, modelID, id, nullable(actorMemberID))
			if err != nil {
				return fmt.Errorf("gatex grants: grant: %w", err)
			}
			n, _ := res.RowsAffected()
			added += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if added > 0 {
		s.Changed(ctx)
	}
	return added, nil
}

// Revoke removes one member's grant (nothing to remove is not an error) and
// reports whether there was one.
func (s *Service) Revoke(ctx context.Context, a teamsvc.Actor, modelID, memberID int64) (bool, error) {
	if memberID <= 0 {
		return false, fmt.Errorf("%w: member id", ErrInvalidInput)
	}
	removed := false
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if err := s.checkModel(ctx, tx, a, modelID, false); err != nil {
			return err
		}
		if err := lockTarget(ctx, tx, a, memberID); err != nil && !errors.Is(err, errRemovedTarget) {
			return &MemberError{MemberID: memberID, Err: err}
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM gatex_model_grants WHERE model_id = $1 AND member_id = $2`, modelID, memberID)
		if err != nil {
			return fmt.Errorf("gatex grants: revoke: %w", err)
		}
		n, _ := res.RowsAffected()
		removed = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	if removed {
		s.Changed(ctx)
	}
	return removed, nil
}

// checkModel checks the actor may act on the model: it exists, a team admin
// holds it, and (to grant) its access is 'granted'.
func (s *Service) checkModel(ctx context.Context, q queryRower, a teamsvc.Actor, modelID int64, granting bool) error {
	if err := a.RequireAdmin(); err != nil {
		return err
	}
	var access string
	err := q.QueryRowContext(ctx, `SELECT access FROM gatex_models WHERE id = $1`, modelID).Scan(&access)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrModelNotFound
	case err != nil:
		return fmt.Errorf("gatex grants: read model: %w", err)
	}
	if !a.IsPlatform() {
		// The actor's own grant is locked FOR SHARE until commit: revoking it
		// meanwhile waits for this transaction, or has already happened and
		// the model is not held.
		var one int
		err := q.QueryRowContext(ctx, `SELECT 1 FROM gatex_model_grants WHERE model_id = $1 AND member_id = $2 FOR SHARE`,
			modelID, a.MemberID()).Scan(&one)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return ErrModelNotFound
		case err != nil:
			return fmt.Errorf("gatex grants: read own grant: %w", err)
		}
	}
	if granting && access != "granted" {
		return ErrNotGrantable
	}
	return nil
}

var errRemovedTarget = errors.New("gatex grants: removed member")

// lockTarget locks the member row (FOR SHARE: a concurrent removal waits, and
// its trigger then deletes what this transaction granted) and checks it is in
// the actor's scope, not removed, and not the team admin themselves.
func lockTarget(ctx context.Context, tx *sql.Tx, a teamsvc.Actor, memberID int64) error {
	// Same chain as the team service's member writers: the person's GateX user
	// row FOR UPDATE, then the member's team row FOR NO KEY UPDATE (a
	// concurrent MoveTeam or removal waits, so the path checked below is the
	// one that holds at commit), and the member row FOR SHARE.
	var userID int64
	err := tx.QueryRowContext(ctx, `SELECT gatex_user_id FROM gatex_members WHERE id = $1`, memberID).Scan(&userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrMemberNotFound
	case err != nil:
		return fmt.Errorf("gatex grants: read member: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT 1 FROM gatex_users WHERE id = $1 FOR UPDATE`, userID); err != nil {
		return fmt.Errorf("gatex grants: lock user: %w", err)
	}
	var status, path string
	var deleted, upstreamAdmin bool
	err = tx.QueryRowContext(ctx, `SELECT m.status, m.deleted_at IS NOT NULL, t.path,
  EXISTS (SELECT 1 FROM gatex_gateway_users ua WHERE ua.id = m.native_user_id AND ua.role = 'admin')
FROM gatex_members m JOIN gatex_teams t ON t.id = m.team_id
WHERE m.id = $1 FOR NO KEY UPDATE OF t FOR SHARE OF m`, memberID).Scan(&status, &deleted, &path, &upstreamAdmin)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrMemberNotFound
	case err != nil:
		return fmt.Errorf("gatex grants: read member: %w", err)
	}
	if len(path) < len(a.Scope()) || path[:len(a.Scope())] != a.Scope() {
		return ErrMemberNotFound
	}
	if !a.IsPlatform() && upstreamAdmin {
		return teamsvc.ErrRootReserved
	}
	if !a.IsPlatform() && memberID == a.MemberID() {
		return teamsvc.ErrSelfTarget
	}
	if deleted || status == "removed" {
		return fmt.Errorf("%w: %w", ErrMemberNotFound, errRemovedTarget)
	}
	return nil
}

type queryRower interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func nullable(id int64) any {
	if id <= 0 {
		return nil
	}
	return id
}
