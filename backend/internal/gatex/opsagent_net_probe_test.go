//go:build unit

package gatex

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

type netProbeFakeAccounts struct {
	accounts map[int64]*service.Account
}

func (f netProbeFakeAccounts) CreateAccount(context.Context, *service.CreateAccountInput) (*service.Account, error) {
	return nil, errors.New("not implemented")
}

func (f netProbeFakeAccounts) UpdateAccount(context.Context, int64, *service.UpdateAccountInput) (*service.Account, error) {
	return nil, errors.New("not implemented")
}

func (f netProbeFakeAccounts) GetAccount(_ context.Context, id int64) (*service.Account, error) {
	if acc, ok := f.accounts[id]; ok {
		return acc, nil
	}
	return nil, errors.New("not found")
}

func (f netProbeFakeAccounts) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if acc, ok := f.accounts[id]; ok {
			out = append(out, acc)
		}
	}
	return out, nil
}

func (f netProbeFakeAccounts) ListAccountsForSchedulerScoreFilter(context.Context, string, string, string, string, int64, string) ([]service.Account, error) {
	return nil, errors.New("not implemented")
}

func (f netProbeFakeAccounts) DeleteAccount(context.Context, int64) error {
	return errors.New("not implemented")
}

func (f netProbeFakeAccounts) ClearAccountError(context.Context, int64) (*service.Account, error) {
	return nil, errors.New("not implemented")
}

func (f netProbeFakeAccounts) SetAccountSchedulable(context.Context, int64, bool) (*service.Account, error) {
	return nil, errors.New("not implemented")
}

func TestModuleUpstreamProbeTargetStripsCredentials(t *testing.T) {
	const secret = "URL-SECRET-MARKER"
	accounts := netProbeFakeAccounts{accounts: map[int64]*service.Account{
		42: {
			ID:       42,
			Platform: service.PlatformOpenAI,
			Type:     service.AccountTypeAPIKey,
			Credentials: map[string]any{
				"base_url": "https://user:" + secret + "@upstream.example/v1?token=" + secret + "#frag",
				"api_key":  "sk-upstream-" + secret,
			},
		},
	}}
	m := &Module{deps: ModuleDeps{Providers: accounts}}
	deps := m.opsAgentDeps(Options{}, ModuleDeps{Providers: accounts})
	require.NotNil(t, deps.UpstreamAccount)

	target, err := deps.UpstreamAccount(context.Background(), 42)
	require.NoError(t, err)
	require.Equal(t, int64(42), target.AccountID)
	require.Equal(t, service.PlatformOpenAI, target.Platform)
	require.Equal(t, service.AccountTypeAPIKey, target.AccountType)
	require.Equal(t, "https://upstream.example/v1", target.URL)
	require.NotContains(t, target.URL, secret)
	require.NotContains(t, target.URL, "user")

	_, err = deps.UpstreamAccount(context.Background(), 999)
	require.Error(t, err)
	require.NotContains(t, err.Error(), secret)

	empty := &Module{}
	_, err = empty.upstreamProbeTarget(context.Background(), 42)
	require.Error(t, err)
}
