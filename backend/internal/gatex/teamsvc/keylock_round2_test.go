//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func (k *keyEnv) guards() {
	teamsvc.InstallKeyStatusGuard(k.st)
	k.t.Cleanup(func() {
		service.SetGatexAPIKeyStatusGuard(nil)
		service.SetGatexAPIKeyDeleteGuard(nil)
	})
}

func lockedReason(t *testing.T, err error) {
	t.Helper()
	var ae *infraerrors.ApplicationError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, []any{int32(403), teamsvc.KeyAdminLockedReason}, []any{ae.Code, ae.Reason})
}

// A lock is never lifted by the key's owner, through any path: not as the owner
// through upstream, and not as an admin through GateX either.
func TestKeyLockIsNeverLiftedByItsOwner(t *testing.T) {
	k := newKeyEnv(t)
	k.guards()
	bg := context.Background()
	admA := k.actor(k.adm)
	_, second := k.member(k.a, domain.RoleTeamAdmin) // another admin of the same team
	other := k.actor(second)
	up := k.upstreamKeys()
	id := k.key(k.adm, "the admin's own key", "active", nil)

	// The platform admin switches the team admin's key off.
	v, err := k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.True(t, v.AdminLocked)

	// The owner is a team admin and the key is in its own scope: still refused.
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.ErrorIs(t, err, teamsvc.ErrKeyAdminLocked)
	_, err = up.Update(bg, id, k.adm.NativeUserID, service.UpdateAPIKeyRequest{Status: str("active")})
	lockedReason(t, err)
	require.Equal(t, []any{"inactive", 1}, []any{k.keyStatus(id), k.locks(id)})
	// Re-stating "inactive" on its own locked key changes nothing and keeps the lock.
	v, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, []any{"inactive", true}, []any{v.Status, v.AdminLocked})
	require.Equal(t, 1, k.locks(id))

	// Any OTHER admin with the key in scope may lift it (no ranking between admins).
	v, err = k.svc.SetKeyStatus(bg, other, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.Equal(t, []any{"active", false}, []any{v.Status, v.AdminLocked})
	require.Zero(t, k.locks(id))
	// Unlocked, the owner's choices are its own again, on both paths.
	v, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.False(t, v.AdminLocked)
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	// A peer locks it; the platform admin lifts it.
	_, err = k.svc.SetKeyStatus(bg, other, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.ErrorIs(t, err, teamsvc.ErrKeyAdminLocked)
	_, err = k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.Equal(t, []any{"active", 0}, []any{k.keyStatus(id), k.locks(id)})
}

// Deleting a locked key and creating a new one with the same secret would be a
// way around the lock: the owner cannot delete a locked key, and while it exists
// its value cannot be used for a new key.
func TestLockedKeyCannotBeDeletedAndRecreated(t *testing.T) {
	k := newKeyEnv(t)
	k.guards()
	bg := context.Background()
	admA := k.actor(k.adm)
	up := k.upstreamKeys()
	owner := k.al.NativeUserID
	id := k.key(k.al, "laptop", "active", nil)
	secret := k.raw[id]
	_, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)

	// The exact sequence: delete, then create with the original value.
	lockedReason(t, up.Delete(bg, id, owner))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE id = $1 AND deleted_at IS NULL AND key = $2 AND status = 'inactive'`, id, secret))
	taken, err := k.apiKeys.ExistsByKey(bg, secret)
	require.NoError(t, err)
	require.True(t, taken, "upstream's Create refuses a custom key that exists (APIKeyService.Create: ExistsByKey -> API_KEY_EXISTS)")
	_, err = k.db.Exec(`INSERT INTO api_keys (user_id, key, name, status) VALUES ($1, $2, 'again', 'active')`, owner, secret)
	require.Error(t, err, "and the unique index behind it refuses the value as well")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE key = $1`, secret))

	// Somebody else's delete attempt is upstream's own refusal, not ours.
	require.ErrorIs(t, up.Delete(bg, id, k.sameA.NativeUserID), service.ErrInsufficientPerms)
	// An unlocked key is deleted as always, and a key the admin unlocked too.
	free := k.key(k.al, "free", "inactive", nil)
	require.NoError(t, up.Delete(bg, free, owner))
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.NoError(t, up.Delete(bg, id, owner))
	// The delete guard fails closed as well.
	guard := teamsvc.NewKeyDeleteGuard(k.st)
	dead, cancel := context.WithCancel(bg)
	cancel()
	var ae *infraerrors.ApplicationError
	require.ErrorAs(t, guard(dead, id), &ae)
	require.Equal(t, int32(503), ae.Code)
}

// The database keeps "a locked key is never active" by itself: whatever writes
// 'active' to a locked key stores 'inactive'.
func TestLockedKeyIsKeptOffByTheDatabase(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	up := k.upstreamKeys() // NO guard installed: only the trigger is at work
	owner := k.al.NativeUserID
	id := k.key(k.al, "laptop", "active", nil)
	free := k.key(k.al, "free", "inactive", nil)
	_, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)

	// A direct write, upstream's key update without the guard, and upstream's own
	// auto-revival (quota reset on an exhausted key) all end "inactive".
	_, err = k.db.Exec(`UPDATE api_keys SET status = 'active' WHERE id = $1`, id)
	require.NoError(t, err)
	require.Equal(t, "inactive", k.keyStatus(id))
	_, err = up.Update(bg, id, owner, service.UpdateAPIKeyRequest{Status: str("active")})
	require.NoError(t, err, "coerced, not refused: a raise would break upstream transactions")
	require.Equal(t, "inactive", k.keyStatus(id))
	_, err = k.db.Exec(`UPDATE api_keys SET status = 'quota_exhausted' WHERE id = $1`, id)
	require.NoError(t, err)
	reset := true
	_, err = up.Update(bg, id, owner, service.UpdateAPIKeyRequest{ResetQuota: &reset})
	require.NoError(t, err)
	require.Equal(t, "inactive", k.keyStatus(id), "upstream revived it to active; the lock keeps it off")
	// Other statuses and other columns are written as they are.
	_, err = k.db.Exec(`UPDATE api_keys SET status = 'expired', name = 'renamed' WHERE id = $1`, id)
	require.NoError(t, err)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE id = $1 AND status = 'expired' AND name = 'renamed'`, id))
	_, err = k.db.Exec(`UPDATE api_keys SET quota_used = quota_used + 1, last_used_at = NOW() WHERE id = $1`, id)
	require.NoError(t, err)
	// An unlocked key is not touched by any of this.
	_, err = up.Update(bg, free, owner, service.UpdateAPIKeyRequest{Status: str("active")})
	require.NoError(t, err)
	require.Equal(t, "active", k.keyStatus(free))

	// The administrator's "on" removes the lock and writes the status in one
	// transaction, lock first, so it is not coerced.
	_, err = k.db.Exec(`UPDATE api_keys SET status = 'inactive' WHERE id = $1`, id)
	require.NoError(t, err)
	v, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	require.Equal(t, []any{"active", false}, []any{v.Status, v.AdminLocked})
	require.Equal(t, []any{"active", 0}, []any{k.keyStatus(id), k.locks(id)})
	// The store reports whether THIS call created the lock.
	locked, changed, err := k.st.LockKeyOff(bg, id, nil, k.adminNID)
	require.NoError(t, err)
	require.Equal(t, []bool{true, true}, []bool{locked, changed})
	locked, changed, err = k.st.LockKeyOff(bg, id, nil, k.adminNID)
	require.NoError(t, err)
	require.Equal(t, []bool{false, false}, []bool{locked, changed})
}

// parallel runs every fn at once and returns their errors in order.
func parallel(fns ...func() error) []error {
	errs := make([]error, len(fns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = fn()
		}()
	}
	close(start)
	wg.Wait()
	return errs
}

// The owner switching a key on while an admin switches it off: whichever order
// the two land in, the key is never "locked and active". The guard is not
// installed here, so the owner's write always goes through: what holds is the
// transaction of the lock plus the trigger.
func TestOwnerEnableRacingAdminDisable(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	up := k.upstreamKeys()
	owner := k.al.NativeUserID
	for i := 0; i < 25; i++ {
		id := k.key(k.al, "raced", "inactive", nil) // off by the owner's own choice, unlocked
		errs := parallel(
			func() error { _, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive); return err },
			func() error {
				_, err := up.Update(bg, id, owner, service.UpdateAPIKeyRequest{Status: str("active")})
				return err
			},
			func() error {
				_, err := k.db.Exec(`UPDATE api_keys SET status = 'active' WHERE id = $1`, id)
				return err
			},
		)
		for _, err := range errs {
			require.NoError(t, err, "iteration %d", i)
		}
		require.Equal(t, 1, k.locks(id), "iteration %d: the admin's lock is there", i)
		require.Equal(t, "inactive", k.keyStatus(id), "iteration %d: a locked key is never active", i)
	}
	require.Zero(t, k.count(`SELECT COUNT(*) FROM api_keys a JOIN gatex_key_locks l ON l.api_key_id = a.id WHERE a.status = 'active'`))
}

// Two admins locking and unlocking the same key at once: every call succeeds and
// the end state is one of the two consistent ones.
func TestAdminsLockingAndUnlockingConcurrently(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	_, second := k.member(k.a, domain.RoleTeamAdmin)
	other := k.actor(second)
	id := k.key(k.al, "contended", "active", nil)
	set := func(a teamsvc.Actor, status string) func() error {
		return func() error { _, err := k.svc.SetKeyStatus(bg, a, id, status); return err }
	}
	for i := 0; i < 25; i++ {
		errs := parallel(
			set(admA, teamsvc.KeyStatusInactive), set(other, teamsvc.KeyStatusInactive),
			set(k.rootAdm, teamsvc.KeyStatusActive), set(other, teamsvc.KeyStatusActive),
			set(admA, teamsvc.KeyStatusInactive),
		)
		for _, err := range errs {
			require.NoError(t, err, "iteration %d", i)
		}
		status, locks := k.keyStatus(id), k.locks(id)
		require.Contains(t, [][2]any{{"inactive", 1}, {"active", 0}}, [2]any{status, locks}, "iteration %d", i)
	}
	// Two admins locking at once leave exactly one lock.
	_, err := k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusActive)
	require.NoError(t, err)
	for _, err := range parallel(set(admA, teamsvc.KeyStatusInactive), set(other, teamsvc.KeyStatusInactive), set(k.rootAdm, teamsvc.KeyStatusInactive)) {
		require.NoError(t, err)
	}
	require.Equal(t, []any{"inactive", 1}, []any{k.keyStatus(id), k.locks(id)})
}

// A removal racing a deduction (what billing does) and a grant: the removal
// locks both rows before it reads, so whatever committed first is part of the
// amount and whatever comes later finds the member removed or the row empty. No
// money appears or disappears, the member's row ends at exactly zero, and the
// ledger says exactly what was moved.
func TestRemovalRacingDeductionAndGrant(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	k.fund(k.adm.NativeUserID, 1000)
	for i := 0; i < 20; i++ {
		_, m := k.member(k.a, domain.RoleTeamMember)
		k.fund(m.NativeUserID, 100)
		before, admBefore, rows := k.totalBalance(), k.balance(k.adm.NativeUserID), len(k.ledger())
		var deducted int64
		var res *teamsvc.RemoveResult
		errs := parallel(
			func() (err error) { res, err = k.svc.RemoveMember(bg, admA, m.ID); return },
			func() error { // billing: an atomic conditional decrement, as upstream does it
				r, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = balance - 7 WHERE id = $1 AND balance >= 7`, m.NativeUserID)
				if err == nil {
					deducted, _ = r.RowsAffected()
				}
				return err
			},
			func() error {
				_, err := k.svc.Transfer(bg, admA, teamsvc.TransferInput{MemberID: m.ID, Amount: 5, Direction: teamsvc.DirectionGrant})
				return err
			},
		)
		require.NoError(t, errs[0], "iteration %d", i)
		require.NoError(t, errs[1], "iteration %d", i)
		granted := 0.0
		if errs[2] == nil {
			granted = 5
		} else {
			require.ErrorIs(t, errs[2], domain.ErrInvalidState, "iteration %d: the only way the grant may fail is the member being removed", i)
		}
		want := 100 - 7*float64(deducted) + granted
		require.InDelta(t, want, res.Reclaimed, 1e-9, "iteration %d: deducted=%d granted=%v", i, deducted, granted)
		require.Zero(t, k.balance(m.NativeUserID), "iteration %d: nothing is left on, or owed by, the removed row", i)
		require.InDelta(t, admBefore-granted+res.Reclaimed, k.balance(k.adm.NativeUserID), 1e-9, "iteration %d", i)
		require.InDelta(t, before-7*float64(deducted), k.totalBalance(), 1e-9, "iteration %d: only the deduction left the system", i)
		added := k.ledger()[rows:]
		var reclaimed float64
		for _, r := range added {
			if r.Notes == teamsvc.RemovalReclaimNote {
				reclaimed += r.Amount
			}
		}
		require.InDelta(t, res.Reclaimed, reclaimed, 1e-9, "iteration %d: the ledger amount is the amount moved", i)
	}
}

// Two removals of the same member at once: one removes and reclaims, the other
// is told the member is already removed. One ledger row, money conserved.
func TestConcurrentRemovalsReclaimOnce(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	for i := 0; i < 15; i++ {
		_, m := k.member(k.a, domain.RoleTeamMember)
		k.fund(m.NativeUserID, 40)
		before, rows := k.totalBalance(), len(k.ledger())
		remove := func(a teamsvc.Actor) func() error {
			return func() error { _, err := k.svc.RemoveMember(bg, a, m.ID); return err }
		}
		errs := parallel(remove(admA), remove(k.rootAdm), remove(admA))
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else {
				require.ErrorIs(t, err, domain.ErrInvalidState, "iteration %d", i)
			}
		}
		require.Equal(t, 1, ok, "iteration %d: exactly one removal", i)
		added := k.ledger()[rows:]
		require.Len(t, added, 1, "iteration %d: one reclaim", i)
		require.Equal(t, []any{40.0, m.NativeUserID}, []any{added[0].Amount, added[0].From})
		require.Zero(t, k.balance(m.NativeUserID))
		require.InDelta(t, before, k.totalBalance(), 1e-9)
	}
}

// The removal must read the balance UNDER the row lock. Here a grant-like
// change to the member's row is still uncommitted when the removal starts: the
// removal has to wait for it (it shows up as blocked on a lock) and then moves
// the amount that is really there.
//
// This fails if the FOR UPDATE of the removal's balance read is dropped: a plain
// read does not wait, sees the old 100 through its snapshot, and the removal then
// moves 100 while 105 is on the row: 5 is left behind on a removed member and
// the ledger says 100 (the two final assertions).
func TestRemovalReadsTheBalanceUnderTheLock(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	_, m := k.member(k.a, domain.RoleTeamMember)
	k.fund(m.NativeUserID, 100)
	before := k.totalBalance()

	tx, err := k.db.Begin()
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`UPDATE gatex_gateway_users SET balance = balance + 5 WHERE id = $1`, m.NativeUserID)
	require.NoError(t, err)

	done := make(chan error, 1)
	var res *teamsvc.RemoveResult
	go func() {
		var err error
		res, err = k.svc.RemoveMember(bg, admA, m.ID)
		done <- err
	}()
	k.waitBlocked()
	select {
	case err := <-done:
		t.Fatalf("the removal did not wait for the uncommitted change: %v", err)
	default:
	}
	require.NoError(t, tx.Commit())
	require.NoError(t, <-done)
	require.Equal(t, 105.0, res.Reclaimed)
	require.Zero(t, k.balance(m.NativeUserID), "nothing is left behind on the removed row")
	last := k.ledger()
	require.Equal(t, 105.0, last[len(last)-1].Amount, "the ledger amount is the amount that was there")
	require.InDelta(t, before+5, k.totalBalance(), 1e-9)
}

// A frozen balance (an upstream hold that has not settled) is held everywhere a
// balance is, and a member with one cannot be removed until it has settled.
func TestFrozenBalanceIsHeld(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	freeze := func(native int64, v float64) {
		_, err := k.db.Exec(`UPDATE gatex_gateway_users SET frozen_balance = $2 WHERE id = $1`, native, v)
		require.NoError(t, err)
	}
	person, err := k.st.GetUserByEmail(bg, "al@example.com")
	require.NoError(t, err)
	k.fund(k.al.NativeUserID, 10)
	freeze(k.al.NativeUserID, 3)
	rows := len(k.ledger())

	// Removal: refused with the row and both amounts, and nothing changes.
	for _, a := range []teamsvc.Actor{admA, k.rootAdm} {
		res, err := k.svc.RemoveMember(bg, a, k.al.ID)
		require.ErrorIs(t, err, teamsvc.ErrMemberHasFrozenBalance)
		require.Nil(t, res)
		var held *teamsvc.BalanceHeldError
		require.ErrorAs(t, err, &held)
		require.Equal(t, []teamsvc.HeldBalance{{MemberID: k.al.ID, NativeUserID: k.al.NativeUserID, TeamID: k.a.ID, TeamCode: "aa", Balance: 10, Frozen: 3}}, held.Held)
	}
	require.Equal(t, domain.StatusActive, k.detail(k.al.ID).Status)
	require.Equal(t, 10.0, k.balance(k.al.NativeUserID))
	require.Len(t, k.ledger(), rows)
	// PurgeTeam refuses up front for the same reason.
	_, err = k.svc.PurgeTeam(bg, k.rootAdm, k.a1.ID)
	require.NoError(t, err) // (aa1 has no frozen balance: a control)
	leaf := k.team(k.root, "leaf")
	_, lm := k.member(leaf, domain.RoleTeamMember)
	freeze(lm.NativeUserID, 1)
	_, err = k.svc.PurgeTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance)
	require.Equal(t, domain.StatusActive, k.detail(lm.ID).Status)

	// The hold settles; the member is removed; then a hold appears on the removed
	// row (a late one): every purge path reports it and leaves the row alone.
	freeze(k.al.NativeUserID, 0)
	freeze(lm.NativeUserID, 0)
	_, err = k.svc.RemoveMember(bg, admA, k.al.ID)
	require.NoError(t, err)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, lm.ID)
	require.NoError(t, err)
	freeze(k.al.NativeUserID, 2)
	freeze(lm.NativeUserID, 4)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	var held *teamsvc.BalanceHeldError
	require.ErrorAs(t, err, &held)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasBalance)
	require.Equal(t, []teamsvc.HeldBalance{{MemberID: k.al.ID, NativeUserID: k.al.NativeUserID, TeamID: k.a.ID, TeamCode: "aa", Frozen: 2}}, held.Held)
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorAs(t, err, &held)
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance)
	require.Equal(t, 4.0, held.Held[0].Frozen)
	claimed, status, funds, err := k.st.ClaimMemberForPurge(bg, lm.ID)
	require.NoError(t, err)
	require.Equal(t, []any{false, domain.StatusRemoved, store.NativeFunds{Frozen: 4}}, []any{claimed, status, funds})
	_, err = k.svc.SettleMember(bg, k.rootAdm, lm.ID)
	require.ErrorIs(t, err, teamsvc.ErrMemberHasFrozenBalance, "a hold cannot be settled away either")
	for _, id := range []int64{k.al.NativeUserID, lm.NativeUserID} {
		_, err := k.users.GetByID(bg, id)
		require.NoError(t, err, "no row was purged")
	}
	// Once the holds are gone everything goes through.
	freeze(k.al.NativeUserID, 0)
	freeze(lm.NativeUserID, 0)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	require.NoError(t, err)
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
}

// SettleMember zeroes a removed member's row on record: it is the remedy for
// what the ordinary operations cannot reach (a claimed member, a soft-deleted
// team, a debt).
func TestSettleRemovedMember(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	k.fund(k.adminNID, 50)
	leaf := k.team(k.root, "leaf")
	_, stuck := k.member(leaf, domain.RoleTeamMember)
	_, debtor := k.member(leaf, domain.RoleTeamMember)
	for _, m := range []*domain.MemberDetail{stuck, debtor} {
		_, err := k.svc.RemoveMember(bg, k.rootAdm, m.ID)
		require.NoError(t, err)
	}
	// The team is deleted, but the purge stops after its claims (a crash); then
	// money reaches one row and a late deduction leaves a debt on the other.
	restore := teamsvc.SetPurgeCrashHookForTest(func(int64) error { return errors.New("process died") })
	_, err := k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	k.fund(stuck.NativeUserID, 4)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -2.5 WHERE id = $1`, debtor.NativeUserID)
	require.NoError(t, err)
	// Out of reach for everything else: the team is gone, the members are claimed.
	_, err = k.svc.Transfer(bg, k.rootAdm, teamsvc.TransferInput{MemberID: stuck.ID, Amount: 4, Direction: teamsvc.DirectionReclaim})
	require.ErrorIs(t, err, domain.ErrNotFound)
	rep, err := k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 2)

	rows, sum, admin := len(k.ledger()), k.totalBalance(), k.balance(k.adminNID)
	// Platform only; unknown and live members are refused.
	_, err = k.svc.SettleMember(bg, admA, stuck.ID)
	require.ErrorIs(t, err, teamsvc.ErrPlatformOnly)
	_, err = k.svc.SettleMember(bg, k.actor(k.al), stuck.ID)
	require.ErrorIs(t, err, teamsvc.ErrNotTeamAdmin)
	_, err = k.svc.SettleMember(bg, k.rootAdm, 999999)
	require.ErrorIs(t, err, domain.ErrNotFound)
	_, err = k.svc.SettleMember(bg, k.rootAdm, k.al.ID)
	require.ErrorIs(t, err, domain.ErrInvalidState)
	require.Len(t, k.ledger(), rows)

	// A positive balance is reclaimed to the platform admin's row.
	res, err := k.svc.SettleMember(bg, k.rootAdm, stuck.ID)
	require.NoError(t, err)
	require.Equal(t, &teamsvc.SettleResult{Direction: teamsvc.SettleReclaimed, Amount: 4}, res)
	require.Equal(t, []float64{0, admin + 4}, []float64{k.balance(stuck.NativeUserID), k.balance(k.adminNID)})
	require.InDelta(t, sum, k.totalBalance(), 1e-9)
	// A negative balance is covered by a mint to the row: written off, on record.
	res, err = k.svc.SettleMember(bg, k.rootAdm, debtor.ID)
	require.NoError(t, err)
	require.Equal(t, &teamsvc.SettleResult{Direction: teamsvc.SettleCovered, Amount: 2.5}, res)
	require.Zero(t, k.balance(debtor.NativeUserID))
	require.InDelta(t, sum+2.5, k.totalBalance(), 1e-9, "the debt was written off: exactly that much was minted")
	require.Equal(t, "gatex:settle", teamsvc.SettleNote)
	require.Equal(t, []ledgerRow{
		{Kind: domain.TransferKindReclaim, Notes: teamsvc.SettleNote, Amount: 4, From: stuck.NativeUserID, To: k.adminNID, Actor: k.adminNID},
		{Kind: domain.TransferKindMint, Notes: teamsvc.SettleNote, Amount: 2.5, To: debtor.NativeUserID, Actor: k.adminNID},
	}, k.ledger()[rows:])
	// Settling again finds nothing.
	res, err = k.svc.SettleMember(bg, k.rootAdm, stuck.ID)
	require.NoError(t, err)
	require.Equal(t, &teamsvc.SettleResult{Direction: teamsvc.SettleNone}, res)
	require.Len(t, k.ledger(), rows+2)

	// Now the interrupted deletion can be finished.
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{stuck.ID, debtor.ID}, rep.Purged)

	// The same remedy for a debt on a removed member of a live team.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -1 WHERE id = $1`, k.al.NativeUserID)
	require.NoError(t, err)
	_, err = k.svc.RemoveMember(bg, admA, k.al.ID)
	require.NoError(t, err)
	person, err := k.st.GetUserByEmail(bg, "al@example.com")
	require.NoError(t, err)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasBalance)
	res, err = k.svc.SettleMember(bg, k.rootAdm, k.al.ID)
	require.NoError(t, err)
	require.Equal(t, &teamsvc.SettleResult{Direction: teamsvc.SettleCovered, Amount: 1}, res)
	_, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	require.NoError(t, err)
}

// A purge that dies between its claim and the upstream delete is found and
// finished by every repeat path, and a person is not deleted while one is open.
func TestInterruptedPurgeIsRecovered(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	crash := func() func() {
		return teamsvc.SetPurgeCrashHookForTest(func(int64) error { return errors.New("process died") })
	}
	stuck := func(m *domain.MemberDetail) int {
		return k.count(`SELECT COUNT(*) FROM gatex_members m JOIN gatex_gateway_users u ON u.id = m.native_user_id
WHERE m.id = $1 AND m.deleted_at IS NOT NULL AND u.deleted_at IS NULL`, m.ID)
	}

	// DeletePerson.
	person, err := k.st.GetUserByEmail(bg, "al@example.com")
	require.NoError(t, err)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.al.ID)
	require.NoError(t, err)
	restore := crash()
	rep, err := k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 1)
	require.Equal(t, 1, stuck(k.al), "claimed, the upstream row still there")
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1 AND deleted_at IS NULL`, person.ID), "the person is not deleted over an open purge")
	// The claimed row cannot come back in the meantime.
	_, err = k.svc.CreateMember(bg, k.rootAdm, teamsvc.CreateMemberInput{TeamID: k.a.ID, Email: "al@example.com"})
	require.Error(t, err)
	require.Equal(t, 1, stuck(k.al))
	// Repeating finishes it.
	rep, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{k.al.ID}, rep.Purged)
	require.Zero(t, stuck(k.al))
	_, uerr := k.users.GetByID(bg, k.al.NativeUserID)
	require.ErrorIs(t, uerr, service.ErrUserNotFound)

	// DeleteTeam, finished by repeating it ...
	leaf := k.team(k.root, "leaf")
	_, m1 := k.member(leaf, domain.RoleTeamMember)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, m1.ID)
	require.NoError(t, err)
	restore = crash()
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Equal(t, 1, stuck(m1))
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{m1.ID}, rep.Purged)

	// ... or by Reconcile.
	other := k.team(k.root, "other")
	_, m2 := k.member(other, domain.RoleTeamMember)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, m2.ID)
	require.NoError(t, err)
	restore = crash()
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, other.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Equal(t, 1, stuck(m2))
	rec, err := k.svc.ReconcileWith(bg, k.rootAdm, k.root.Path, teamsvc.ReconcileOptions{})
	require.NoError(t, err)
	require.Contains(t, rec.Purged, m2.ID)
	require.Zero(t, stuck(m2))
}
