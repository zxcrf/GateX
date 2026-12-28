package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// ActiveKeyBrief describes an active API key owned by a member (never the secret).
type ActiveKeyBrief struct {
	ID        int64
	Name      string
	GroupID   *int64
	GroupName string
}

// ActiveKeysByNativeIDs returns active, non-deleted API keys grouped by upstream
// user id in a single query.
func (s *Store) ActiveKeysByNativeIDs(ctx context.Context, nativeUserIDs []int64) (map[int64][]ActiveKeyBrief, error) {
	out := make(map[int64][]ActiveKeyBrief, len(nativeUserIDs))
	if len(nativeUserIDs) == 0 {
		return out, nil
	}
	type row struct {
		nativeID int64
		key      ActiveKeyBrief
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		var gid sql.NullInt64
		err := r.Scan(&x.nativeID, &x.key.ID, &x.key.Name, &gid, &x.key.GroupName)
		if gid.Valid {
			v := gid.Int64
			x.key.GroupID = &v
		}
		return x, err
	}, `SELECT k.user_id, k.id, k.name, k.group_id, COALESCE(g.name, '')
FROM api_keys k
LEFT JOIN groups g ON g.id = k.group_id AND g.deleted_at IS NULL
WHERE k.user_id = ANY($1::bigint[]) AND k.deleted_at IS NULL AND k.status = 'active'
ORDER BY k.user_id, k.id`, pq.Array(nativeUserIDs))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.nativeID] = append(out[x.nativeID], x.key)
	}
	return out, nil
}

// GroupNamesByIDs returns names of non-deleted groups indexed by id.
func (s *Store) GroupNamesByIDs(ctx context.Context, groupIDs []int64) (map[int64]string, error) {
	out := make(map[int64]string, len(groupIDs))
	if len(groupIDs) == 0 {
		return out, nil
	}
	type row struct {
		id   int64
		name string
	}
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.id, &x.name)
	}, `SELECT id, name FROM groups WHERE id = ANY($1::bigint[]) AND deleted_at IS NULL`, pq.Array(dedupe(groupIDs)))
	if err != nil {
		return nil, err
	}
	for _, x := range rows {
		out[x.id] = x.name
	}
	return out, nil
}

// TeamEffectiveGroupIDs returns the non-deleted groups granted to teamID plus
// the live public gateway group (same union as ReadMemberTruth).
func (s *Store) TeamEffectiveGroupIDs(ctx context.Context, teamID int64) ([]int64, error) {
	ids, err := queryAll(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT tg.group_id FROM gatex_team_groups tg JOIN groups g ON g.id = tg.group_id AND g.deleted_at IS NULL
WHERE tg.team_id = $1
UNION
SELECT pg.group_id FROM gatex_public_gateway pg JOIN groups g ON g.id = pg.group_id AND g.deleted_at IS NULL
ORDER BY 1`, teamID)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		return []int64{}, nil
	}
	return ids, nil
}

// MoveMemberParams describes a guarded, lock-free member relocation across teams.
type MoveMemberParams struct {
	MemberID           int64
	NativeUserID       int64
	FromTeamID         int64
	ToTeamID           int64
	ExpectStatus       string
	ExpectRole         string
	ExpectUpdatedAt    time.Time
	NextRole           string
	NextSyntheticEmail string
}

// MoveMember moves a live business-team member row to another active business
// team in a single short transaction using conditional UPDATE (CAS) and DB
// unique constraints. It deliberately executes zero explicit row-lock clauses
// for compatibility with OceanBase and strict banking DBA policies.
//
// Any failure (including synthetic email collision or concurrent modification)
// rolls back the whole transaction atomically.
func (s *Store) MoveMember(ctx context.Context, in MoveMemberParams) error {
	if !domain.ValidRole(in.NextRole) {
		return domain.ErrInvalidState
	}
	if in.FromTeamID <= 0 || in.ToTeamID <= 0 || in.FromTeamID == in.ToTeamID {
		return domain.ErrInvalidState
	}
	if in.MemberID <= 0 || in.NativeUserID <= 0 || in.NextSyntheticEmail == "" {
		return domain.ErrInvalidState
	}
	return s.WithTx(ctx, func(txCtx context.Context) error {
		ex := s.ex(txCtx)
		if _, err := ex.ExecContext(txCtx, `SELECT set_config('gatex.allow_member_move', 'on', true)`); err != nil {
			return mapErr(err)
		}
		type targetRow struct {
			status    string
			deletedAt sql.NullTime
			kind      string
		}
		target, err := queryOne(txCtx, ex, func(r scanner) (targetRow, error) {
			var t targetRow
			return t, r.Scan(&t.status, &t.deletedAt, &t.kind)
		}, `SELECT status, deleted_at, kind FROM gatex_teams WHERE id = $1`, in.ToTeamID)
		if err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return domain.ErrTeamDeleted
			}
			return err
		}
		if target.deletedAt.Valid {
			return domain.ErrTeamDeleted
		}
		if target.kind == domain.KindRoot {
			return domain.ErrRootImmutable
		}
		if target.status != domain.StatusActive {
			return domain.ErrTeamDisabled
		}

		res, err := ex.ExecContext(txCtx, `
UPDATE gatex_members
SET team_id = $2, role = $3, updated_at = NOW()
WHERE id = $1 AND team_id = $4 AND status = $5 AND role = $6 AND deleted_at IS NULL AND updated_at = $7`,
			in.MemberID, in.ToTeamID, in.NextRole, in.FromTeamID, in.ExpectStatus, in.ExpectRole, in.ExpectUpdatedAt)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return domain.ErrConflict
		}

		res, err = ex.ExecContext(txCtx, `
UPDATE gatex_gateway_users
SET email = $2, updated_at = NOW()
WHERE id = $1 AND role = 'user' AND deleted_at IS NULL`,
			in.NativeUserID, in.NextSyntheticEmail)
		if err != nil {
			return mapErr(err)
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return domain.ErrInvalidState
		}

		return s.EnqueueProjectionMember(txCtx, in.MemberID, "member_moved")
	})
}
