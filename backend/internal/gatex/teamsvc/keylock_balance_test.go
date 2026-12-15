//go:build integration

package teamsvc_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// upstreamKeys is upstream's real user-facing key service over the test
// repositories: what a key's owner reaches through PUT /api/v1/keys/:id.
func (k *keyEnv) upstreamKeys() *service.APIKeyService {
	return service.NewAPIKeyService(k.apiKeys, k.users, nil, nil, nil, nil, &config.Config{})
}

func (k *keyEnv) keyStatus(id int64) (status string) {
	k.t.Helper()
	require.NoError(k.t, k.db.QueryRow(`SELECT status FROM api_keys WHERE id = $1`, id).Scan(&status))
	return
}

func (k *keyEnv) locks(id int64) int {
	return k.count(`SELECT COUNT(*) FROM gatex_key_locks WHERE api_key_id = $1`, id)
}

func str(s string) *string { return &s }

// An administrator's "off" holds against the key's owner: upstream's own key
// update refuses to switch an admin-locked key on, and only that.
func TestAdminKeyLockHoldsAgainstTheOwner(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	up := k.upstreamKeys()
	owner := k.al.NativeUserID
	id := k.key(k.al, "laptop", "active", nil)
	set := func(status string) error {
		_, err := up.Update(bg, id, owner, service.UpdateAPIKeyRequest{Status: str(status)})
		return err
	}
	lockedInLists := func() (team, member bool) {
		vs, _ := k.list(admA, k.a, teamsvc.KeyQuery{MemberID: k.al.ID})
		ms, _, err := k.svc.ListMemberKeys(bg, admA, k.al.ID, 1, 50)
		require.NoError(t, err)
		for _, v := range vs {
			if v.ID == id {
				team = v.AdminLocked
			}
		}
		for _, v := range ms {
			if v.ID == id {
				member = v.AdminLocked
			}
		}
		return
	}

	// WITHOUT the guard upstream's code path is what it always was and accepts
	// the owner's request; the database alone keeps the locked key off.
	service.SetGatexAPIKeyStatusGuard(nil)
	t.Cleanup(func() {
		service.SetGatexAPIKeyStatusGuard(nil)
		service.SetGatexAPIKeyDeleteGuard(nil)
	})
	_, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.NoError(t, set("active"), "no guard installed: upstream does not refuse")
	require.Equal(t, "inactive", k.keyStatus(id), "the trigger of gatex_0005 coerced the write")
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive) // clears the lock again
	require.NoError(t, err)
	require.Zero(t, k.locks(id))

	// With the guard (what the module installs at startup).
	teamsvc.InstallKeyStatusGuard(k.st)

	// The owner's own choice is never locked: off and on again through upstream.
	require.NoError(t, set("inactive"))
	require.Zero(t, k.locks(id))
	team, member := lockedInLists()
	require.Equal(t, []bool{false, false}, []bool{team, member})
	require.NoError(t, set("active"))
	require.Equal(t, "active", k.keyStatus(id))

	// The admin switches it off: locked, and shown as such in both listings.
	v, err := k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, []any{"inactive", true}, []any{v.Status, v.AdminLocked})
	require.Equal(t, 1, k.locks(id))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_key_locks WHERE api_key_id = $1 AND locked_by_member_id = $2 AND locked_by_native_user_id = $3`,
		id, k.adm.ID, k.adm.NativeUserID))
	team, member = lockedInLists()
	require.Equal(t, []bool{true, true}, []bool{team, member})

	// The owner cannot switch it on: a typed 403 the UI can translate; nothing changed.
	err = set("active")
	var ae *infraerrors.ApplicationError
	require.ErrorAs(t, err, &ae)
	require.Equal(t, []any{int32(403), teamsvc.KeyAdminLockedReason, "this key was disabled by an administrator"}, []any{ae.Code, ae.Reason, ae.Message})
	require.Equal(t, "GATEX_KEY_ADMIN_LOCKED", teamsvc.KeyAdminLockedReason)
	require.Equal(t, "inactive", k.keyStatus(id))
	// Not even together with other changes, which are then not applied either.
	_, err = up.Update(bg, id, owner, service.UpdateAPIKeyRequest{Status: str("active"), Name: str("sneaky")})
	require.ErrorAs(t, err, &ae)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE id = $1 AND name = 'laptop' AND status = 'inactive'`, id))
	// Everything else about the key stays the owner's: rename, limits, and
	// re-stating "inactive".
	_, err = up.Update(bg, id, owner, service.UpdateAPIKeyRequest{Name: str("renamed")})
	require.NoError(t, err)
	require.NoError(t, set("inactive"))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM api_keys WHERE id = $1 AND name = 'renamed' AND status = 'inactive'`, id))
	require.Equal(t, 1, k.locks(id))
	// Another key of the same owner is not affected.
	other := k.key(k.al, "other", "inactive", nil)
	_, err = up.Update(bg, other, owner, service.UpdateAPIKeyRequest{Status: str("active")})
	require.NoError(t, err)

	// Repeating the admin's "off" keeps the one lock; "on" removes it and enables.
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, 1, k.locks(id))
	v, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.NoError(t, err, "the admin path writes through the repository: its own guard does not block it")
	require.Equal(t, []any{"active", false}, []any{v.Status, v.AdminLocked})
	require.Zero(t, k.locks(id))
	team, member = lockedInLists()
	require.Equal(t, []bool{false, false}, []bool{team, member})
	// The owner may toggle again.
	require.NoError(t, set("inactive"))
	require.NoError(t, set("active"))

	// An admin's "off" on a key its owner had switched off makes it stick too.
	require.NoError(t, set("inactive"))
	v, err = k.svc.SetKeyStatus(bg, k.rootAdm, id, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.True(t, v.AdminLocked)
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_key_locks WHERE api_key_id = $1 AND locked_by_member_id IS NULL AND locked_by_native_user_id = $2`, id, k.adminNID),
		"the platform admin acts without a member row")
	require.ErrorAs(t, set("active"), &ae)
	require.Equal(t, "inactive", k.keyStatus(id))

	// An admin switching their OWN key off is an owner's choice: no lock.
	own := k.key(k.adm, "admin's own", "active", nil)
	v, err = k.svc.SetKeyStatus(bg, admA, own, teamsvc.KeyStatusInactive)
	require.NoError(t, err)
	require.Equal(t, []any{"inactive", false}, []any{v.Status, v.AdminLocked})
	require.Zero(t, k.locks(own))
	_, err = up.Update(bg, own, k.adm.NativeUserID, service.UpdateAPIKeyRequest{Status: str("active")})
	require.NoError(t, err)

	// Deleting a locked key leaves nothing that acts: the key is gone for GateX,
	// the orphan lock row matches no key, and a new key is a new, unlocked key.
	require.NoError(t, k.apiKeys.Delete(bg, id))
	_, err = k.svc.SetKeyStatus(bg, admA, id, teamsvc.KeyStatusActive)
	require.ErrorIs(t, err, domain.ErrNotFound)
	vs, _ := k.list(admA, k.a, teamsvc.KeyQuery{MemberID: k.al.ID})
	require.NotContains(t, keyIDs(vs), id)
	fresh := k.key(k.al, "fresh", "inactive", nil)
	_, err = up.Update(bg, fresh, owner, service.UpdateAPIKeyRequest{Status: str("active")})
	require.NoError(t, err)

	// The guard fails closed: if the lock cannot be read (here: the lookup's
	// context is dead), "on" is refused; anything else is still allowed.
	guard := teamsvc.NewKeyStatusGuard(k.st)
	require.NoError(t, guard(bg, fresh, "inactive"))
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	err = guard(cancelled, fresh, "active")
	require.ErrorAs(t, err, &ae)
	require.Equal(t, int32(503), ae.Code)
	require.NotContains(t, err.Error(), "context")
}

// The SQL mask of the team listing and the Go mask of the per-member listing
// are the same rule: every length agrees, and neither shows more than a third.
func TestKeyMaskIsTheSameInSQLAndGo(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	raws := map[string]string{} // name -> raw key
	for n := 1; n <= 40; n++ {
		raw := (fmt.Sprintf("%02d", n) + strings.Repeat("abcdefghij", 4))[:n]
		name := fmt.Sprintf("len-%02d", n)
		raws[name] = raw
		_, err := k.db.Exec(`INSERT INTO api_keys (user_id, key, name) VALUES ($1, $2, $3)`, k.al.NativeUserID, raw, name)
		require.NoError(t, err)
	}
	raws["cjk"] = strings.Repeat("密钥", 13)
	raws["padded"] = "  0123456789abcdefghijklmnop  "
	for _, name := range []string{"cjk", "padded"} {
		_, err := k.db.Exec(`INSERT INTO api_keys (user_id, key, name) VALUES ($1, $2, $3)`, k.al.NativeUserID, raws[name], name)
		require.NoError(t, err)
	}
	sql, total, err := k.svc.ListTeamKeys(bg, k.rootAdm, k.a.ID, teamsvc.KeyQuery{MemberID: k.al.ID, Page: store.Page{Limit: 100}})
	require.NoError(t, err)
	require.Equal(t, len(raws), total)
	goSide, _, err := k.svc.ListMemberKeys(bg, k.rootAdm, k.al.ID, 1, 100)
	require.NoError(t, err)
	byName := map[string]string{}
	for _, v := range goSide {
		byName[v.Name] = v.MaskedKey
	}
	for _, v := range sql {
		raw := raws[v.Name]
		want := teamsvc.MaskKey(strings.TrimSpace(raw))
		require.Equal(t, want, v.MaskedKey, "SQL mask of %s", v.Name)
		require.Equal(t, want, byName[v.Name], "Go mask of %s", v.Name)
		shown := len([]rune(v.MaskedKey)) - 4
		require.LessOrEqual(t, shown*3, len([]rune(strings.TrimSpace(raw))), v.Name)
	}
	require.Equal(t, "16ab****", byName["len-16"], "a 16-character key shows a quarter, not half")
	require.Equal(t, "****", byName["len-11"])
	require.Equal(t, "24ab****ijab", byName["len-24"])
}

// balEnv helpers on keyEnv: every balance in the system, and the ledger.
func (k *keyEnv) totalBalance() float64 {
	k.t.Helper()
	var sum float64
	require.NoError(k.t, k.db.QueryRow(`SELECT COALESCE(SUM(balance), 0)::double precision FROM gatex_gateway_users`).Scan(&sum))
	return sum
}

type ledgerRow struct {
	Kind, Notes string
	Amount      float64
	From, To    int64
	Actor       int64 // actor native id
	ActorMember int64 // 0 = none
}

func (k *keyEnv) ledger() []ledgerRow {
	k.t.Helper()
	rows, err := k.db.Query(`SELECT kind, notes, amount::double precision, COALESCE(from_native_user_id, 0), COALESCE(to_native_user_id, 0),
COALESCE(actor_native_user_id, 0), COALESCE(actor_member_id, 0) FROM gatex_balance_transfers ORDER BY id`)
	require.NoError(k.t, err)
	defer func() { _ = rows.Close() }()
	out := []ledgerRow{}
	for rows.Next() {
		var r ledgerRow
		require.NoError(k.t, rows.Scan(&r.Kind, &r.Notes, &r.Amount, &r.From, &r.To, &r.Actor, &r.ActorMember))
		out = append(out, r)
	}
	require.NoError(k.t, rows.Err())
	return out
}

func TestRemovalReclaimsTheBalance(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	k.fund(k.adm.NativeUserID, 20)
	k.fund(k.al.NativeUserID, 12.5)
	k.fund(k.dv.NativeUserID, 3)
	k.fund(k.adminNID, 100)
	before := k.totalBalance()
	require.Equal(t, "gatex:removed_member", teamsvc.RemovalReclaimNote)

	// A team admin removes a member: the balance moves to the admin's own row in
	// the same transaction, with a ledger row; no money appears or disappears.
	res, err := k.svc.RemoveMember(bg, admA, k.al.ID)
	require.NoError(t, err)
	require.Equal(t, 12.5, res.Reclaimed)
	require.Equal(t, []float64{0, 32.5}, []float64{k.balance(k.al.NativeUserID), k.balance(k.adm.NativeUserID)})
	require.Equal(t, []ledgerRow{{Kind: domain.TransferKindReclaim, Notes: teamsvc.RemovalReclaimNote, Amount: 12.5,
		From: k.al.NativeUserID, To: k.adm.NativeUserID, Actor: k.adm.NativeUserID, ActorMember: k.adm.ID}}, k.ledger())
	require.InDelta(t, before, k.totalBalance(), 1e-9)
	require.Equal(t, domain.StatusRemoved, k.detail(k.al.ID).Status)
	require.Positive(t, k.cache.userInvalidations(k.al.NativeUserID))
	require.Positive(t, k.cache.userInvalidations(k.adm.NativeUserID))

	// Repeating the removal is refused and moves nothing.
	_, err = k.svc.RemoveMember(bg, admA, k.al.ID)
	require.ErrorIs(t, err, domain.ErrInvalidState)
	require.Len(t, k.ledger(), 1)
	require.Equal(t, 32.5, k.balance(k.adm.NativeUserID))

	// The platform admin removes: the balance goes to its root-team row.
	res, err = k.svc.RemoveMember(bg, k.rootAdm, k.dv.ID)
	require.NoError(t, err)
	require.Equal(t, 3.0, res.Reclaimed)
	require.Equal(t, []float64{0, 103}, []float64{k.balance(k.dv.NativeUserID), k.balance(k.adminNID)})
	last := k.ledger()[1]
	require.Equal(t, ledgerRow{Kind: domain.TransferKindReclaim, Notes: teamsvc.RemovalReclaimNote, Amount: 3,
		From: k.dv.NativeUserID, To: k.adminNID, Actor: k.adminNID}, last)
	require.InDelta(t, before, k.totalBalance(), 1e-9)

	// Nothing to reclaim: no ledger row.
	res, err = k.svc.RemoveMember(bg, admA, k.sameA.ID)
	require.NoError(t, err)
	require.Zero(t, res.Reclaimed)
	require.Len(t, k.ledger(), 2)

	// A negative balance stays where it is and nothing is recorded.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -3 WHERE id = $1`, k.gone.NativeUserID)
	require.NoError(t, err)
	res, err = k.svc.RemoveMember(bg, admA, k.gone.ID)
	require.NoError(t, err)
	require.Zero(t, res.Reclaimed)
	require.Equal(t, -3.0, k.balance(k.gone.NativeUserID))
	require.Len(t, k.ledger(), 2)

	// A reclaim that cannot be done fails the removal as a whole: the admin's own
	// balance is negative and would stay negative.
	_, bob := k.member(k.a, domain.RoleTeamMember)
	k.fund(bob.NativeUserID, 5)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -100 WHERE id = $1`, k.adm.NativeUserID)
	require.NoError(t, err)
	sum := k.totalBalance()
	_, err = k.svc.RemoveMember(bg, admA, bob.ID)
	require.ErrorIs(t, err, teamsvc.ErrRecipientBalanceNegative)
	require.Equal(t, domain.StatusActive, k.detail(bob.ID).Status, "no half state: the member is still a member")
	require.Equal(t, service.StatusActive, k.upstream(bob.NativeUserID).Status)
	require.Equal(t, []float64{5, -100}, []float64{k.balance(bob.NativeUserID), k.balance(k.adm.NativeUserID)})
	require.Len(t, k.ledger(), 2)
	require.Zero(t, k.pendingCount())
	require.InDelta(t, sum, k.totalBalance(), 1e-9)
	// Somebody whose row can take it removes the member instead.
	res, err = k.svc.RemoveMember(bg, k.rootAdm, bob.ID)
	require.NoError(t, err)
	require.Equal(t, 5.0, res.Reclaimed)
	require.InDelta(t, sum, k.totalBalance(), 1e-9)
}

func TestReclaimFromARemovedMember(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA, admB := k.actor(k.adm), k.actor(k.admB)
	_, err := k.svc.RemoveMember(bg, admA, k.al.ID)
	require.NoError(t, err)
	k.fund(k.al.NativeUserID, 4) // a leftover (e.g. a refund that arrived after the removal)
	k.fund(k.adm.NativeUserID, 10)
	before := k.totalBalance()
	move := func(a teamsvc.Actor, dir string, amount float64) error {
		_, err := k.svc.Transfer(bg, a, teamsvc.TransferInput{MemberID: k.al.ID, Amount: amount, Direction: dir, Notes: "leftover"})
		return err
	}
	// Nothing can be granted to (or minted for) a removed member.
	require.ErrorIs(t, move(admA, teamsvc.DirectionGrant, 1), domain.ErrInvalidState)
	_, err = k.svc.Mint(bg, k.rootAdm, teamsvc.MintInput{MemberID: k.al.ID, Amount: 1})
	require.ErrorIs(t, err, domain.ErrInvalidState)
	// The scope rules are the usual ones.
	require.ErrorIs(t, move(admB, teamsvc.DirectionReclaim, 1), domain.ErrNotFound)
	require.ErrorIs(t, move(k.actor(k.sameA), teamsvc.DirectionReclaim, 1), teamsvc.ErrNotTeamAdmin)
	require.ErrorIs(t, move(admA, teamsvc.DirectionReclaim, 5), teamsvc.ErrInsufficientBalance)
	require.Empty(t, k.ledger())
	// The reclaim itself.
	require.NoError(t, move(admA, teamsvc.DirectionReclaim, 4))
	require.Equal(t, []float64{0, 14}, []float64{k.balance(k.al.NativeUserID), k.balance(k.adm.NativeUserID)})
	require.Equal(t, []ledgerRow{{Kind: domain.TransferKindReclaim, Notes: "leftover", Amount: 4,
		From: k.al.NativeUserID, To: k.adm.NativeUserID, Actor: k.adm.NativeUserID, ActorMember: k.adm.ID}}, k.ledger())
	require.InDelta(t, before, k.totalBalance(), 1e-9)
	// A purged member is out of reach (and has nothing).
	_, err = k.db.Exec(`UPDATE gatex_members SET deleted_at = NOW() WHERE id = $1`, k.al.ID)
	require.NoError(t, err)
	require.ErrorIs(t, move(admA, teamsvc.DirectionReclaim, 1), domain.ErrNotFound)
}

func TestTeamDeletionRefusesWhileBalanceIsHeld(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	leaf := k.team(k.root, "leaf")
	_, m1 := k.member(leaf, domain.RoleTeamMember)
	_, m2 := k.member(leaf, domain.RoleTeamMember)
	_, m3 := k.member(leaf, domain.RoleTeamMember)
	for _, m := range []*domain.MemberDetail{m1, m2, m3} {
		_, err := k.svc.RemoveMember(bg, k.rootAdm, m.ID)
		require.NoError(t, err)
	}
	k.fund(m1.NativeUserID, 4)
	_, err := k.db.Exec(`UPDATE gatex_gateway_users SET balance = -2 WHERE id = $1`, m2.NativeUserID)
	require.NoError(t, err)
	before := k.totalBalance()

	// DeleteTeam: refused with the rows and amounts, and nothing changes.
	rep, err := k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance)
	require.Nil(t, rep)
	var held *teamsvc.BalanceHeldError
	require.ErrorAs(t, err, &held)
	require.ElementsMatch(t, []teamsvc.HeldBalance{
		{MemberID: m1.ID, NativeUserID: m1.NativeUserID, TeamID: leaf.ID, TeamCode: "leaf", Balance: 4},
		{MemberID: m2.ID, NativeUserID: m2.NativeUserID, TeamID: leaf.ID, TeamCode: "leaf", Balance: -2},
	}, held.Held)
	live, err := k.st.GetTeamByIDRaw(bg, leaf.ID)
	require.NoError(t, err)
	require.Nil(t, live.DeletedAt)
	for _, m := range []*domain.MemberDetail{m1, m2, m3} {
		_, err := k.users.GetByID(bg, m.NativeUserID)
		require.NoError(t, err, "no upstream row was purged")
	}
	// PurgeTeam is refused the same way, before it touches anything.
	_, err = k.svc.PurgeTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance)
	require.InDelta(t, before, k.totalBalance(), 1e-9)

	// Settle: reclaim the leftover, clear the debt; then the deletion goes through.
	_, err = k.svc.Transfer(bg, k.rootAdm, teamsvc.TransferInput{MemberID: m1.ID, Amount: 4, Direction: teamsvc.DirectionReclaim})
	require.NoError(t, err)
	require.InDelta(t, before, k.totalBalance(), 1e-9)
	_, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance, "the debt still refuses it")
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 0 WHERE id = $1`, m2.NativeUserID)
	require.NoError(t, err)
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{m1.ID, m2.ID, m3.ID}, rep.Purged)

	// PurgeTeam reclaims as it removes: live members' balances go to the platform
	// admin, with a ledger row each, and the total is conserved.
	busy := k.team(k.root, "busy")
	_, p1 := k.member(busy, domain.RoleTeamAdmin)
	_, p2 := k.member(busy, domain.RoleTeamMember)
	_, p3 := k.member(busy, domain.RoleTeamMember)
	k.fund(p1.NativeUserID, 7)
	k.fund(p2.NativeUserID, 1.5)
	rows := len(k.ledger())
	sum, admin := k.totalBalance(), k.balance(k.adminNID)
	// A debt on a live member refuses the purge up front: nobody is removed.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = -1 WHERE id = $1`, p3.NativeUserID)
	require.NoError(t, err)
	_, err = k.svc.PurgeTeam(bg, k.rootAdm, busy.ID)
	require.ErrorAs(t, err, &held)
	require.Equal(t, []teamsvc.HeldBalance{{MemberID: p3.ID, NativeUserID: p3.NativeUserID, TeamID: busy.ID, TeamCode: "busy", Balance: -1}}, held.Held)
	require.Equal(t, domain.StatusActive, k.detail(p1.ID).Status)
	require.Len(t, k.ledger(), rows)
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 0 WHERE id = $1`, p3.NativeUserID)
	require.NoError(t, err) // back to what `sum` was taken at

	rep, err = k.svc.PurgeTeam(bg, k.rootAdm, busy.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{p1.ID, p2.ID, p3.ID}, rep.Purged)
	require.InDelta(t, admin+8.5, k.balance(k.adminNID), 1e-9)
	require.InDelta(t, sum, k.totalBalance(), 1e-9, "the purge deleted rows, not money")
	added := k.ledger()[rows:]
	require.Len(t, added, 2)
	for _, r := range added {
		require.Equal(t, []any{domain.TransferKindReclaim, teamsvc.RemovalReclaimNote, k.adminNID, k.adminNID}, []any{r.Kind, r.Notes, r.To, r.Actor})
	}
}

// The purge never trusts what its caller checked: a membership that comes back,
// or balance that appears, between the checks and the purge stops it, and the
// live row is not deleted.
func TestPurgeDecidesAgainUnderTheLock(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	admA := k.actor(k.adm)
	person, err := k.st.GetUserByEmail(bg, "al@example.com")
	require.NoError(t, err)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.al.ID)
	require.NoError(t, err)
	key := k.key(k.al, "still mine", "active", nil)

	// Between DeletePerson's checks and the purge a team admin re-adds the person
	// (which reactivates the very same upstream row).
	calls := 0
	restore := teamsvc.SetPurgeHookForTest(func(memberID int64) {
		calls++
		require.Equal(t, k.al.ID, memberID)
		res, err := k.svc.CreateMember(bg, admA, teamsvc.CreateMemberInput{TeamID: k.a.ID, Email: "al@example.com"})
		require.NoError(t, err)
		require.True(t, res.Reactivated)
		require.Equal(t, k.al.NativeUserID, res.Member.NativeUserID)
		k.fund(k.al.NativeUserID, 9)
	})
	rep, err := k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPersonHasMemberships)
	require.Equal(t, 1, calls)
	require.Empty(t, rep.Purged)
	up, err := k.users.GetByID(bg, k.al.NativeUserID)
	require.NoError(t, err, "the live upstream row was not deleted")
	require.Equal(t, []any{service.StatusActive, 9.0}, []any{up.Status, up.Balance})
	require.Equal(t, "active", k.keyStatus(key))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND status = 'active' AND deleted_at IS NULL`, k.al.ID))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_users WHERE id = $1 AND deleted_at IS NULL AND status = 'active'`, person.ID))

	// Balance that appears on a removed row between the check and the purge.
	_, err = k.svc.RemoveMember(bg, k.rootAdm, k.al.ID) // reclaims the 9
	require.NoError(t, err)
	restore = teamsvc.SetPurgeHookForTest(func(int64) { k.fund(k.al.NativeUserID, 2) })
	_, err = k.svc.DeletePerson(bg, k.rootAdm, person.ID)
	restore()
	var held *teamsvc.BalanceHeldError
	require.ErrorAs(t, err, &held)
	require.ErrorIs(t, err, teamsvc.ErrPersonHasBalance)
	require.Equal(t, []teamsvc.HeldBalance{{MemberID: k.al.ID, NativeUserID: k.al.NativeUserID, TeamID: k.a.ID, TeamCode: "aa", Balance: 2}}, held.Held)
	require.Equal(t, 2.0, k.balance(k.al.NativeUserID))
	require.Equal(t, 1, k.count(`SELECT COUNT(*) FROM gatex_members WHERE id = $1 AND deleted_at IS NULL`, k.al.ID))

	// The same decision protects team deletion: balance appearing after its check
	// leaves that row (and its money) in place and reports the purge incomplete.
	leaf := k.team(k.root, "leaf")
	_, m := k.member(leaf, domain.RoleTeamMember)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, m.ID)
	require.NoError(t, err)
	_, m2 := k.member(leaf, domain.RoleTeamMember)
	_, err = k.svc.RemoveMember(bg, k.rootAdm, m2.ID)
	require.NoError(t, err)
	restore = teamsvc.SetPurgeHookForTest(func(id int64) {
		if id == m2.ID { // the first member is claimed by then
			k.fund(m2.NativeUserID, 6)
		}
	})
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrTeamHasBalance)
	require.Nil(t, rep)
	require.ErrorAs(t, err, &held)
	require.Equal(t, []teamsvc.HeldBalance{{MemberID: m2.ID, NativeUserID: m2.NativeUserID, TeamID: leaf.ID, TeamCode: "leaf", Balance: 6}}, held.Held)
	// Nothing irreversible happened: the team is live, the member that had been
	// claimed is released again, and the money is reachable by an ordinary reclaim.
	live, err := k.st.GetTeamByIDRaw(bg, leaf.ID)
	require.NoError(t, err)
	require.Nil(t, live.DeletedAt)
	require.Equal(t, 2, k.count(`SELECT COUNT(*) FROM gatex_members WHERE team_id = $1 AND deleted_at IS NULL AND status = 'removed'`, leaf.ID))
	_, err = k.users.GetByID(bg, m.NativeUserID)
	require.NoError(t, err)
	_, err = k.svc.Transfer(bg, k.rootAdm, teamsvc.TransferInput{MemberID: m2.ID, Amount: 6, Direction: teamsvc.DirectionReclaim})
	require.NoError(t, err)
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []int64{m.ID, m2.ID}, rep.Purged)
	_, uerr := k.users.GetByID(bg, m.NativeUserID)
	require.ErrorIs(t, uerr, service.ErrUserNotFound)
}

// tail of the earlier version of this test, kept as its own case: balance on a
// member of an ALREADY deleted team refuses that member's purge and is reported.
func TestPurgeOfDeletedTeamRefusesHeldMember(t *testing.T) {
	k := newKeyEnv(t)
	bg := context.Background()
	leaf := k.team(k.root, "leaf")
	_, m := k.member(leaf, domain.RoleTeamMember)
	_, err := k.svc.RemoveMember(bg, k.rootAdm, m.ID)
	require.NoError(t, err)
	// The deletion stops between the claim and the upstream delete (a crash).
	restore := teamsvc.SetPurgeCrashHookForTest(func(int64) error { return errors.New("process died") })
	rep, err := k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	restore()
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 1)
	k.fund(m.NativeUserID, 6) // and balance reaches the row afterwards
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.ErrorIs(t, err, teamsvc.ErrPurgeIncomplete)
	require.Len(t, rep.Failed, 1)
	require.Equal(t, 6.0, k.balance(m.NativeUserID))
	// Once settled, repeating the deletion finishes it.
	_, err = k.db.Exec(`UPDATE gatex_gateway_users SET balance = 0 WHERE id = $1`, m.NativeUserID)
	require.NoError(t, err)
	rep, err = k.svc.DeleteTeam(bg, k.rootAdm, leaf.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{m.ID}, rep.Purged)
	_, uerr := k.users.GetByID(bg, m.NativeUserID)
	require.ErrorIs(t, uerr, service.ErrUserNotFound)
}

// A limits change survives a client that disconnects once the write has begun:
// the row is stored AND the auth cache is invalidated (upstream does both in one
// call, which no longer runs on the request's context).
func TestLimitsChangeSurvivesCancelledRequest(t *testing.T) {
	k := newKeyEnv(t)
	admA := k.actor(k.adm)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	k.admin.setHooks(func(int64, *service.UpdateUserInput) error { cancel(); return nil }, nil)
	invalidated := k.cache.userInvalidations(k.al.NativeUserID)
	n := 9
	l, err := k.svc.SetMemberLimits(ctx, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: &n})
	require.NoError(t, err)
	require.Error(t, ctx.Err())
	require.Equal(t, 9, l.Concurrency)
	require.Equal(t, 9, k.upstream(k.al.NativeUserID).Concurrency)
	require.Greater(t, k.cache.userInvalidations(k.al.NativeUserID), invalidated)

	// A request that is already gone starts nothing.
	k.admin.setHooks(nil, nil)
	n = 11
	_, err = k.svc.SetMemberLimits(ctx, admA, k.al.ID, teamsvc.LimitsInput{Concurrency: &n})
	require.True(t, errors.Is(err, context.Canceled), "%v", err)
	require.Equal(t, 9, k.upstream(k.al.NativeUserID).Concurrency)
}
