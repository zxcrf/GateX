package authsvc

import (
	"context"
	"errors"
	"fmt"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
)

func validPassword(p string) bool { return len(p) >= minPasswordBytes && len(p) <= maxPasswordBytes }

// ChangePassword changes the caller's password. It requires the old password,
// clears must_change_password, revokes every OTHER GateX session of the person
// (with their upstream families) and writes the new hash to the person's
// genuine platform-admin upstream row(s) (IsPlatformAdminRow; never to member
// rows or promoted synthetic rows). The GateX hash and the admin-row hashes
// change in ONE database transaction: if any part fails nothing changes. Those
// rows' old tokens die because the token fingerprint changes.
func (s *Service) ChangePassword(ctx context.Context, token, oldPassword, newPassword string) error {
	p, err := s.Authenticate(ctx, token)
	if err != nil {
		return err
	}
	if !validPassword(newPassword) {
		return ErrInvalidPassword
	}
	key := "gatex:thr:chg:" + sum(fmt.Sprint(p.Person.ID))
	limits := []limit{{key, changePwMax}}
	wait, err := s.thr.blockedFor(ctx, limits)
	if err != nil {
		return err
	}
	if wait > 0 {
		return tooManyAttempts(wait)
	}
	if len(oldPassword) > maxPasswordBytes || !s.Auth.CheckPassword(oldPassword, p.user.PasswordHash) {
		if err := s.thr.fail(ctx, key); err != nil {
			return err
		}
		return ErrWrongOldPassword
	}
	if newPassword == oldPassword {
		return ErrPasswordUnchanged
	}
	hash, err := s.Auth.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("authsvc: hash password: %w", err)
	}
	rows, err := s.setPassword(ctx, p.Person.ID, hash, false, hash)
	if err != nil {
		return err
	}
	s.thr.clear(ctx, key)

	// Committed. From here on every step runs even if an earlier one fails or the
	// client is gone (the caller's cancellation is ignored, bounded by
	// cleanupTimeout), and any failure is reported as incomplete cleanup of a
	// password that WAS changed.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	var errs []error
	// Keep the current session alive under the new epoch. If this fails the
	// session simply becomes stale and Authenticate will reject it.
	if s.Shared != nil { // the caller gets a new sign-in next (ReissueShared)
		errs = append(errs, s.Shared.RevokeUser(ctx, p.Person.ID))
	} else {
		if err := s.Sessions.SetEpoch(ctx, token, PasswordEpoch(hash)); err != nil {
			errs = append(errs, fmt.Errorf("authsvc: renew current session: %w", err))
		}
		fams, rerr := s.Sessions.RevokeUser(ctx, p.Person.ID, token)
		errs = append(errs, rerr, s.revokeFamilies(ctx, fams))
	}
	for _, id := range rows {
		if err := s.Auth.RevokeAllUserSessions(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("authsvc: revoke native sessions: %w", err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("authsvc: the password WAS changed but session cleanup was incomplete: %w", err)
	}
	return nil
}

// AdminResetPassword sets a new password for a person and ends all of the
// person's sessions (ForceLogout). The caller generates the temporary password
// and MUST authorise the actor (platform admin, or a team admin whose scope
// covers every one of the person's memberships).
//
// With mustChange=true the password is temporary and is NEVER copied to an
// upstream admin row: that row gets a fresh unusable hash, so the person regains
// direct upstream login only after their own ChangePassword. With
// mustChange=false the new hash is copied to the platform-admin row(s). The
// GateX hash and the admin rows change in one transaction.
func (s *Service) AdminResetPassword(ctx context.Context, gatexUserID int64, newPassword string, mustChange bool) error {
	if !validPassword(newPassword) {
		return ErrInvalidPassword
	}
	hash, err := s.Auth.HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("authsvc: hash password: %w", err)
	}
	adminHash := hash
	if mustChange {
		if adminHash, err = s.unusableHash(); err != nil {
			return err
		}
	}
	// The point of no return. A request that is already gone changes nothing;
	// from here on the caller's cancellation is ignored (bounded by
	// cleanupTimeout), so the write cannot end ambiguously and a stored password
	// is always followed by the forced logout, client or no client.
	if err := ctx.Err(); err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if _, err := s.setPassword(dctx, gatexUserID, hash, mustChange, adminHash); err != nil {
		return err
	}
	if _, err = s.ForceLogout(dctx, gatexUserID); err != nil {
		return &PasswordChangedError{Err: err}
	}
	return nil
}

// cleanupTimeout bounds the work that must finish once a password was stored.
const cleanupTimeout = 30 * time.Second

// PasswordChangedError is AdminResetPassword's failure AFTER the new password
// was stored: the old password is gone and the new one works, but ending the
// person's sessions was incomplete (repeat ForceLogout). Every other error of
// AdminResetPassword means nothing changed.
type PasswordChangedError struct{ Err error }

func (e *PasswordChangedError) Error() string {
	return "authsvc: the password WAS changed but ending the sessions was incomplete: " + e.Err.Error()
}
func (e *PasswordChangedError) Unwrap() error { return e.Err }

// setPassword atomically stores hash on the GateX user and adminHash on every
// platform-admin row of the person, returning those rows' ids.
func (s *Service) setPassword(ctx context.Context, gatexUserID int64, hash string, mustChange bool, adminHash string) ([]int64, error) {
	var ids []int64
	err := s.Store.WithTx(ctx, func(ctx context.Context) error {
		ids = ids[:0]
		if err := s.Store.SetUserPassword(ctx, gatexUserID, hash, mustChange); err != nil {
			return fmt.Errorf("authsvc: set password: %w", err)
		}
		rows, err := s.platformAdminRows(ctx, gatexUserID)
		if err != nil {
			return err
		}
		for _, u := range rows {
			if err := s.setNativeHash(ctx, u.ID, adminHash); err != nil {
				return err
			}
			ids = append(ids, u.ID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// setNativeHash writes users.password_hash inside the ctx transaction. The
// upstream repository's Update opens its own transaction and would not join
// ours, so the single column is written directly.
func (s *Service) setNativeHash(ctx context.Context, id int64, hash string) error {
	var ex store.Executor = s.Store.DB()
	if tx := dbent.TxFromContext(ctx); tx != nil {
		ex = tx.Client()
	}
	res, err := ex.ExecContext(ctx, `UPDATE gatex_gateway_users SET password_hash = $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL`, hash, id)
	if err != nil {
		return fmt.Errorf("authsvc: sync admin hash: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return fmt.Errorf("authsvc: sync admin hash: row %d not updated", id)
	}
	return nil
}
