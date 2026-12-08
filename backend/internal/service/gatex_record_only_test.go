//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// RecordOnly (the passthrough entry) writes the usage row but never prices it:
// the same priced model and token counts that are charged normally cost 0.
func TestOpenAIGatewayServiceRecordUsage_RecordOnlyNeverCharges(t *testing.T) {
	run := func(recordOnly bool) (*openAIRecordUsageLogRepoStub, *openAIRecordUsageBillingRepoStub) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID: "resp_record_only",
				Usage:     OpenAIUsage{InputTokens: 1200, OutputTokens: 300},
				Model:     "gpt-5.1",
				Duration:  time.Second,
			},
			APIKey:        &APIKey{ID: 1000, Group: &Group{RateMultiplier: 1}},
			User:          &User{ID: 2000},
			Account:       &Account{ID: 3000, Type: AccountTypeAPIKey},
			APIKeyService: &openAIRecordUsageAPIKeyQuotaStub{},
			RecordOnly:    recordOnly,
		})
		require.NoError(t, err)
		return usageRepo, billingRepo
	}

	charged, _ := run(false)
	require.Greater(t, charged.lastLog.ActualCost, 0.0, "precondition: the model is priced")

	usageRepo, billingRepo := run(true)
	require.Equal(t, 1, usageRepo.calls, "the call is still recorded")
	require.Equal(t, "gpt-5.1", usageRepo.lastLog.Model)
	require.Zero(t, usageRepo.lastLog.TotalCost)
	require.Zero(t, usageRepo.lastLog.ActualCost)
	require.NotNil(t, billingRepo.lastCmd)
	require.Zero(t, billingRepo.lastCmd.BalanceCost)
	require.Zero(t, billingRepo.lastCmd.SubscriptionCost)
}
