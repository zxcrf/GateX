package fixedpass

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type fakeUsers struct {
	byEmail map[string]*service.User
	creates int
	raced   bool // Create answers ErrEmailExists once (another instance won)
}

func (f *fakeUsers) GetByEmail(_ context.Context, email string) (*service.User, error) {
	u, ok := f.byEmail[email]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (f *fakeUsers) Create(_ context.Context, u *service.User) error {
	f.creates++
	if f.raced {
		f.byEmail[u.Email] = &service.User{ID: 41, Email: u.Email, AllowedGroups: []int64{9}}
		return service.ErrEmailExists
	}
	u.ID = 40
	cp := *u
	f.byEmail[u.Email] = &cp
	return nil
}

type fakeAdmin struct {
	users   *fakeUsers
	updates int
}

func (a *fakeAdmin) UpdateUser(_ context.Context, id int64, in *service.UpdateUserInput) (*service.User, error) {
	a.updates++
	for _, u := range a.users.byEmail {
		if u.ID == id {
			u.AllowedGroups = *in.AllowedGroups
			u.RestrictPublicGroups = *in.RestrictPublicGroups
			return u, nil
		}
	}
	return nil, service.ErrUserNotFound
}

func TestEnsure(t *testing.T) {
	ctx := context.Background()
	users := &fakeUsers{byEmail: map[string]*service.User{}}
	admin := &fakeAdmin{users: users}
	gid, known := int64(0), false
	a := New(users, admin, func() (int64, bool) { return gid, known })

	_, _, err := a.Ensure(ctx)
	require.ErrorIs(t, err, ErrNotReady, "public group id not loaded")
	known = true
	_, _, err = a.Ensure(ctx)
	require.ErrorIs(t, err, ErrNotReady, "nothing published: no public group")
	require.Zero(t, users.creates)

	gid = 9
	uid, g, err := a.Ensure(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(40), uid)
	require.Equal(t, int64(9), g)
	u := users.byEmail[Email]
	require.Equal(t, service.RoleUser, u.Role)
	require.Equal(t, service.StatusActive, u.Status)
	require.Equal(t, []int64{9}, u.AllowedGroups)
	require.True(t, u.RestrictPublicGroups)
	require.Zero(t, u.Concurrency, "unlimited user concurrency")
	require.NotEmpty(t, u.PasswordHash)

	uid, _, err = a.Ensure(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(40), uid)
	require.Equal(t, 1, users.creates, "created once")
	require.Zero(t, admin.updates)

	users.byEmail[Email].AllowedGroups = []int64{3}
	_, _, err = a.Ensure(ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{3, 9}, users.byEmail[Email].AllowedGroups, "the public group is given back, other groups kept")

	users.byEmail[Email].Status = service.StatusDisabled
	_, _, err = a.Ensure(ctx)
	require.NoError(t, err)
	require.Equal(t, service.StatusDisabled, users.byEmail[Email].Status, "an administrator's disable is kept")
}

func TestEnsureRace(t *testing.T) {
	users := &fakeUsers{byEmail: map[string]*service.User{}, raced: true}
	a := New(users, &fakeAdmin{users: users}, func() (int64, bool) { return 9, true })
	uid, _, err := a.Ensure(context.Background())
	require.NoError(t, err)
	require.Equal(t, int64(41), uid, "the row another instance created is used")
}
