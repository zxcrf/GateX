// Package fixedpass keeps the system account that the fixed-path passthrough
// (server/routes/gatex_custom_passthrough.go) records keyless calls on.
//
// Calls to the private small models' own paths that carry no GateX key are let
// through and recorded on a key of this account. The account is created when
// first needed, so a deployment only switches gatex.fixed_passthrough on:
//   - an upstream user row with an unusable password (nobody logs in as it),
//     no GateX member, unlimited user concurrency (each upstream account still
//     has its own), holding only the public group;
//   - its key on the public group (created by the middleware through upstream's
//     key service).
//
// A platform administrator may disable the user in the upstream admin console
// to stop keyless calls; Ensure leaves its status alone.
package fixedpass

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"

	"golang.org/x/crypto/bcrypt"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// Email is the account's upstream email. A leading underscore is never a team
// code, so no member's synthetic email (<team code>-<email>) can take it.
const Email = "_gatex-fixed-passthrough@system.invalid"

// Users is upstream's user repository.
type Users interface {
	GetByEmail(ctx context.Context, email string) (*service.User, error)
	Create(ctx context.Context, user *service.User) error
}

// Admin is upstream's admin service (the allowed groups and the auth cache).
type Admin interface {
	UpdateUser(ctx context.Context, id int64, input *service.UpdateUserInput) (*service.User, error)
}

// PublicGroup reports the public group: known=false while its id is not read
// yet, id 0 while none exists (nothing published).
type PublicGroup func() (id int64, known bool)

// ErrNotReady: there is no public group yet (no model published), or its id is
// not loaded yet.
var ErrNotReady = errors.New("gatex fixed passthrough: the public group does not exist yet")

// Account ensures the system account.
type Account struct {
	users Users
	admin Admin
	group PublicGroup
	mu    sync.Mutex
}

// New returns the account keeper.
func New(users Users, admin Admin, group PublicGroup) *Account {
	return &Account{users: users, admin: admin, group: group}
}

// Ensure returns the account's upstream user id and the public group id,
// creating the user, or adding the public group to it, when missing.
func (a *Account) Ensure(ctx context.Context) (userID, groupID int64, err error) {
	gid, known := a.group()
	if !known || gid <= 0 {
		return 0, 0, ErrNotReady
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	u, err := a.users.GetByEmail(ctx, Email)
	if errors.Is(err, service.ErrUserNotFound) {
		u, err = a.create(ctx, gid)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("gatex fixed passthrough account: %w", err)
	}
	if !slices.Contains(u.AllowedGroups, gid) {
		groups := append(slices.Clone(u.AllowedGroups), gid)
		restrict := true
		if _, err := a.admin.UpdateUser(ctx, u.ID, &service.UpdateUserInput{AllowedGroups: &groups, RestrictPublicGroups: &restrict}); err != nil {
			return 0, 0, fmt.Errorf("gatex fixed passthrough account: public group: %w", err)
		}
	}
	return u.ID, gid, nil
}

func (a *Account) create(ctx context.Context, gid int64) (*service.User, error) {
	pw := make([]byte, 32)
	if _, err := rand.Read(pw); err != nil {
		return nil, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(pw)), bcrypt.MinCost)
	if err != nil {
		return nil, err
	}
	u := &service.User{
		Email:                Email,
		Username:             "小模型固定入口",
		Notes:                "GateX 小模型固定入口：没带 GateX Key 的调用记在这里。由 GateX 自动创建，不能登录。",
		PasswordHash:         string(hash),
		Role:                 service.RoleUser,
		Status:               service.StatusActive,
		AllowedGroups:        []int64{gid},
		RestrictPublicGroups: true,
	}
	if err := a.users.Create(ctx, u); err != nil {
		if errors.Is(err, service.ErrEmailExists) { // another instance created it
			return a.users.GetByEmail(ctx, Email)
		}
		return nil, err
	}
	return u, nil
}
