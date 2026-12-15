package store

import "context"

// Leftover is a member row that is out of the ordinary flows but whose upstream
// row still exists: it holds funds, or its purge is not finished.
type Leftover struct {
	ResolvedNativeUser
	// Balance and Frozen are what the upstream row holds.
	Balance float64
	Frozen  float64
}

// A leftover is a removed (or claimed) member whose upstream row is still there
// and
//   - holds a non-zero balance or frozen balance (to reclaim or settle), or
//   - is claimed for purge (deleted_at set): a purge that did not finish, or
//   - belongs to a soft-deleted team: the team's purge did not finish.
//
// A removed member of a live team with nothing on its row is not one: it is
// kept until its team or its person is deleted.
const leftoverFrom = `
FROM gatex_members m
JOIN gatex_gateway_users up ON up.id = m.native_user_id AND up.deleted_at IS NULL
JOIN gatex_users u ON u.id = m.gatex_user_id
JOIN gatex_teams t ON t.id = m.team_id
WHERE (m.status = 'removed' OR m.deleted_at IS NOT NULL)
  AND (up.balance <> 0 OR up.frozen_balance <> 0 OR m.deleted_at IS NOT NULL OR t.deleted_at IS NOT NULL)`

// CountLeftovers counts the leftovers of the whole platform.
func (s *Store) CountLeftovers(ctx context.Context) (int, error) {
	return queryCount(ctx, s.ex(ctx), `SELECT COUNT(*)`+leftoverFrom)
}

// ListLeftovers pages the leftovers of the whole platform, oldest member first,
// in any team (soft-deleted ones included).
func (s *Store) ListLeftovers(ctx context.Context, p Page) ([]Leftover, int, error) {
	total, err := s.CountLeftovers(ctx)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.norm()
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (Leftover, error) {
		var x Leftover
		return x, r.Scan(&x.NativeUserID, &x.MemberID, &x.MemberStatus, &x.MemberPurged,
			&x.PersonID, &x.PersonEmail, &x.PersonDisplayName, &x.PersonDeleted,
			&x.TeamID, &x.TeamCode, &x.TeamName, &x.TeamPath, &x.TeamDeleted,
			&x.Balance, &x.Frozen)
	}, `
SELECT m.native_user_id, m.id, m.status, m.deleted_at IS NOT NULL,
       u.id, u.email, u.display_name, u.deleted_at IS NOT NULL,
       t.id, t.code, t.name, t.path, t.deleted_at IS NOT NULL,
       up.balance::double precision, up.frozen_balance::double precision`+leftoverFrom+`
ORDER BY m.id LIMIT $1 OFFSET $2`, limit, offset)
	return rows, total, err
}
