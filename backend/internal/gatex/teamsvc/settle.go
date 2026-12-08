package teamsvc

import (
	"context"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// SettleNote is the note of the ledger row SettleMember writes. Like
// RemovalReclaimNote it is a fixed marker for a UI to translate.
const SettleNote = "gatex:settle"

// Settle directions.
const (
	SettleReclaimed = "reclaimed" // a positive balance moved to the platform admin's row
	SettleCovered   = "covered"   // a negative balance was covered by a mint to the member's row
	SettleNone      = "none"      // the row held nothing
)

// SettleResult says what SettleMember did.
type SettleResult struct {
	Direction string
	// Amount is the absolute amount moved or covered (0 for SettleNone).
	Amount float64
}

// SettleMember brings the upstream row of a REMOVED member to a zero balance
// (platform only), so that the member can be purged and nothing is lost on the
// way:
//   - a positive balance is reclaimed to the platform admin's own root-team row
//     (ledger row of kind reclaim);
//   - a negative balance is covered by a mint to the member's row (ledger row of
//     kind mint): the debt is written off explicitly and on record instead of
//     disappearing with the row.
//
// Both ledger rows carry the note SettleNote. It is the remedy for everything a
// removed row can be left with that the ordinary operations cannot reach: a
// leftover in a soft-deleted team or on a claimed member (the ordinary reclaim
// needs a live team), and a negative balance (a removal leaves it, a purge
// refuses it).
//
// It refuses a member that is not removed (domain.ErrInvalidState; live members
// are settled by Transfer and Mint) and a non-zero frozen balance
// (BalanceHeldError of kind ErrMemberHasFrozenBalance: the hold must settle
// first). The decision is taken under the person's row lock and both upstream
// rows are locked before the balance is read, as in a removal.
func (s *Service) SettleMember(ctx context.Context, a Actor, memberID int64) (*SettleResult, error) {
	if err := a.requirePlatform(); err != nil {
		return nil, err
	}
	own := a.nativeID
	if own <= 0 {
		return nil, fmt.Errorf("%w: the platform admin has no upstream balance row", domain.ErrInvalidState)
	}
	m, err := s.st.GetMemberByIDRaw(ctx, memberID)
	if err != nil {
		return nil, notFound(err)
	}
	if m.Status != domain.StatusRemoved {
		return nil, fmt.Errorf("%w: the member is not removed", domain.ErrInvalidState)
	}
	res := &SettleResult{}
	native := m.NativeUserID
	err = s.st.WithTxRetry(ctx, retryAttempts, func(txCtx context.Context) error {
		*res = SettleResult{Direction: SettleNone}
		cur, err := s.st.LockMemberRaw(txCtx, memberID)
		if err != nil {
			return notFound(err)
		}
		if cur.Status != domain.StatusRemoved {
			return fmt.Errorf("%w: the member is not removed", domain.ErrInvalidState)
		}
		funds, err := s.st.LockNativeFunds(txCtx, native, own)
		if err != nil {
			return err
		}
		f := funds[native]
		if f.Frozen != 0 {
			return &BalanceHeldError{Kind: ErrMemberHasFrozenBalance, Held: []HeldBalance{{MemberID: cur.ID, NativeUserID: native,
				TeamID: cur.TeamID, Balance: f.Balance, Frozen: f.Frozen}}}
		}
		adjust := func(id int64, delta float64) error {
			_, err := s.d.Users.AdjustBalance(txCtx, id, delta)
			if errors.Is(err, service.ErrBalanceNegative) {
				return ErrRecipientBalanceNegative
			}
			return err
		}
		row := &domain.BalanceTransfer{ActorNativeUserID: &own, Notes: SettleNote}
		switch {
		case f.Balance > 0:
			steps := [2]balanceStep{{native, -f.Balance}, {own, f.Balance}}
			if own < native {
				steps[0], steps[1] = steps[1], steps[0]
			}
			for _, st := range steps {
				if err := adjust(st.nativeUserID, st.delta); err != nil {
					return err
				}
			}
			row.Kind, row.Amount, row.FromNativeUserID, row.ToNativeUserID = domain.TransferKindReclaim, f.Balance, &native, &own
			*res = SettleResult{Direction: SettleReclaimed, Amount: f.Balance}
		case f.Balance < 0:
			if err := adjust(native, -f.Balance); err != nil {
				return err
			}
			row.Kind, row.Amount, row.ToNativeUserID = domain.TransferKindMint, -f.Balance, &native
			*res = SettleResult{Direction: SettleCovered, Amount: -f.Balance}
		default:
			return nil
		}
		return s.st.InsertBalanceTransfer(txCtx, row)
	})
	if err != nil {
		return nil, err
	}
	if res.Direction != SettleNone {
		cctx, cancel := detach(ctx)
		defer cancel()
		s.invalidateUser(cctx, native)
		s.invalidateUser(cctx, own)
		if res.Direction == SettleCovered {
			s.recordAdjustHistory(cctx, native, res.Amount, SettleNote)
		}
	}
	return res, nil
}
