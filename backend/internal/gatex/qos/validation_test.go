//go:build unit

package qos

import (
	"math"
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

func TestValidateWaitSeconds_EnforcesSafeRange1To300(t *testing.T) {
	for _, wait := range []int{1, 45, 120, 300} {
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

	for _, badWait := range []int{0, -5, 301, 3600} {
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

func TestValidateQueue_WaitDepthPerUserAndGroupTag(t *testing.T) {
	ip := func(v int) *int { return &v }
	sp := func(s string) *string { return &s }

	base := CreateQueueInput{
		Code:           "v2_queue",
		Name:           "v2 队列",
		Priority:       2,
		MaxWaitSeconds: 10,
		OverflowMode:   OverflowRetryPool,
		MinPct:         10,
		MaxPct:         50,
	}

	// Omitted wait depth defaults to ("pct", 50).
	omitted := base
	require.NoError(t, ValidateCreateQueue(&omitted))
	require.Equal(t, WaitDepthModePct, omitted.WaitDepthMode)
	require.NotNil(t, omitted.WaitDepthValue)
	require.Equal(t, 50, *omitted.WaitDepthValue)

	// Valid pct 0..500, fixed >= 0, per_user_max >= 0, group_tag <= 64 runes.
	validPct := base
	validPct.WaitDepthMode = WaitDepthModePct
	validPct.WaitDepthValue = ip(500)
	validPct.PerUserMax = 10
	validPct.GroupTag = "  研发部  "
	require.NoError(t, ValidateCreateQueue(&validPct))
	require.Equal(t, "研发部", validPct.GroupTag)

	validFixed := base
	validFixed.WaitDepthMode = WaitDepthModeFixed
	validFixed.WaitDepthValue = ip(0)
	require.NoError(t, ValidateCreateQueue(&validFixed))

	// Invalid wait_depth_mode / value / per_user_max / group_tag.
	for _, tc := range []struct {
		name   string
		mutate func(*CreateQueueInput)
	}{
		{"bad mode", func(c *CreateQueueInput) { c.WaitDepthMode = "ratio"; c.WaitDepthValue = ip(10) }},
		{"pct > 500", func(c *CreateQueueInput) { c.WaitDepthMode = WaitDepthModePct; c.WaitDepthValue = ip(501) }},
		{"pct < 0", func(c *CreateQueueInput) { c.WaitDepthMode = WaitDepthModePct; c.WaitDepthValue = ip(-1) }},
		{"fixed < 0", func(c *CreateQueueInput) { c.WaitDepthMode = WaitDepthModeFixed; c.WaitDepthValue = ip(-1) }},
		{"per_user_max < 0", func(c *CreateQueueInput) { c.PerUserMax = -1 }},
		{"group_tag too long", func(c *CreateQueueInput) { c.GroupTag = strings.Repeat("部", 65) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := base
			tc.mutate(&bad)
			require.ErrorIs(t, ValidateCreateQueue(&bad), ErrInvalidInput)
		})
	}

	// Update: omitted wait depth keeps stored (nil/nil); mismatched pair rejected.
	keep := UpdateQueueInput{Name: "v2", Priority: 2, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 50}
	require.NoError(t, ValidateUpdateQueue(&keep, false))
	require.Nil(t, keep.WaitDepthMode)
	require.Nil(t, keep.WaitDepthValue)

	mismatch1 := keep
	mismatch1.WaitDepthMode = sp(WaitDepthModeFixed)
	require.ErrorIs(t, ValidateUpdateQueue(&mismatch1, false), ErrInvalidInput)

	mismatch2 := keep
	mismatch2.WaitDepthValue = ip(20)
	require.ErrorIs(t, ValidateUpdateQueue(&mismatch2, false), ErrInvalidInput)

	// Template wait depth defaults & bounds.
	tpl := CreateTemplateInput{
		Code:                  "v2_tpl",
		Name:                  "v2 模板",
		DefaultPriority:       2,
		DefaultMaxWaitSeconds: 10,
		DefaultOverflowMode:   OverflowRetryPool,
		DefaultMinPct:         10,
		DefaultMaxPct:         50,
	}
	require.NoError(t, ValidateCreateTemplate(&tpl))
	require.Equal(t, WaitDepthModePct, tpl.DefaultWaitDepthMode)
	require.NotNil(t, tpl.DefaultWaitDepthValue)
	require.Equal(t, 50, *tpl.DefaultWaitDepthValue)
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

	for _, v := range []float64{0.1, 0.25, 0.5, 0.8, 1.0, 1.25, 1.5, 2.0, 10.0} {
		in := base
		in.BillingMultiplier = f(v)
		require.NoError(t, ValidateCreateQueue(&in), v)
		require.Equal(t, v, *in.BillingMultiplier)

		up := UpdateQueueInput{Name: "高优", Priority: 1, MaxWaitSeconds: 10, OverflowMode: OverflowRetryPool, MaxPct: 50, BillingMultiplier: f(v)}
		require.NoError(t, ValidateUpdateQueue(&up, false), v)
		require.Equal(t, v, *up.BillingMultiplier)
	}

	for _, v := range []float64{0, -1, 0.05, 10.01, 1.234, math.NaN(), math.Inf(1)} {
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
