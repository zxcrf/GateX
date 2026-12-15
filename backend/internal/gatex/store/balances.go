package store

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// TeamBalance is what the member rows of ONE team hold on their upstream rows
// (the team itself, not its subtree).
type TeamBalance struct {
	Team domain.Team
	// MemberCount, BalanceTotal, FrozenTotal and NegativeCount are over the
	// members that are not removed.
	MemberCount   int
	BalanceTotal  float64
	FrozenTotal   float64
	NegativeCount int
	// RemovedWithBalance counts removed members whose upstream row still holds a
	// non-zero balance or frozen balance: leftovers to reclaim or settle. They
	// are in none of the totals.
	RemovedWithBalance int
}

// BalanceTotals sums a scope.
type BalanceTotals struct {
	Balance            float64
	Frozen             float64
	Members            int
	Negative           int
	RemovedWithBalance int
}

// The member rows of a live team with their upstream funds. A member row
// without a live upstream row counts as a member holding nothing. "live" is a
// member that is not removed (and not claimed for purge); "left" is a removed
// one whose upstream row still holds something.
func teamBalanceFrom(o ListOpts) string {
	return `
FROM gatex_teams t
LEFT JOIN LATERAL (
  SELECT m.status <> 'removed' AND m.deleted_at IS NULL AS live,
         COALESCE(u.balance, 0)::double precision AS balance,
         COALESCE(u.frozen_balance, 0)::double precision AS frozen
  FROM gatex_members m
  LEFT JOIN gatex_gateway_users u ON u.id = m.native_user_id AND u.deleted_at IS NULL
  WHERE m.team_id = t.id` + o.cond() + `
) x ON TRUE
WHERE t.deleted_at IS NULL AND `
}

const teamBalanceAggs = `
  COUNT(*) FILTER (WHERE x.live),
  COALESCE(SUM(x.balance) FILTER (WHERE x.live), 0),
  COALESCE(SUM(x.frozen) FILTER (WHERE x.live), 0),
  COUNT(*) FILTER (WHERE x.live AND x.balance < 0),
  COUNT(*) FILTER (WHERE NOT x.live AND (x.balance <> 0 OR x.frozen <> 0))`

// ListTeamBalances returns, for the live teams matching the scope, what their
// members hold, ordered by team path (a parent before its children), one page
// at a time, with the number of teams and the totals of the WHOLE scope (not of
// the page). With subtree the scope is every team under scopePath, otherwise
// the one team whose path is scopePath. Two grouped queries, whatever the size
// of the scope.
func (s *Store) ListTeamBalances(ctx context.Context, scopePath string, subtree bool, p Page, o ListOpts) ([]TeamBalance, int, BalanceTotals, error) {
	cond := `t.path = $1`
	if subtree {
		cond = `t.path LIKE $1 || '%'`
	}
	type sum struct {
		teams int
		t     BalanceTotals
	}
	tot, err := queryOne(ctx, s.ex(ctx), func(r scanner) (sum, error) {
		var x sum
		return x, r.Scan(&x.teams, &x.t.Members, &x.t.Balance, &x.t.Frozen, &x.t.Negative, &x.t.RemovedWithBalance)
	}, `SELECT COUNT(DISTINCT t.id),`+teamBalanceAggs+teamBalanceFrom(o)+cond, scopePath)
	if err != nil {
		return nil, 0, BalanceTotals{}, err
	}
	limit, offset := p.norm()
	rows, err := queryAll(ctx, s.ex(ctx), func(r scanner) (TeamBalance, error) {
		var b TeamBalance
		t := &b.Team
		return b, r.Scan(&t.ID, &t.Code, &t.Name, &t.ParentID, &t.Kind, &t.Status, &t.Path, &t.Depth, &t.CreatedAt, &t.UpdatedAt,
			&b.MemberCount, &b.BalanceTotal, &b.FrozenTotal, &b.NegativeCount, &b.RemovedWithBalance)
	}, `SELECT t.id, t.code, t.name, t.parent_id, t.kind, t.status, t.path, t.depth, t.created_at, t.updated_at,`+
		teamBalanceAggs+teamBalanceFrom(o)+cond+`
GROUP BY t.id, t.code, t.name, t.parent_id, t.kind, t.status, t.path, t.depth, t.created_at, t.updated_at ORDER BY t.path LIMIT $2 OFFSET $3`, scopePath, limit, offset)
	if err != nil {
		return nil, 0, BalanceTotals{}, err
	}
	return rows, tot.teams, tot.t, nil
}
