//go:build integration

package teamsvc_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
)

func TestIdempotentTransferReplayMovesMoneyOnce(t *testing.T) {
	b := newBalEnv(t, 100, 0)
	bg := context.Background()
	in := teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 10, Direction: teamsvc.DirectionGrant, Notes: "n", IdempotencyKey: "req-1"}
	first, err := b.svc.Transfer(bg, b.a, in)
	require.NoError(t, err)
	again, err := b.svc.Transfer(bg, b.a, in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "same ledger row")
	require.Equal(t, 90.0, b.balance(b.adm.NativeUserID))
	require.Equal(t, 10.0, b.balance(b.mem.NativeUserID))
	require.Equal(t, 1, b.ledger())

	// the same key with other parameters is a typed conflict and moves nothing
	for name, bad := range map[string]teamsvc.TransferInput{
		"amount":    {MemberID: b.mem.ID, Amount: 11, Direction: teamsvc.DirectionGrant, Notes: "n", IdempotencyKey: "req-1"},
		"direction": {MemberID: b.mem.ID, Amount: 10, Direction: teamsvc.DirectionReclaim, Notes: "n", IdempotencyKey: "req-1"},
		"notes":     {MemberID: b.mem.ID, Amount: 10, Direction: teamsvc.DirectionGrant, Notes: "other", IdempotencyKey: "req-1"},
	} {
		_, err := b.svc.Transfer(bg, b.a, bad)
		require.ErrorIs(t, err, teamsvc.ErrIdempotencyConflict, name)
		require.ErrorIs(t, err, domain.ErrConflict, name)
	}
	require.Equal(t, 90.0, b.balance(b.adm.NativeUserID))
	require.Equal(t, 1, b.ledger())

	// without a key behaviour is unchanged: every call moves money
	plain := teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 1, Direction: teamsvc.DirectionGrant}
	_, err = b.svc.Transfer(bg, b.a, plain)
	require.NoError(t, err)
	_, err = b.svc.Transfer(bg, b.a, plain)
	require.NoError(t, err)
	require.Equal(t, 88.0, b.balance(b.adm.NativeUserID))

	// keys are scoped to the acting row: another actor may reuse the text
	other := e2(b)
	_, err = b.svc.Transfer(bg, other, teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 5, Direction: teamsvc.DirectionGrant, IdempotencyKey: "req-1"})
	require.NoError(t, err)

	// malformed keys are rejected before anything happens
	for _, k := range []string{"has space", "a/b", string(make([]byte, 101))} {
		in.IdempotencyKey = k
		_, err = b.svc.Transfer(bg, b.a, in)
		require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
	}
}

// e2 builds a second, funded team admin of the same team.
func e2(b *balEnv) teamsvc.Actor {
	_, adm2 := b.member(&b.adm.Team, domain.RoleTeamAdmin)
	b.fund(adm2.NativeUserID, 50)
	return b.actor(adm2)
}

func TestIdempotentTransferReplayRaceMovesMoneyOnce(t *testing.T) {
	b := newBalEnv(t, 100, 0)
	bg := context.Background()
	in := teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 7, Direction: teamsvc.DirectionGrant, IdempotencyKey: "same"}
	const n = 12
	var wg sync.WaitGroup
	ids := make(chan int64, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			row, err := b.svc.Transfer(bg, b.a, in)
			if err != nil {
				errs <- err
				return
			}
			ids <- row.ID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	seen := map[int64]bool{}
	for id := range ids {
		seen[id] = true
	}
	require.Len(t, seen, 1, "every caller gets the winner's row")
	require.Equal(t, 93.0, b.balance(b.adm.NativeUserID))
	require.Equal(t, 7.0, b.balance(b.mem.NativeUserID))
	require.Equal(t, 1, b.ledger())
}

func TestIdempotentMint(t *testing.T) {
	b := newBalEnv(t, 0, 0)
	bg := context.Background()
	in := teamsvc.MintInput{MemberID: b.mem.ID, Amount: 20, Notes: "x", IdempotencyKey: "m1"}
	first, err := b.svc.Mint(bg, b.rootAdm, in)
	require.NoError(t, err)
	again, err := b.svc.Mint(bg, b.rootAdm, in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, 20.0, b.balance(b.mem.NativeUserID))
	in.Amount = 21
	_, err = b.svc.Mint(bg, b.rootAdm, in)
	require.ErrorIs(t, err, teamsvc.ErrIdempotencyConflict)
	require.Equal(t, 20.0, b.balance(b.mem.NativeUserID))
	require.Equal(t, 1, b.ledger())
	// a key needs the actor's own upstream row
	_, err = b.svc.Mint(bg, teamsvc.PlatformActor(b.root.Path, 0), teamsvc.MintInput{MemberID: b.mem.ID, Amount: 1, IdempotencyKey: "k"})
	require.ErrorIs(t, err, teamsvc.ErrInvalidInput)
}

// A failure after the ledger insert leaves neither money nor key behind.
func TestIdempotentFailureRollsBackKey(t *testing.T) {
	b := newBalEnv(t, 100, 0)
	bg := context.Background()
	b.flaky.adjusts.Store(0)
	b.flaky.failAdjustAt = 2
	in := teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 7, Direction: teamsvc.DirectionGrant, IdempotencyKey: "retry-me"}
	_, err := b.svc.Transfer(bg, b.a, in)
	require.ErrorContains(t, err, "injected")
	require.Zero(t, b.ledger())
	b.flaky.failAdjustAt = 0
	_, err = b.svc.Transfer(bg, b.a, in)
	require.NoError(t, err)
	require.Equal(t, 93.0, b.balance(b.adm.NativeUserID))
}

// L1: crediting a member whose balance is negative.
func TestRecipientWithNegativeBalance(t *testing.T) {
	b := newBalEnv(t, 100, 0)
	bg := context.Background()
	_, err := b.db.Exec(`UPDATE gatex_gateway_users SET balance = -5 WHERE id = $1`, b.mem.NativeUserID)
	require.NoError(t, err)
	_, err = b.svc.Transfer(bg, b.a, teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 3, Direction: teamsvc.DirectionGrant})
	require.ErrorIs(t, err, teamsvc.ErrRecipientBalanceNegative)
	require.NotErrorIs(t, err, teamsvc.ErrInsufficientBalance)
	require.Equal(t, 100.0, b.balance(b.adm.NativeUserID))
	require.Equal(t, -5.0, b.balance(b.mem.NativeUserID))
	require.Zero(t, b.ledger())
	// a credit that covers the shortfall works
	_, err = b.svc.Transfer(bg, b.a, teamsvc.TransferInput{MemberID: b.mem.ID, Amount: 10, Direction: teamsvc.DirectionGrant})
	require.NoError(t, err)
	require.Equal(t, 5.0, b.balance(b.mem.NativeUserID))
}

// A replay is authorised by actor + key: it returns the original row even when
// the counterpart is no longer live or no longer in the actor's scope.
func TestIdempotentReplayIgnoresLaterTargetState(t *testing.T) {
	e := newEnv(t)
	bg := context.Background()
	tr := newTree(e)
	adm, mem := tr.adm["aa1"], tr.mem["aa1"]
	a := e.actor(adm)
	in := teamsvc.TransferInput{MemberID: mem.ID, Amount: 5, Direction: teamsvc.DirectionGrant, IdempotencyKey: "r-1"}
	first, err := e.svc.Transfer(bg, a, in)
	require.NoError(t, err)

	_, err = e.svc.RemoveMember(bg, e.rootAdm, mem.ID) // no longer live
	require.NoError(t, err)
	again, err := e.svc.Transfer(bg, a, in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	// a fresh (unkeyed or new-key) transfer to the removed member is still refused
	in2 := in
	in2.IdempotencyKey = "r-2"
	_, err = e.svc.Transfer(bg, a, in2)
	require.ErrorIs(t, err, domain.ErrInvalidState)

	require.NoError(t, e.st.MoveTeam(bg, tr.a1.ID, tr.b.ID)) // now out of the actor's... root path scope
	again, err = e.svc.Transfer(bg, a, in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	// a replay with different parameters is still a conflict, and reveals nothing new
	in.Amount = 6
	_, err = e.svc.Transfer(bg, a, in)
	require.ErrorIs(t, err, teamsvc.ErrIdempotencyConflict)
}

// The counterpart is re-verified inside the transaction, under its row locks.
func TestTransferReverifiesCounterpartInTransaction(t *testing.T) {
	for name, change := range map[string]func(e *env, tr *tree, mem *domain.MemberDetail){
		"moved out of scope": func(e *env, tr *tree, mem *domain.MemberDetail) {
			require.NoError(t, e.st.MoveTeam(context.Background(), tr.a1.ID, tr.b.ID))
		},
		"promoted to admin row": func(e *env, tr *tree, mem *domain.MemberDetail) { e.tamper(mem.NativeUserID) },
		"removed": func(e *env, tr *tree, mem *domain.MemberDetail) {
			_, _ = e.st.RemoveMember(context.Background(), mem.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			tr := newTree(e)
			a := e.actor(tr.adm["aa"])
			_, mem := e.member(tr.a1, domain.RoleTeamMember)
			e.fund(mem.NativeUserID, 10)
			before := e.balance(tr.adm["aa"].NativeUserID)
			// the first upstream read belongs to the outer scope check; the change lands right after it
			e.flaky.gets.Store(0)
			e.flaky.afterGet = func(n int) {
				if n == 1 {
					change(e, tr, mem)
				}
			}
			_, err := e.svc.Transfer(context.Background(), a, teamsvc.TransferInput{MemberID: mem.ID, Amount: 3, Direction: teamsvc.DirectionGrant})
			e.flaky.afterGet = nil
			require.Error(t, err)
			require.Equal(t, before, e.balance(tr.adm["aa"].NativeUserID), "no money moved")
			require.Equal(t, 10.0, e.balance(mem.NativeUserID))
			require.Zero(t, e.count(`SELECT COUNT(*) FROM gatex_balance_transfers`))
		})
	}
}

// A failed Mint must not call UpdateUserBalance (no redeem_codes row, no cache
// churn), and a replay must not call it again.
func TestMintLedgerDecisionPrecedesUpstreamCall(t *testing.T) {
	b := newBalEnv(t, 0, 0)
	bg := context.Background()
	redeems := func() int { return b.count(`SELECT COUNT(*) FROM redeem_codes WHERE used_by = $1`, b.mem.NativeUserID) }

	_, err := b.db.Exec(`CREATE OR REPLACE FUNCTION gx_block_ledger() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'ledger down'; END $$ LANGUAGE plpgsql;
CREATE TRIGGER gx_block BEFORE INSERT ON gatex_balance_transfers FOR EACH ROW EXECUTE FUNCTION gx_block_ledger()`)
	require.NoError(t, err)
	_, err = b.svc.Mint(bg, b.rootAdm, teamsvc.MintInput{MemberID: b.mem.ID, Amount: 4, IdempotencyKey: "m"})
	require.Error(t, err)
	require.Zero(t, redeems(), "the ledger failed first, so upstream was never called")
	require.Zero(t, b.balance(b.mem.NativeUserID))
	invalidations := b.cache.userInvalidations(b.mem.NativeUserID)

	_, err = b.db.Exec(`DROP TRIGGER gx_block ON gatex_balance_transfers`)
	require.NoError(t, err)
	_, err = b.svc.Mint(bg, b.rootAdm, teamsvc.MintInput{MemberID: b.mem.ID, Amount: 4, IdempotencyKey: "m"})
	require.NoError(t, err)
	require.Equal(t, 1, redeems())
	_, err = b.svc.Mint(bg, b.rootAdm, teamsvc.MintInput{MemberID: b.mem.ID, Amount: 4, IdempotencyKey: "m"})
	require.NoError(t, err)
	require.Equal(t, 1, redeems(), "a replay does not call UpdateUserBalance again")
	require.Equal(t, 4.0, b.balance(b.mem.NativeUserID))
	require.Greater(t, b.cache.userInvalidations(b.mem.NativeUserID), invalidations)
}
