package store

import (
	"context"

	"github.com/lib/pq"
)

// ResolvedNativeUser says which member row, person and team an upstream users
// row belongs to. Nothing is filtered by liveness: usage of a removed member,
// a deleted person or a deleted team still has to be shown under its real name,
// so those are flagged instead.
type ResolvedNativeUser struct {
	NativeUserID int64
	MemberID     int64
	MemberStatus string
	// MemberPurged: the member row is claimed for purge or purged (deleted_at set).
	MemberPurged bool

	PersonID          int64
	PersonEmail       string
	PersonDisplayName string
	PersonDeleted     bool

	TeamID      int64
	TeamCode    string
	TeamName    string
	TeamPath    string
	TeamDeleted bool
}

// ResolveNativeUsers returns, in one query, the member rows behind the given
// upstream user ids, ordered by upstream id. Ids that are not member rows are
// simply absent. native_user_id is unique in gatex_members, so there is at most
// one row per id.
func (s *Store) ResolveNativeUsers(ctx context.Context, nativeUserIDs []int64) ([]ResolvedNativeUser, error) {
	if len(nativeUserIDs) == 0 {
		return nil, nil
	}
	return queryAll(ctx, s.ex(ctx), func(r scanner) (ResolvedNativeUser, error) {
		var x ResolvedNativeUser
		return x, r.Scan(&x.NativeUserID, &x.MemberID, &x.MemberStatus, &x.MemberPurged,
			&x.PersonID, &x.PersonEmail, &x.PersonDisplayName, &x.PersonDeleted,
			&x.TeamID, &x.TeamCode, &x.TeamName, &x.TeamPath, &x.TeamDeleted)
	}, `
SELECT m.native_user_id, m.id, m.status, m.deleted_at IS NOT NULL,
       u.id, u.email, u.display_name, u.deleted_at IS NOT NULL,
       t.id, t.code, t.name, t.path, t.deleted_at IS NOT NULL
FROM gatex_members m
JOIN gatex_users u ON u.id = m.gatex_user_id
JOIN gatex_teams t ON t.id = m.team_id
WHERE m.native_user_id = ANY($1::bigint[])
ORDER BY m.native_user_id`, pq.Array(nativeUserIDs))
}

// NativeUserMatch is one upstream users row found by SearchNativeUsers: its
// own address, and the member row, person and team behind it when it is one
// (ResolvedNativeUser.MemberID 0: an upstream user GateX does not manage).
type NativeUserMatch struct {
	ResolvedNativeUser
	// NativeEmail is the upstream row's own address (a member row's is the
	// synthetic `<team code>-<e-mail>`).
	NativeEmail string
	// NativeDeleted: the upstream row is soft-deleted.
	NativeDeleted bool
}

// SearchNativeUsers finds at most limit upstream users whose own address or
// username, or whose person's e-mail or display name, contains q (case
// insensitive). Removed and purged members, deleted people and deleted
// upstream rows are found too (their calls are still listed) and sort last;
// then by the person's e-mail (else the upstream address) and upstream id.
// An empty q finds nothing.
func (s *Store) SearchNativeUsers(ctx context.Context, q string, limit int) ([]NativeUserMatch, error) {
	if q == "" || limit <= 0 {
		return nil, nil
	}
	return queryAll(ctx, s.ex(ctx), func(r scanner) (NativeUserMatch, error) {
		var x NativeUserMatch
		return x, r.Scan(&x.NativeUserID, &x.NativeEmail, &x.NativeDeleted,
			&x.MemberID, &x.MemberStatus, &x.MemberPurged,
			&x.PersonID, &x.PersonEmail, &x.PersonDisplayName, &x.PersonDeleted,
			&x.TeamID, &x.TeamCode, &x.TeamName, &x.TeamPath, &x.TeamDeleted)
	}, `
SELECT us.id, us.email, us.deleted_at IS NOT NULL,
       COALESCE(m.id, 0), COALESCE(m.status, ''), COALESCE(m.deleted_at IS NOT NULL, false),
       COALESCE(u.id, 0), COALESCE(u.email, ''), COALESCE(u.display_name, ''), COALESCE(u.deleted_at IS NOT NULL, false),
       COALESCE(t.id, 0), COALESCE(t.code, ''), COALESCE(t.name, ''), COALESCE(t.path::text, ''), COALESCE(t.deleted_at IS NOT NULL, false)
FROM gatex_gateway_users us
LEFT JOIN gatex_members m ON m.native_user_id = us.id
LEFT JOIN gatex_users u ON u.id = m.gatex_user_id
LEFT JOIN gatex_teams t ON t.id = m.team_id
WHERE us.email ILIKE $1 ESCAPE '\' OR us.username ILIKE $1 ESCAPE '\'
   OR u.email ILIKE $1 ESCAPE '\' OR u.display_name ILIKE $1 ESCAPE '\'
ORDER BY (us.deleted_at IS NOT NULL OR m.deleted_at IS NOT NULL OR COALESCE(m.status, '') = 'removed' OR u.deleted_at IS NOT NULL),
         COALESCE(u.email, us.email), us.id
LIMIT $2`, "%"+escapeLike(q)+"%", limit)
}
