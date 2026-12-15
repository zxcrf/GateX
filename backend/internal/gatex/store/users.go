package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
)

// A person AIStack made may have no password: ” (no password matches it).
const userCols = `id, email, COALESCE(password_hash, ''), display_name, status, disabled_reason, must_change_password, last_login_at, created_at, updated_at, deleted_at`

func scanUser(r scanner) (domain.User, error) {
	var u domain.User
	var reason sql.NullString
	err := r.Scan(&u.ID, &u.Email, &u.PasswordHash, &u.DisplayName, &u.Status, &reason, &u.MustChangePassword,
		&u.LastLoginAt, &u.CreatedAt, &u.UpdatedAt, &u.DeletedAt)
	u.DisabledReason = reason.String
	return u, err
}

// CreateUser inserts u (email is normalised and validated) and fills ID and
// timestamps. Status defaults to active. A live user must get a membership in
// the same transaction or the commit fails with domain.ErrNoTeam.
func (s *Store) CreateUser(ctx context.Context, u *domain.User) error {
	u.Email = domain.NormalizeEmail(u.Email)
	if err := domain.ValidateEmail(u.Email); err != nil {
		return err
	}
	if err := domain.ValidateDisplayName(u.DisplayName); err != nil {
		return err
	}
	if u.Status == "" {
		u.Status = domain.StatusActive
	}
	switch u.Status {
	case domain.StatusActive:
		u.DisabledReason = ""
	case domain.StatusDisabled:
		if u.DisabledReason == "" {
			u.DisabledReason = domain.DisabledAdmin
		}
		if u.DisabledReason != domain.DisabledAdmin && u.DisabledReason != domain.DisabledNoTeam {
			return domain.ErrInvalidState
		}
	default:
		return domain.ErrInvalidState
	}
	got, err := queryOne(ctx, s.ex(ctx), scanUser, `
INSERT INTO gatex_users (email, password_hash, display_name, status, disabled_reason, must_change_password)
VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6)
RETURNING `+userCols, u.Email, u.PasswordHash, u.DisplayName, u.Status, u.DisabledReason, u.MustChangePassword)
	if err != nil {
		return err
	}
	*u = got
	return nil
}

// GetUserByIDRaw returns the row regardless of soft deletion or status (check
// DeletedAt/Status). Not for authentication decisions.
func (s *Store) GetUserByIDRaw(ctx context.Context, id int64) (*domain.User, error) {
	u, err := queryOne(ctx, s.ex(ctx), scanUser, `SELECT `+userCols+` FROM gatex_users WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// GetUserByEmail looks up a non-deleted user by normalised email. Disabled
// users are returned; callers check Status.
func (s *Store) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	u, err := queryOne(ctx, s.ex(ctx), scanUser,
		`SELECT `+userCols+` FROM gatex_users WHERE email = $1 AND deleted_at IS NULL`, domain.NormalizeEmail(email))
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) updateUser(ctx context.Context, id int64, set string, args ...any) error {
	return execOne(ctx, s.ex(ctx),
		`UPDATE gatex_users SET `+set+`, updated_at = NOW() WHERE id = $1 AND deleted_at IS NULL`,
		append([]any{id}, args...)...)
}

// SetUserDisplayName updates the display name.
func (s *Store) SetUserDisplayName(ctx context.Context, id int64, name string) error {
	if err := domain.ValidateDisplayName(name); err != nil {
		return err
	}
	return s.updateUser(ctx, id, `display_name = $2`, name)
}

// SetUserStatus is the administrative switch. Disabling records reason
// "admin" (also overriding "no_team"); enabling clears the reason. Enabling a
// user without a live membership fails at commit with domain.ErrNoTeam.
func (s *Store) SetUserStatus(ctx context.Context, id int64, status string) error {
	switch status {
	case domain.StatusDisabled:
		return s.updateUser(ctx, id, `status = 'disabled', disabled_reason = 'admin'`)
	case domain.StatusActive:
		return s.updateUser(ctx, id, `status = 'active', disabled_reason = NULL`)
	}
	return domain.ErrInvalidState
}

// SetUserPassword stores a new bcrypt hash and the must-change flag.
func (s *Store) SetUserPassword(ctx context.Context, id int64, hash string, mustChange bool) error {
	return s.updateUser(ctx, id, `password_hash = $2, must_change_password = $3`, hash, mustChange)
}

// SetMustChangePassword updates only the must-change flag.
func (s *Store) SetMustChangePassword(ctx context.Context, id int64, mustChange bool) error {
	return s.updateUser(ctx, id, `must_change_password = $2`, mustChange)
}

// SetUserLastLogin records a login time.
func (s *Store) SetUserLastLogin(ctx context.Context, id int64, at time.Time) error {
	return s.updateUser(ctx, id, `last_login_at = $2`, at)
}

// SoftDeleteUser marks the user deleted, freeing the email under the partial
// unique index. Remove the user's members in the same transaction: the
// membership trigger ignores deleted users.
func (s *Store) SoftDeleteUser(ctx context.Context, id int64) error {
	return s.updateUser(ctx, id, `deleted_at = NOW()`)
}

// ListUsersFilter filters ListUsers. Search matches email or display name.
type ListUsersFilter struct {
	Search string
	Status string
}

// ListUsers pages non-deleted users ordered by id.
func (s *Store) ListUsers(ctx context.Context, f ListUsersFilter, p Page) ([]domain.User, int, error) {
	where := []string{"deleted_at IS NULL"}
	var args []any
	if q := strings.TrimSpace(f.Search); q != "" {
		args = append(args, "%"+escapeLike(q)+"%")
		where = append(where, `(email ILIKE $1 ESCAPE '\' OR display_name ILIKE $1 ESCAPE '\')`)
	}
	if f.Status != "" {
		args = append(args, f.Status)
		where = append(where, "status = $"+itoa(len(args)))
	}
	cond := strings.Join(where, " AND ")
	total, err := queryCount(ctx, s.ex(ctx), `SELECT COUNT(*) FROM gatex_users WHERE `+cond, args...)
	if err != nil {
		return nil, 0, err
	}
	limit, offset := p.norm()
	args = append(args, limit, offset)
	rows, err := queryAll(ctx, s.ex(ctx), scanUser,
		`SELECT `+userCols+` FROM gatex_users WHERE `+cond+
			` ORDER BY id LIMIT $`+itoa(len(args)-1)+` OFFSET $`+itoa(len(args)), args...)
	return rows, total, err
}
