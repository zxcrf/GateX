package store

import (
	"context"

	"github.com/lib/pq"
)

// Counterpart is what the ledger needs to know about the person behind an
// upstream user id in order to name them to a team member: the CURRENT state of
// the member row, its person and team, and the upstream row's role and email.
// Nothing is filtered by liveness; the caller decides.
type Counterpart struct {
	NativeUserID int64
	MemberRole   string
	MemberStatus string
	MemberLive   bool // deleted_at IS NULL

	PersonDisplayName string
	PersonEmail       string
	PersonStatus      string
	PersonLive        bool

	TeamPath   string
	TeamKind   string
	TeamStatus string
	TeamLive   bool

	// NativeRole and NativeEmail are the upstream users row's.
	NativeRole  string
	NativeEmail string
	// NativeLive: the upstream row is active and not deleted.
	NativeLive bool
	// ChainActive: every team from the root down to the member's team is active
	// and not deleted (as effectiveCond requires).
	ChainActive bool
}

// ResolveCounterparts returns the member rows behind the given upstream ids
// (ids that are not member rows are absent).
func (s *Store) ResolveCounterparts(ctx context.Context, nativeUserIDs []int64) ([]Counterpart, error) {
	if len(nativeUserIDs) == 0 {
		return nil, nil
	}
	return queryAll(ctx, s.ex(ctx), func(r scanner) (Counterpart, error) {
		var x Counterpart
		return x, r.Scan(&x.NativeUserID, &x.MemberRole, &x.MemberStatus, &x.MemberLive,
			&x.PersonDisplayName, &x.PersonEmail, &x.PersonStatus, &x.PersonLive,
			&x.TeamPath, &x.TeamKind, &x.TeamStatus, &x.TeamLive,
			&x.NativeRole, &x.NativeEmail, &x.NativeLive, &x.ChainActive)
	}, `
SELECT m.native_user_id, m.role, m.status, m.deleted_at IS NULL,
       gu.display_name, gu.email, gu.status, gu.deleted_at IS NULL,
       t.path, t.kind, t.status, t.deleted_at IS NULL,
       nu.role, nu.email, (nu.status = 'active' AND nu.deleted_at IS NULL),
       NOT EXISTS (SELECT 1 FROM gatex_teams a
         WHERE a.id = ANY(string_to_array(trim(both '/' from t.path), '/')::bigint[])
           AND (a.status <> 'active' OR a.deleted_at IS NOT NULL))
FROM gatex_members m
JOIN gatex_users gu ON gu.id = m.gatex_user_id
JOIN gatex_teams t ON t.id = m.team_id
JOIN gatex_gateway_users nu ON nu.id = m.native_user_id
WHERE m.native_user_id = ANY($1::bigint[])
ORDER BY m.native_user_id`, pq.Array(nativeUserIDs))
}
