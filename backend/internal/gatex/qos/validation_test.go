//go:build unit

package qos

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCreateQueue_KeepsCodeCaseAndChecksFormat(t *testing.T) {
	in := CreateQueueInput{
		Code:           "  Tier \t 1 ",
		Name:           "基础档",
		Priority:       3,
		MaxWaitSeconds: 10,
		OverflowMode:   OverflowRetryPool,
		MinPct:         10,
		MaxPct:         50,
	}
	require.NoError(t, ValidateCreateQueue(&in))
	require.Equal(t, "Tier 1", in.Code)

	for _, ok := range []string{"default", "Tier 1", "VIP_Gold-2", "ab", "Tier 1 Premium"} {
		good := in
		good.Code = ok
		require.NoError(t, ValidateCreateQueue(&good), ok)
		require.Equal(t, ok, good.Code)
	}
	for _, code := range []string{"1invalid", "T", " ", "Tier 1!", "Tier_一", "-tier", strings.Repeat("a", 65)} {
		bad := in
		bad.Code = code
		require.ErrorIs(t, ValidateCreateQueue(&bad), ErrInvalidInput, code)
	}
}

func TestValidateUpdateQueue_DefaultAllowsCodeChangeLocksMinPct(t *testing.T) {
	code := " Tier 1 "
	in := UpdateQueueInput{
		Code:           &code,
		Name:           "Tier 1 基础档",
		Priority:       3,
		MaxWaitSeconds: 10,
		OverflowMode:   OverflowRetryPool,
		MaxPct:         100,
	}
	require.NoError(t, ValidateUpdateQueue(&in, true))
	require.NotNil(t, in.Code)
	require.Equal(t, "Tier 1", *in.Code)

	badCode := "BAD!"
	inBadCode := in
	inBadCode.Code = &badCode
	require.ErrorIs(t, ValidateUpdateQueue(&inBadCode, true), ErrInvalidInput)

	minPct := 20
	inMin := in
	inMin.MinPct = &minPct
	require.ErrorIs(t, ValidateUpdateQueue(&inMin, true), ErrDefaultQueueLocked)
}

func TestValidateUpdateTemplate_AllowsCodeChangeAndChecksFormat(t *testing.T) {
	code := " Tier1-Preset "
	in := UpdateTemplateInput{
		Code:                  &code,
		Name:                  "Tier 1 预设",
		DefaultPriority:       3,
		DefaultMaxWaitSeconds: 10,
		DefaultOverflowMode:   OverflowRetryPool,
		DefaultMinPct:         20,
		DefaultMaxPct:         70,
	}
	require.NoError(t, ValidateUpdateTemplate(&in))
	require.NotNil(t, in.Code)
	require.Equal(t, "tier1-preset", *in.Code)

	badCode := "x"
	inBad := in
	inBad.Code = &badCode
	require.ErrorIs(t, ValidateUpdateTemplate(&inBad), ErrInvalidInput)
}

func TestValidateWaitSeconds_AllowsArbitraryPositiveInt(t *testing.T) {
	for _, wait := range []int{120, 3600} {
		inCreate := CreateQueueInput{
			Code:           "slow_queue",
			Name:           "慢模型队列",
			Priority:       2,
			MaxWaitSeconds: wait,
			OverflowMode:   OverflowRetryPool,
			MinPct:         10,
			MaxPct:         50,
		}
		require.NoError(t, ValidateCreateQueue(&inCreate))

		inUpdate := UpdateQueueInput{
			Name:           "慢模型队列",
			Priority:       2,
			MaxWaitSeconds: wait,
			OverflowMode:   OverflowRetryPool,
			MaxPct:         100,
		}
		require.NoError(t, ValidateUpdateQueue(&inUpdate, true))

		inTpl := CreateTemplateInput{
			Code:                  "slow_tpl",
			Name:                  "慢模型模板",
			DefaultPriority:       2,
			DefaultMaxWaitSeconds: wait,
			DefaultOverflowMode:   OverflowRetryPool,
			DefaultMinPct:         10,
			DefaultMaxPct:         50,
		}
		require.NoError(t, ValidateCreateTemplate(&inTpl))
	}

	for _, badWait := range []int{0, -5} {
		badCreate := CreateQueueInput{
			Code:           "bad_queue",
			Name:           "无效等待",
			Priority:       2,
			MaxWaitSeconds: badWait,
			OverflowMode:   OverflowRetryPool,
			MinPct:         10,
			MaxPct:         50,
		}
		require.ErrorIs(t, ValidateCreateQueue(&badCreate), ErrInvalidInput)

		badUpdate := UpdateQueueInput{
			Name:           "无效等待",
			Priority:       2,
			MaxWaitSeconds: badWait,
			OverflowMode:   OverflowRetryPool,
			MaxPct:         100,
		}
		require.ErrorIs(t, ValidateUpdateQueue(&badUpdate, true), ErrInvalidInput)

		badTpl := CreateTemplateInput{
			Code:                  "bad_tpl",
			Name:                  "无效模板",
			DefaultPriority:       2,
			DefaultMaxWaitSeconds: badWait,
			DefaultOverflowMode:   OverflowRetryPool,
			DefaultMinPct:         10,
			DefaultMaxPct:         50,
		}
		require.ErrorIs(t, ValidateCreateTemplate(&badTpl), ErrInvalidInput)
	}
}

func TestValidateQueue_BillingMultiplierTiers(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	base := CreateQueueInput{
		Code:           "premium",
		Name:           "高优",
		Priority:       1,
		MaxWaitSeconds: 10,
		OverflowMode:   OverflowRetryPool,
		MinPct:         10,
		MaxPct:         50,
	}

	omitted := base
	require.NoError(t, ValidateCreateQueue(&omitted))
	require.NotNil(t, omitted.BillingMultiplier)
	require.Equal(t, 1.0, *omitted.BillingMultiplier)

	for _, v := range []float64{0.5, 1.0, 1.5} {
		in := base
		in.BillingMultiplier = f(v)
		require.NoError(t, ValidateCreateQueue(&in), v)
		require.Equal(t, v, *in.BillingMultiplier)

		up := UpdateQueueInput{Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 50, BillingMultiplier: f(v)}
		require.NoError(t, ValidateUpdateQueue(&up, false), v)
	}

	for _, v := range []float64{0, -1, 0.75, 2} {
		in := base
		in.BillingMultiplier = f(v)
		var ie *InputError
		require.ErrorAs(t, ValidateCreateQueue(&in), &ie, v)
		require.Equal(t, "billing_multiplier", ie.Field)

		up := UpdateQueueInput{Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 50, BillingMultiplier: f(v)}
		require.ErrorIs(t, ValidateUpdateQueue(&up, false), ErrInvalidInput, v)
	}

	keep := UpdateQueueInput{Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 50}
	require.NoError(t, ValidateUpdateQueue(&keep, false))
	require.Nil(t, keep.BillingMultiplier, "omitted on update keeps the stored tier")
}
