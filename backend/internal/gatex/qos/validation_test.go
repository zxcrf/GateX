//go:build unit

package qos

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateCreateQueue_AllowsDefaultCodeAndChecksFormat(t *testing.T) {
	in := CreateQueueInput{
		Code:           "  DEFAULT ",
		Name:           "基础档",
		Priority:       3,
		MaxWaitSeconds: 10,
		OverflowMode:   OverflowRetryPool,
		MinPct:         10,
		MaxPct:         50,
	}
	require.NoError(t, ValidateCreateQueue(&in))
	require.Equal(t, "default", in.Code)

	bad := in
	bad.Code = "1invalid"
	err := ValidateCreateQueue(&bad)
	require.ErrorIs(t, err, ErrInvalidInput)
}

func TestValidateUpdateQueue_DefaultAllowsCodeChangeLocksMinPct(t *testing.T) {
	code := " Tier1 "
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
	require.Equal(t, "tier1", *in.Code)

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
