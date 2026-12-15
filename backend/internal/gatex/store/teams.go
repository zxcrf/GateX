package store

import (
	"context"

	"github.com/lib/pq"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

const teamCols = `id, code, name, parent_id, kind, status, path, depth, created_at, updated_at, deleted_at`

func scanTeam(r scanner) (domain.Team, error) {
	var t domain.Team
	err := r.Scan(&t.ID, &t.Code, &t.Name, &t.ParentID, &t.Kind, &t.Status, &t.Path, &t.Depth,
		&t.CreatedAt, &t.UpdatedAt, &t.DeletedAt)
	return t, err
}

// lockTree serialises every tree mutation by locking the root row. Must run
// inside a transaction (callers use WithTx).
func (s *Store) lockTree(ctx context.Context) error {
	_, err := queryOne(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT id FROM gatex_teams WHERE kind = 'root' FOR UPDATE`)
	return err
}

func (s *Store) nextTeamID(ctx context.Context) (int64, error) {
	return queryOne(ctx, s.ex(ctx), func(r scanner) (int64, error) {
		var id int64
		return id, r.Scan(&id)
	}, `SELECT nextval(pg_get_serial_sequence('teams', 'gatex_id'))`)
}

// CreateRootTeam inserts the single root team (code "root"). A second root
// fails with domain.ErrConflict.
func (s *Store) CreateRootTeam(ctx context.Context, name string) (*domain.Team, error) {
	if err := domain.ValidateTeamName(name); err != nil {
		return nil, err
	}
	var out domain.Team
	err := s.WithTx(ctx, func(ctx context.Context) error {
		id, err := s.nextTeamID(ctx)
		if err != nil {
			return err
		}
		out, err = queryOne(ctx, s.ex(ctx), scanTeam, `
INSERT INTO gatex_teams (id, code, name, parent_id, kind, path, depth)
VALUES ($1, $2, $3, NULL, 'root', $4, 0)
RETURNING `+teamCols, id, domain.RootCode, name, domain.RootPath(id))
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateChildTeam inserts a business team under parentID with path/depth
// derived from the parent, under the tree lock.
func (s *Store) CreateChildTeam(ctx context.Context, parentID int64, code, name string) (*domain.Team, error) {
	if err := domain.ValidateNewTeamCode(code); err != nil {
		return nil, err
	}
	if err := domain.ValidateTeamName(name); err != nil {
		return nil, err
	}
	var out domain.Team
	err := s.WithTx(ctx, func(ctx context.Context) error {
		if err := s.lockTree(ctx); err != nil {
			return err
		}
		parent, err := s.GetTeamByIDRaw(ctx, parentID)
		if err != nil {
			return err
		}
		if parent.DeletedAt != nil {
			return domain.ErrNotFound
		}
		if parent.Depth+1 > domain.MaxTeamDepth {
			return domain.ErrDepthExceeded
		}
		id, err := s.nextTeamID(ctx)
		if err != nil {
			return err
		}
		out, err = queryOne(ctx, s.ex(ctx), scanTeam, `
INSERT INTO gatex_teams (id, code, name, parent_id, kind, path, depth)
VALUES ($1, $2, $3, $4, 'business', $5, $6)
RETURNING `+teamCols, id, code, name, parent.ID, domain.ChildPath(parent.Path, id), parent.Depth+1)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTeamByIDRaw returns the row regardless of soft deletion or status (check
// DeletedAt/Status). Not for authentication decisions.
func (s *Store) GetTeamByIDRaw(ctx context.Context, id int64) (*domain.Team, error) {
	t, err := queryOne(ctx, s.ex(ctx), scanTeam, `SELECT `+teamCols+` FROM gatex_teams WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// GetTeamByCode returns the non-deleted team with the code.
func (s *Store) GetTeamByCode(ctx context.Context, code string) (*domain.Team, error) {
	t, err := queryOne(ctx, s.ex(ctx), scanTeam,
		`SELECT `+teamCols+` FROM gatex_teams WHERE code = $1 AND deleted_at IS NULL`, code)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// RenameTeam changes the display name of a non-deleted team.
func (s *Store) RenameTeam(ctx context.Context, id int64, name string) error {
	if err := domain.ValidateTeamName(name); err != nil {
		return err
	}
	return execOne(ctx, s.ex(ctx),
		`UPDATE gatex_teams SET name = $2, updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`, id, name)
}

// SetTeamStatus sets active/disabled on a non-deleted business team.
func (s *Store) SetTeamStatus(ctx context.Context, id int64, status string) error {
	if !domain.ValidEntityStatus(status) {
		return domain.ErrInvalidState
	}
	return s.WithTx(ctx, func(ctx context.Context) error {
		// FOR UPDATE conflicts with the FOR SHARE chain locks of membership
		// creators: once this commits, every later creator sees the new status.
		t, err := queryOne(ctx, s.ex(ctx), scanTeam,
			`SELECT `+teamCols+` FROM gatex_teams WHERE id = $1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		if t.DeletedAt != nil {
			return domain.ErrNotFound
		}
		if t.Kind == domain.KindRoot {
			return domain.ErrRootImmutable
		}
		return execOne(ctx, s.ex(ctx),
			`UPDATE gatex_teams SET status = $2, updated_at = NOW() WHERE id = $1`, id, status)
	})
}

// MoveTeam re-parents a business team and rewrites the paths and depths of
// its whole subtree (soft-deleted rows included) under the tree lock, in one
// UPDATE: every row gets its new path and depth together, so the row-local
// CHECKs hold at every step, and the cross-row parent/path trigger is deferred
// to commit and only sees the final state. It rejects moves under itself/its
// descendants and results deeper than 8 (soft-deleted descendants are ignored
// for the limit and may exceed it).
func (s *Store) MoveTeam(ctx context.Context, id, newParentID int64) error {
	return s.WithTx(ctx, func(ctx context.Context) error {
		if err := s.lockTree(ctx); err != nil {
			return err
		}
		team, err := s.GetTeamByIDRaw(ctx, id)
		if err != nil {
			return err
		}
		if team.DeletedAt != nil {
			return domain.ErrNotFound
		}
		if team.Kind == domain.KindRoot {
			return domain.ErrRootImmutable
		}
		parent, err := s.GetTeamByIDRaw(ctx, newParentID)
		if err != nil {
			return err
		}
		if parent.DeletedAt != nil {
			return domain.ErrNotFound
		}
		if domain.InScope(team.Path, parent.Path) {
			return domain.ErrCycle
		}
		maxDepth, err := queryOne(ctx, s.ex(ctx), func(r scanner) (int, error) {
			var d int
			return d, r.Scan(&d)
		}, `SELECT COALESCE(MAX(depth), 0) FROM gatex_teams WHERE path LIKE $1 || '%' AND deleted_at IS NULL`, team.Path)
		if err != nil {
			return err
		}
		newDepth := parent.Depth + 1
		delta := newDepth - team.Depth
		if maxDepth+delta > domain.MaxTeamDepth {
			return domain.ErrDepthExceeded
		}
		newPath := domain.ChildPath(parent.Path, team.ID)
		if _, err := s.ex(ctx).ExecContext(ctx, `
UPDATE gatex_teams
SET path = $1 || substr(path, length($2) + 1),
    depth = depth + $3,
    parent_id = CASE WHEN id = $4 THEN $5 ELSE parent_id END,
    updated_at = NOW()
WHERE path LIKE $2 || '%'`, newPath, team.Path, delta, team.ID, parent.ID); err != nil {
			return mapErr(err)
		}
		return nil
	})
}

// SoftDeleteTeam sets deleted_at on a business team with no live child teams
// and no non-removed members. Member rows are left untouched.
func (s *Store) SoftDeleteTeam(ctx context.Context, id int64) error {
	return s.WithTx(ctx, func(ctx context.Context) error {
		if err := s.lockTree(ctx); err != nil {
			return err
		}
		t, err := queryOne(ctx, s.ex(ctx), scanTeam,
			`SELECT `+teamCols+` FROM gatex_teams WHERE id = $1 FOR UPDATE`, id)
		if err != nil {
			return err
		}
		if t.DeletedAt != nil {
			return domain.ErrNotFound
		}
		if t.Kind == domain.KindRoot {
			return domain.ErrRootImmutable
		}
		children, err := queryCount(ctx, s.ex(ctx),
			`SELECT COUNT(*) FROM gatex_teams WHERE parent_id = $1 AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		if children > 0 {
			return domain.ErrHasChildren
		}
		members, err := s.CountNonRemovedMembers(ctx, id)
		if err != nil {
			return err
		}
		if members > 0 {
			return domain.ErrHasMembers
		}
		return execOne(ctx, s.ex(ctx),
			`UPDATE gatex_teams SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, id)
	})
}

// ListSubtree returns the team at scopePath and all descendants ordered by
// (depth, id). Soft-deleted teams are excluded unless includeDeleted.
func (s *Store) ListSubtree(ctx context.Context, scopePath string, includeDeleted bool) ([]domain.Team, error) {
	if err := validScope(scopePath); err != nil {
		return nil, err
	}
	q := `SELECT ` + teamCols + ` FROM gatex_teams WHERE path LIKE $1 || '%'`
	if !includeDeleted {
		q += ` AND deleted_at IS NULL`
	}
	return queryAll(ctx, s.ex(ctx), scanTeam, q+` ORDER BY depth, id`, scopePath)
}

// ListAncestors returns the strict ancestors of a team, root first.
func (s *Store) ListAncestors(ctx context.Context, teamID int64) ([]domain.Team, error) {
	t, err := s.GetTeamByIDRaw(ctx, teamID)
	if err != nil {
		return nil, err
	}
	ids, err := domain.PathIDs(t.Path)
	if err != nil {
		return nil, err
	}
	if len(ids) < 2 {
		return nil, nil
	}
	return queryAll(ctx, s.ex(ctx), scanTeam,
		`SELECT `+teamCols+` FROM gatex_teams WHERE id = ANY($1) ORDER BY depth`, pq.Array(ids[:len(ids)-1]))
}
