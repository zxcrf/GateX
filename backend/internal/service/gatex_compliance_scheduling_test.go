//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// Behaviour-level guard for the compliance hook's placement: the schedulers must
// actually shrink the candidate set, not merely mention the filter. The tripwire
// test counts GATEX-HOOK markers, so it cannot tell a filter that runs before the
// return from one that runs after it; these tests observe the returned accounts.

// gatexComplianceSchedulingCache is a SchedulerCache that serves a fixed account
// pool through the two snapshot read paths the schedulers use. Every read hands
// out a fresh copy: compactSchedulableAccounts and filterAccountsByGatexCompliance
// both compact the slice in place, so a shared backing array would leak the
// previous call's filtering into the next one.
type gatexComplianceSchedulingCache struct {
	SchedulerCache
	pool []Account
}

func (c *gatexComplianceSchedulingCache) GetSnapshotValues(context.Context, SchedulerBucket) ([]Account, bool, error) {
	return append([]Account(nil), c.pool...), true, nil
}

func (c *gatexComplianceSchedulingCache) GetAccount(_ context.Context, accountID int64) (*Account, error) {
	for i := range c.pool {
		if c.pool[i].ID == accountID {
			account := c.pool[i]
			return &account, nil
		}
	}
	return nil, nil
}

// gatexComplianceSchedulingPool is the three-account candidate set the gateway
// test schedules over: A reaches data level 5, B reaches 2, C carries no extra
// and therefore falls back to level 1.
func gatexComplianceSchedulingPool(internalA bool) []Account {
	extraA := map[string]any{GatexExtraKeyGuardMaxDataLevel: 5}
	if internalA {
		extraA[GatexExtraKeyGuardIsInternal] = true
	}
	return []Account{
		{ID: 1, Name: "A", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Extra: extraA},
		{ID: 2, Name: "B", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
			Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 2}},
		{ID: 3, Name: "C", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
			Extra: map[string]any{}},
	}
}

func newGatexComplianceSchedulingGateway(pool []Account) *GatewayService {
	return &GatewayService{
		schedulerSnapshot: NewSchedulerSnapshotService(&gatexComplianceSchedulingCache{pool: pool}, nil, nil, nil, nil),
	}
}

func gatexComplianceSchedulingAccountIDs(accounts []Account) []int64 {
	ids := make([]int64, 0, len(accounts))
	for i := range accounts {
		ids = append(ids, accounts[i].ID)
	}
	return ids
}

// TestGatexComplianceSchedulingGatewayListTrimsCandidates proves
// GatewayService.listSchedulableAccounts drops the vetoed accounts before it
// returns. Moving the filter past the return statement leaves the marker count
// intact but fails every assertion below.
func TestGatexComplianceSchedulingGatewayListTrimsCandidates(t *testing.T) {
	svc := newGatexComplianceSchedulingGateway(gatexComplianceSchedulingPool(true))

	accounts, _, err := svc.listSchedulableAccounts(gatexComplianceCtx(nil), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, []int64{1, 2, 3}, gatexComplianceSchedulingAccountIDs(accounts),
		"no requirement must keep the whole pool in its original order")

	accounts, _, err = svc.listSchedulableAccounts(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 4}), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, gatexComplianceSchedulingAccountIDs(accounts),
		"level 4 must keep only the account that reaches level 5")

	accounts, _, err = svc.listSchedulableAccounts(gatexComplianceCtx(&GatexComplianceRequirement{RequireInternal: true}), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, []int64{1}, gatexComplianceSchedulingAccountIDs(accounts),
		"internal-only must keep only the account flagged guard_is_internal")

	accounts, _, err = svc.listSchedulableAccounts(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 7}), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Empty(t, gatexComplianceSchedulingAccountIDs(accounts),
		"a level no account reaches must empty the candidate set instead of panicking")
}

// TestGatexComplianceSchedulingGeminiCompatGetAccountVetoes proves the
// load-by-id path reports the veto as ErrGatexComplianceVetoed, which the
// callers' existing "if err != nil" guard already handles.
func TestGatexComplianceSchedulingGeminiCompatGetAccountVetoes(t *testing.T) {
	pool := []Account{{
		ID: 11, Name: "gemini-level-1", Platform: PlatformGemini, Type: AccountTypeAPIKey,
		Status: StatusActive, Schedulable: true,
		Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 1},
	}}
	svc := &GeminiMessagesCompatService{
		schedulerSnapshot: NewSchedulerSnapshotService(&gatexComplianceSchedulingCache{pool: pool}, nil, nil, nil, nil),
	}

	account, err := svc.getSchedulableAccount(gatexComplianceCtx(nil), 11)
	require.NoError(t, err)
	require.NotNil(t, account)
	require.Equal(t, int64(11), account.ID)

	account, err = svc.getSchedulableAccount(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 5}), 11)
	require.Nil(t, account)
	require.ErrorIs(t, err, ErrGatexComplianceVetoed)
}

// TestGatexComplianceSchedulingOpenAISchedulerVetoes proves the OpenAI
// candidate filter rejects the account with the named reason the filter stats
// record.
func TestGatexComplianceSchedulingOpenAISchedulerVetoes(t *testing.T) {
	scheduler := &defaultOpenAIAccountScheduler{}
	account := &Account{
		ID: 21, Name: "openai-level-1", Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Status: StatusActive, Schedulable: true,
		Extra: map[string]any{GatexExtraKeyGuardMaxDataLevel: 1},
	}

	compatible, reason := scheduler.isAccountRequestCompatibleReason(gatexComplianceCtx(nil), account, OpenAIAccountScheduleRequest{})
	require.True(t, compatible)
	require.Empty(t, reason)

	compatible, reason = scheduler.isAccountRequestCompatibleReason(gatexComplianceCtx(&GatexComplianceRequirement{DataLevel: 5}), account, OpenAIAccountScheduleRequest{})
	require.False(t, compatible)
	require.Equal(t, "guard_data_level", reason)
}
