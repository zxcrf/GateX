//go:build integration

package teamsvc_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

func (k *keyEnv) setFunds(m *domain.MemberDetail, balance, frozen float64) {
	k.t.Helper()
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = $2, frozen_balance = $3 WHERE id = $1`, m.NativeUserID, balance, frozen)
	require.NoError(k.t, err)
}

// row is a team's line of the overview without the team itself.
type balRow struct {
	Members, Negative, Removed int
	Balance, Frozen            float64
}

func balRows(ov *teamsvc.BalanceOverview) map[string]balRow {
	out := map[string]balRow{}
	for _, b := range ov.Teams {
		out[b.Team.Code] = balRow{Members: b.MemberCount, Negative: b.NegativeCount, Removed: b.RemovedWithBalance, Balance: b.BalanceTotal, Frozen: b.FrozenTotal}
	}
	return out
}

func TestTeamBalancesOverview(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	// aa: adm 10, al 2.5 (frozen 1), same -4, bad (an upstream-admin row) 100, gone (removed) 7
	// aa1: dv 0.25      bb: admB 0, ca 3, same 1
	k.setFunds(k.adm, 10, 0)
	k.setFunds(k.al, 2.5, 1)
	k.setFunds(k.sameA, -4, 0)
	k.setFunds(k.bad, 100, 0)
	k.tamper(k.bad.NativeUserID)
	k.setFunds(k.dv, 0.25, 0)
	k.setFunds(k.ca, 3, 0)
	k.setFunds(k.sameB, 1, 0)
	_, err := k.svc.RemoveMember(bg, k.rootAdm, k.gone.ID)
	require.NoError(t, err)
	k.setFunds(k.gone, 7, 0) // a leftover that reached the removed row afterwards
	empty := k.team(k.a, "aa2")

	// The team itself.
	ov, err := k.svc.TeamBalances(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 1, ov.TeamCount)
	require.Equal(t, map[string]balRow{"aa": {Members: 3, Negative: 1, Removed: 1, Balance: 8.5, Frozen: 1}}, balRows(ov),
		"the upstream-admin row is left out for a team admin; the removed member is in no total")
	require.Equal(t, store.BalanceTotals{Balance: 8.5, Frozen: 1, Members: 3, Negative: 1, RemovedWithBalance: 1}, ov.Totals)
	require.Equal(t, []any{k.a.ID, "aa", k.a.Name, k.a.Path, k.a.Depth, domain.StatusActive},
		[]any{ov.Teams[0].Team.ID, ov.Teams[0].Team.Code, ov.Teams[0].Team.Name, ov.Teams[0].Team.Path, ov.Teams[0].Team.Depth, ov.Teams[0].Team.Status})

	// The subtree: one row per team, parents first, a team without members included.
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, true, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 3, ov.TeamCount)
	require.Equal(t, "aa", ov.Teams[0].Team.Code)
	require.Equal(t, map[string]balRow{
		"aa":  {Members: 3, Negative: 1, Removed: 1, Balance: 8.5, Frozen: 1},
		"aa1": {Members: 1, Balance: 0.25},
		"aa2": {},
	}, balRows(ov))
	require.Equal(t, store.BalanceTotals{Balance: 8.75, Frozen: 1, Members: 4, Negative: 1, RemovedWithBalance: 1}, ov.Totals)
	require.Equal(t, empty.ID, ov.Teams[2].Team.ID)

	// The totals are exactly the sum of the member balances the same actor can list.
	for _, a := range []teamsvc.Actor{admA, k.rootAdm} {
		for _, team := range []*domain.Team{k.a, k.root} {
			if !a.IsPlatform() && team == k.root {
				continue
			}
			ov, err := k.svc.TeamBalances(bg, a, team.ID, true, store.Page{Limit: 100})
			require.NoError(t, err)
			ms, total, err := k.svc.ListMembers(bg, a, team.ID, teamsvc.MemberQuery{Subtree: true, Status: store.NonRemoved, Page: store.Page{Limit: 100}})
			require.NoError(t, err)
			sum, perTeam := 0.0, 0.0
			for _, m := range ms {
				sum += m.Balance
			}
			members := 0
			for _, b := range ov.Teams {
				perTeam += b.BalanceTotal
				members += b.MemberCount
			}
			require.InDelta(t, sum, ov.Totals.Balance, 1e-9)
			require.InDelta(t, sum, perTeam, 1e-9, "and of the per-team rows")
			require.Equal(t, []int{total, total}, []int{ov.Totals.Members, members})
		}
	}

	// The platform admin sees the upstream-admin row as well, anywhere.
	ov, err = k.svc.TeamBalances(bg, k.rootAdm, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, map[string]balRow{"aa": {Members: 4, Negative: 1, Removed: 1, Balance: 108.5, Frozen: 1}}, balRows(ov))
	ov, err = k.svc.TeamBalances(bg, k.rootAdm, k.root.ID, true, store.Page{Limit: 100})
	require.NoError(t, err)
	require.Equal(t, 5, ov.TeamCount)
	require.Equal(t, balRow{Members: 3, Balance: 4}, balRows(ov)["bb"])
	require.Equal(t, 1, balRows(ov)["root"].Members, "the platform admin's own row")

	// Pages are over teams; the totals stay those of the scope.
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, true, store.Page{Limit: 1, Offset: 1})
	require.NoError(t, err)
	require.Equal(t, 3, ov.TeamCount)
	require.Len(t, ov.Teams, 1)
	require.Equal(t, "aa1", ov.Teams[0].Team.Code)
	require.Equal(t, store.BalanceTotals{Balance: 8.75, Frozen: 1, Members: 4, Negative: 1, RemovedWithBalance: 1}, ov.Totals)
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, true, store.Page{Limit: 10, Offset: 50})
	require.NoError(t, err)
	require.Equal(t, []any{0, 3}, []any{len(ov.Teams), ov.TeamCount})

	// Removed members: frozen leftovers count too; a settled one no longer does.
	k.setFunds(k.gone, 0, 2)
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 1, ov.Totals.RemovedWithBalance)
	k.setFunds(k.gone, 0, 0)
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, store.BalanceTotals{Balance: 8.5, Frozen: 1, Members: 3, Negative: 1}, ov.Totals)
	// A disabled member is still a member holding its balance.
	require.NoError(t, k.svc.SetMemberStatus(bg, k.rootAdm, k.al.ID, domain.StatusDisabled))
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, false, store.Page{})
	require.NoError(t, err)
	require.Equal(t, store.BalanceTotals{Balance: 8.5, Frozen: 1, Members: 3, Negative: 1}, ov.Totals)

	// Isolation.
	for name, c := range map[string]struct {
		a    teamsvc.Actor
		team int64
		is   error
	}{
		"sibling team":       {admA, k.b.ID, domain.ErrNotFound},
		"the other way":      {admB, k.a.ID, domain.ErrNotFound},
		"a child of another": {admB, k.a1.ID, domain.ErrNotFound},
		"the parent":         {admA, k.root.ID, domain.ErrNotFound},
		"missing":            {admA, 999999, domain.ErrNotFound},
		"a plain member":     {k.actor(k.sameA), k.a.ID, teamsvc.ErrNotTeamAdmin},
		"member, other team": {k.actor(k.sameA), k.b.ID, teamsvc.ErrNotTeamAdmin},
	} {
		for _, sub := range []bool{false, true} {
			_, err := k.svc.TeamBalances(bg, c.a, c.team, sub, store.Page{})
			require.ErrorIs(t, err, c.is, name)
		}
	}
	// A deleted team is gone from the overview and cannot be asked for.
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, empty.ID)
	require.NoError(t, err)
	_, err = k.svc.TeamBalances(bg, admA, empty.ID, false, store.Page{})
	require.ErrorIs(t, err, domain.ErrNotFound)
	ov, err = k.svc.TeamBalances(bg, admA, k.a.ID, true, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 2, ov.TeamCount)
}

// The platform admin's ledger: everything, unmasked, filterable.
func TestListAllTransfers(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	k.fund(k.adm.NativeUserID, 100)
	k.fund(k.admB.NativeUserID, 100)
	move := func(a teamsvc.Actor, m *domain.MemberDetail, amount float64, dir, note string) {
		t.Helper()
		_, err := k.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: m.ID, Amount: amount, Direction: dir, Notes: note})
		require.NoError(t, err)
	}
	_, err := k.svc.Mint(bg, k.rootAdm, teamsvc.MintInput{MemberID: k.adm.ID, Amount: 50, Notes: "budget aa"})
	require.NoError(t, err)
	move(admA, k.al, 10, teamsvc.DirectionGrant, "al grant")
	move(admA, k.dv, 5, teamsvc.DirectionGrant, "dv grant")
	move(admB, k.ca, 7, teamsvc.DirectionGrant, "ca grant")
	move(admA, k.al, 4, teamsvc.DirectionReclaim, "al back")
	_, err = k.svc.RemoveMember(bg, admA, k.dv.ID) // an automatic reclaim of 5
	require.NoError(t, err)
	list := func(q teamsvc.LedgerQuery, p store.Page) ([]teamsvc.TransferView, int) {
		t.Helper()
		vs, n, err := k.svc.ListAllTransfers(bg, k.rootAdm, q, p)
		require.NoError(t, err)
		return vs, n
	}
	notes := func(vs []teamsvc.TransferView) []string {
		out := []string{}
		for _, v := range vs {
			out = append(out, v.Notes)
		}
		return out
	}
	all, n := list(teamsvc.LedgerQuery{}, store.Page{})
	require.Equal(t, 6, n)
	require.Equal(t, []string{teamsvc.RemovalReclaimNote, "al back", "ca grant", "dv grant", "al grant", "budget aa"}, notes(all), "newest first, every team")
	for _, v := range all {
		require.Equal(t, []bool{false, false, false}, []bool{v.ActorExternal, v.FromExternal, v.ToExternal}, "nothing is masked for the platform admin")
	}
	require.Equal(t, []any{domain.TransferKindTransfer, 7.0, k.admB.NativeUserID, k.ca.NativeUserID}, []any{all[2].Kind, all[2].Amount, *all[2].From, *all[2].To})
	require.Equal(t, k.admB.ID, *all[2].ActorMemberID)
	// The team admin's own view of the same ledger is its scope only (a control).
	own, ownN, err := k.svc.ListTransfers(bg, admA, k.a.ID, store.TransferFilter{}, store.Page{})
	require.NoError(t, err)
	require.Equal(t, 5, ownN)
	require.NotContains(t, notes(own), "ca grant")

	// Filters.
	vs, n := list(teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{Kind: domain.TransferKindReclaim}}, store.Page{})
	require.Equal(t, []any{2, []string{teamsvc.RemovalReclaimNote, "al back"}}, []any{n, notes(vs)})
	vs, n = list(teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{Kind: domain.TransferKindMint}}, store.Page{})
	require.Equal(t, []any{1, []string{"budget aa"}}, []any{n, notes(vs)})
	vs, n = list(teamsvc.LedgerQuery{TeamID: k.b.ID}, store.Page{})
	require.Equal(t, []any{1, []string{"ca grant"}}, []any{n, notes(vs)})
	vs, n = list(teamsvc.LedgerQuery{TeamID: k.a1.ID}, store.Page{})
	require.Equal(t, []any{2, []string{teamsvc.RemovalReclaimNote, "dv grant"}}, []any{n, notes(vs)}, "a removed member's rows stay with its team")
	_, n = list(teamsvc.LedgerQuery{TeamID: k.a.ID}, store.Page{})
	require.Equal(t, 5, n, "a team and what is below it")
	vs, n = list(teamsvc.LedgerQuery{TeamID: k.a.ID, TransferFilter: store.TransferFilter{Kind: domain.TransferKindTransfer}}, store.Page{})
	require.Equal(t, []any{2, []string{"dv grant", "al grant"}}, []any{n, notes(vs)})
	vs, n = list(teamsvc.LedgerQuery{}, store.Page{Limit: 2, Offset: 2})
	require.Equal(t, []any{6, []string{"ca grant", "dv grant"}}, []any{n, notes(vs)})
	// Time bounds: from inclusive, to exclusive.
	_, err = k.db.Exec(`UPDATE gatex_balance_transfers SET created_at = '2026-01-10T12:00:00Z' WHERE notes = 'al grant'`)
	require.NoError(t, err)
	at := func(s string) *time.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return &v
	}
	vs, n = list(teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{From: at("2026-01-10T12:00:00Z"), To: at("2026-01-10T12:00:01Z")}}, store.Page{})
	require.Equal(t, []any{1, []string{"al grant"}}, []any{n, notes(vs)})
	_, n = list(teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{To: at("2026-01-10T12:00:00Z")}}, store.Page{})
	require.Zero(t, n)
	_, n = list(teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{From: at("2026-01-10T12:00:01Z")}}, store.Page{})
	require.Equal(t, 5, n)

	// A deleted team's ledger can still be read by its id; a row that touches no
	// member row at all is in the global listing.
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, k.a1.ID)
	require.NoError(t, err)
	_, n = list(teamsvc.LedgerQuery{TeamID: k.a1.ID}, store.Page{})
	require.Equal(t, 2, n)
	var stranger int64
	require.NoError(t, k.db.QueryRow(`INSERT INTO gatex_gateway_users (email, password_hash, role) VALUES ('stranger@upstream.test', 'x', 'user') RETURNING id`).Scan(&stranger))
	_, err = k.db.Exec(`INSERT INTO gatex_balance_transfers (actor_native_user_id, to_native_user_id, amount, kind, notes) VALUES ($1, $2, 1, 'mint', 'outside')`, k.adminNID, stranger)
	require.NoError(t, err)
	vs, n = list(teamsvc.LedgerQuery{}, store.Page{Limit: 1})
	require.Equal(t, []any{7, []string{"outside"}}, []any{n, notes(vs)})

	// Refusals.
	_, _, err = k.svc.ListAllTransfers(bg, k.rootAdm, teamsvc.LedgerQuery{TransferFilter: store.TransferFilter{Kind: "gift"}}, store.Page{})
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	_, _, err = k.svc.ListAllTransfers(bg, k.rootAdm, teamsvc.LedgerQuery{TeamID: 999999}, store.Page{})
	require.ErrorIs(t, err, domain.ErrNotFound)
	for _, q := range []teamsvc.LedgerQuery{{}, {TeamID: k.a.ID}, {TeamID: k.b.ID}} {
		_, _, err = k.svc.ListAllTransfers(bg, admA, q, store.Page{})
		require.ErrorIs(t, err, teamsvc.ErrPlatformOnly, "not even about its own team")
		_, _, err = k.svc.ListAllTransfers(bg, k.actor(k.sameA), q, store.Page{})
		require.ErrorIs(t, err, teamsvc.ErrForbidden)
	}
}
