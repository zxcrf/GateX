//go:build unit

package gatex

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/gatex/guard"
	"github.com/Wei-Shaw/sub2api/internal/gatex/providers"
	"github.com/Wei-Shaw/sub2api/internal/gatex/teamsvc"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeGuardAccounts embeds the interface so only the two methods the guard
// adapter uses are implemented; anything else panics, which is what a test
// wants when the adapter reaches for a method it should not.
type fakeGuardAccounts struct {
	providers.Accounts
	acc     *service.Account
	getErr  error
	updErr  error
	updates map[string]any
}

func (f *fakeGuardAccounts) GetAccount(context.Context, int64) (*service.Account, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.acc, nil
}

func (f *fakeGuardAccounts) UpdateAccountExtra(_ context.Context, _ int64, updates map[string]any) error {
	f.updates = updates
	return f.updErr
}

type fakeGuardKeys struct {
	teamsvc.APIKeyLister
	err error
}

func (f *fakeGuardKeys) GetByID(context.Context, int64) (*service.APIKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &service.APIKey{}, nil
}

// TestGuardAdminNilStaysNil: a nil *guard.Service must become a nil interface,
// otherwise registerGuard mounts the routes and the first request panics.
func TestGuardAdminNilStaysNil(t *testing.T) {
	require.Nil(t, guardAdmin(nil))
	require.NotNil(t, guardAdmin(&guard.Service{}))
}

func TestGuardExtraInt(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   any
		want int
		ok   bool
	}{
		{"int", 5, 5, true},
		{"int32", int32(6), 6, true},
		{"int64", int64(7), 7, true},
		{"float64 integral", float64(4), 4, true},
		{"float64 fractional", 4.5, 0, false},
		{"json number", json.Number("3"), 3, true},
		{"json number invalid", json.Number("x"), 0, false},
		{"string", "5", 0, false},
		{"nil", nil, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := guardExtraInt(tc.in)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGuardAccountStoreReadsTheTwoKeys(t *testing.T) {
	ctx := context.Background()
	store := guardAccountStore{accounts: &fakeGuardAccounts{acc: &service.Account{
		ID: 42,
		Extra: map[string]any{
			guard.ExtraKeyGuardMaxDataLevel: float64(6),
			guard.ExtraKeyGuardIsInternal:   true,
			"privacy_mode":                  "strict",
		},
	}}}

	got, err := store.GetAccountCompliance(ctx, 42)
	require.NoError(t, err)
	require.EqualValues(t, 42, got.AccountID)
	require.EqualValues(t, 6, got.MaxDataLevel)
	require.True(t, got.IsInternal)
	require.True(t, got.Configured)
	require.Equal(t, "strict", got.Extra["privacy_mode"], "the rest of the map is carried through")
}

func TestGuardAccountStoreDefaultsWhenUnconfigured(t *testing.T) {
	ctx := context.Background()
	store := guardAccountStore{accounts: &fakeGuardAccounts{acc: &service.Account{ID: 1}}}

	got, err := store.GetAccountCompliance(ctx, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.MaxDataLevel, "an absent key means level 1")
	require.False(t, got.IsInternal)
	require.False(t, got.Configured)
}

func TestGuardAccountStoreMapsNotFound(t *testing.T) {
	ctx := context.Background()
	store := guardAccountStore{accounts: &fakeGuardAccounts{getErr: service.ErrAccountNotFound}}

	_, err := store.GetAccountCompliance(ctx, 9)
	require.ErrorIs(t, err, guard.ErrAccountNotFound)
}

func TestGuardAccountStoreMergesOnlyTheGivenKeys(t *testing.T) {
	ctx := context.Background()
	fake := &fakeGuardAccounts{}
	store := guardAccountStore{accounts: fake}

	require.NoError(t, store.UpdateAccountExtra(ctx, 7, map[string]any{
		guard.ExtraKeyGuardMaxDataLevel: 3,
	}))
	require.Equal(t, map[string]any{guard.ExtraKeyGuardMaxDataLevel: 3}, fake.updates,
		"the adapter must send only the keys it was given, never the whole map")
}

func TestGuardAccountStoreWrapsUpdateFailure(t *testing.T) {
	ctx := context.Background()
	store := guardAccountStore{accounts: &fakeGuardAccounts{updErr: errors.New("upstream down")}}

	err := store.UpdateAccountExtra(ctx, 7, map[string]any{guard.ExtraKeyGuardIsInternal: true})
	require.ErrorIs(t, err, guard.ErrAccountUpdateFailed)
}

func TestGuardAPIKeyLookup(t *testing.T) {
	ctx := context.Background()

	ok, err := guardAPIKeyLookup{keys: &fakeGuardKeys{}}.Exists(ctx, 1)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = guardAPIKeyLookup{keys: &fakeGuardKeys{err: service.ErrAPIKeyNotFound}}.Exists(ctx, 1)
	require.NoError(t, err)
	require.False(t, ok, "a missing key is (false, nil), not an error")

	// A database failure must not look like a missing key.
	boom := errors.New("connection reset")
	_, err = guardAPIKeyLookup{keys: &fakeGuardKeys{err: boom}}.Exists(ctx, 1)
	require.ErrorIs(t, err, boom)
}
