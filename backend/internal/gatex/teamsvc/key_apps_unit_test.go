//go:build unit

package teamsvc

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/authsvc"
	"github.com/Wei-Shaw/sub2api/internal/gatex/domain"
	"github.com/Wei-Shaw/sub2api/internal/gatex/store"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// The application name of a key labels cached dashboard answers: SetKeyApp must
// tell the composition root once the store write succeeded, and stay silent when
// it did not (invalid input, refusal, missing key, store failure).

const (
	keyAppOwnerNative = int64(11) // the caller who owns the key
	keyAppOtherNative = int64(12) // a plain member who does not
)

type keyAppUsers struct{}

func (keyAppUsers) Create(context.Context, *service.User) error { return nil }
func (keyAppUsers) GetByID(context.Context, int64) (*service.User, error) {
	return &service.User{ID: keyAppOwnerNative, Role: service.RoleUser, Status: service.StatusActive}, nil
}
func (keyAppUsers) AdjustBalance(context.Context, int64, float64) (service.BalanceChange, error) {
	return service.BalanceChange{}, nil
}

type keyAppAdmin struct{}

func (keyAppAdmin) UpdateUser(context.Context, int64, *service.UpdateUserInput) (*service.User, error) {
	return nil, nil
}
func (keyAppAdmin) DeleteUser(context.Context, int64) error { return nil }

type keyAppSessions struct{}

func (keyAppSessions) RevokeAllUserSessions(context.Context, int64) error { return nil }

type keyAppSettings struct{}

func (keyAppSettings) GetDefaultConcurrency(context.Context) int            { return 3 }
func (keyAppSettings) IsUngroupedKeySchedulingAllowed(context.Context) bool { return false }
func (keyAppSettings) IsRegistrationEnabled(context.Context) bool           { return false }
func (keyAppSettings) IsBackendModeEnabled(context.Context) bool            { return false }

// keyAppKeys answers GetByID with keyAppKey (unless keyAppErr is set) and counts
// nothing: the store write is the only SQL SetKeyApp issues.
type keyAppKeys struct{ err error }

func (keyAppKeys) ListByUserID(context.Context, int64, pagination.PaginationParams, service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (k keyAppKeys) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	if k.err != nil {
		return nil, k.err
	}
	return &service.APIKey{ID: id, UserID: keyAppOwnerNative}, nil
}
func (keyAppKeys) Update(context.Context, *service.APIKey, service.APIKeyUpdateFields) error {
	return nil
}

type keyAppAuthCache struct{}

func (keyAppAuthCache) InvalidateAuthCacheByUserID(context.Context, int64) {}
func (keyAppAuthCache) InvalidateAuthCacheByKey(context.Context, string)   {}

type keyAppBilling struct{}

func (keyAppBilling) InvalidateUserBalance(context.Context, int64) error { return nil }

type keyAppPeople struct{}

func (keyAppPeople) ForceLogout(context.Context, int64) (authsvc.ForceLogoutResult, error) {
	return authsvc.ForceLogoutResult{}, nil
}
func (keyAppPeople) AdminResetPassword(context.Context, int64, string, bool) error { return nil }

// newKeyAppService builds a Service around sqlmock: no database is needed, and
// the store write is the expectation under test.
func newKeyAppService(t *testing.T, keys keyAppKeys) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(store.New(db), Deps{
		Users: keyAppUsers{}, Admin: keyAppAdmin{}, Sessions: keyAppSessions{}, Settings: keyAppSettings{},
		APIKeys: keys, AuthCache: keyAppAuthCache{}, BillingCache: keyAppBilling{}, PersonSessions: keyAppPeople{},
		NoBalanceHistory: true,
	})
	require.NoError(t, err)
	return svc, mock
}

// keyAppActor builds the actor of a plain member of one business team.
func keyAppActor(t *testing.T, nativeID int64) Actor {
	t.Helper()
	a, err := NewMemberActor(&domain.MemberDetail{
		Member: domain.Member{ID: 3, TeamID: 7, Role: domain.RoleTeamMember, NativeUserID: nativeID},
		Team:   domain.Team{ID: 7, Path: "/1/7/", Kind: domain.KindBusiness},
	}, service.RoleUser)
	require.NoError(t, err)
	return a
}

// A rename that commits notifies once with the stored name.
func TestSetKeyAppNotifiesAfterTheWrite(t *testing.T) {
	svc, mock := newKeyAppService(t, keyAppKeys{})
	var calls atomic.Int64
	svc.SetOnKeyAppChanged(func() { calls.Add(1) })
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO gatex_api_key_apps")).WillReturnResult(sqlmock.NewResult(0, 1))

	name, err := svc.SetKeyApp(context.Background(), keyAppActor(t, keyAppOwnerNative), 42, "  知识库助手  ")
	require.NoError(t, err)
	require.Equal(t, "知识库助手", name)
	require.NoError(t, mock.ExpectationsWereMet())
	require.EqualValues(t, 1, calls.Load(), "a committed rename invalidates the cached answers")
}

// Clearing the name ("" deletes the row) is a write like any other: the labels
// left the board and the pivot, so they must be dropped too.
func TestSetKeyAppClearingTheNameNotifies(t *testing.T) {
	svc, mock := newKeyAppService(t, keyAppKeys{})
	var calls atomic.Int64
	svc.SetOnKeyAppChanged(func() { calls.Add(1) })
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM gatex_api_key_apps")).WillReturnResult(sqlmock.NewResult(0, 1))

	name, err := svc.SetKeyApp(context.Background(), keyAppActor(t, keyAppOwnerNative), 42, "")
	require.NoError(t, err)
	require.Equal(t, "", name)
	require.NoError(t, mock.ExpectationsWereMet())
	require.EqualValues(t, 1, calls.Load(), "clearing the name invalidates the cached answers")
}

// Every refusal before the write leaves the cache alone.
func TestSetKeyAppDoesNotNotifyWhenNothingWasWritten(t *testing.T) {
	cases := []struct {
		name  string
		keys  keyAppKeys
		actor func(*testing.T) Actor
		id    int64
		app   string
	}{
		{
			name:  "invalid input",
			actor: func(t *testing.T) Actor { return keyAppActor(t, keyAppOwnerNative) },
			app:   "bad\nname",
		},
		{
			name:  "key owned by someone else",
			actor: func(t *testing.T) Actor { return keyAppActor(t, keyAppOtherNative) },
			app:   "知识库助手",
		},
		{
			name:  "missing key",
			keys:  keyAppKeys{err: service.ErrAPIKeyNotFound},
			actor: func(t *testing.T) Actor { return keyAppActor(t, keyAppOwnerNative) },
			app:   "知识库助手",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := newKeyAppService(t, tc.keys)
			var calls atomic.Int64
			svc.SetOnKeyAppChanged(func() { calls.Add(1) })

			_, err := svc.SetKeyApp(context.Background(), tc.actor(t), 42, tc.app)
			require.Error(t, err)
			require.NoError(t, mock.ExpectationsWereMet(), "nothing reached the store")
			require.Zero(t, calls.Load(), "a refused rename must not drop the cache")
		})
	}
}

// A store failure is not a write: the cached answers still describe the row.
func TestSetKeyAppDoesNotNotifyWhenTheStoreFails(t *testing.T) {
	svc, mock := newKeyAppService(t, keyAppKeys{})
	var calls atomic.Int64
	svc.SetOnKeyAppChanged(func() { calls.Add(1) })
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO gatex_api_key_apps")).WillReturnError(errors.New("boom"))

	_, err := svc.SetKeyApp(context.Background(), keyAppActor(t, keyAppOwnerNative), 42, "知识库助手")
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Zero(t, calls.Load(), "a failed write must not drop the cache")
}

// The hook is optional: without it SetKeyApp writes and returns, and a nil
// Service stays harmless.
func TestSetKeyAppWithoutAHookIsHarmless(t *testing.T) {
	svc, mock := newKeyAppService(t, keyAppKeys{})
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO gatex_api_key_apps")).WillReturnResult(sqlmock.NewResult(0, 1))

	name, err := svc.SetKeyApp(context.Background(), keyAppActor(t, keyAppOwnerNative), 42, "知识库助手")
	require.NoError(t, err)
	require.Equal(t, "知识库助手", name)
	require.NoError(t, mock.ExpectationsWereMet())

	var nilSvc *Service
	nilSvc.SetOnKeyAppChanged(func() { t.Fatal("a nil Service has no hook") })
	nilSvc.notifyKeyAppChanged()
}

// Installing the hook while writes are in flight is safe under -race.
func TestSetOnKeyAppChangedIsSafeUnderConcurrentUse(t *testing.T) {
	svc, _ := newKeyAppService(t, keyAppKeys{})
	var calls atomic.Int64
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			svc.SetOnKeyAppChanged(func() { calls.Add(1) })
		}
		close(stop)
	}()
	for i := 0; i < 100; i++ {
		svc.notifyKeyAppChanged()
	}
	wg.Wait()
	<-stop
	// The last installed hook is in place and still called once per notify.
	before := calls.Load()
	svc.notifyKeyAppChanged()
	require.EqualValues(t, before+1, calls.Load())
}
